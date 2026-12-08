# People, Profiles and Roles Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Two roles (admin, user), a full profile per person (name, username, email, password, Telegram), a My account section for everyone, and a rebuilt admin-only People page.

**Architecture:** Role, username and email are config fields canonicalised in `internal/config`. `ports.Principal` gains `Admin`, filled at the two ingresses that run owner actions (the panel session guard and the event dispatcher); every other principal stays non-admin and fails closed. Panel routes, chat commands and tools each declare admin-only in one place, and a test fails on anything undeclared.

**Tech Stack:** Go 1.26 (standard library), React/TypeScript SPA under `website/` (bun, tsc).

**Spec:** `docs/superpowers/specs/2026-12-08-people-and-profiles-design.md`

## Global Constraints

- Roles are exactly `admin` and `user`. The owner (`web.password_account_id`) is always `admin`.
- Migration: when **no** account has a `role`, every account is `admin`; once any has one, nobody is promoted.
- Username: 3–64 characters of `a-z 0-9 . _ - @`, after trimming and lowercasing; empty means the id.
- Usernames, emails and ids are distinct across accounts; only the owner may use `EGGY_UI_USER_EMAIL`.
- A role never grants reading another account's private records.
- No database change and no `MachineStateVersion` bump.
- Refusal copy: `That needs an Eggy admin: <names>.` with display names joined by ", " and " or " before the last.
- A user's username/email clash says "That username is taken" / "That email is taken"; an admin's names the person: "That username is taken by Paul".
- Commits go straight to main; run `make fmt vet race build` before the last commit; every commit message ends `Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>`.

## Review Focus

1. A user who types their **old** username after an admin renamed them: login fails with the ordinary wrong-credentials message, not a 500. (Task 3 test.)
2. A role demotion while the person has the panel open: their next request is 401 and their chat stream closes, not a half-working admin UI. (Task 4 test.)
3. Two admins editing the same person at once: the second write validates against the first's result under the config lock, so a username clash cannot slip in. (Task 1 test: sequential `EditAccount` calls that would collide.)
4. A scheduled or heartbeat turn owned by an admin: it runs non-admin, so `agent_runner` is absent; nothing previously working breaks because those turns already run on allowlists without it. (Task 5 bootstrap test.)
5. A legacy config with mixed-case usernames or a blank email: it loads, and saving an unrelated setting writes back canonical values without failing validation. (Task 1 test.)

---

### Task 1: Config fields, validation, migration and lookups

**Files:**
- Modify: `internal/config/accounts.go`, `internal/config/config.go` (`applyDefaults`, validation)
- Test: `internal/config/accounts_roles_test.go` (new)

**Interfaces:**
- Produces:
  - `AccountConfig.Role, Username, Email string` (yaml `role`, `username`, `email`, omitempty)
  - `const RoleAdmin = "admin"; RoleUser = "user"`
  - `func (c Config) AccountForLogin(name string) (AccountConfig, bool)` — environment alias → owner, then username, then email; case-insensitive.
  - `func (c Config) IsAdmin(id string) bool`
  - `func (c Config) AdminNames() []string` — display names (name, else username) of admins, config order.
  - `func (a AccountConfig) DisplayName() string`
  - `AccountInput{ID, Name, Username, Email string; TelegramUserID int64; Role string}`
  - `func SetOwnProfile(path, id string, p ProfileInput) error` with `ProfileInput{Name, Username, Email string}`
  - `var ErrUsernameTaken, ErrEmailTaken` carrying the holder: `type TakenError struct{ Field, HolderID, HolderName string }` with `errors.Is` matching `ErrUsernameTaken`/`ErrEmailTaken`.
  - `var ErrOwnerProtected = errors.New("the owner's sign-in is set in the deployment environment")`

- [ ] **Step 1: Write failing tests**

```go
func TestRolesMigrateEveryoneToAdminOnlyWhenNoneAreSet(t *testing.T)   // no roles → both admin; save → file has role: admin twice
func TestAnyRolePresentPromotesNobody(t *testing.T)                    // partner: user stays user; unset third → user
func TestOwnerIsAlwaysAdmin(t *testing.T)                              // role: user on owner → load error mentioning "owner"
func TestUsernamesAreCanonicalAndDefaultToTheID(t *testing.T)          // " Lauren.T " → "lauren.t"; empty → id
func TestUsernameFormat(t *testing.T)                                  // "ab", 65 chars, "a b", "Ünï" refused
func TestLoginNamesAreUniqueAcrossAccounts(t *testing.T)               // a.username == b.email refused; a.username == b.id refused
func TestOnlyTheOwnerMayUseTheEnvironmentEmail(t *testing.T)
func TestOwnerEmailDefaultsToTheEnvironmentEmail(t *testing.T)
func TestAccountForLogin(t *testing.T)                                 // by alias, username, email, any case; an id that isn't a username → false
func TestSetOwnProfileCannotTouchRoleOrTelegram(t *testing.T)
func TestEditAccountRefusesTheOwnersRoleAndAClashNamesTheHolder(t *testing.T) // errors.As TakenError{HolderName:"Paul"}
func TestLegacyMixedCaseConfigSavesCanonically(t *testing.T)           // Review Focus 5
func TestSequentialEditsCannotCreateAClash(t *testing.T)               // Review Focus 3
```

- [ ] **Step 2:** `go test ./internal/config/ -run 'Role|Username|Login|Owner|Profile|Legacy|Sequential'` — expect FAIL (undefined fields).
- [ ] **Step 3:** Implement. Canonicalise in `applyDefaults`; the migration test ("no account has a role") runs there, before validation. `EGGY_UI_USER_EMAIL` reaches config through the existing getenv used for the environment alias. `AddAccount` sets `ID` to the canonical username.
- [ ] **Step 4:** Re-run; expect PASS. Then `go test ./internal/config/...`.
- [ ] **Step 5:** Commit `config: roles, usernames and emails on accounts`.

### Task 2: The principal's role, at the two owner ingresses

**Files:**
- Modify: `internal/ports/account.go`, `internal/core/services/dispatcher.go`, `internal/panel/session.go`, `internal/bootstrap` (dispatcher construction)
- Test: `internal/core/services/dispatcher_test.go`, `internal/panel/session_test.go`

**Interfaces:**
- Consumes: `Config.IsAdmin` (Task 1)
- Produces:
  - `ports.Principal{AccountID string; Admin bool}`
  - `var ports.ErrAdminOnly = errors.New("admin only")`
  - `services.AccountResolver func(accountID string) (known, admin bool)`
  - `accountSession.admin bool` in panel

- [ ] **Step 1: Failing tests:** `TestDispatcherPutsTheOwnersRoleOnThePrincipal` (resolver returns admin=true → handler sees `Admin`); `TestSessionGuardMarksAdmins` (nigel admin, partner user; a handler reads `PrincipalFromContext`).
- [ ] **Step 2:** Run; FAIL.
- [ ] **Step 3:** Implement. Bootstrap passes `func(id) (bool,bool){ a,ok := cfg.Account(id); return ok, ok && cfg.IsAdmin(id) }`. Every other `WithPrincipal` site is unchanged (non-admin).
- [ ] **Step 4:** `go test ./internal/core/services/ ./internal/panel/ ./internal/bootstrap/`; PASS.
- [ ] **Step 5:** Commit `ports: a principal knows whether it is an admin`.

### Task 3: Panel routes declare access; sign-in by username or email

**Files:**
- Modify: `internal/panel/web.go`, `internal/panel/ext_*.go` mount helpers, `internal/panel/account_auth.go` (`resolveUsername` → `Config.AccountForLogin`), session JSON in `internal/panel/` (`/api/session`)
- Create: `internal/panel/access.go`
- Test: `internal/panel/access_test.go`

**Interfaces:**
- Produces:
  - `type access int; const (public access = iota; personal; admin)`
  - `func (r webRoutes) mount(pattern string, level access, h http.HandlerFunc)` recording `r.levels[pattern] = level`
  - `func (r webRoutes) adminGuard(next http.HandlerFunc) http.Handler` → 403 `{"error":"That needs an Eggy admin: …"}`
  - `/api/session` adds `admin`, `owner`, `username`, `email`.

Admin level: every `/api/config/*` route, `POST /api/restart`, MCP/Google/Discord/Telegram channel config, marketplace MCP enable, agent runner and terminal routes. Personal: everything else behind a session, skills included. Per-person `/api/accounts/{id}/…`: personal, handler allows `id == self` or (admin and id is not the owner's, unless self).

- [ ] **Step 1: Failing tests:**
  - `TestEveryRouteDeclaresAnAccessLevel` — collect patterns registered on the mux (wrap with a recording mux) and require each in `levels`.
  - `TestAUserIsRefusedEveryAdminRoute` — table over `levels` where level==admin; partner set to `role: user`; expect 403 and body naming the admins.
  - `TestSignInByUsernameEmailOrAlias` — case-insensitive; old username after rename → 401 "invalid" (Review Focus 1).
  - `TestSessionReportsRoleAndProfile`.
- [ ] **Step 2:** Run; FAIL.
- [ ] **Step 3:** Implement; convert every `r.mux.Handle(..., r.guard(...))` to `r.mount`.
- [ ] **Step 4:** `go test ./internal/panel/`; PASS.
- [ ] **Step 5:** Commit `panel: every route declares who may use it`.

### Task 4: People and My account API

**Files:**
- Modify: `internal/panel/accounts.go`, `internal/storage/sqlite/account_auth.go` (generation bump reused), `internal/panel/my_sessions.go` (unchanged routes, re-mounted personal)
- Create: `internal/panel/me.go`
- Test: `internal/panel/accounts_test.go`, `internal/panel/me_test.go`

**Interfaces:**
- Consumes: Task 1 config mutations and `TakenError`; Task 3 `mount`.
- Produces routes:
  - `GET /api/config/accounts` rows add `username, email, role, owner, active_sessions int` (drop `signed_in`).
  - `POST /api/config/accounts` requires `name, username, email, role, password`.
  - `PATCH /api/config/accounts/{id}` takes `name, username, email, telegram_user_id, role`; a role change calls the existing revoke-all path (generation bump + `closeAccountStreams`).
  - `POST /api/config/accounts/{id}/password`: admin only, refuses own id (400 "Change your own password in My account").
  - `GET`/`PATCH /api/me/profile`, `POST /api/me/password`, `POST /api/me/telegram/pairing`, `DELETE /api/me/telegram`, `POST /api/me/discord/link`, `DELETE /api/me/discord` — personal, account from the session only.
  - 400 body `{"error": "...", "field": "username"|"email"}`.

- [ ] **Step 1: Failing tests:**
  - `TestAddRequiresProfileAndSavesTheName` (the bug)
  - `TestRoleChangeSignsThePersonOut` — partner demoted → old cookie 401, stream closed (Review Focus 2)
  - `TestOwnerCannotBeEditedByAnotherAdmin` — PATCH/password/revoke on nigel by an admin partner → 403
  - `TestClashMessages` — admin sees "taken by Paul", user via `/api/me/profile` sees "That username is taken"
  - `TestMeRoutesActOnlyOnTheSession` — a body `id` field is ignored
  - `TestOwnPasswordMovedToMe` — `/api/me/password` keeps this device, ends others (reuse `SetOwnPassword`)
  - `TestActiveSessionsCount`
- [ ] **Step 2:** Run; FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** `go test ./internal/panel/ ./internal/storage/...`; PASS.
- [ ] **Step 5:** Commit `panel: people API with roles, and My account`.

### Task 4b: An admin can pin a person's model

**Files:**
- Modify: `internal/config/accounts.go` (`AccountConfig.Model string \`yaml:"model,omitempty"\``, `AccountInput.Model`, validation: alias must exist in `models:`, refused on admins and the owner; model removal refuses an alias someone is pinned to, naming them), `internal/core/services/agent_runtime.go`, `internal/panel/accounts.go` (PATCH/POST accept `model`; rows report `model`), `/api/agent` response gains `model_pinned bool`
- Test: `internal/config/accounts_model_test.go`, `internal/core/services/agent_runtime_test.go`, `internal/panel/accounts_test.go`

**Interfaces:**
- Produces: a narrow port read by `AgentRuntime`: `type ModelPins func(accountID string) (alias string, pinned bool)` passed at construction from bootstrap's live account directory; `AgentRuntime.SelectedModel` returns the pin when set; `SelectModel` returns `ErrModelPinned` (message "Your model is set by an admin: <names>.") when set. Effort/thinking unaffected.

- [ ] **Step 1: Failing tests:** `TestPinnedModelWinsOverTheStoredChoice`; `TestSelectModelRefusedWhilePinned`; `TestUnpinRestoresTheLastChoice`; `TestPinMustNameAConfiguredAliasAndNotAnAdmin`; `TestRemovingAPinnedAliasIsRefusedWithTheirName`; panel `TestAdminPinsAModel` (PATCH model, `/api/agent` for that user shows `model_pinned: true`).
- [ ] **Step 2:** Run; FAIL.
- [ ] **Step 3:** Implement. `/model` and the settings tool already go through `SelectModel`, so they inherit the refusal.
- [ ] **Step 4:** `go test ./internal/config/... ./internal/core/... ./internal/panel/... ./internal/commands/...`; PASS.
- [ ] **Step 5:** Commit `people: an admin can pin someone's model`.

### Task 5: Commands, tools, restart and marketplace

**Files:**
- Modify: `internal/commands/help.go` (table gains `AdminOnly bool`), `internal/commands/commands.go` (`Execute` refuses before the switch; `Restart` gains a `ports.Principal` check via ctx), `internal/commands/settings_tool.go`, `internal/ports/tools.go`, `internal/core/agent/loop.go`, agent runner tool definition, `internal/extensions/marketplace` install executor
- Test: `internal/commands/roles_test.go`, `internal/core/agent/loop_test.go`, `internal/bootstrap/` catalog test

**Interfaces:**
- Consumes: `ports.Principal.Admin`, `ports.ErrAdminOnly`, `Config.AdminNames`.
- Produces:
  - `ToolDefinition.AdminOnly bool \`json:"admin_only,omitempty"\``
  - `filteredTools(ctx, options)`: drops `AdminOnly` defs (and their executables) when the principal is not admin, in addition to the existing `TurnScoped` rule.
  - `commands.Options.AdminNames func() []string` for the refusal copy.

Admin-only commands: `restart`, `code`, `mcp` (all but list/show), `google` (connect/disconnect), `model add`/`model remove`. Subcommand cases are checked inside their handlers with one helper `requireAdmin(ctx) (string, bool)`.

- [ ] **Step 1: Failing tests:**
  - `TestEveryCommandDeclaresAdminOnly` — each `telegramCommands` entry plus `code`, `restart` present with an explicit value (table entries without the field fail to compile once it's required in a keyed literal check).
  - `TestUserRefusedAdminCommands` — `/restart`, `/code run x`, `/mcp add`, `/model add` → reply `That needs an Eggy admin: Nigel.`
  - `TestSettingsToolRefusesUserBeforeApproval` — `add_model`, `set_checkin_schedule`: no approval raised.
  - `TestAdminOnlyToolsLeaveAUsersCatalog` (loop).
  - `TestUserCannotInstallAPlanWithAnMCPServer`.
  - Bootstrap: `TestAdminTurnCatalogKeepsAgentRunner`; `TestScheduledAndHeartbeatAllowlistsHoldNoAdminOnlyTool` (Review Focus 4; scheduled events carry the owner's real role, so the allowlist is the guarantee). Also correct the `ports.Principal` doc comment, which claims schedules are never admin.
- [ ] **Step 2:** Run; FAIL.
- [ ] **Step 3:** Implement; `/help` lists only commands the principal may run.
- [ ] **Step 4:** `go test ./internal/commands/ ./internal/core/... ./internal/bootstrap/ ./internal/extensions/...`; PASS.
- [ ] **Step 5:** Commit `commands, tools: admin-only actions refuse users`.

### Task 6: SPA — session, hidden admin surfaces, My account

**Files:**
- Modify: `website/src/settings/PersonalSettingsCard.tsx` (model read-only with "Set by an admin." when `model_pinned`), `website/src/lib/api.ts`, `website/src/settings/ConfigPage.tsx`, `website/src/customize/CustomizePage.tsx`, sidebar entries in `website/src/app/`
- Create: `website/src/settings/MyAccountCard.tsx`
- Remove: `website/src/settings/DevicesCard.tsx` content moves into My account (keep the component, render it inside)
- Test: `website/tests/roles.test.ts`, update `navigation.test.ts`, `personal-settings.test.ts`

**Interfaces:**
- Consumes: Task 3 `/api/session` fields, Task 4 `/api/me/*`.
- Produces: `SectionId` replaces `"devices"` with `"account"` (label "My account"); `visibleSections(admin: boolean)`; `visibleTabs(features, admin)`.

- [ ] **Step 1: Failing tests:** `visibleSections(false)` ids equal `["personal","automation","permissions","account"]`; `visibleTabs(..., false)` equals `["skills"]`; My account renders Profile, Password (owner variant shows `EGGY_UI_PASSWORD` copy), Telegram/Discord, Where you're signed in.
- [ ] **Step 2:** `cd website && bun test`; FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** `bunx tsc --noEmit -p . && bun test`; PASS.
- [ ] **Step 5:** Commit `web: My account, and users see only what they can use`.

### Task 7: SPA — People page rebuilt, Google setting moved

**Files:**
- Modify: `website/src/settings/AccountsCard.tsx` (rewrite as list + detail), `website/src/customize/GoogleCard.tsx` (gains Expected Google account form, same API call)
- Create: `website/src/lib/people.ts` (pure helpers)
- Test: `website/tests/people.test.ts`, update `website/tests/accounts.test.ts`

**Interfaces:**
- Produces in `lib/people.ts`:
  - `rowStatus(row): string` — priority "Password not set" > "Hasn't signed in yet" > "Signed in on N device(s)" ("1 device", "2 devices").
  - `suggestUsername(name: string): string` — first word, lowercased, stripped to the allowed set ("Lauren Tan" → "lauren").
  - `generatePassword(): string` — 20 characters from `crypto.getRandomValues`.

Copy fixed by the spec: header line "Everyone who can use this Eggy. Admins can change Eggy's setup and manage people; users can't."; migration banner "Everyone here is an admin, because Eggy didn't have roles before. Make people users if they shouldn't change Eggy's setup." (shown when every row is admin and not dismissed — dismissal in `localStorage`); remove confirmation "<Name> can no longer sign in. Their conversations and memory are kept but nobody can see them, and their username can't be given to anyone else."; role-change note "They'll be signed out and sign in again with the new role."

- [ ] **Step 1: Failing tests:** a user's opened detail offers Model with "Their choice" first and the configured aliases, and an admin's does not; `rowStatus` priority and plurals; `suggestUsername`; `generatePassword().length === 20` and ≥12; own row's click target is My account; owner row has no Remove/Set password; add form defaults role to User; after add the Invite section renders first; Expected Google account appears in GoogleCard markup and not AccountsCard.
- [ ] **Step 2:** `bun test`; FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** `bunx tsc --noEmit -p . && bun test && bun run audit:mobile`; PASS.
- [ ] **Step 5:** Commit `web: People as a list of people, with an add flow that gets them in`.

### Task 8: AGENTS.md, decisions, docs, full verification

**Files:**
- Modify: `AGENTS.md` (replace *Accounts are ownership, not roles* with *Accounts own records; roles gate the deployment*; amend "Every account holds every capability" and the `settings` tool paragraph), `docs/decisions/README.md` (entry recording the reversal), `docs/src/content/docs/configure/accounts.md`, `config.example.yaml` (`role`, `username`, `email` on the sample accounts), spec status line.

- [ ] **Step 1:** Write the doc changes.
- [ ] **Step 2:** `make fmt vet race build` — no FAIL; `cd website && bun test`; `make smoke` if Docker is up, else report it as an environment blocker.
- [ ] **Step 3:** Commit `docs: roles gate the deployment`.
