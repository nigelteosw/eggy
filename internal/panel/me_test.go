package panel

import (
	"net/http"
	"strings"
	"testing"

	"github.com/nigelteosw/eggy/internal/auth/session"
	"github.com/nigelteosw/eggy/internal/config"
)

func TestMeRoutesActOnlyOnTheSession(t *testing.T) {
	handler, database, path, _, now := rolesHandler(t)
	cookie, csrf := signIn(t, handler, database, "lauren", now)
	response := authenticatedJSON(handler, cookie, csrf, http.MethodPatch, "/api/me/profile", `{"id":"partner","name":"Lauren Tan","username":"laurent","email":"lauren@example.com"}`)
	if response.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
	}
	doc, _ := config.LoadDocument(path)
	if lauren, _ := doc.Account("lauren"); lauren.Name != "Lauren Tan" || lauren.Username != "laurent" || lauren.Email != "lauren@example.com" || lauren.Role != config.RoleUser {
		t.Fatalf("lauren=%+v", lauren)
	}
	if partner, _ := doc.Account("partner"); partner.Name != "Paul" || partner.Username != "partner" {
		t.Fatalf("partner was touched: %+v", partner)
	}
	// Role and Telegram are not reachable from the profile.
	if response := authenticatedJSON(handler, cookie, csrf, http.MethodPatch, "/api/me/profile", `{"name":"L","role":"admin"}`); response.Code != http.StatusBadRequest {
		t.Fatalf("role through profile status=%d", response.Code)
	}
	got := authenticatedJSON(handler, cookie, csrf, http.MethodGet, "/api/me/profile", "")
	if got.Code != http.StatusOK || !strings.Contains(got.Body.String(), `"username":"laurent"`) || !strings.Contains(got.Body.String(), `"owner":false`) || !strings.Contains(got.Body.String(), `"telegram_enabled":`) || !strings.Contains(got.Body.String(), `"discord_linking_available":`) {
		t.Fatalf("get status=%d body=%s", got.Code, got.Body.String())
	}
	// Unlinking Telegram through /api/me acts on the session's account.
	if response := authenticatedJSON(handler, cookie, csrf, http.MethodDelete, "/api/me/telegram", ""); response.Code != http.StatusOK {
		t.Fatalf("unlink status=%d body=%s", response.Code, response.Body.String())
	}
	doc, _ = config.LoadDocument(path)
	if nigel, _ := doc.Account("nigel"); nigel.TelegramUserID != 42 {
		t.Fatalf("someone else's Telegram was unlinked: %+v", nigel)
	}
}

func TestOwnPasswordMovedToMe(t *testing.T) {
	handler, database, _, streams, now := rolesHandler(t)
	nigelCookie, nigelCSRF := signIn(t, handler, database, "nigel", now)
	if response := authenticatedJSON(handler, nigelCookie, nigelCSRF, http.MethodPost, "/api/config/accounts/lauren/password", `{"password":"lauren-password-one"}`); response.Code != http.StatusOK {
		t.Fatalf("reset status=%d body=%s", response.Code, response.Body.String())
	}
	other := passwordLogin(handler, "lauren", "lauren-password-one").Result().Cookies()[0]
	this := passwordLogin(handler, "lauren", "lauren-password-one").Result().Cookies()[0]
	csrf := csrfToken(session.HashToken(this.Value))
	// A user cannot use the admin route, even for themselves.
	if response := authenticatedJSON(handler, this, csrf, http.MethodPost, "/api/config/accounts/lauren/password", `{"password":"lauren-password-two","current_password":"lauren-password-one"}`); response.Code != http.StatusForbidden {
		t.Fatalf("admin route for a user status=%d", response.Code)
	}
	if response := authenticatedJSON(handler, this, csrf, http.MethodPost, "/api/me/password", `{"password":"lauren-password-two","current_password":"wrong-password-xx"}`); response.Code != http.StatusUnauthorized {
		t.Fatalf("wrong current status=%d", response.Code)
	}
	streams.closed = nil
	response := authenticatedJSON(handler, this, csrf, http.MethodPost, "/api/me/password", `{"password":"lauren-password-two","current_password":"lauren-password-one"}`)
	if response.Code != http.StatusOK {
		t.Fatalf("change status=%d body=%s", response.Code, response.Body.String())
	}
	cookies := response.Result().Cookies()
	if len(cookies) != 1 || cookies[0].Value == this.Value {
		t.Fatalf("no fresh cookie: %#v", cookies)
	}
	if sessionStatus(handler, other) != http.StatusUnauthorized || sessionStatus(handler, this) != http.StatusUnauthorized || sessionStatus(handler, cookies[0]) != http.StatusOK {
		t.Fatal("other devices must end and this one keep a fresh session")
	}
	if len(streams.closed) != 1 || streams.closed[0] != "lauren" {
		t.Fatalf("streams closed=%v", streams.closed)
	}
	// The owner's password lives in the environment.
	if response := authenticatedJSON(handler, nigelCookie, nigelCSRF, http.MethodPost, "/api/me/password", `{"password":"nigel-password-two","current_password":"hunter2-long-x"}`); response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), "EGGY_UI_PASSWORD") {
		t.Fatalf("owner status=%d body=%s", response.Code, response.Body.String())
	}
}
