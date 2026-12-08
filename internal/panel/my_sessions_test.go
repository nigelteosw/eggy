package panel

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/nigelteosw/eggy/internal/auth/session"
	"github.com/nigelteosw/eggy/internal/ports"
)

// A session in use stays alive: a request renews it once its expiry is a day
// behind, and re-sends the cookie to match. A fresh one is left alone, so
// renewal costs at most one write a day.
func TestASessionInUseIsRenewedAtMostOnceADay(t *testing.T) {
	now := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	cfg, database, _ := accountWebConfig(t, now)
	clock := now
	cfg.Now = func() time.Time { return clock }
	handler := NewWebHandler("", cfg)
	cookie, _ := signIn(t, handler, database, "partner", now)

	get := func() *httptest.ResponseRecorder {
		response := httptest.NewRecorder()
		request := httptest.NewRequest(http.MethodGet, "/api/session", nil)
		request.AddCookie(cookie)
		handler.ServeHTTP(response, request)
		return response
	}
	clock = now.Add(time.Hour)
	if response := get(); response.Code != http.StatusOK || len(response.Result().Cookies()) != 0 {
		t.Fatalf("a fresh session was renewed: status=%d cookies=%v", response.Code, response.Result().Cookies())
	}

	clock = now.Add(25 * 24 * time.Hour)
	response := get()
	cookies := response.Result().Cookies()
	if response.Code != http.StatusOK || len(cookies) != 1 || cookies[0].Value != cookie.Value || !cookies[0].Expires.Equal(clock.Add(webSessionIdle)) {
		t.Fatalf("a day-old session was not renewed: status=%d cookies=%#v", response.Code, cookies)
	}
	if _, expires, _ := database.SessionAccount(context.Background(), session.HashToken(cookie.Value), clock); !expires.Equal(clock.Add(webSessionIdle)) {
		t.Fatalf("stored expiry=%v", expires)
	}

	// Thirty days on from the renewal, not from sign-in, it is still alive;
	// thirty days of silence after that and it is gone.
	clock = now.Add(50 * 24 * time.Hour)
	if get().Code != http.StatusOK {
		t.Fatal("a renewed session ran out on its original schedule")
	}
	clock = clock.Add(webSessionIdle)
	if get().Code != http.StatusUnauthorized {
		t.Fatal("a session idle for thirty days was accepted")
	}
}

// failingRenewal is the session store with renewal broken.
type failingRenewal struct{ SessionStore }

func (failingRenewal) RenewSession(context.Context, string, time.Time, time.Time) error {
	return errors.New("disk full")
}

func TestAFailedRenewalDoesNotFailTheRequest(t *testing.T) {
	now := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	cfg, database, _ := accountWebConfig(t, now)
	handler := NewWebHandler("", cfg)
	cookie, _ := signIn(t, handler, database, "partner", now)
	cfg.Sessions = failingRenewal{database}
	cfg.Now = func() time.Time { return now.Add(10 * 24 * time.Hour) }
	handler = NewWebHandler("", cfg)
	response := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/api/session", nil)
	request.AddCookie(cookie)
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusOK || len(response.Result().Cookies()) != 0 {
		t.Fatalf("status=%d cookies=%v", response.Code, response.Result().Cookies())
	}
}

type mySessionsView struct {
	Sessions []mySession `json:"sessions"`
}

func listMySessions(t *testing.T, handler http.Handler, cookie *http.Cookie, csrf string) []mySession {
	t.Helper()
	response := authenticatedJSON(handler, cookie, csrf, http.MethodGet, "/api/me/sessions", "")
	if response.Code != http.StatusOK {
		t.Fatalf("list status=%d body=%s", response.Code, response.Body.String())
	}
	var view mySessionsView
	if err := json.Unmarshal(response.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	return view.Sessions
}

// The device list is your own sessions only, says how each signed in, marks
// the one you are using, and never hands out the hash the CSRF token is
// derived from.
func TestMySessionsListsOnlyYourOwnAndMarksThisDevice(t *testing.T) {
	now := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	cfg, database, _ := accountWebConfig(t, now)
	handler := NewWebHandler("", cfg)
	localPassword(t, database, "partner", "partner-password")

	login := func(username, password, agent string) *http.Cookie {
		t.Helper()
		body, _ := json.Marshal(map[string]string{"username": username, "password": password})
		request := httptest.NewRequest(http.MethodPost, "/api/login", bytes.NewReader(body))
		request.Header.Set("User-Agent", agent)
		request.RemoteAddr = "10.1.0.1:1000"
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if response.Code != http.StatusOK {
			t.Fatalf("login status=%d body=%s", response.Code, response.Body.String())
		}
		return response.Result().Cookies()[0]
	}
	phone := login("partner", "partner-password", "Mozilla/5.0 (iPhone) Safari")
	laptop := login("partner", "partner-password", "Mozilla/5.0 (Macintosh) Firefox")
	owner := login("owner@example.com", "hunter2", "curl")

	sessions := listMySessions(t, handler, laptop, csrfToken(session.HashToken(laptop.Value)))
	if len(sessions) != 2 {
		t.Fatalf("sessions=%+v", sessions)
	}
	var current int
	for _, s := range sessions {
		if s.Method != ports.SessionMethodPassword {
			t.Fatalf("method=%q", s.Method)
		}
		if s.ID == session.HashToken(phone.Value) || s.ID == session.HashToken(laptop.Value) {
			t.Fatal("the store hash left the server")
		}
		if s.Current {
			current++
			if s.UserAgent != "Mozilla/5.0 (Macintosh) Firefox" {
				t.Fatalf("this device is %q", s.UserAgent)
			}
		}
	}
	if current != 1 {
		t.Fatalf("%d sessions marked current", current)
	}
	ownerSessions := listMySessions(t, handler, owner, csrfToken(session.HashToken(owner.Value)))
	if len(ownerSessions) != 1 || ownerSessions[0].Method != ports.SessionMethodEnvironment {
		t.Fatalf("owner sessions=%+v", ownerSessions)
	}
}

func TestSigningOutOtherDevices(t *testing.T) {
	now := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	cfg, database, _ := accountWebConfig(t, now)
	handler := NewWebHandler("", cfg)
	here, csrf := signIn(t, handler, database, "partner", now)
	phone, _ := signIn(t, handler, database, "partner", now)
	tablet, _ := signIn(t, handler, database, "partner", now)
	someoneElse, someoneElseCSRF := signIn(t, handler, database, "nigel", now)
	alive := func(cookie *http.Cookie) bool {
		_, _, err := database.SessionAccount(context.Background(), session.HashToken(cookie.Value), now)
		return err == nil
	}

	revoke := func(cookie *http.Cookie, csrf, id string) int {
		return authenticatedJSON(handler, cookie, csrf, http.MethodPost, "/api/me/sessions/"+id+"/revoke", "").Code
	}
	if code := revoke(here, csrf, deviceID(session.HashToken(here.Value))); code != http.StatusBadRequest {
		t.Fatalf("revoking this device status=%d", code)
	}
	if code := revoke(someoneElse, someoneElseCSRF, deviceID(session.HashToken(phone.Value))); code != http.StatusNotFound || !alive(phone) {
		t.Fatalf("another account revoked partner's phone: status=%d", code)
	}
	if code := revoke(here, csrf, deviceID(session.HashToken(phone.Value))); code != http.StatusOK || alive(phone) {
		t.Fatalf("revoking the phone status=%d", code)
	}
	if !alive(here) || !alive(tablet) {
		t.Fatal("revoking one device ended another")
	}

	if response := authenticatedJSON(handler, here, csrf, http.MethodPost, "/api/me/sessions/revoke-others", ""); response.Code != http.StatusOK {
		t.Fatalf("revoke-others status=%d body=%s", response.Code, response.Body.String())
	}
	if !alive(here) || alive(tablet) || !alive(someoneElse) {
		t.Fatal("revoke-others must keep exactly this device, and only touch this account")
	}
}
