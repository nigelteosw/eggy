package panel

import (
	"errors"
	"net/http"
	"time"

	"github.com/nigelteosw/eggy/internal/auth/session"
	"github.com/nigelteosw/eggy/internal/config"
	"github.com/nigelteosw/eggy/internal/ports"
)

// My account: everything a person changes about themselves. Every route here
// takes the account from the session alone; nothing in the path or body
// names one, so there is no ownership question left to get wrong.

func (r webRoutes) mountMe() {
	path, web := r.configPath, r.web
	r.mount("GET /api/me/profile", personal, myProfileGetRoute(path, web))
	r.mount("PATCH /api/me/profile", personal, myProfileSetRoute(path))
	r.mount("POST /api/me/password", personal, myPasswordRoute(path, web, r.limiter, r.now))
	// The chat links reuse the per-person handlers with the path's account
	// set to the session's.
	if web.IdentityLinks != nil && web.TelegramBotUsername != "" {
		r.mount("POST /api/me/telegram/pairing", personal, asSelf(telegramPairingCreateRoute(web.Accounts, web.IdentityLinks, web.TelegramBotUsername, cryptoRead, r.now)))
	}
	r.mount("DELETE /api/me/telegram", personal, asSelf(telegramUnlinkRoute(web.Accounts, path, web.IdentityLinks)))
	if web.IdentityLinks != nil && web.DiscordLinking {
		r.mount("POST /api/me/discord/link", personal, asSelf(discordLinkCreateRoute(web.Accounts, web.IdentityLinks, web.DiscordApplicationID, cryptoRead, r.now)))
	}
	r.mount("DELETE /api/me/discord", personal, asSelf(discordUnlinkRoute(web.Accounts, path, web.IdentityLinks)))
}

// asSelf runs a per-person handler on the session's own account.
func asSelf(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		current, ok := sessionFromContext(r.Context())
		if !ok {
			writeWebError(w, http.StatusUnauthorized, "not authenticated")
			return
		}
		r.SetPathValue("id", current.account.ID)
		next(w, r)
	}
}

type myProfile struct {
	State    string `json:"state"`
	Name     string `json:"name"`
	Username string `json:"username"`
	Email    string `json:"email"`
	Role     string `json:"role"`
	Owner    bool   `json:"owner"`
	// TelegramUserID and DiscordUserID say whether each chat is linked.
	TelegramUserID int64  `json:"telegram_user_id,omitempty"`
	DiscordUserID  string `json:"discord_user_id,omitempty"`
	// What can be linked on this deployment, as the People view reports it, so
	// the page offers only the controls that work.
	TelegramEnabled bool `json:"telegram_enabled"`
	TelegramPairing bool `json:"telegram_pairing_available"`
	DiscordEnabled  bool `json:"discord_enabled"`
	DiscordLinking  bool `json:"discord_linking_available"`
}

func myProfileGetRoute(configPath string, web WebUIConfig) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		current, ok := sessionFromContext(r.Context())
		if !ok {
			writeWebError(w, http.StatusUnauthorized, "not authenticated")
			return
		}
		cfg, err := config.LoadDocument(configPath)
		if err != nil {
			writeWebError(w, http.StatusInternalServerError, "could not read the configuration")
			return
		}
		account, found := cfg.Account(current.account.ID)
		if !found {
			writeWebError(w, http.StatusNotFound, "account not found")
			return
		}
		writeJSON(w, myProfile{
			State: webSuccess, Name: account.Name, Username: account.Username, Email: account.Email,
			Role: account.Role, Owner: account.ID == cfg.PasswordAccountID(),
			TelegramUserID: account.TelegramUserID, DiscordUserID: account.DiscordUserID,
			TelegramEnabled: cfg.TelegramEnabled(), TelegramPairing: web.TelegramBotUsername != "" && web.IdentityLinks != nil,
			DiscordEnabled: cfg.DiscordEnabled(), DiscordLinking: web.DiscordLinking && web.IdentityLinks != nil,
		})
	}
}

// myProfileSetRoute is PATCH /api/me/profile. An "id" in the body is read
// and dropped, so a stale or hostile form cannot name another account.
func myProfileSetRoute(configPath string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		current, ok := sessionFromContext(r.Context())
		if !ok {
			writeWebError(w, http.StatusUnauthorized, "not authenticated")
			return
		}
		var input struct {
			ID       string `json:"id"`
			Name     string `json:"name"`
			Username string `json:"username"`
			Email    string `json:"email"`
		}
		if err := decodeAuthBody(r, &input); err != nil {
			writeWebError(w, http.StatusBadRequest, "invalid request body")
			return
		}
		err := config.SetOwnProfile(configPath, current.account.ID, config.ProfileInput{Name: input.Name, Username: input.Username, Email: input.Email})
		switch {
		case err == nil:
		case writeTaken(w, err, false):
			return
		default:
			writeConfigWriteError(w, err)
			return
		}
		writeWebResult(w, webResult{State: webSuccess, Title: "Profile saved."})
	}
}

// myPasswordRoute is POST /api/me/password: change your own, with the current
// one. This device gets a fresh session at the new generation in the same
// transaction that signs every other one out. The owner's password is the
// deployment environment's.
func myPasswordRoute(configPath string, webConfig WebUIConfig, limiter verifyLimiter, now func() time.Time) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		current, ok := sessionFromContext(r.Context())
		if !ok {
			writeWebError(w, http.StatusUnauthorized, "not authenticated")
			return
		}
		self := current.account.ID
		var input struct {
			Password        string `json:"password"`
			CurrentPassword string `json:"current_password"`
		}
		if err := decodeAuthBody(r, &input); err != nil {
			writeWebError(w, http.StatusBadRequest, "invalid request body")
			return
		}
		if environmentBound(webConfig, self) || ownerID(webConfig) == self {
			writeWebError(w, http.StatusBadRequest, "You sign in with the password in the deployment environment (EGGY_UI_PASSWORD). Change it there and restart Eggy.")
			return
		}
		if webConfig.Auth == nil {
			writeWebError(w, http.StatusServiceUnavailable, "credential store is unavailable")
			return
		}
		if input.CurrentPassword == "" || len(input.CurrentPassword) > session.MaxPasswordBytes {
			writeFieldError(w, "current_password", "current password is required to change your own")
			return
		}
		if err := session.ValidatePassword(input.Password); err != nil {
			writeFieldError(w, "password", err.Error())
			return
		}
		record, err := webConfig.Auth.AccountAuth(r.Context(), self)
		switch {
		case errors.Is(err, ports.ErrAuthDenied), err == nil && record.Retired:
			writeWebError(w, http.StatusNotFound, "account not found")
			return
		case err != nil:
			writeWebError(w, http.StatusServiceUnavailable, "credential store is unavailable")
			return
		}
		if !limiter.acquire() {
			w.Header().Set("Retry-After", "1")
			writeWebError(w, http.StatusTooManyRequests, "too many password operations in progress, try again shortly")
			return
		}
		verified := record.PasswordHash != "" && session.VerifyPassword(record.PasswordHash, input.CurrentPassword)
		var encoded string
		if verified {
			encoded, err = session.HashPassword(input.Password)
		}
		limiter.release()
		if !verified {
			writeWebError(w, http.StatusUnauthorized, "current password is incorrect")
			return
		}
		if err != nil {
			writeWebError(w, http.StatusInternalServerError, "could not store the password")
			return
		}
		raw, sessionHash, err := session.NewToken()
		if err != nil {
			writeWebError(w, http.StatusInternalServerError, "could not create a session")
			return
		}
		expiresAt := now().Add(webSessionIdle)
		err = withMembership(configPath, webConfig, self, func(m membership) error {
			if m.passwordAccountID == self {
				return errors.New("this account signs in with the deployment environment's credentials")
			}
			return webConfig.Auth.SetOwnPassword(r.Context(), self, encoded, record.Generation, sessionHash, expiresAt, sessionOrigin(r, ports.SessionMethodPassword))
		})
		switch {
		case err == nil:
		case errors.Is(err, ports.ErrAuthDenied):
			writeWebError(w, http.StatusConflict, "the password changed while this request was running; try again")
			return
		default:
			writeWebError(w, http.StatusBadRequest, err.Error())
			return
		}
		closeAccountStreams(webConfig, self)
		setAccountSessionCookie(w, raw, expiresAt)
		writeWebResult(w, webResult{State: webSuccess, Title: "Password changed.", Detail: "Your other devices have been signed out; this one stays signed in."})
	}
}
