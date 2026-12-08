package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/nigelteosw/eggy/internal/ports"
)

// ErrSessionNotFound reports a session hash with no live row behind it:
// never issued, expired, or revoked. The three are deliberately one answer,
// so a caller cannot tell a revoked token from a forged one.
var ErrSessionNotFound = errors.New("session not found")

// sessionSchema holds browser sessions. Both sides of a session store only
// a hash of what the browser holds: a database read yields nothing that can
// be presented as a cookie.
//
// Neither table carries private records, so neither takes a principal: a
// session is what establishes the principal, and revoking every session of
// an account is an operation on the account, not one made as it.
const sessionSchema = `
CREATE TABLE IF NOT EXISTS sessions (
    hash       TEXT PRIMARY KEY,
    account_id TEXT NOT NULL,
    created_at TEXT NOT NULL,
    expires_at TEXT NOT NULL,
    user_agent TEXT NOT NULL DEFAULT '',
    method     TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_sessions_account ON sessions(account_id);
`

// SessionAccount resolves a live session to its account as of now, with
// when it expires, so the caller can decide whether to renew it.
func (s *Store) SessionAccount(ctx context.Context, hash string, now time.Time) (string, time.Time, error) {
	var accountID, expires string
	err := s.db.QueryRowContext(ctx, `SELECT account_id, expires_at FROM sessions WHERE hash = ?`, hash).Scan(&accountID, &expires)
	if errors.Is(err, sql.ErrNoRows) {
		return "", time.Time{}, ErrSessionNotFound
	}
	if err != nil {
		return "", time.Time{}, err
	}
	expiresAt, err := parseTime(expires)
	if err != nil {
		return "", time.Time{}, err
	}
	if !now.Before(expiresAt) {
		return "", time.Time{}, ErrSessionNotFound
	}
	return accountID, expiresAt, nil
}

// RenewSession moves a live session's expiry to expiresAt. Only a row that is
// still unexpired at now is touched, so renewal can never bring back a
// session that was revoked or ran out; that case is ErrSessionNotFound.
func (s *Store) RenewSession(ctx context.Context, hash string, expiresAt, now time.Time) error {
	result, err := s.db.ExecContext(ctx, `UPDATE sessions SET expires_at = ? WHERE hash = ? AND expires_at > ?`,
		formatTime(expiresAt.UTC()), hash, formatTime(now.UTC()))
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil {
		return err
	} else if n != 1 {
		return ErrSessionNotFound
	}
	return nil
}

// AccountSessions lists an account's unexpired sessions, most recently
// renewed first, for the person's own list of where they are signed in.
func (s *Store) AccountSessions(ctx context.Context, accountID string, now time.Time) ([]ports.SessionInfo, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT hash, created_at, expires_at, user_agent, method FROM sessions WHERE account_id = ? AND expires_at > ? ORDER BY expires_at DESC`,
		accountID, formatTime(now.UTC()))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var sessions []ports.SessionInfo
	for rows.Next() {
		var info ports.SessionInfo
		var created, expires string
		if err := rows.Scan(&info.Hash, &created, &expires, &info.Origin.UserAgent, &info.Origin.Method); err != nil {
			return nil, err
		}
		if info.CreatedAt, err = parseTime(created); err != nil {
			return nil, err
		}
		if info.ExpiresAt, err = parseTime(expires); err != nil {
			return nil, err
		}
		sessions = append(sessions, info)
	}
	return sessions, rows.Err()
}

// RevokeOtherSessions ends every session of the account but keepHash: "sign
// out other devices" from the one the person is using.
func (s *Store) RevokeOtherSessions(ctx context.Context, accountID, keepHash string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM sessions WHERE account_id = ? AND hash <> ?`, accountID, keepHash)
	return err
}

// RevokeSession ends one session. Revoking one that is already gone is not
// an error: the caller asked for it to be absent, and it is.
func (s *Store) RevokeSession(ctx context.Context, hash string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM sessions WHERE hash = ?`, hash)
	return err
}

// RevokeAccountSessions ends every session of one account: on removal, on
// identity reset, or on any other reason the account must sign in again.
func (s *Store) RevokeAccountSessions(ctx context.Context, accountID string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM sessions WHERE account_id = ?`, accountID)
	return err
}

// ActiveSessions counts an account's unexpired sessions, for the accounts
// card's "signed in" indicator.
func (s *Store) ActiveSessions(ctx context.Context, accountID string, now time.Time) (int, error) {
	var count int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sessions WHERE account_id = ? AND expires_at > ?`, accountID, formatTime(now.UTC())).Scan(&count)
	return count, err
}

// pruneAuth drops expired sessions and web login links. It runs inside
// the operations that add rows, so the tables stay bounded by live traffic
// rather than by a goroutine nobody wants.
func (s *Store) pruneAuth(ctx context.Context, now time.Time) error {
	stamp := formatTime(now)
	if _, err := s.db.ExecContext(ctx, `DELETE FROM sessions WHERE expires_at <= ?`, stamp); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx, `DELETE FROM web_login_links WHERE expires_at <= ?`, now.UnixMilli())
	return err
}
