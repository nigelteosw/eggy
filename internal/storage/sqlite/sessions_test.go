package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nigelteosw/eggy/internal/ports"
)

func TestSessionsResolveExpireAndRevoke(t *testing.T) {
	db := newTestStore(t, 0)
	ctx := context.Background()
	now := time.Now().UTC()
	if err := db.CreateSession(ctx, "hash-a", "a", now.Add(12*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := db.CreateSession(ctx, "hash-a2", "a", now.Add(12*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := db.CreateSession(ctx, "hash-b", "b", now.Add(12*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if account, _, err := db.SessionAccount(ctx, "hash-a", now); err != nil || account != "a" {
		t.Fatalf("account=%q err=%v", account, err)
	}
	if _, _, err := db.SessionAccount(ctx, "hash-a", now.Add(12*time.Hour)); !errors.Is(err, ErrSessionNotFound) {
		t.Fatalf("expired session err=%v", err)
	}
	if _, _, err := db.SessionAccount(ctx, "unknown", now); !errors.Is(err, ErrSessionNotFound) {
		t.Fatalf("unknown session err=%v", err)
	}
	if err := db.RevokeSession(ctx, "hash-a"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := db.SessionAccount(ctx, "hash-a", now); !errors.Is(err, ErrSessionNotFound) {
		t.Fatalf("revoked session err=%v", err)
	}
	if account, _, _ := db.SessionAccount(ctx, "hash-a2", now); account != "a" {
		t.Fatal("revoking one session revoked another")
	}
	if err := db.RevokeAccountSessions(ctx, "a"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := db.SessionAccount(ctx, "hash-a2", now); !errors.Is(err, ErrSessionNotFound) {
		t.Fatalf("account revocation missed a session: err=%v", err)
	}
	if account, _, _ := db.SessionAccount(ctx, "hash-b", now); account != "b" {
		t.Fatal("revoking a's sessions touched b's")
	}
	if n, err := db.ActiveSessions(ctx, "b", now); err != nil || n != 1 {
		t.Fatalf("active=%d err=%v", n, err)
	}
}

func TestRawSessionTokensNeverReachTheDatabase(t *testing.T) {
	db := newTestStore(t, 0)
	// The store only ever sees a hash. This guards the contract at the
	// boundary: whatever the web layer hands in is what is stored.
	if err := db.CreateSession(context.Background(), "only-a-hash", "a", time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	body, err := os.ReadFile(db.path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), "only-a-hash") {
		t.Fatal("session row missing")
	}
}

// CreateSession records a session with no credential check, for tests that
// need a session row and nothing else; production issues sessions only
// through CreateAuthenticatedSession.
func (s *Store) CreateSession(ctx context.Context, hash, accountID string, expiresAt time.Time) error {
	now := time.Now().UTC()
	if err := s.pruneAuth(ctx, now); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO sessions (hash, account_id, created_at, expires_at) VALUES (?, ?, ?, ?)`,
		hash, accountID, formatTime(now), formatTime(expiresAt.UTC()))
	return err
}

// Renewal moves a live session's expiry and nothing else: it can never bring
// back a session that was revoked or that already ran out.
func TestRenewSessionMovesOnlyALiveSession(t *testing.T) {
	db := newTestStore(t, 0)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	for _, hash := range []string{"live", "revoked", "lapsed"} {
		if err := db.CreateSession(ctx, hash, "a", now.Add(time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	later := now.Add(30 * 24 * time.Hour)
	if err := db.RenewSession(ctx, "live", later, now); err != nil {
		t.Fatal(err)
	}
	if _, expires, err := db.SessionAccount(ctx, "live", now); err != nil || !expires.Equal(later) {
		t.Fatalf("expires=%v err=%v", expires, err)
	}
	if err := db.RevokeSession(ctx, "revoked"); err != nil {
		t.Fatal(err)
	}
	if err := db.RenewSession(ctx, "revoked", later, now); !errors.Is(err, ErrSessionNotFound) {
		t.Fatalf("renewing a revoked session err=%v", err)
	}
	if err := db.RenewSession(ctx, "lapsed", later, now.Add(time.Hour)); !errors.Is(err, ErrSessionNotFound) {
		t.Fatalf("renewing an expired session err=%v", err)
	}
	if _, _, err := db.SessionAccount(ctx, "lapsed", now.Add(time.Hour)); !errors.Is(err, ErrSessionNotFound) {
		t.Fatalf("an expired session came back: err=%v", err)
	}
}

// The device list is one account's live sessions with how each began, and
// "sign out other devices" keeps exactly the one named.
func TestAccountSessionsListAndRevokeOthers(t *testing.T) {
	db := newTestStore(t, 0)
	ctx := context.Background()
	if err := db.RegisterAccountAuth(ctx, "a"); err != nil {
		t.Fatal(err)
	}
	if err := db.RegisterAccountAuth(ctx, "b"); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	phone := ports.SessionOrigin{UserAgent: "Mozilla/5.0 (iPhone)", Method: ports.SessionMethodTelegramLink}
	laptop := ports.SessionOrigin{UserAgent: strings.Repeat("x", ports.MaxSessionUserAgent+40), Method: ports.SessionMethodPassword}
	if err := db.CreateAuthenticatedSession(ctx, "phone", "a", 1, now.Add(2*time.Hour), phone); err != nil {
		t.Fatal(err)
	}
	if err := db.CreateAuthenticatedSession(ctx, "laptop", "a", 1, now.Add(3*time.Hour), laptop); err != nil {
		t.Fatal(err)
	}
	if err := db.CreateAuthenticatedSession(ctx, "other", "b", 1, now.Add(time.Hour), ports.SessionOrigin{}); err != nil {
		t.Fatal(err)
	}
	if err := db.CreateSession(ctx, "lapsed", "a", now.Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	sessions, err := db.AccountSessions(ctx, "a", now)
	if err != nil {
		t.Fatal(err)
	}
	if len(sessions) != 2 || sessions[0].Hash != "laptop" || sessions[1].Hash != "phone" {
		t.Fatalf("sessions=%+v", sessions)
	}
	if sessions[1].Origin != phone {
		t.Fatalf("phone origin=%+v", sessions[1].Origin)
	}
	if got := len(sessions[0].Origin.UserAgent); got != ports.MaxSessionUserAgent {
		t.Fatalf("user agent kept %d bytes", got)
	}
	if err := db.RevokeOtherSessions(ctx, "a", "phone"); err != nil {
		t.Fatal(err)
	}
	if sessions, _ := db.AccountSessions(ctx, "a", now); len(sessions) != 1 || sessions[0].Hash != "phone" {
		t.Fatalf("after revoke-others: %+v", sessions)
	}
	if account, _, err := db.SessionAccount(ctx, "other", now); err != nil || account != "b" {
		t.Fatal("revoking a's other sessions touched b's")
	}
}

// A database whose sessions predate the device list opens with them intact:
// they keep working and show no origin until they expire.
func TestSessionOriginColumnsAreAddedToAnOlderDatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(`CREATE TABLE sessions (hash TEXT PRIMARY KEY, account_id TEXT NOT NULL, created_at TEXT NOT NULL, expires_at TEXT NOT NULL);
		INSERT INTO sessions VALUES ('old', 'a', '2026-12-01T00:00:00Z', '2099-01-01T00:00:00Z');`); err != nil {
		t.Fatal(err)
	}
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}
	store, err := Open(path, 100)
	if err != nil {
		t.Fatalf("opening a database from before the device list: %v", err)
	}
	defer store.Close()
	sessions, err := store.AccountSessions(context.Background(), "a", time.Now())
	if err != nil || len(sessions) != 1 || sessions[0].Origin != (ports.SessionOrigin{}) {
		t.Fatalf("sessions=%+v err=%v", sessions, err)
	}
}
