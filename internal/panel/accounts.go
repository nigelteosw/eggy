// Account management: the settings card's routes. Every write goes through
// internal/config's mutations under its lock and validation; this file only
// decides who may do what to whom, and what the card is told.
package panel

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/nigelteosw/eggy/internal/auth/session"
	"github.com/nigelteosw/eggy/internal/config"
	"github.com/nigelteosw/eggy/internal/ports"
)

// accountView is one row of the People card. PasswordState says how the
// person signs in: "environment" for the account bound to the operator's
// credentials, "set" once a local password exists, "pending" for a
// membership whose credential was never stored. WebLinkAvailable says
// whether /web in their Telegram chat can mint a browser login. Nothing
// here is a hash or a password.
type accountView struct {
	ID             string `json:"id"`
	Name           string `json:"name,omitempty"`
	Username       string `json:"username"`
	Email          string `json:"email,omitempty"`
	Role           string `json:"role"`
	Owner          bool   `json:"owner"`
	TelegramUserID int64  `json:"telegram_user_id,omitempty"`
	DiscordUserID  string `json:"discord_user_id,omitempty"`
	// Model is the alias an admin pinned for them; empty is "their choice".
	Model            string `json:"model,omitempty"`
	PasswordState    string `json:"password_state"`
	WebLinkAvailable bool   `json:"web_link_available"`
	ActiveSessions   int    `json:"active_sessions"`
	Self             bool   `json:"self"`
}

const (
	passwordStateEnvironment = "environment"
	passwordStateSet         = "set"
	passwordStatePending     = "pending"
)

type accountsView struct {
	State             string        `json:"state"`
	AccountMode       bool          `json:"account_mode"`
	Accounts          []accountView `json:"accounts"`
	PasswordAccountID string        `json:"password_account_id"`
	// EnvironmentAlias is the username the environment credentials answer
	// to. The password itself never leaves the environment.
	EnvironmentAlias string `json:"environment_alias,omitempty"`
	ExpectedEmail    string `json:"expected_email"`
	MigrationOwnerID string `json:"migration_owner_id,omitempty"`
	// LegacyOwner is the single owner a legacy deployment has, so the
	// conversion form can propose it as the migration owner.
	LegacyOwner      string `json:"legacy_owner,omitempty"`
	LegacyTelegramID int64  `json:"legacy_telegram_id,omitempty"`
	TelegramEnabled  bool   `json:"telegram_enabled"`
	TelegramPairing  bool   `json:"telegram_pairing_available"`
	DiscordEnabled   bool   `json:"discord_enabled"`
	DiscordLinking   bool   `json:"discord_linking_available"`
}

func accountsGetRoute(configPath string, webConfig WebUIConfig, now func() time.Time) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		cfg, err := config.LoadDocument(configPath)
		if err != nil {
			writeWebError(w, http.StatusInternalServerError, err.Error())
			return
		}
		self := ""
		if current, ok := sessionFromContext(r.Context()); ok {
			self = current.account.ID
		}
		view := accountsView{
			State: webSuccess, AccountMode: cfg.AccountMode(),
			PasswordAccountID: cfg.PasswordAccountID(), EnvironmentAlias: webConfig.EnvironmentAlias,
			ExpectedEmail: cfg.Google.ExpectedEmail, MigrationOwnerID: cfg.MigrationOwnerID,
			LegacyOwner: cfg.Owner.ID, LegacyTelegramID: cfg.Telegram.OwnerID,
			Accounts:        []accountView{},
			TelegramEnabled: cfg.TelegramEnabled(), TelegramPairing: webConfig.TelegramBotUsername != "" && webConfig.IdentityLinks != nil,
			DiscordEnabled: cfg.DiscordEnabled(), DiscordLinking: webConfig.DiscordLinking && webConfig.IdentityLinks != nil,
		}
		for _, account := range cfg.Principals() {
			row := accountView{ID: account.ID, Name: account.Name, Username: account.Username, Email: account.Email, Role: account.Role, Owner: account.ID == cfg.PasswordAccountID(), TelegramUserID: account.TelegramUserID, DiscordUserID: account.DiscordUserID, Model: account.Model, Self: account.ID == self, PasswordState: passwordStatePending}
			live := false
			if webConfig.Auth != nil {
				record, err := webConfig.Auth.AccountAuth(r.Context(), account.ID)
				switch {
				case errors.Is(err, ports.ErrAuthDenied):
				case err != nil:
					writeWebError(w, http.StatusServiceUnavailable, "credential store is unavailable")
					return
				case !record.Retired:
					live = true
					if record.PasswordHash != "" {
						row.PasswordState = passwordStateSet
					}
				}
			}
			if account.ID == cfg.PasswordAccountID() {
				row.PasswordState = passwordStateEnvironment
			}
			row.WebLinkAvailable = live && cfg.TelegramEnabled() && account.TelegramUserID != 0
			if webConfig.Sessions != nil {
				count, err := webConfig.Sessions.ActiveSessions(r.Context(), account.ID, now())
				if err != nil {
					writeWebError(w, http.StatusServiceUnavailable, "session store is unavailable")
					return
				}
				row.ActiveSessions = count
			}
			view.Accounts = append(view.Accounts, row)
		}
		writeJSON(w, view)
	}
}

// accountInput is the conversion form's row: an id and a Telegram sender.
type accountInput struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	TelegramUserID int64  `json:"telegram_user_id"`
	Password       string `json:"password,omitempty"`
}

// personInput is the People card's form: a profile, a role and, when
// adding, a first password.
type personInput struct {
	Name           string `json:"name"`
	Username       string `json:"username"`
	Email          string `json:"email"`
	Role           string `json:"role"`
	TelegramUserID int64  `json:"telegram_user_id"`
	Password       string `json:"password,omitempty"`
	// Model pins a model alias. Absent keeps it; "" returns the choice to the
	// person.
	Model *string `json:"model,omitempty"`
}

// ownerProtectedMessage is what another admin is told about the owner's row.
const ownerProtectedMessage = "The owner's sign-in is set in the deployment environment."

// ownerID is the account bound to the environment credentials, as the live
// directory has it.
func ownerID(webConfig WebUIConfig) string {
	if webConfig.Accounts != nil {
		if id := webConfig.Accounts.PasswordAccountID(); id != "" {
			return id
		}
	}
	return webConfig.PasswordAccountID
}

// refuseOwnerTarget answers 403 when someone other than the owner acts on
// the owner's account. It reports whether it refused.
func refuseOwnerTarget(w http.ResponseWriter, r *http.Request, webConfig WebUIConfig, target string) bool {
	owner := ownerID(webConfig)
	if owner == "" || target != owner {
		return false
	}
	if current, ok := sessionFromContext(r.Context()); ok && current.account.ID == owner {
		return false
	}
	writeWebError(w, http.StatusForbidden, ownerProtectedMessage)
	return true
}

// writeFieldError is a 400 naming the form field it belongs to, so the form
// can say it in place.
func writeFieldError(w http.ResponseWriter, field, message string) {
	body, _ := json.Marshal(map[string]string{"state": string(webError), "title": message, "error": message, "field": field})
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusBadRequest)
	_, _ = w.Write(body)
}

// writeTaken answers a username or email clash. An admin is told whose it
// is; anyone else only that it is taken. It reports whether err was one.
func writeTaken(w http.ResponseWriter, err error, admin bool) bool {
	var taken config.TakenError
	if !errors.As(err, &taken) {
		return false
	}
	message := "That " + taken.Field + " is taken"
	if admin && taken.HolderName != "" {
		message += " by " + taken.HolderName
	}
	writeFieldError(w, taken.Field, message)
	return true
}

// accountAddRoute creates a person: membership in YAML, then the credential
// row and initial password in SQLite. The hash is computed before any lock.
// The YAML append is refused for an ID any existing credential row already
// uses, retired included, so a removed person's ID cannot come back with a
// fresh password and their old private records. If the store steps fail
// after the membership is written, the response says so explicitly: the
// account exists, its password is pending, and setting it again is the
// retry.
func accountAddRoute(configPath string, webConfig WebUIConfig, limiter verifyLimiter) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var input personInput
		if err := decodeAuthBody(r, &input); err != nil {
			writeWebError(w, http.StatusBadRequest, "invalid request body")
			return
		}
		for _, required := range []struct{ field, value, message string }{
			{"name", input.Name, "A name is required"},
			{"username", input.Username, "A username is required"},
			{"email", input.Email, "An email is required"},
			{"role", input.Role, "Choose a role"},
		} {
			if strings.TrimSpace(required.value) == "" {
				writeFieldError(w, required.field, required.message)
				return
			}
		}
		// The new id is the username, and an id cannot hold @.
		if strings.Contains(input.Username, "@") {
			writeFieldError(w, "username", "Usernames for new people can't contain @")
			return
		}
		if webConfig.Auth == nil {
			writeWebError(w, http.StatusServiceUnavailable, "credential store is unavailable")
			return
		}
		if err := session.ValidatePassword(input.Password); err != nil {
			writeFieldError(w, "password", err.Error())
			return
		}
		if !limiter.acquire() {
			w.Header().Set("Retry-After", "1")
			writeWebError(w, http.StatusTooManyRequests, "too many password operations in progress, try again shortly")
			return
		}
		encoded, err := session.HashPassword(input.Password)
		limiter.release()
		if err != nil {
			writeWebError(w, http.StatusInternalServerError, "could not store the password")
			return
		}
		id := strings.ToLower(strings.TrimSpace(input.Username))
		err = config.AddAccount(configPath, config.AccountInput{
			Name: input.Name, Username: id, Email: input.Email, Role: input.Role, TelegramUserID: input.TelegramUserID, Model: input.Model,
		}, func(id string) error {
			_, err := webConfig.Auth.AccountAuth(r.Context(), id)
			switch {
			case errors.Is(err, ports.ErrAuthDenied):
				return nil
			case err != nil:
				return err
			}
			return ports.ErrAccountIDUsed
		})
		switch {
		case err == nil:
		case errors.Is(err, ports.ErrAccountIDUsed):
			writeFieldError(w, "username", "That username belonged to someone who was removed, so it can't be reused.")
			return
		case writeTaken(w, err, true):
			return
		default:
			writeConfigWriteError(w, err)
			return
		}
		if webConfig.InitializeAccount != nil {
			if err := webConfig.InitializeAccount(id); err != nil {
				writePendingAccount(w, "account was added but runtime initialization failed; retry setting their password after resolving the error")
				return
			}
		}
		if err := registerAndSetPassword(r.Context(), webConfig, id, encoded); err != nil {
			writePendingAccount(w, "account was added but its password could not be stored; set it again from the People card")
			return
		}
		writeWebResult(w, webResult{State: webSuccess, Title: "Account added.", Detail: "They can sign in with their username and password now."})
	}
}

// registerAndSetPassword stores the first credential for an account whose
// membership was just written, or for a pending one being retried.
func registerAndSetPassword(ctx context.Context, webConfig WebUIConfig, id, encoded string) error {
	err := webConfig.Auth.RegisterAccountAuth(ctx, id)
	if err != nil && !errors.Is(err, ports.ErrAccountIDUsed) {
		return err
	}
	record, err := webConfig.Auth.AccountAuth(ctx, id)
	if err != nil {
		return err
	}
	if record.Retired {
		return ports.ErrAccountIDUsed
	}
	return webConfig.Auth.SetAccountPassword(ctx, id, encoded, record.Generation)
}

// writePendingAccount is the partial-failure answer: membership exists, the
// credential does not, and the body says which without echoing anything.
func writePendingAccount(w http.ResponseWriter, detail string) {
	body, _ := json.Marshal(struct {
		State          string `json:"state"`
		Title          string `json:"title"`
		Detail         string `json:"detail"`
		AccountCreated bool   `json:"account_created"`
		PasswordState  string `json:"password_state"`
	}{State: webError, Title: "Account is pending.", Detail: detail, AccountCreated: true, PasswordState: passwordStatePending})
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusServiceUnavailable)
	_, _ = w.Write(body)
}

// accountEditRoute is PATCH /api/config/accounts/{id}. The owner's row is
// the owner's alone. A role change ends the person's sessions and streams,
// so they sign in again under the new role.
func accountEditRoute(configPath string, webConfig WebUIConfig) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		var input personInput
		if err := decodeAuthBody(r, &input); err != nil || input.Password != "" {
			writeWebError(w, http.StatusBadRequest, "invalid request body")
			return
		}
		if refuseOwnerTarget(w, r, webConfig, id) {
			return
		}
		before := storedRole(configPath, id)
		err := config.EditAccount(configPath, id, config.AccountInput{
			Name: input.Name, Username: input.Username, Email: input.Email, Role: input.Role, TelegramUserID: input.TelegramUserID, Model: input.Model,
		})
		switch {
		case err == nil:
		case errors.Is(err, config.ErrOwnerProtected):
			writeWebError(w, http.StatusForbidden, ownerProtectedMessage)
			return
		case writeTaken(w, err, true):
			return
		default:
			writeConfigWriteError(w, err)
			return
		}
		if after := storedRole(configPath, id); after != before {
			if err := signOutEverywhere(r.Context(), webConfig, id); err != nil {
				writeWebError(w, http.StatusServiceUnavailable, "the role changed, but their sessions could not be ended; use Sign out everywhere")
				return
			}
			if current, ok := sessionFromContext(r.Context()); ok && current.account.ID == id {
				clearSessionCookie(w)
			}
			writeWebResult(w, webResult{State: webSuccess, Title: "Account updated.", Detail: "They'll be signed out and sign in again with the new role."})
			return
		}
		writeWebResult(w, webResult{State: webSuccess, Title: "Account updated.", Detail: "Access changed now."})
	}
}

// storedRole is the account's role in config.yaml now, or "" when it cannot
// be read.
func storedRole(configPath, id string) string {
	cfg, err := config.LoadDocument(configPath)
	if err != nil {
		return ""
	}
	account, ok := cfg.Account(id)
	if !ok {
		return ""
	}
	return account.Role
}

// signOutEverywhere is the one revoke-all path: the generation advances, so
// every session and unused link ends, and open streams close.
func signOutEverywhere(ctx context.Context, webConfig WebUIConfig, id string) error {
	if webConfig.Auth != nil {
		if err := webConfig.Auth.RevokeAccountAuth(ctx, id); err != nil {
			return err
		}
	}
	closeAccountStreams(webConfig, id)
	return nil
}

// accountRemoveRoute takes the account out of config and ends its access
// now: the credential row is retired, sessions and links go, and open
// streams close. Your own account is refused so nobody locks themselves
// out from a form; the last account and the environment-bound one are
// refused by config itself. Once the YAML write has committed the person is
// out at every ingress even if the cleanup below fails; the retired row is
// what keeps the ID from being reused, and a failed cleanup is reconciled
// at the next startup.
func accountRemoveRoute(configPath string, webConfig WebUIConfig) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		if current, ok := sessionFromContext(r.Context()); ok && current.account.ID == id {
			writeWebError(w, http.StatusBadRequest, "you cannot remove your own account; ask another Eggy user to")
			return
		}
		if refuseOwnerTarget(w, r, webConfig, id) {
			return
		}
		if err := config.RemoveAccount(configPath, id); err != nil {
			writeConfigWriteError(w, err)
			return
		}
		if webConfig.ChatHub != nil {
			webConfig.ChatHub.CloseAccount(id)
		}
		if err := retireAccount(r.Context(), webConfig, id); err != nil {
			writeWebError(w, http.StatusServiceUnavailable, "account was removed from the configuration and is locked out, but its credentials could not be cleaned up; the cleanup is retried at the next restart")
			return
		}
		writeWebResult(w, webResult{State: webSuccess, Title: "Account removed.", Detail: "They are signed out now. Their private history stays in the database until you delete it, and their username is never reissued."})
	}
}

// retireAccount ends everything issued for a removed account. Retiring the
// credential row also deletes its sessions and links in one transaction;
// the identity links (chat pairings) are a separate table.
func retireAccount(ctx context.Context, webConfig WebUIConfig, id string) error {
	if webConfig.Auth != nil {
		if err := webConfig.Auth.RetireAccountAuth(ctx, id); err != nil {
			return err
		}
	} else if webConfig.Sessions != nil {
		if err := webConfig.Sessions.RevokeAccountSessions(ctx, id); err != nil {
			return err
		}
	}
	if webConfig.IdentityLinks != nil {
		if err := webConfig.IdentityLinks.DeleteIdentityLinks(ctx, id, ""); err != nil {
			return err
		}
	}
	return nil
}

// accountPasswordRoute is POST /api/config/accounts/{id}/password: an admin
// resets someone else's password. Your own is changed in My account, with
// the current one; the owner's is operator configuration. The change
// advances the generation, so every session and link of the target ends.
func accountPasswordRoute(configPath string, webConfig WebUIConfig, limiter verifyLimiter) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		current, ok := sessionFromContext(r.Context())
		if !ok {
			writeWebError(w, http.StatusUnauthorized, "not authenticated")
			return
		}
		target := r.PathValue("id")
		if target == current.account.ID {
			writeWebError(w, http.StatusBadRequest, "Change your own password in My account")
			return
		}
		if refuseOwnerTarget(w, r, webConfig, target) {
			return
		}
		var input struct {
			Password string `json:"password"`
		}
		if err := decodeAuthBody(r, &input); err != nil {
			writeWebError(w, http.StatusBadRequest, "invalid request body")
			return
		}
		if webConfig.Auth == nil {
			writeWebError(w, http.StatusServiceUnavailable, "credential store is unavailable")
			return
		}
		if err := session.ValidatePassword(input.Password); err != nil {
			writeFieldError(w, "password", err.Error())
			return
		}
		record, err := webConfig.Auth.AccountAuth(r.Context(), target)
		switch {
		case errors.Is(err, ports.ErrAuthDenied):
			writeWebError(w, http.StatusNotFound, "account not found")
			return
		case err != nil:
			writeWebError(w, http.StatusServiceUnavailable, "credential store is unavailable")
			return
		case record.Retired:
			writeWebError(w, http.StatusNotFound, "account not found")
			return
		}
		if !limiter.acquire() {
			w.Header().Set("Retry-After", "1")
			writeWebError(w, http.StatusTooManyRequests, "too many password operations in progress, try again shortly")
			return
		}
		encoded, err := session.HashPassword(input.Password)
		limiter.release()
		if err != nil {
			writeWebError(w, http.StatusInternalServerError, "could not store the password")
			return
		}
		err = withMembership(configPath, webConfig, target, func(m membership) error {
			if m.passwordAccountID == target {
				return errors.New("this account signs in with the deployment environment's credentials")
			}
			return webConfig.Auth.SetAccountPassword(r.Context(), target, encoded, record.Generation)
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
		closeAccountStreams(webConfig, target)
		writeWebResult(w, webResult{State: webSuccess, Title: "Password reset.", Detail: "They have been signed out everywhere and any unused sign-in link is void."})
	}
}

// accountRevokeSessionsRoute is POST /api/config/accounts/{id}/revoke-sessions:
// the generation advances without touching the password, so every session
// and link ends. It is the documented manual invalidation for the
// environment-bound account too, whose password cannot be changed here.
func accountRevokeSessionsRoute(configPath string, webConfig WebUIConfig) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		current, ok := sessionFromContext(r.Context())
		if !ok {
			writeWebError(w, http.StatusUnauthorized, "not authenticated")
			return
		}
		target := r.PathValue("id")
		if refuseOwnerTarget(w, r, webConfig, target) {
			return
		}
		var input struct{}
		if err := decodeAuthBody(r, &input); err != nil {
			writeWebError(w, http.StatusBadRequest, "invalid request body")
			return
		}
		if webConfig.Auth == nil {
			writeWebError(w, http.StatusServiceUnavailable, "credential store is unavailable")
			return
		}
		err := withMembership(configPath, webConfig, target, func(membership) error {
			return webConfig.Auth.RevokeAccountAuth(r.Context(), target)
		})
		switch {
		case err == nil:
		case errors.Is(err, ports.ErrAuthDenied):
			writeWebError(w, http.StatusNotFound, "account not found")
			return
		default:
			writeWebError(w, http.StatusBadRequest, err.Error())
			return
		}
		closeAccountStreams(webConfig, target)
		if current.account.ID == target {
			clearSessionCookie(w)
		}
		writeWebResult(w, webResult{State: webSuccess, Title: "Sessions revoked.", Detail: "Every session and unused sign-in link of that account has ended."})
	}
}

// telegramEnabledRoute switches Telegram on or off. Enabling requires the
// bot's deployment credentials to already be present in the environment --
// writing enabled:true without them would only be discovered at the next
// restart, in safe mode, so this checks the same two variables
// validateSecrets requires before the write ever happens. Disabling needs no
// such check: there is nothing an absent credential could break by turning
// the channel off.
func telegramEnabledRoute(configPath string, webConfig WebUIConfig) http.HandlerFunc {
	getenv := webConfig.getenv()
	return func(w http.ResponseWriter, r *http.Request) {
		var input struct {
			Enabled bool `json:"enabled"`
		}
		if err := decodeJSONBody(w, r, &input); err != nil {
			writeWebError(w, http.StatusBadRequest, "invalid request body")
			return
		}
		if input.Enabled {
			var missing []string
			if strings.TrimSpace(getenv("TELEGRAM_BOT_TOKEN")) == "" {
				missing = append(missing, "TELEGRAM_BOT_TOKEN")
			}
			if strings.TrimSpace(getenv("TELEGRAM_WEBHOOK_SECRET")) == "" {
				missing = append(missing, "TELEGRAM_WEBHOOK_SECRET")
			}
			if len(missing) > 0 {
				writeWebError(w, http.StatusBadRequest, "set "+strings.Join(missing, " and ")+" in the deployment environment and restart before enabling Telegram")
				return
			}
		}
		if err := config.SetTelegramEnabled(configPath, input.Enabled); err != nil {
			writeConfigWriteError(w, err)
			return
		}
		title := "Telegram enabled."
		if !input.Enabled {
			title = "Telegram disabled."
		}
		writeWebResult(w, webResult{State: webSuccess, Title: title, Detail: restartToApply})
	}
}

// getenv is the configured environment lookup, defaulting to the process
// environment like the raw editor does.
func (c WebUIConfig) getenv() func(string) string {
	if c.Getenv == nil {
		return os.Getenv
	}
	return c.Getenv
}

func expectedEmailSetRoute(configPath string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var input struct {
			Email string `json:"email"`
		}
		if err := decodeJSONBody(w, r, &input); err != nil {
			writeWebError(w, http.StatusBadRequest, "invalid request body")
			return
		}
		if err := config.SetExpectedGoogleEmail(configPath, input.Email); err != nil {
			writeConfigWriteError(w, err)
			return
		}
		writeWebResult(w, webResult{State: webSuccess, Title: "Expected Google account saved.", Detail: "Restart Eggy to apply. Only this account can be connected as Eggy."})
	}
}

// accountsConvertRoute turns a single-owner deployment into an accounts
// deployment in one write. It is the one way to get there from the panel;
// once converted, the card edits the list directly. The accounts it names
// get credential rows so /web works for them; their passwords are set
// afterwards from the People card. The environment credentials follow the
// account named as the password account, which must be one of the list.
func accountsConvertRoute(configPath string, webConfig WebUIConfig) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var input struct {
			Accounts          []accountInput `json:"accounts"`
			MigrationOwnerID  string         `json:"migration_owner_id"`
			PasswordAccountID string         `json:"password_account_id"`
		}
		if err := decodeAuthBody(r, &input); err != nil {
			writeWebError(w, http.StatusBadRequest, "invalid request body")
			return
		}
		convert := config.ConvertInput{MigrationOwnerID: input.MigrationOwnerID, PasswordAccountID: input.PasswordAccountID}
		for _, account := range input.Accounts {
			if account.Password != "" {
				writeWebError(w, http.StatusBadRequest, "set passwords from the People card after converting")
				return
			}
			convert.Accounts = append(convert.Accounts, config.AccountInput{ID: account.ID, TelegramUserID: account.TelegramUserID})
		}
		if err := config.ConvertToAccounts(configPath, convert); err != nil {
			writeConfigWriteError(w, err)
			return
		}
		if webConfig.Auth != nil {
			for _, account := range convert.Accounts {
				err := webConfig.Auth.RegisterAccountAuth(r.Context(), strings.TrimSpace(account.ID))
				if err != nil && !errors.Is(err, ports.ErrAccountIDUsed) {
					writeWebError(w, http.StatusServiceUnavailable, "converted, but credential rows could not be created; they are created at the next restart")
					return
				}
			}
		}
		writeWebResult(w, webResult{State: webSuccess, Title: "Converted to accounts.", Detail: "Restart Eggy. Set each new person's password from the People card; the environment login follows the account you named."})
	}
}
