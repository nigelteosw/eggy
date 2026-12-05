package google

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

const calendarScope = "https://www.googleapis.com/auth/calendar"

func seedGrant(t *testing.T, store *TokenStore, email string, scopes ...string) {
	t.Helper()
	if err := store.Update(func(record *TokenRecord) error {
		record.AccessToken, record.RefreshToken, record.TokenType = "old-access", "refresh-token", "Bearer"
		record.Expiry = time.Now().Add(30 * time.Minute)
		record.Email, record.Scopes, record.Generation = email, scopes, 3
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// A live grant renews in place: the token is refreshed even though it had not
// expired, the refresh token and identity are kept, and the generation does not
// move, because it is the same connection and approvals bound to it stay good.
func TestRenewRefreshesALiveGrantInPlace(t *testing.T) {
	endpoint := &authServer{}
	endpoint.start(t)
	store := testStore(t)
	seedGrant(t, store, "eggy@example.com", calendarScope, "openid")
	auth := expectingAuth(t, store, "eggy@example.com")

	if err := auth.Renew(context.Background()); err != nil {
		t.Fatal(err)
	}
	if endpoint.form.Get("grant_type") != "refresh_token" || endpoint.form.Get("refresh_token") != "refresh-token" {
		t.Fatalf("token request=%v, want a refresh", endpoint.form)
	}
	record, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	if record.AccessToken != "access-token" || record.RefreshToken != "refresh-token" || record.Email != "eggy@example.com" || record.Generation != 3 {
		t.Fatalf("record=%#v", record)
	}
}

// Each of these needs Google's consent screen, so Renew refuses without asking
// Google anything and the caller falls back to a full login.
func TestRenewRefusesWhatOnlyConsentCanFix(t *testing.T) {
	cases := map[string]func(*TokenStore){
		"no grant":            func(*TokenStore) {},
		"a missing scope":     func(s *TokenStore) { seedGrant(t, s, "eggy@example.com", "openid") },
		"another identity":    func(s *TokenStore) { seedGrant(t, s, "person@example.com", calendarScope) },
		"an unverified grant": func(s *TokenStore) { seedGrant(t, s, "", calendarScope) },
	}
	for name, seed := range cases {
		t.Run(name, func(t *testing.T) {
			endpoint := &authServer{}
			endpoint.start(t)
			store := testStore(t)
			seed(store)
			if err := expectingAuth(t, store, "eggy@example.com").Renew(context.Background()); err == nil {
				t.Fatal("Renew succeeded, want a refusal")
			}
			if endpoint.form != nil {
				t.Fatalf("Google was asked: %v", endpoint.form)
			}
		})
	}
}

// A refresh token Google no longer honours is the case Reconnect exists for:
// Renew reports it, and the stored grant is left for the login to replace.
func TestRenewReportsARefreshGoogleRefuses(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":"invalid_grant","error_description":"Token has been expired or revoked."}`))
	}))
	previous := tokenEndpoint
	tokenEndpoint = server.URL
	t.Cleanup(func() { tokenEndpoint = previous; server.Close() })
	store := testStore(t)
	seedGrant(t, store, "eggy@example.com", calendarScope)

	if err := expectingAuth(t, store, "eggy@example.com").Renew(context.Background()); err == nil {
		t.Fatal("Renew succeeded on a revoked grant")
	}
	record, _ := store.Load()
	if record.AccessToken != "old-access" || record.Generation != 3 {
		t.Fatalf("record changed on a failed renew: %#v", record)
	}
}
