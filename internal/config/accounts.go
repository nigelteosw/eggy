// Accounts: who may use this deployment. Two shapes describe the same thing.
// The legacy shape is one owner.id (or a telegram.owner_id it is derived
// from); the explicit shape is an accounts list, each entry naming an
// immutable ID and, optionally, the Telegram sender that speaks for it. Both
// normalize to Principals, so the runtime only ever sees a list of accounts
// and never asks which shape it came from.
//
// How a person signs in to the web panel is not in this file's YAML at all:
// one account, web.password_account_id, uses the operator's environment
// credentials; every other account has a local password held as a machine
// record in SQLite. Membership is YAML, credentials are not.
package config

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// The two roles. An admin changes how Eggy is set up; a user works inside it.
// Ownership of private records is still the only per-record rule.
const (
	RoleAdmin = "admin"
	RoleUser  = "user"
)

// AccountConfig is one person. ID is the permanent key every record is stored
// under; Username and Email are what the person signs in with and can change.
type AccountConfig struct {
	ID string `yaml:"id"`
	// Name is what the panel calls the person. Optional: with none set the ID
	// is shown. The ID stays the key everything is stored under.
	Name string `yaml:"name,omitempty"`
	// TelegramUserID is the numeric sender that maps onto this account. Zero
	// means this person does not use Telegram. Never a username: those are
	// reassignable.
	TelegramUserID int64 `yaml:"telegram_user_id,omitempty"`
	// DiscordUserID is the opaque Discord user that maps onto this account,
	// bound by redeeming a linking token in a DM. Empty means this person does
	// not use Discord.
	DiscordUserID string `yaml:"discord_user_id,omitempty"`
	// Role is "admin" or "user". Canonicalised on load; the owner is always
	// an admin.
	Role string `yaml:"role,omitempty"`
	// Username is the sign-in name. Empty on disk means the ID.
	Username string `yaml:"username,omitempty"`
	// Email is optional, and also a sign-in name.
	Email string `yaml:"email,omitempty"`
	// Model pins the person to one configured model alias, set by an admin.
	// Empty means their own choice. Never set on an admin or the owner.
	Model string `yaml:"model,omitempty"`
}

// DisplayName is what a person is called: their name, else their username,
// else their ID.
func (a AccountConfig) DisplayName() string {
	if name := strings.TrimSpace(a.Name); name != "" {
		return name
	}
	if username := strings.TrimSpace(a.Username); username != "" {
		return username
	}
	return a.ID
}

// WebConfig holds the inbound login binding. The only thing YAML says about
// web login is which account the operator's environment credentials
// (EGGY_UI_USER_EMAIL / EGGY_UI_PASSWORD) sign in; every other credential is
// a SQLite record.
type WebConfig struct {
	// PasswordAccountID names the account bound to the environment
	// credentials. Required with an accounts list -- list order never
	// decides it -- and implied by owner.id in the legacy shape.
	PasswordAccountID string `yaml:"password_account_id,omitempty"`
}

// AccountMode reports whether the deployment authenticates people through the
// explicit accounts list. The migration mapping only makes sense with that
// list, so it selects the mode too, as does a password binding with no
// legacy owner to bind: a config that names one and forgets the list is
// reported as missing the list rather than silently treated as a legacy
// owner.
func (c Config) AccountMode() bool {
	if len(c.Accounts) > 0 || strings.TrimSpace(c.MigrationOwnerID) != "" {
		return true
	}
	return strings.TrimSpace(c.Web.PasswordAccountID) != "" && strings.TrimSpace(c.Owner.ID) == "" && c.Telegram.OwnerID == 0
}

// PasswordAccountID is the account the environment credentials sign in:
// the explicit binding, or the legacy owner, who is the only account there
// is. Empty only for a document validation has already refused.
func (c Config) PasswordAccountID() string {
	if id := strings.TrimSpace(c.Web.PasswordAccountID); id != "" {
		return id
	}
	if !c.AccountMode() {
		return strings.TrimSpace(c.Owner.ID)
	}
	return ""
}

// AccountForUsername resolves what a person typed into the login form: an
// account ID exactly as stored (after trimming), or the environment alias,
// which is reserved case-insensitively for the password account. The alias
// is compared case-insensitively because it is an address-shaped string
// people type from memory; IDs are not, because they name directories.
func (c Config) AccountForUsername(username, environmentAlias string) (AccountConfig, bool) {
	username = strings.TrimSpace(username)
	if username == "" {
		return AccountConfig{}, false
	}
	if alias := strings.TrimSpace(environmentAlias); alias != "" && strings.EqualFold(username, alias) {
		return c.Account(c.PasswordAccountID())
	}
	return c.Account(username)
}

// Principals is the list of accounts the runtime authorizes against, in the
// order the owner wrote them. A legacy owner is one account whose ID is the
// owner.id and whose Telegram sender is telegram.owner_id, so the rest of
// the program has exactly one shape to read.
func (c Config) Principals() []AccountConfig {
	if c.AccountMode() {
		return c.Accounts
	}
	if strings.TrimSpace(c.Owner.ID) == "" {
		return nil
	}
	// The one legacy owner is, by definition, the owner: an admin.
	return []AccountConfig{{ID: c.Owner.ID, Username: strings.ToLower(c.Owner.ID), Role: RoleAdmin, TelegramUserID: c.Telegram.OwnerID}}
}

// Account resolves a configured account by ID. It is the one lookup every
// ingress uses to decide whether an identity still exists: a removed account
// stops resolving here, and everything that depends on it fails closed.
func (c Config) Account(id string) (AccountConfig, bool) {
	for _, account := range c.Principals() {
		if account.ID == id {
			return account, true
		}
	}
	return AccountConfig{}, false
}

// AccountForLogin resolves what a person typed into the sign-in form,
// case-insensitively: the environment alias (the owner), then a username, then
// an email. An ID that is not also a username does not sign anyone in.
func (c Config) AccountForLogin(name string) (AccountConfig, bool) {
	name = strings.TrimSpace(name)
	if name == "" {
		return AccountConfig{}, false
	}
	if alias := strings.TrimSpace(c.EnvironmentAlias); alias != "" && strings.EqualFold(name, alias) {
		return c.Account(c.PasswordAccountID())
	}
	for _, account := range c.Principals() {
		if strings.EqualFold(account.Username, name) {
			return account, true
		}
	}
	for _, account := range c.Principals() {
		if account.Email != "" && strings.EqualFold(account.Email, name) {
			return account, true
		}
	}
	return AccountConfig{}, false
}

// IsAdmin reports whether the configured account holds the admin role. An
// unknown account is not an admin.
func (c Config) IsAdmin(id string) bool {
	account, ok := c.Account(id)
	return ok && account.Role == RoleAdmin
}

// AdminNames is who to point someone at when they need an admin: display
// names, in config order.
func (c Config) AdminNames() []string {
	var names []string
	for _, account := range c.Principals() {
		if account.Role == RoleAdmin {
			names = append(names, account.DisplayName())
		}
	}
	return names
}

// withoutDefaultedOwnerEmail returns the accounts as they should be written:
// an owner email that is only EGGY_UI_USER_EMAIL filled in on load stays out of
// the file, so changing the variable later is not shadowed by a stale copy.
func (c Config) withoutDefaultedOwnerEmail() []AccountConfig {
	alias := normalizeEmail(c.EnvironmentAlias)
	if alias == "" || len(c.Accounts) == 0 {
		return c.Accounts
	}
	out := append([]AccountConfig(nil), c.Accounts...)
	for i := range out {
		if out[i].ID == c.Web.PasswordAccountID && out[i].Email == alias {
			out[i].Email = ""
		}
	}
	return out
}

// AccountForTelegram resolves the account a verified numeric Telegram sender
// speaks for. Unmapped senders resolve to nothing, and nothing is the answer:
// there is no first-configured-user fallback.
func (c Config) AccountForTelegram(userID int64) (AccountConfig, bool) {
	if userID <= 0 {
		return AccountConfig{}, false
	}
	for _, account := range c.Principals() {
		if account.TelegramUserID == userID {
			return account, true
		}
	}
	return AccountConfig{}, false
}

// TelegramEnabled reports whether Telegram is a channel for this deployment:
// whether any account can be reached there. It replaces reading
// telegram.owner_id directly, which in account mode is always zero.
func (c Config) TelegramEnabled() bool {
	if c.Telegram.Enabled != nil {
		return *c.Telegram.Enabled
	}
	for _, account := range c.Principals() {
		if account.TelegramUserID != 0 {
			return true
		}
	}
	return false
}

// ProactiveChannel names the channel unprompted output goes to -- heartbeat
// check-ins and scheduled reminders -- as its connection ID, or "" when this
// deployment has none. It is Telegram, deliberately and for now: the web panel
// is a pull surface the owner opens, not one Eggy pushes to. Every check that
// asks "can Eggy reach people unprompted?" asks this, so offering another
// channel is a new case here plus the per-account rule in bootstrap's
// proactiveDestination, not a search for every mention of Telegram.
func (c Config) ProactiveChannel() string {
	if c.TelegramEnabled() {
		return TelegramConnection
	}
	return ""
}

// normalizeEmail is the one spelling rule for an address: trimmed and
// lowercased, nothing more. An empty result means no address.
func normalizeEmail(email string) string {
	return strings.ToLower(strings.TrimSpace(email))
}

// validEmail is deliberately loose: one @ with something on each side. Google
// decides what an address is; this only catches a value that cannot be one.
func validEmail(email string) bool {
	at := strings.IndexByte(email, '@')
	return at > 0 && at < len(email)-1 && !strings.ContainsAny(email, " \t\r\n") && strings.Count(email, "@") == 1
}

// normalizeAccounts applies the spelling rules in place so every reader sees
// canonical values, the same way Google product names are canonicalized.
func (c *Config) normalizeAccounts() {
	c.Web.PasswordAccountID = strings.TrimSpace(c.Web.PasswordAccountID)
	// A config from before roles has none anywhere: everyone is an admin, so
	// nobody loses access on upgrade. Once any account has a role, nobody is
	// promoted again.
	preRoles := true
	for _, account := range c.Accounts {
		if strings.TrimSpace(account.Role) != "" {
			preRoles = false
		}
	}
	alias := normalizeEmail(c.EnvironmentAlias)
	for i := range c.Accounts {
		a := &c.Accounts[i]
		a.ID = strings.TrimSpace(a.ID)
		a.Name = strings.TrimSpace(a.Name)
		a.Role = strings.ToLower(strings.TrimSpace(a.Role))
		a.Username = strings.ToLower(strings.TrimSpace(a.Username))
		if a.Username == "" {
			a.Username = strings.ToLower(a.ID)
		}
		a.Email = normalizeEmail(a.Email)
		owner := a.ID == c.Web.PasswordAccountID
		if a.Role == "" {
			if preRoles || owner {
				a.Role = RoleAdmin
			} else {
				a.Role = RoleUser
			}
		}
		if owner && a.Email == "" && validEmail(alias) {
			a.Email = alias
		}
	}
	c.Google.ExpectedEmail = normalizeEmail(c.Google.ExpectedEmail)
	c.MigrationOwnerID = strings.TrimSpace(c.MigrationOwnerID)
	c.Web.PasswordAccountID = strings.TrimSpace(c.Web.PasswordAccountID)
}

// validateAccounts is every rule that decides whether the account list is
// usable. It runs on both shapes: legacy checks are here too, so the two ways
// of naming the owner cannot be mixed into a document that means two things.
func (c Config) validateAccounts() error {
	if !c.AccountMode() {
		if strings.TrimSpace(c.Owner.ID) == "" {
			return errors.New("owner.id must be set")
		}
		// owner.id is the system-wide identity; Telegram is one optional
		// channel onto it. A negative owner_id is a typo rather than an
		// omission, so it is still rejected -- but omitting the block
		// entirely is a web-only deployment, not an error.
		if c.Telegram.OwnerID < 0 {
			return errors.New("telegram.owner_id must be positive when set")
		}
		if c.Telegram.Configured() && strconv.FormatInt(c.Telegram.OwnerID, 10) != c.Owner.ID {
			return errors.New("owner.id must match telegram.owner_id when Telegram is configured")
		}
		if c.Telegram.Enabled != nil && *c.Telegram.Enabled && c.Telegram.OwnerID == 0 {
			return errors.New("telegram.enabled requires telegram.owner_id outside account mode")
		}
		if bound := c.Web.PasswordAccountID; bound != "" && bound != strings.TrimSpace(c.Owner.ID) {
			return fmt.Errorf("web.password_account_id %q must name the owner %q", bound, c.Owner.ID)
		}
		return nil
	}
	if len(c.Accounts) == 0 {
		return errors.New("accounts must list at least one account")
	}
	// The two shapes are exclusive. A legacy owner beside an accounts list
	// would leave the question of who owns the historical records to
	// whichever reader looked first; migration_owner_id is the one explicit
	// answer to that.
	if strings.TrimSpace(c.Owner.ID) != "" {
		return errors.New("owner.id cannot be set alongside accounts; name the historical owner with migration_owner_id")
	}
	if c.Telegram.OwnerID != 0 {
		return errors.New("telegram.owner_id cannot be set alongside accounts; set telegram_user_id on the account instead")
	}
	ids := map[string]bool{}
	telegramIDs := map[int64]bool{}
	for _, account := range c.Accounts {
		id := strings.TrimSpace(account.ID)
		if !configuredNamePattern.MatchString(id) {
			return fmt.Errorf("account id %q must be 1-64 characters of letters, digits, '.', '_' or '-', starting with a letter or digit", account.ID)
		}
		// IDs name directories under the home, and the home may sit on a
		// case-insensitive filesystem, so two IDs that differ only by case
		// would share one memory directory.
		if ids[strings.ToLower(id)] {
			return fmt.Errorf("duplicate account id %q", id)
		}
		ids[strings.ToLower(id)] = true
		// Empty role and username are what a Config built in code, rather than
		// loaded, carries; loading fills them, so they are not an error here.
		if account.Role != "" && account.Role != RoleAdmin && account.Role != RoleUser {
			return fmt.Errorf("account %q role must be %q or %q", id, RoleAdmin, RoleUser)
		}
		if id == c.Web.PasswordAccountID && account.Role != "" && account.Role != RoleAdmin {
			return fmt.Errorf("account %q is the owner and must be an admin", id)
		}
		// A username that is only the ID spelled lower case predates the
		// format and is kept as it is; anything chosen must fit it.
		if account.Username != "" && account.Username != strings.ToLower(id) && !usernamePattern.MatchString(account.Username) {
			return fmt.Errorf("username %q must be 3-64 characters of a-z, 0-9, '.', '_', '-' or '@'", account.Username)
		}
		if account.Email != "" && !validEmail(account.Email) {
			return fmt.Errorf("email %q is not an email address", account.Email)
		}
		if account.Model != "" {
			if _, ok := c.ModelAliases[account.Model]; !ok {
				return fmt.Errorf("account %q model %q is not a configured model alias", id, account.Model)
			}
			if id == c.Web.PasswordAccountID || account.Role == RoleAdmin {
				return fmt.Errorf("account %q is an admin; only a user's model can be pinned", id)
			}
		}
		if account.TelegramUserID < 0 {
			return fmt.Errorf("account %q telegram_user_id must be positive when set", id)
		}
		if account.TelegramUserID != 0 {
			if telegramIDs[account.TelegramUserID] {
				return fmt.Errorf("duplicate account telegram_user_id %d", account.TelegramUserID)
			}
			telegramIDs[account.TelegramUserID] = true
		}
	}
	if err := c.validateLoginNames(); err != nil {
		return err
	}
	// The environment credentials sign in exactly one account, and the
	// list's order never chooses it: a reordered YAML must not hand the
	// operator's password to someone else.
	bound := c.Web.PasswordAccountID
	if bound == "" {
		return errors.New("web.password_account_id is required when accounts are configured: it names the account EGGY_UI_USER_EMAIL and EGGY_UI_PASSWORD sign in")
	}
	if _, ok := c.Account(bound); !ok {
		return fmt.Errorf("web.password_account_id %q does not name a configured account", bound)
	}
	if owner := strings.TrimSpace(c.MigrationOwnerID); owner != "" {
		if _, ok := c.Account(owner); !ok {
			return fmt.Errorf("migration_owner_id %q does not name a configured account", owner)
		}
	}
	if c.Google.Enabled && strings.TrimSpace(c.Google.ExpectedEmail) == "" {
		return ErrGoogleIdentityRequired
	}
	return nil
}

var usernamePattern = regexp.MustCompile(`^[a-z0-9._@-]{3,64}$`)

// ErrUsernameTaken and ErrEmailTaken are what a clash matches with errors.Is;
// the TakenError behind them names who holds the value.
var (
	ErrUsernameTaken = errors.New("that username is already in use")
	ErrEmailTaken    = errors.New("that email is already in use")
	// ErrOwnerProtected refuses what the owner's account cannot have changed
	// from here.
	ErrOwnerProtected = errors.New("the owner's sign-in is set in the deployment environment")
)

// TakenError is a sign-in name that is already someone else's. Field is
// "username" or "email" (what the claimant tried to set), and the holder is
// named so a surface can say who has it.
type TakenError struct {
	Field      string
	HolderID   string
	HolderName string
}

func (e TakenError) Error() string {
	return fmt.Sprintf("that %s is already used by %s", e.Field, e.HolderName)
}

func (e TakenError) Is(target error) bool {
	return (target == ErrUsernameTaken && e.Field == "username") || (target == ErrEmailTaken && e.Field == "email")
}

// loginNames is every spelling that signs an account in or names it: its ID,
// username and email, lower case.
func loginNames(a AccountConfig) []string {
	names := []string{strings.ToLower(a.ID)}
	for _, n := range []string{a.Username, a.Email} {
		if n != "" && n != names[0] {
			names = append(names, n)
		}
	}
	return names
}

// validateLoginNames checks that whatever someone types at sign-in matches
// exactly one person, and that the environment alias is only the owner's.
func (c Config) validateLoginNames() error {
	holders := map[string]AccountConfig{}
	alias := strings.ToLower(strings.TrimSpace(c.EnvironmentAlias))
	for _, account := range c.Accounts {
		for i, name := range loginNames(account) {
			if other, ok := holders[name]; ok && other.ID != account.ID {
				field := "username"
				if name == account.Email {
					field = "email"
				}
				return TakenError{Field: field, HolderID: other.ID, HolderName: other.DisplayName()}
			}
			holders[name] = account
			if i > 0 && alias != "" && name == alias && account.ID != c.Web.PasswordAccountID {
				return fmt.Errorf("account %q cannot use EGGY_UI_USER_EMAIL %q as a username or email; it signs in the owner", account.ID, alias)
			}
		}
	}
	return nil
}

// checkLoginNames refuses an edit that would give an account a name another
// holds, before validation would, so the error names the right holder.
func (c Config) checkLoginNames(id, username, email string) error {
	for _, other := range c.Accounts {
		if other.ID == id {
			continue
		}
		for _, name := range loginNames(other) {
			if name == username {
				return TakenError{Field: "username", HolderID: other.ID, HolderName: other.DisplayName()}
			}
			if email != "" && name == email {
				return TakenError{Field: "email", HolderID: other.ID, HolderName: other.DisplayName()}
			}
		}
	}
	return nil
}

// AccountInput is the set of account fields a surface can set. Zero
// TelegramUserID means "no Telegram", both on add and on edit: a blank field
// is the way an owner detaches a sender. On edit, a blank Username, Email or
// Role keeps what is stored; clearing an email is SetOwnProfile's. There is no
// credential here: a password never passes through internal/config.
type AccountInput struct {
	ID             string
	Name           string
	Username       string
	Email          string
	TelegramUserID int64
	Role           string
	// Model pins a model alias. nil keeps what is stored; a pointer to ""
	// clears the pin ("their choice"). On add, nil and "" both mean no pin.
	Model *string
}

// ProfileInput is what a person may change about themselves.
type ProfileInput struct {
	Name     string
	Username string
	Email    string
}

// SetOwnProfile is the self-service write: name, username and email, and
// nothing else. Role and Telegram ID are not reachable from it.
func SetOwnProfile(path, id string, p ProfileInput) error {
	return mutate(path, func(cfg *Config) error {
		index := cfg.accountIndex(id)
		if index < 0 {
			return fmt.Errorf("account %q is not configured", id)
		}
		username := strings.ToLower(strings.TrimSpace(p.Username))
		if username == "" {
			username = strings.ToLower(id)
		}
		email := normalizeEmail(p.Email)
		if err := cfg.checkLoginNames(id, username, email); err != nil {
			return err
		}
		a := &cfg.Accounts[index]
		a.Name, a.Username, a.Email = strings.TrimSpace(p.Name), username, email
		cfg.normalizeAccounts()
		return nil
	})
}

func (c Config) accountIndex(id string) int {
	for i, account := range c.Accounts {
		if account.ID == id {
			return i
		}
	}
	return -1
}

// AddAccount appends one account. It is refused in legacy mode rather than
// silently converting the deployment: conversion is an explicit choice that
// also has to name a migration owner and the password account.
//
// check, when not nil, is one more refusal run under the same lock before the
// append: it may consult the credential store (a retired row for the same ID,
// say) but never mutates config. It lets the web layer serialize "is this ID
// free anywhere?" with the YAML write without writing YAML itself.
func AddAccount(path string, input AccountInput, check func(id string) error) error {
	return mutate(path, func(cfg *Config) error {
		if !cfg.AccountMode() {
			return errors.New("this deployment uses a single owner; convert it to accounts before adding one")
		}
		// The ID is the canonical username when one was given: it is what the
		// person was first known by, and never changes after.
		id := strings.TrimSpace(input.ID)
		username := strings.ToLower(strings.TrimSpace(input.Username))
		if username != "" {
			id = username
		}
		email := normalizeEmail(input.Email)
		role := strings.ToLower(strings.TrimSpace(input.Role))
		if role == "" {
			role = RoleUser
		}
		if err := cfg.checkLoginNames("", strings.ToLower(id), email); err != nil {
			return err
		}
		for _, account := range cfg.Accounts {
			if strings.EqualFold(account.ID, id) {
				return fmt.Errorf("account %q already exists", id)
			}
		}
		if check != nil {
			if err := check(id); err != nil {
				return err
			}
		}
		model := ""
		if input.Model != nil {
			model = strings.TrimSpace(*input.Model)
		}
		cfg.Accounts = append(cfg.Accounts, AccountConfig{ID: id, Name: input.Name, Email: email, Role: role, TelegramUserID: input.TelegramUserID, Model: model})
		cfg.normalizeAccounts()
		return nil
	})
}

// EditAccount changes one account's name, username, email, role and Telegram
// sender. The ID is the record's name in every private table and directory, so
// it cannot be renamed here. The owner's role cannot be changed.
func EditAccount(path, id string, input AccountInput) error {
	return mutate(path, func(cfg *Config) error {
		index := -1
		for i, account := range cfg.Accounts {
			if account.ID == id {
				index = i
			}
		}
		if index < 0 {
			return fmt.Errorf("account %q is not configured", id)
		}
		a := &cfg.Accounts[index]
		role := strings.ToLower(strings.TrimSpace(input.Role))
		if id == cfg.Web.PasswordAccountID && role != "" && role != RoleAdmin {
			return ErrOwnerProtected
		}
		username := strings.ToLower(strings.TrimSpace(input.Username))
		if username == "" {
			username = a.Username
		}
		email := normalizeEmail(input.Email)
		if email == "" {
			email = a.Email
		}
		if err := cfg.checkLoginNames(id, username, email); err != nil {
			return err
		}
		a.Name = strings.TrimSpace(input.Name)
		a.TelegramUserID = input.TelegramUserID
		a.Username, a.Email = username, email
		promoted := role == RoleAdmin && a.Role != RoleAdmin
		if role != "" {
			a.Role = role
		}
		if input.Model != nil {
			a.Model = strings.TrimSpace(*input.Model)
		}
		// An admin's model is never pinned, so promotion ends the pin. Asking
		// to pin in the same request is still refused by validation.
		if promoted && (input.Model == nil || *input.Model == "") {
			a.Model = ""
		}
		return nil
	})
}

// PinnedTo names the people whose model is pinned to alias, by display name.
func (c Config) PinnedTo(alias string) []string {
	var names []string
	for _, account := range c.Accounts {
		if account.Model == alias {
			names = append(names, account.DisplayName())
		}
	}
	return names
}

// RemoveAccount deletes one account from the list. The last account cannot go:
// a deployment nobody can sign in to is only recoverable from the host. What
// happens to the account's private records and sessions is the caller's job
// (bootstrap revokes sessions on the next resolution); the config only stops
// naming it.
func RemoveAccount(path, id string) error {
	return mutate(path, func(cfg *Config) error {
		kept := make([]AccountConfig, 0, len(cfg.Accounts))
		found := false
		for _, account := range cfg.Accounts {
			if account.ID == id {
				found = true
				continue
			}
			kept = append(kept, account)
		}
		if !found {
			return fmt.Errorf("account %q is not configured", id)
		}
		if len(kept) == 0 {
			return errors.New("the last account cannot be removed")
		}
		if cfg.Web.PasswordAccountID == id {
			return fmt.Errorf("account %q is bound to the environment credentials and cannot be removed; rebind web.password_account_id first", id)
		}
		if cfg.MigrationOwnerID == id {
			// The mapping is a record of what already happened, not a
			// setting; once the account is gone the field would only fail
			// validation.
			cfg.MigrationOwnerID = ""
		}
		cfg.Accounts = kept
		return nil
	})
}

// ErrGoogleIdentityRequired refuses enabling Google in account mode without
// naming Eggy's own Workspace identity. Surfaces match it to say how to name it.
var ErrGoogleIdentityRequired = errors.New("google.expected_email is required when accounts are configured and google is enabled: it names Eggy's own Workspace identity, the only one a user may connect")

// SetExpectedGoogleEmail writes the address Eggy's shared Google grant must
// belong to. Blank clears it, which validation then refuses while Google is
// enabled in account mode.
func SetExpectedGoogleEmail(path, email string) error {
	normalized, err := expectedGoogleEmail(email)
	if err != nil {
		return RefusedError{err}
	}
	return mutate(path, func(cfg *Config) error {
		cfg.Google.ExpectedEmail = normalized
		return nil
	})
}

// expectedGoogleEmail is the one normalization and check every write of
// google.expected_email goes through, whichever surface it comes from.
func expectedGoogleEmail(email string) (string, error) {
	normalized := normalizeEmail(email)
	if normalized != "" && !validEmail(normalized) {
		return "", fmt.Errorf("google.expected_email %q is not an email address", email)
	}
	return normalized, nil
}

// RecoveryIdentity is the least a broken config must still establish for
// safe mode to let anyone in: who the accounts are, which one the
// environment credentials sign in, the public origin, and where the session
// database lives. Safe mode uses exactly the normal login, so if this cannot
// be read the repair happens on the host.
type RecoveryIdentity struct {
	AccountMode bool
	Config      Config
	Secrets     Secrets
}

// LoadRecoveryIdentity reads the identity-bearing parts of a config that
// failed to load. It decodes leniently -- unknown keys are exactly the kind
// of mistake that lands a deployment in safe mode -- and validates only the
// account rules, the login binding, and the public base URL.
func LoadRecoveryIdentity(path string, getenv func(string) string) (RecoveryIdentity, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return RecoveryIdentity{}, fmt.Errorf("open config: %w", err)
	}
	var cfg Config
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return RecoveryIdentity{}, fmt.Errorf("decode config: %w", err)
	}
	cfg.normalizeAccounts()
	cfg.defaultDataDir(path)
	if cfg.Owner.ID == "" && cfg.Telegram.OwnerID != 0 && !cfg.AccountMode() {
		cfg.Owner.ID = strconv.FormatInt(cfg.Telegram.OwnerID, 10)
	}
	identity := RecoveryIdentity{AccountMode: cfg.AccountMode()}
	if err := cfg.validateAccounts(); err != nil {
		return identity, err
	}
	u, err := url.Parse(cfg.Server.PublicBaseURL)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return identity, errors.New("server.public_base_url must be an HTTP(S) URL")
	}
	secrets := SecretsFromEnv(getenv)
	if err := cfg.validateLoginSecrets(secrets); err != nil {
		return identity, err
	}
	if strings.TrimSpace(secrets.EncryptionKey) == "" {
		return identity, errors.New("required environment variable EGGY_ENCRYPTION_KEY is missing")
	}
	identity.Config, identity.Secrets = cfg, secrets
	return identity, nil
}

// ConvertInput is everything a legacy deployment needs to become an
// accounts deployment in one write: the people, which account the history
// belongs to, and which one the environment credentials sign in. One write
// rather than several because the intermediate documents would not
// validate.
type ConvertInput struct {
	Accounts          []AccountInput
	MigrationOwnerID  string
	PasswordAccountID string
}

// ConvertToAccounts replaces owner.id and telegram.owner_id with an explicit
// accounts list. The legacy owner's Telegram sender is not carried over by
// itself: the list says who has which sender, and the migration owner is the
// one whose history it becomes. Refused on a deployment that already has
// accounts, where the accounts card edits the list directly.
func ConvertToAccounts(path string, input ConvertInput) error {
	return mutate(path, func(cfg *Config) error {
		if cfg.AccountMode() {
			return errors.New("this deployment already uses accounts")
		}
		cfg.Owner = OwnerConfig{}
		cfg.Telegram = TelegramConfig{}
		cfg.Accounts = nil
		for _, account := range input.Accounts {
			cfg.Accounts = append(cfg.Accounts, AccountConfig{
				ID: strings.TrimSpace(account.ID), Name: account.Name, Username: account.Username, Email: account.Email,
				Role: account.Role, TelegramUserID: account.TelegramUserID,
			})
		}
		cfg.Web.PasswordAccountID = strings.TrimSpace(input.PasswordAccountID)
		cfg.MigrationOwnerID = strings.TrimSpace(input.MigrationOwnerID)
		cfg.normalizeAccounts()
		if cfg.MigrationOwnerID == "" {
			return errors.New("migration_owner_id must name the account that receives the existing history")
		}
		// Heartbeat delivery moved with the sender; a heartbeat that now has
		// nobody on Telegram is refused here, as SetHeartbeat refuses it.
		if cfg.Heartbeat.Interval > 0 && cfg.ProactiveChannel() == "" {
			return errors.New("heartbeat is configured but no account has a telegram_user_id to deliver it to")
		}
		return nil
	})
}
