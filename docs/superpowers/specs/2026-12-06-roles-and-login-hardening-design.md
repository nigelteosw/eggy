# Roles, account profiles, and login hardening

Status: design, awaiting review. Date: 2026-12-06.

> **Amended 2026-12-08:** roles, profiles and their enforcement moved to
> `2026-12-08-people-and-profiles-design.md`, which supersedes the *Roles*,
> *Data model (YAML and `ports.Principal`)*, *Enforcement* and *Profile
> self-service* sections here. This spec now covers login hardening only:
> Argon2id, the password floor, persistent throttle and lockout,
> re-authentication, TOTP, and the audit log.

## Why

Every signed-in account can do everything today: edit `config.yaml`, restart
Eggy, add MCP servers, reset another person's password, remove people. That
was a deliberate decision while Eggy served a few people who all ran it
(AGENTS.md, *Accounts are ownership, not roles*). It no longer holds: the
deployment now has people who use Eggy but should not be able to reconfigure
it or lock others out. This change reverses that recorded decision on
purpose, and rewrites the AGENTS.md section rather than working around it.

It also gives every person a profile they own -- username, display name,
email, Telegram, password -- and hardens login, including optional TOTP.

### What stays true

- **Ownership is still the first authorization question.** A role never lets
  one account read another's private records (conversations, memory, watch
  list, schedules, finance, traces, approvals). An admin manages *people and
  the deployment*, not other people's data.
- `ports.Principal` is still resolved once at a trusted ingress and nothing
  downstream -- body, URL, tool argument, message text -- may choose the
  acting account *or its role*.
- `/mode` and the approval gate are unchanged. The role is a separate filter
  on what a principal may reach at all; it is never a second approval
  mechanism.
- Membership is YAML, credentials are SQLite.

## Roles

Two roles: `admin` and `user`.

| Capability | user | admin |
|---|---|---|
| Chat, own threads, own memory / USER.md / WATCH.md, own schedules, own finance, own traces and approvals | yes | yes |
| Personal settings: appearance, heartbeat on/off, `/mode` (not `auto`), `/model` choice among configured models, effort/thinking | yes | yes |
| Own profile: display name, username, email, password, 2FA, Telegram and Discord link | yes | yes |
| Skills: create, edit, delete (shared across all accounts) | yes | yes |
| Marketplace: review and install **skills** | yes | yes |
| Marketplace: enable a catalog **MCP server** | no | yes |
| `config.yaml` sections: models, providers, MCP, Google, Discord/Telegram bot, check-in schedule, raw config, `google.expected_email` | no | yes |
| Restart (`/restart`, `POST /api/restart`) | no | yes |
| Agent runner (panel, `/code run`, the `agent_runner` tool) and terminals | no | yes |
| People: add, remove, set role, reset password, reset 2FA, revoke sessions | no | yes |
| Security card: auth audit log | no | yes |

`auto` mode stays selectable by any account for itself, exactly as today: it
is a choice about how much *that person* is asked, and it cannot reach
anything the role filter has removed.

### The sysadmin

The account named by `web.password_account_id` -- the one that signs in with
`EGGY_UI_USER_EMAIL` / `EGGY_UI_PASSWORD` -- is the **sysadmin**:

- always `admin`, whatever its YAML `role` says (validation rejects any other
  value for it, so the file cannot claim otherwise);
- cannot be removed, demoted, or have its password or username changed from
  the panel; its credentials are operator configuration;
- its username is the environment alias (`EGGY_UI_USER_EMAIL`), and its
  `id` stays as configured;
- may edit its own display name and email, and enroll 2FA;
- no other admin may act on it (reset 2FA, revoke its sessions, edit it).
  Only the sysadmin may revoke its own sessions.

Because the sysadmin always exists and is always admin, there is no
"last admin" problem to solve; an admin may demote themselves.

## Data model

### YAML (`internal/config`)

`AccountConfig` gains:

```go
Role     string `yaml:"role,omitempty"`     // "admin" | "user"; empty = "user"
Username string `yaml:"username,omitempty"` // empty = ID
Email    string `yaml:"email,omitempty"`
```

- `id` stays immutable and stays the storage key (workspace paths, SQLite
  ownership columns). `username` is what a person types and can be renamed.
- `config.applyDefaults` canonicalizes once (the Google-product lesson):
  `Role` lowercased, empty becomes `user`; `Username` trimmed, empty becomes
  `ID`; `Email` through `normalizeEmail`.
- Validation:
  - `Role` is `admin` or `user`; the sysadmin's is `admin` (empty is filled
    in as `admin` for it by `applyDefaults`).
  - Usernames are unique case-insensitively across all accounts, 3–64
    characters of `[a-z0-9._@-]` after lowercasing, and may not equal another
    account's `id` or email (so a login string resolves to exactly one
    account).
  - Emails are unique, `validEmail`, and may not equal another account's
    username.
  - No account other than the sysadmin may use the environment alias as
    username or email.
- `Config.AccountForUsername` resolves, in order: the environment alias (to
  the sysadmin), a username, an email. All three comparisons are
  case-insensitive. The `id` is no longer a login string unless it is also the
  username (which it is by default, so existing logins keep working).

`AccountInput` / `EditAccount` grow the new fields. New mutations in
`internal/config`, each under the one config lock with the same validation:

- `SetAccountRole(path, id, role)` -- refuses the sysadmin.
- `SetAccountProfile(path, id, ProfileInput{Name, Username, Email})` -- the
  self-service write; refuses a username change for the sysadmin.

#### Migration

On load, a document whose accounts carry no `role` at all (every existing
deployment) is treated as pre-roles: `applyDefaults` makes **every existing
account `admin`**, and the next config write persists those roles. Detection
is "no account has a `role` key", so a deployment that has started assigning
roles is never re-promoted. The panel's People card shows a one-time notice
to admins that everyone is currently admin and roles can be lowered there.

The legacy single-owner shape normalizes to one account that is the sysadmin
and therefore admin.

### `ports.Principal`

```go
type Principal struct {
    AccountID string
    Role      Role // RoleUser | RoleAdmin
}
func (p Principal) Admin() bool
```

Every ingress that resolves a principal fills `Role` from the same config
lookup that resolves the account (session guard, Telegram dispatcher, Discord
dispatcher, schedule owner). The zero value is `RoleUser`, so a forgotten
fill-in fails closed. A role change takes effect on the next request: the
session guard re-reads the account on every request already, and the role
comes with it. Role changes also advance the account's auth generation (see
below), so open streams and sessions are re-established under the new role.

### SQLite (additive, `IF NOT EXISTS`, no `MachineStateVersion` bump)

- `account_totp(account_id PK, secret_sealed, enrolled_at, last_step)` --
  secret sealed with the same AEAD and key as `internal/auth/connections`,
  with `account_id` as associated data so a row cannot be moved to another
  account.
- `account_recovery_codes(account_id, code_hash, used_at)` -- 10 codes,
  SHA-256 hashed (they are 80-bit random, so a fast hash is enough).
- `login_attempts(key PK, failures, window_start, locked_until)` -- the
  throttle, persisted.
- `auth_events(id, at, account_id, actor_id, kind, remote_addr, detail)` --
  append-only audit; pruned to 90 days on insert, the way the session and trace stores prune themselves today.
- `account_auth` (existing) gains `reauth_at` on the session row, nullable,
  and nothing else.

A rollback leaves the new tables unread; older code still logs everyone in
(as it ignores roles), which is the documented cost of rolling back a
security feature.

## Enforcement, surface by surface

The rule: **each surface checks the role in one place, by declaration, and a
test fails when something is left undeclared.**

### Web panel (`internal/panel`)

- A second guard, `adminGuard := guard ∘ requireAdmin`, answers 403
  `{"error":"admin only"}` for a non-admin principal. `requireAdmin` reads only
  `ports.Principal` from the context.
- Every route in `web.go` (and the extension `mount*Routes` helpers) is
  mounted through exactly one of `guard`, `adminGuard`, or the existing
  unauthenticated set. Route registration goes through a small table
  `mount(mux, pattern, access, handler)` with `access ∈ {public, personal,
  admin}`; a test walks the table and fails on any pattern registered on the
  mux without an entry. This is the `google.Mutations()` pattern: classify or
  the build is red.
- Per-account paths keep their ownership checks. `/api/accounts/{id}/…`
  (Telegram pairing, Discord link/unlink) accept `id == self` for anyone and
  any `id` for an admin, except the sysadmin's for anyone but the sysadmin.
- `GET /api/session` adds `role`, `admin`, `sysadmin`, `username`, `email`,
  `totp_enrolled`, and `totp_required`. The SPA hides admin-only cards and
  sidebar entries from users; the server's 403 is the boundary, the hidden UI
  is courtesy.
- Marketplace: the install executor checks the plan. A plan containing any
  MCP server entry needs an admin principal at install time (not only at
  review), so a user cannot have an admin approve a card and then install it.

### Chat commands (`internal/commands`)

A command declares `AdminOnly: true` on its definition; the dispatcher
refuses it for a non-admin with "That needs an Eggy admin." before running
it. Admin-only: `/restart`, `/model add` and `/model remove`, `/mcp …`
(except listing), `/code run`, `/google connect|disconnect`. `/plugin install`
and `/plugin approve` stay available, limited to skills as above. `/help`
lists only what the principal can run. A test asserts every command has an
explicit classification.

### Agent tools (`internal/core/services`, `internal/commands/settings_tool.go`)

- The `settings` tool's `add_model` and `set_checkin_schedule` return a
  refusal for a non-admin principal before raising an approval, so a user is
  never shown an approval card they could not legitimately grant.
- The `agent_runner` tool declares `AdminOnly` on its definition, the same way
  `TurnScoped` works today: the catalog a non-admin's turn runs on leaves it
  out, so a user's turn does not pay its schema.
- MCP tools stay available to users. An MCP server is configured by an admin,
  and is trusted wholesale at configuration time as today; `require_approval`
  and `/mode` still govern each call. (If a server should be admin-only, that
  is a future `mcp.<name>.admins_only` key, not part of this change.)

### Restart

`commands.Restart` checks the principal is admin, so `/restart` and
`POST /api/restart` keep sharing one function and one check.

## Profile self-service

Settings → **Account** (the current `PersonalSettingsCard` grows into it):

- display name, username, email -- `PATCH /api/me/profile`
  (`SetAccountProfile` on the caller's own `id`; the path never names an
  account). Username and email changes require a fresh re-auth (below).
- password -- `POST /api/me/password` with `current_password`; same behavior
  as today's self-change (signs out everywhere).
- two-factor -- enroll, disable, regenerate recovery codes (below).
- Telegram / Discord link -- the existing pairing flows, now under
  `/api/me/…`; the `/api/accounts/{id}/…` forms remain for admins.

The sysadmin sees username and password as read-only, with a line saying
they come from the deployment environment.

Settings → **People** (admin only; the current `AccountsCard`): add, remove,
role, reset password (no current password needed; signs them out
everywhere), reset 2FA, revoke sessions, and each person's username, email,
role, 2FA state and last sign-in. Adding an account takes username, display
name, email, role, and an initial password the admin hands over out of band;
the person is required to change it on first sign-in (`must_change_password`
on the credential row).

Admins cannot read, set, or see anyone else's TOTP secret or recovery codes.

## Login hardening

### Passwords

- **Argon2id** for every new hash (`golang.org/x/crypto/argon2`, already a
  dependency): `m=64 MiB, t=3, p=2`, 16-byte salt, PHC-style encoding.
  `VerifyPassword` still accepts PBKDF2; a successful login with a PBKDF2 hash
  rehashes to Argon2id in the same transaction as the session insert. The
  existing `verificationSlots = 2` limiter stays and also bounds memory to
  128 MiB of concurrent hashing.
- The dummy hash used for unknown usernames becomes Argon2id too, so timing
  does not reveal whether a username exists.
- `ValidatePassword`: 12–256 bytes, valid UTF-8, not in a bundled list of the
  100,000 most common passwords (embedded, ~800 KB, checked case-insensitively),
  not equal to the username or email. Applies to new and changed passwords
  only. `EGGY_UI_PASSWORD` is checked at startup with the same rule, but a
  weak one only warns (in `/status` and the Security card) rather than
  refusing to boot, so an upgrade cannot strand an existing deployment.

### Throttle and lockout

- `LoginThrottle` keeps its shape (per address and per account, 5 free
  failures per 15 minutes, then a 2-second delay per attempt) but persists to
  `login_attempts`, so a restart no longer grants a fresh burst. The comment
  justifying in-memory state ("acceptable while only an account holder can
  restart Eggy") stops being true once users exist, which is why this moves.
- After 10 failures against one account in the window, that account is locked
  for 15 minutes for password login. A lockout writes an `auth_events` row and
  is shown on the People card; an admin can clear it. `/web` sign-in links
  minted from the person's own verified Telegram chat still work while
  locked, so a lockout cannot be used to keep someone out of their own
  account.
- A TOTP failure counts toward the same keys.
- The client address is `clientIP` with `server.trusted_proxy_hops`, unchanged:
  the rightmost trusted hop, never an attacker-supplied entry.

### Sessions

- Lifetime is the rolling 30 days of
  `2026-12-08-staying-signed-in-design.md`, which replaced the 12-hour
  absolute lifetime and the 2-hour idle timeout this spec first proposed.
  Friction belongs in re-authentication (below), not in signing people out.
- A new session token is issued at login and at every privilege change of the
  account (role change, password change, 2FA change); old tokens die through
  the existing generation bump.
- The cookie becomes `__Host-eggy_session` (requires `Secure`, `Path=/`, no
  `Domain`), keeps `HttpOnly` and `Secure`, and **stays `SameSite=Lax`**:
  `Strict` would drop the cookie when someone opens the panel from a link in
  Telegram, and the CSRF token on every state-changing request already covers
  what `Strict` would add.

### Re-authentication

Sensitive actions require a password (and TOTP when enrolled) confirmed in the
last 10 minutes on this session (`reauth_at`):

- changing your own username, email, or disabling 2FA;
- every People-card write (role, reset password, reset 2FA, add, remove);
- raw config writes and restart.

The API answers `403 {"error":"reauth_required"}`; the SPA shows one
password/code dialog and retries. `POST /api/reauth` goes through the same
throttle, limiter and audit as login.

### TOTP two-factor

- RFC 6238, SHA-1, 6 digits, 30-second step, ±1 step skew. Implemented on the
  standard library (`crypto/hmac`, `crypto/sha1`, `encoding/base32`), tested
  against the RFC's vectors. No new dependency.
- **Enroll**: `POST /api/me/2fa/begin` returns a fresh secret and an
  `otpauth://` URI (the SPA draws the QR code client-side), held server-side
  pending for 10 minutes; `POST /api/me/2fa/confirm` with a valid code stores
  the sealed secret and returns 10 recovery codes, shown once.
- **Login**: a correct password for an enrolled account returns
  `{"state":"totp_required","challenge":"…"}` instead of a session. The
  challenge is random, single-use, account-bound, held in memory, and valid
  for 5 minutes. `POST /api/login/totp` with the challenge and a code (or a
  recovery code) issues the session. Each accepted code's step is recorded in
  `last_step`, and a code at or before it is refused, so a code cannot be
  replayed within its window.
- **`/web` links** from Telegram: a link mints a session only for an account
  without 2FA; an enrolled account gets the TOTP step after redeeming the link,
  because a phone holding the Telegram session is one factor.
- **Disable / regenerate**: requires re-auth. An admin's "reset 2FA" on another
  account clears its row and advances its generation.
- **`security.require_2fa_for_admins`** (bool, default `false`, admin-only
  settings card): when true, an admin without 2FA can sign in and use personal
  features but every `adminGuard` route answers `403 {"error":"2fa_required"}`
  and the SPA routes them to enrollment. It never applies to `user`s and never
  blocks sign-in itself, so it cannot lock anyone out.
- **Sysadmin recovery**: if the sysadmin loses their authenticator and
  recovery codes, the operator sets `EGGY_RESET_SYSADMIN_2FA=1` and restarts;
  startup clears the sysadmin's TOTP row, writes an audit event, and logs a
  warning while the variable remains set. It touches no other account.

### Audit

`auth_events` records login success and failure (with the reason class, never
the password or code), lockout, logout, password change and reset, 2FA enroll,
disable, reset and recovery-code use, role change, account add and remove,
session revocation, and sysadmin 2FA reset. `actor_id` is the principal who did
it, or empty for a login attempt. The Security card (admin only) lists the last
90 days, filterable by account. Users see their own recent sign-ins on the
Account card.

## AGENTS.md changes

- Replace *Accounts are ownership, not roles* with **Accounts own records;
  roles gate the deployment**: two roles, the sysadmin rule, the principle that
  a role never grants reading another account's private records, and the
  classification tests as the enforcement.
- In *Boundaries*, amend "Every account holds every capability -- config,
  restart, MCP, the shared Google connection" and the `settings` tool
  paragraph to name which actions are admin-only.
- Update the `LoginThrottle` comment's restart rationale.
- `docs/decisions/README.md` gets an entry recording the reversal and why.

## Cost

- Production lines: roughly 1,500–2,000, about 40% of it in the SPA (Account
  card, People card changes, Security card, 2FA enrollment and login step,
  re-auth dialog).
- Config keys: `accounts[].role`, `accounts[].username`, `accounts[].email`,
  `security.require_2fa_for_admins`. Environment: `EGGY_RESET_SYSADMIN_2FA`.
- SQLite: four additive tables or columns as listed; no version bump.
- Background loops: none; audit and attempt rows are pruned on write, as the
  session and trace stores already do.
- Tool schemas: none new. `agent_runner` leaves non-admin catalogs, so users'
  turns get slightly cheaper.
- Dependencies: none new (`x/crypto` is already required). One embedded
  common-password list (~800 KB in the binary).

## Testing

- `internal/config`: canonicalization; uniqueness rules across username,
  email, and id; sysadmin forced to admin; migration (no `role` anywhere →
  everyone admin, persisted on next write; any `role` present → no
  promotion); `AccountForUsername` resolution order.
- `internal/panel`: route-classification test (every mounted pattern is
  public, personal, or admin); a `user` principal gets 403 on every admin
  route (table-driven over the classification); sysadmin untouchable by
  another admin; marketplace MCP install refused for a user at install time;
  `/api/me/*` never accepts an account in the path or body.
- `internal/commands`: every command classified; `/restart`, `/code run`, and
  `/mcp` refused for a user; `settings add_model` refused before any approval
  is raised.
- Bootstrap: a user's turn catalog excludes `agent_runner`; an owner turn for
  an admin includes it.
- `internal/auth/session`: Argon2id round trip; PBKDF2 hash verifies and is
  rehashed on login; password floor; TOTP RFC 6238 vectors, skew, and replay
  refusal; recovery codes are single-use.
- Throttle: failures survive a restart (new throttle over the same database);
  lockout after 10; a `/web` link still works while locked; TOTP failures
  count.
- Sessions: generation bump on role change ends open sessions
  and streams; cookie attributes.
- `make fmt vet race build`, and `make smoke` with Docker.

## Out of scope

- Password reset by email (Eggy has no mail sender; admins reset, the
  environment resets the sysadmin).
- Passkeys / WebAuthn.
- Per-MCP-server or per-skill role restrictions.
- More than two roles or custom permissions.
