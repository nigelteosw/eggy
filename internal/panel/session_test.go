package panel

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nigelteosw/eggy/internal/auth/session"
	"github.com/nigelteosw/eggy/internal/ports"
	sqlitestore "github.com/nigelteosw/eggy/internal/storage/sqlite"
)

// fakeAccounts is a mutable account list, so a test can remove someone
// between requests.
type fakeAccounts struct {
	list            map[string]AccountRecord
	passwordAccount string
	telegram        bool
}

func (f *fakeAccounts) Account(id string) (AccountRecord, bool) {
	record, ok := f.list[id]
	return record, ok
}

func (f *fakeAccounts) PasswordAccountID() string { return f.passwordAccount }

func (f *fakeAccounts) TelegramEnabled() bool { return f.telegram }

func (f *fakeAccounts) Accounts() []AccountRecord {
	records := make([]AccountRecord, 0, len(f.list))
	for _, record := range f.list {
		records = append(records, record)
	}
	return records
}

func accountWebConfig(t *testing.T, now time.Time) (WebUIConfig, *sqlitestore.Store, *fakeAccounts) {
	t.Helper()
	database, err := sqlitestore.Open(filepath.Join(t.TempDir(), "eggy.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	accounts := &fakeAccounts{list: map[string]AccountRecord{
		"nigel":   {ID: "nigel", TelegramUserID: 42, Admin: true},
		"partner": {ID: "partner"},
	}, passwordAccount: "nigel", telegram: true}
	for id := range accounts.list {
		if err := database.RegisterAccountAuth(context.Background(), id); err != nil {
			t.Fatal(err)
		}
	}
	cfg := WebUIConfig{
		Auth: database, Sessions: database, Accounts: accounts,
		PasswordAccountID: "nigel", EnvironmentAlias: "owner@example.com", EnvironmentPasswordHash: environmentHash(t, "hunter2"),
		PublicBaseURL: "https://eggy.example",
		Now:           func() time.Time { return now },
		Threads:       newTestMemoryStore(t), Memory: newTestMemoryStore(t),
	}
	return cfg, database, accounts
}

// environmentHash caches the prehashed environment password per value: the
// KDF costs tens of milliseconds, and the fixtures ask for the same one.
func environmentHash(t *testing.T, password string) string {
	t.Helper()
	hashMu.Lock()
	defer hashMu.Unlock()
	if encoded, ok := hashCache[password]; ok {
		return encoded
	}
	encoded, err := session.HashEnvironmentPassword(password)
	if err != nil {
		t.Fatal(err)
	}
	hashCache[password] = encoded
	return encoded
}

var (
	hashMu    sync.Mutex
	hashCache = map[string]string{}
)

// localPassword stores a local password for the account, as the People
// card would, and returns the encoding for the caller's assertions.
func localPassword(t *testing.T, database *sqlitestore.Store, accountID, password string) string {
	t.Helper()
	encoded := environmentHash(t, password)
	record, err := database.AccountAuth(context.Background(), accountID)
	if err != nil {
		t.Fatal(err)
	}
	if err := database.SetAccountPassword(context.Background(), accountID, encoded, record.Generation); err != nil {
		t.Fatal(err)
	}
	return encoded
}

// signIn mints a session the way the Google callback will, and returns the
// cookie plus the CSRF token GET /api/session hands out for it.
func signIn(t *testing.T, handler http.Handler, database *sqlitestore.Store, accountID string, now time.Time) (*http.Cookie, string) {
	t.Helper()
	raw, hash, err := session.NewToken()
	if err != nil {
		t.Fatal(err)
	}
	record, err := database.AccountAuth(context.Background(), accountID)
	if err != nil {
		t.Fatal(err)
	}
	if err := database.CreateAuthenticatedSession(context.Background(), hash, accountID, record.Generation, now.Add(webSessionIdle), ports.SessionOrigin{}); err != nil {
		t.Fatal(err)
	}
	cookie := &http.Cookie{Name: webSessionCookie, Value: raw}
	response := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/api/session", nil)
	request.AddCookie(cookie)
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("session status=%d body=%s", response.Code, response.Body.String())
	}
	var body struct {
		Account struct{ ID, Username string }
		CSRF    string `json:"csrf"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Account.ID != accountID {
		t.Fatalf("session account=%q", body.Account.ID)
	}
	if strings.Contains(response.Body.String(), raw) || strings.Contains(response.Body.String(), hash) {
		t.Fatal("session response leaks the token")
	}
	return cookie, body.CSRF
}

func TestSessionReportsWhenConfigChangedSinceStart(t *testing.T) {
	// The panel offers a restart only when something is waiting for one, so the
	// session says whether the file on disk differs from what this process loaded.
	now := time.Date(2026, 9, 12, 10, 0, 0, 0, time.UTC)
	cfg, database, accounts := accountWebConfig(t, now)
	pending := false
	cfg.RestartPending = func() bool { return pending }
	handler := NewWebHandler("", cfg)
	record := accounts.list["nigel"]
	accounts.list["nigel"] = record
	cookie, _ := signIn(t, handler, database, "nigel", now)

	read := func() bool {
		response := httptest.NewRecorder()
		request := httptest.NewRequest(http.MethodGet, "/api/session", nil)
		request.AddCookie(cookie)
		handler.ServeHTTP(response, request)
		var body struct {
			RestartPending bool `json:"restart_pending"`
		}
		if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		return body.RestartPending
	}
	if read() {
		t.Fatal("a freshly started process reports a restart pending")
	}
	pending = true
	if !read() {
		t.Fatal("a changed config does not report a restart pending")
	}
}

func TestSessionShowsTheAccountDisplayNameNotItsID(t *testing.T) {
	// The ID is the immutable key everything is stored under, so it is often a
	// Telegram number. The panel names the person with the display name when
	// one is set, and with the ID only when it is not.
	now := time.Date(2026, 9, 12, 10, 0, 0, 0, time.UTC)
	cfg, database, accounts := accountWebConfig(t, now)
	handler := NewWebHandler("", cfg)
	record := accounts.list["nigel"]
	record.Name = "Nigel Teo"
	accounts.list["nigel"] = record
	cookie, _ := signIn(t, handler, database, "nigel", now)

	response := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/api/session", nil)
	request.AddCookie(cookie)
	handler.ServeHTTP(response, request)
	var body struct {
		Account struct {
			ID       string `json:"id"`
			Name     string `json:"name"`
			Username string `json:"username"`
		} `json:"account"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Account.Name != "Nigel Teo" || body.Account.Username != "nigel" || body.Account.ID != "nigel" {
		t.Fatalf("account=%+v", body.Account)
	}
}

func TestLegacyLinksAndCookiesAreNotSessions(t *testing.T) {
	now := time.Date(2026, 9, 12, 10, 0, 0, 0, time.UTC)
	cfg, _, _ := accountWebConfig(t, now)
	handler := NewWebHandler("", cfg)

	login := httptest.NewRecorder()
	handler.ServeHTTP(login, httptest.NewRequest(http.MethodPost, "/api/login", strings.NewReader(`{"username":"a","password":"b"}`)))
	if login.Code != http.StatusUnauthorized || len(login.Result().Cookies()) != 0 {
		t.Fatalf("unknown login status=%d cookies=%d", login.Code, len(login.Result().Cookies()))
	}
	// The retired ?token= link form never authenticates: /auth/link is a
	// static page and the token only ever travels in the fragment.
	link := httptest.NewRecorder()
	handler.ServeHTTP(link, httptest.NewRequest(http.MethodGet, "/auth/link?token=x", nil))
	if len(link.Result().Cookies()) != 0 {
		t.Fatalf("legacy link issued a cookie")
	}
	// An expiry-only signed cookie from the legacy scheme is not a session.
	legacy := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/api/session", nil)
	request.AddCookie(&http.Cookie{Name: webSessionCookie, Value: session.SignSession([]byte("legacy-key"), now.Add(time.Hour))})
	handler.ServeHTTP(legacy, request)
	if legacy.Code != http.StatusUnauthorized {
		t.Fatalf("legacy cookie status=%d", legacy.Code)
	}
}

func TestAccountSessionExpiresRevokesAndFollowsAccountRemoval(t *testing.T) {
	now := time.Date(2026, 9, 12, 10, 0, 0, 0, time.UTC)
	cfg, database, accounts := accountWebConfig(t, now)
	clock := now
	cfg.Now = func() time.Time { return clock }
	handler := NewWebHandler("", cfg)
	cookie, csrf := signIn(t, handler, database, "nigel", now)

	get := func() int {
		response := httptest.NewRecorder()
		request := httptest.NewRequest(http.MethodGet, "/api/session", nil)
		request.AddCookie(cookie)
		handler.ServeHTTP(response, request)
		return response.Code
	}
	if get() != http.StatusOK {
		t.Fatal("fresh session rejected")
	}
	clock = now.Add(webSessionIdle)
	if get() != http.StatusUnauthorized {
		t.Fatal("expired session accepted")
	}
	clock = now
	if get() != http.StatusOK {
		t.Fatal("session lost before expiry")
	}

	// Logout revokes the row; the same cookie is dead afterwards.
	logout := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/api/logout", nil)
	request.AddCookie(cookie)
	request.Header.Set(csrfHeader, csrf)
	handler.ServeHTTP(logout, request)
	if logout.Code != http.StatusOK {
		t.Fatalf("logout status=%d body=%s", logout.Code, logout.Body.String())
	}
	if cookies := logout.Result().Cookies(); len(cookies) != 1 || cookies[0].MaxAge >= 0 {
		t.Fatalf("logout must clear the cookie: %#v", cookies)
	}
	if get() != http.StatusUnauthorized {
		t.Fatal("revoked session accepted")
	}

	// Removing an account ends its sessions on the next request.
	cookie, _ = signIn(t, handler, database, "partner", now)
	delete(accounts.list, "partner")
	if get() != http.StatusUnauthorized {
		t.Fatal("removed account still signed in")
	}
	if n, _ := database.ActiveSessions(context.Background(), "partner", now); n != 0 {
		t.Fatalf("removed account keeps %d sessions", n)
	}
}

func TestAccountSessionCookieFlags(t *testing.T) {
	now := time.Date(2026, 9, 12, 10, 0, 0, 0, time.UTC)
	cfg, _, _ := accountWebConfig(t, now)
	handler := NewWebHandler("", cfg)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/api/login", strings.NewReader(`{"username":"owner@example.com","password":"hunter2"}`)))
	if response.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
	}
	cookies := response.Result().Cookies()
	if len(cookies) != 1 {
		t.Fatalf("cookies=%d", len(cookies))
	}
	c := cookies[0]
	if !c.Secure || !c.HttpOnly || c.Path != "/" || c.SameSite != http.SameSiteLaxMode || !c.Expires.Equal(now.Add(webSessionIdle)) {
		t.Fatalf("cookie flags: %#v", c)
	}
	if len(c.Value) != 43 {
		t.Fatalf("cookie value is not an opaque token: %q", c.Value)
	}
}

func TestMutatingRoutesRequireCSRFAndSameOrigin(t *testing.T) {
	now := time.Date(2026, 9, 12, 10, 0, 0, 0, time.UTC)
	cfg, database, _ := accountWebConfig(t, now)
	handler := NewWebHandler("", cfg)
	cookie, csrf := signIn(t, handler, database, "nigel", now)

	post := func(headers map[string]string) int {
		response := httptest.NewRecorder()
		request := httptest.NewRequest(http.MethodPost, "/api/logout", nil)
		request.AddCookie(cookie)
		for key, value := range headers {
			request.Header.Set(key, value)
		}
		handler.ServeHTTP(response, request)
		return response.Code
	}
	if code := post(nil); code != http.StatusForbidden {
		t.Fatalf("no csrf header: status=%d", code)
	}
	if code := post(map[string]string{csrfHeader: "wrong"}); code != http.StatusForbidden {
		t.Fatalf("wrong csrf header: status=%d", code)
	}
	if code := post(map[string]string{csrfHeader: csrf, "Origin": "https://evil.example"}); code != http.StatusForbidden {
		t.Fatalf("cross-origin: status=%d", code)
	}
	if code := post(map[string]string{csrfHeader: csrf, "Sec-Fetch-Site": "cross-site"}); code != http.StatusForbidden {
		t.Fatalf("cross-site fetch: status=%d", code)
	}
	// Still signed in after all of that: none of the refused requests ran.
	if code := post(map[string]string{csrfHeader: csrf, "Origin": "https://eggy.example", "Sec-Fetch-Site": "same-origin"}); code != http.StatusOK {
		t.Fatalf("same-origin with csrf: status=%d", code)
	}
}

func TestSessionGuardMarksAdmins(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	cfg, database, accounts := accountWebConfig(t, now)
	accounts.list["nigel"] = AccountRecord{ID: "nigel", TelegramUserID: 42, Admin: true}
	var seen ports.Principal
	guarded := requireAccountSession(cfg, func() time.Time { return now }, func(w http.ResponseWriter, r *http.Request) {
		seen, _ = ports.PrincipalFromContext(r.Context())
	})
	handler := http.NewServeMux()
	handler.HandleFunc("/api/session", guarded)
	for id, want := range map[string]bool{"nigel": true, "partner": false} {
		raw, hash, err := session.NewToken()
		if err != nil {
			t.Fatal(err)
		}
		record, err := database.AccountAuth(context.Background(), id)
		if err != nil {
			t.Fatal(err)
		}
		if err := database.CreateAuthenticatedSession(context.Background(), hash, id, record.Generation, now.Add(webSessionIdle), ports.SessionOrigin{}); err != nil {
			t.Fatal(err)
		}
		request := httptest.NewRequest(http.MethodGet, "/api/session", nil)
		request.AddCookie(&http.Cookie{Name: webSessionCookie, Value: raw})
		handler.ServeHTTP(httptest.NewRecorder(), request)
		if seen.AccountID != id || seen.Admin != want {
			t.Fatalf("%s: principal=%+v want admin=%v", id, seen, want)
		}
	}
}
