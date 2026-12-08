package panel

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"time"
)

// A person's own sessions: where they are signed in, and a way to end one.
// Every route here takes the account from the session alone; nothing in the
// path or body may name another account, so there is no ownership question
// left to get wrong.

// deviceID names a session in the API. The store keys sessions by the hash of
// the token, and that hash never leaves the server: the CSRF token is derived
// from it, so a page that could read hashes could forge writes for any
// session it saw. A second derivation gives the browser something stable to
// point at that is useless anywhere else.
func deviceID(sessionHash string) string {
	sum := sha256.Sum256([]byte("device:" + sessionHash))
	return hex.EncodeToString(sum[:16])
}

type mySession struct {
	ID        string    `json:"id"`
	UserAgent string    `json:"user_agent"`
	Method    string    `json:"method"`
	SignedIn  time.Time `json:"signed_in_at"`
	LastUsed  time.Time `json:"last_used_at"`
	Current   bool      `json:"current"`
}

// mySessionsRoute is GET /api/me/sessions. "Last used" is the last renewal,
// which is accurate to the day renewal works in; a session from before
// renewal existed has none, and reads as last used when it signed in.
func mySessionsRoute(webConfig WebUIConfig, now func() time.Time) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		current, ok := sessionFromContext(r.Context())
		if !ok {
			writeWebError(w, http.StatusUnauthorized, "not authenticated")
			return
		}
		sessions, err := webConfig.Sessions.AccountSessions(r.Context(), current.account.ID, now())
		if err != nil {
			writeWebError(w, http.StatusServiceUnavailable, "could not read your sessions")
			return
		}
		list := make([]mySession, 0, len(sessions))
		for _, s := range sessions {
			lastUsed := s.ExpiresAt.Add(-webSessionIdle)
			if lastUsed.Before(s.CreatedAt) {
				lastUsed = s.CreatedAt
			}
			list = append(list, mySession{
				ID: deviceID(s.Hash), UserAgent: s.Origin.UserAgent, Method: s.Origin.Method,
				SignedIn: s.CreatedAt, LastUsed: lastUsed, Current: s.Hash == current.hash,
			})
		}
		writeJSON(w, map[string]any{"sessions": list})
	}
}

// myRevokeSessionRoute is POST /api/me/sessions/{id}/revoke: sign out one of
// your other devices. This one is refused, because ending it is sign-out.
func myRevokeSessionRoute(webConfig WebUIConfig, now func() time.Time) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		current, ok := sessionFromContext(r.Context())
		if !ok {
			writeWebError(w, http.StatusUnauthorized, "not authenticated")
			return
		}
		id := r.PathValue("id")
		if id == deviceID(current.hash) {
			writeWebError(w, http.StatusBadRequest, "this is the device you are using; sign out instead")
			return
		}
		sessions, err := webConfig.Sessions.AccountSessions(r.Context(), current.account.ID, now())
		if err != nil {
			writeWebError(w, http.StatusServiceUnavailable, "could not read your sessions")
			return
		}
		for _, s := range sessions {
			if deviceID(s.Hash) != id {
				continue
			}
			if err := webConfig.Sessions.RevokeSession(r.Context(), s.Hash); err != nil {
				writeWebError(w, http.StatusInternalServerError, "could not sign that device out")
				return
			}
			closeAccountStreams(webConfig, current.account.ID)
			writeWebResult(w, webResult{State: webSuccess, Title: "Signed out that device."})
			return
		}
		writeWebError(w, http.StatusNotFound, "no such session")
	}
}

// myRevokeOtherSessionsRoute is POST /api/me/sessions/revoke-others: sign out
// everywhere but here.
func myRevokeOtherSessionsRoute(webConfig WebUIConfig) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		current, ok := sessionFromContext(r.Context())
		if !ok {
			writeWebError(w, http.StatusUnauthorized, "not authenticated")
			return
		}
		if err := webConfig.Sessions.RevokeOtherSessions(r.Context(), current.account.ID, current.hash); err != nil {
			writeWebError(w, http.StatusInternalServerError, "could not sign your other devices out")
			return
		}
		closeAccountStreams(webConfig, current.account.ID)
		writeWebResult(w, webResult{State: webSuccess, Title: "Signed out your other devices."})
	}
}

// closeAccountStreams ends the account's open chat streams after one of its
// sessions was revoked. Streams are keyed by account, so this closes them
// all; each tab's keepalive finds out whether its own session survived, and
// the ones that did reconnect on their own.
func closeAccountStreams(webConfig WebUIConfig, accountID string) {
	if webConfig.ChatHub != nil {
		webConfig.ChatHub.CloseAccount(accountID)
	}
}
