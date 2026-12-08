# People, profiles and roles

Status: design, awaiting review. Date: 2026-12-08.

## Why

Two things are wrong with how Eggy handles people today.

**Everyone can do everything.** Any signed-in person can edit `config.yaml`,
restart Eggy, add connectors, reset someone else's password, or remove them.
That was deliberate while Eggy was a few people who all ran it (AGENTS.md,
*Accounts are ownership, not roles*). It no longer holds: the deployment now
has people who should use Eggy but not reconfigure it or lock others out.
This change reverses that recorded decision on purpose.

**A person is barely described, and the page that manages them is hard to
use.** A person is an immutable `id` that doubles as the username, an
optional name, a password and a Telegram ID. There is no email, and a
username can never change. The People card grew one action at a time:

- a row is a wall of five equal text buttons (Getting started, Edit, Reset
  password, Revoke sessions, Remove), Remove included;
- the status line is jargon: "Password set · Not signed in · Telegram
  1907657231 · /web available";
- the add form is always open at the bottom, warns that a username is
  "Immutable", and **drops the name you type** (the add route never passes
  it on);
- "People" appears three times at the top, with a paragraph explaining that
  there are no roles;
- "Expected Google account" sits under People although it is about Eggy's
  Google connection.

This spec adds two roles, gives every person a full profile they can manage
themselves, and rebuilds the People page around what an admin does there.
It takes the roles and profile parts of
`2026-12-06-roles-and-login-hardening-design.md`; that spec keeps login
hardening (Argon2id, persistent lockout, re-authentication, TOTP, audit log).

## Who uses this

**An admin** runs the Eggy for a household or small team. Most often they
come to People to:

1. see who's here and whether they're set up ("has Lauren signed in yet?");
2. add someone and get them in;
3. fix someone's access (a forgotten password, a lost phone);
4. decide who else may run Eggy;
5. remove someone (rare, and should feel deliberate).

**A user** uses Eggy. They want to chat, keep their own settings, and look
after their own account: their name, email, password, Telegram, and where
they're signed in. They should not need to know Eggy has a configuration,
and when they reach for something they can't do, they should learn who can.

Each choice below serves one of these.

## Roles

Two roles, `admin` and `user`.

| | user | admin |
|---|---|---|
| Chat, own conversations, memory, watch list, schedules, finance, traces, approvals | yes | yes |
| My settings: preferences, appearance, check-ins, `/mode` and `/model` among configured models | yes | yes |
| My account: name, username, email, password, Telegram and Discord link, signed-in devices | yes | yes |
| Skills: create, edit, delete; install skills from a marketplace | yes | yes |
| Shared deployment: models, providers, tools, soul, tracing, raw config, check-in schedule | no | yes |
| Customize: channels, connectors (MCP, Google), extensions, enabling a marketplace MCP server | no | yes |
| Restart (`/restart`, `POST /api/restart`) | no | yes |
| Agent runner (panel, `/code run`, the `agent_runner` tool) and terminals | no | yes |
| People: add, remove, edit, set role, set password, sign out everywhere | no | yes |

**A role never reaches another person's private records.** An admin manages
people and the deployment, not anyone's conversations, memory, schedules,
finance or traces. Ownership stays the first authorization question; the
role is a second, coarser filter on what a person may reach at all, and never
a second approval mechanism. `/mode` and the approval gate are unchanged, and
`auto` stays each person's own choice: it cannot reach anything the role
filter removed.

Schedules stay each person's own, as today: a schedule belongs to the
account that made it, runs as that account, and nobody else, admins
included, can see, change or delete it. A scheduled turn runs on the short
scheduled-turn tool list, which holds no admin-only tool, whatever the
owner's role.

### An admin can set a person's model

An admin can pin which model someone uses. In People, a person's Profile has
**Model**: "Their choice" (the default, and today's behaviour) or one of the
configured model aliases. When pinned:

- every turn of theirs runs on that model, whatever they last picked;
- their Preferences show the model read-only: "Set by an admin." Reasoning
  effort and Show thinking stay theirs, among what the pinned model supports;
- `/model` and the `settings` tool's `select_model` refuse with "Your model
  is set by an admin: <names>.";
- choosing "Their choice" again restores whatever they last picked.

An admin's own model is never pinned by another admin, and the owner's never
is. The pin is shared configuration, so it lives in YAML as
`accounts[].model` (an alias that must exist in `models:`), written only
through `EditAccount`; removing a model alias that someone is pinned to is
refused with their name, the way other dangling references are.

MCP tools stay usable by users: an admin chose to configure the server, and
its `require_approval` and `/mode` still govern each call.

### The owner

The account named by `web.password_account_id` (the one that signs in with
`EGGY_UI_USER_EMAIL` / `EGGY_UI_PASSWORD`) is the **owner**:

- always an admin; validation refuses any other role for it, so the file
  cannot say otherwise;
- cannot be removed, demoted, or have its password changed from the panel,
  since those are operator configuration;
- edits its own name, username and email like anyone;
- no other admin may edit it or sign it out everywhere.

Because the owner always exists and is always an admin, there is no
"last admin" problem: any other admin may demote themselves.

### Turning roles on for an existing Eggy

Every existing deployment has no roles in its config. On load, a config in
which **no** account has a `role` is pre-roles, and every account becomes an
admin; the next config write saves those roles. Nobody loses access on
upgrade. Once any account has a role, nobody is promoted again.

Admins then see a one-time banner on People: "Everyone here is an admin,
because Eggy didn't have roles before. Make people users if they shouldn't
change Eggy's setup." with each non-owner row's role one click away. It
disappears once any role is changed, or when dismissed.

## The profile

| Field | Required | Who can change it |
|---|---|---|
| Name | yes, for new people | the person; an admin |
| Username | yes | the person; an admin |
| Email | yes, for new people | the person; an admin |
| Password | yes | the person (with their current one); an admin (except the owner's) |
| Telegram ID | no | linked by the person from Telegram; typed by an admin |
| Role | yes | an admin (not the owner's) |

A user links Telegram only through the pairing flow, never by typing an ID:
a typed ID would let someone map another person's Telegram to their own
account and read what that person sends Eggy. Typing an ID stays an admin
action, as it is today.

Existing accounts load as they are: a missing name shows the username, and a
missing email shows "No email" until someone adds one.

## Data

### Config (`internal/config`)

`AccountConfig` gains three fields; `id` stays, hidden from people, as the
permanent key everything is stored under (conversations, memory, workspaces,
SQLite ownership):

```go
Role     string `yaml:"role,omitempty"`     // "admin" | "user"
Username string `yaml:"username,omitempty"` // empty means the id
Email    string `yaml:"email,omitempty"`
```

- A new person's `id` is their username when they were added. After that the
  username can change and the `id` never does, so renaming moves nothing on
  disk.
- `config.applyDefaults` canonicalises once: `Role` lowercased, empty filled
  per the migration above (and always `admin` for the owner); `Username`
  trimmed and lowercased, empty becoming `ID`; `Email` trimmed and
  lowercased; `Name` trimmed.
- Validation:
  - a role is `admin` or `user`, and the owner's is `admin`;
  - a username is 3–64 characters of `a-z 0-9 . _ - @`;
  - an email passes the existing `validEmail`;
  - usernames, emails and ids are distinct **across** accounts (one account's
    username may not be another's email or id), so whatever someone types at
    sign-in matches exactly one person;
  - nobody but the owner may use `EGGY_UI_USER_EMAIL` as a username or email.
- The owner's email defaults to `EGGY_UI_USER_EMAIL` when it has none.
- Mutations, each under the one config lock with the same validation:
  `AddAccount` and `EditAccount` take `Name, Username, Email,
  TelegramUserID, Role`; `SetOwnProfile(path, id, Name, Username, Email)` is
  the self-service write and cannot touch role or Telegram ID. `EditAccount`
  and role changes refuse the owner where the rules above say so.
- `Config.AccountForLogin(name)` resolves, case-insensitively: the
  environment alias (the owner), a username, an email.

No database change and no `MachineStateVersion` bump. A role change advances
the person's credential generation, so their sessions and open chat streams
end and they sign in again under the new role, as a password reset does
today.

### The principal (`internal/ports`)

```go
type Principal struct {
    AccountID string
    Admin     bool
}
```

Every ingress that resolves a principal (session guard, Telegram and Discord
dispatchers, a schedule's owner) fills `Admin` from the same config lookup
that resolves the account. The zero value is not admin, so an ingress that
forgets fails closed.

## Enforcement

Each surface checks the role in **one place, by declaration**, and a test
fails when something is left undeclared, the way `google.Mutations()` makes
every Google action declare its kind.

- **Panel routes.** Routes are mounted through
  `mount(mux, pattern, access, handler)` with `access` one of `public`,
  `personal` or `admin`; `admin` answers 403 "That needs an Eggy admin." for
  anyone else. A test walks every pattern on the mux and fails on one without
  an access level, and a table-driven test sends a user to every `admin`
  route and expects 403. Per-person routes (`/api/accounts/{id}/…`) accept
  your own id from anyone and any id from an admin, except the owner's.
- **Chat commands.** A command definition declares `AdminOnly`; the
  dispatcher refuses it for a user before running it. Admin-only:
  `/restart`, `/model add` and `/model remove`, `/mcp` beyond listing,
  `/code run`, `/google connect` and `/google disconnect`. `/help` lists only
  what the person can run. A test requires every command to declare.
- **Agent tools.** The `settings` tool's `add_model` and
  `set_checkin_schedule` refuse a user **before** raising an approval, so
  nobody is shown a card they could not grant. `agent_runner` declares
  `AdminOnly` on its definition, like `TurnScoped`: a user's turn catalog
  leaves it out and does not pay its schema. A bootstrap test pins both
  catalogs.
- **Restart.** `commands.Restart` checks the principal, so `/restart` and
  `POST /api/restart` still share one function and one check.
- **Marketplace.** The install executor refuses a plan containing an MCP
  server for a user at install time, not only at review.
- **`GET /api/session`** adds `admin`, `owner`, `username`, `email`. The SPA
  hides what a user can't use; the server's 403 is the boundary and the
  hidden UI is courtesy.

When a user reaches something admin-only (a command, a tool, a stale link),
the refusal names who can help: "That needs an Eggy admin: Nigel or Lauren."
The names are display names, already visible to anyone on the deployment.

## What each person sees

### A user

- **Settings** shows only *My settings*: Preferences, Check-ins, Pending
  approvals, and a new **My account** section (below). The *People* and
  *Shared deployment* groups are not drawn.
- **Customize** shows only **Skills**.
- The sidebar has no agent runner or terminal entries.
- Nothing says "admin only" in the places they never go; the only time a
  user meets a role is the refusal above.

### My account (everyone)

One section for everything about you, replacing the self-service bits that
are scattered today (your own row on People, and Settings → Signed in):

- **Profile**: Name, Username, Email; one form, one **Save**. Changing your
  username says, under the field, "You'll sign in with the new username. You
  stay signed in here." A clash says "That username is taken" (a user is not
  told whose it is).
- **Password**: **Change password**, asking for the current one; your other
  devices are signed out and this one stays. The owner sees instead: "You
  sign in with the password in the deployment environment
  (`EGGY_UI_PASSWORD`). Change it there and restart Eggy."
- **Telegram and Discord**: linked or not, with **Link** (the existing
  pairing flow) or **Unlink**.
- **Where you're signed in**: the device list shipped in
  `2026-12-08-staying-signed-in`, moved here.

### An admin: the People page

**Header.** One title and one line: **People** — "Everyone who can use this
Eggy. Admins can change Eggy's setup and manage people; users can't." with
**Add person** on the title's line, the page's one primary action.

**The list.** One row per person in a grouped list:

- an avatar with their initial;
- **their name** ("you" on your own row), under it `@username · email`;
- a role tag, **Admin** or **User** (the owner's reads **Owner**);
- one plain status, the most useful thing to know, by priority: "Password
  not set" (setup failed partway), "Hasn't signed in yet", "Signed in on 2
  devices";
- a Telegram mark when linked, and a chevron.

The row is the button: clicking it opens that person under the row. Your own
row opens **My account** instead, so there is one way to edit yourself.

**A person, opened**, in order:

- **Profile**: Name, Username, Email, Telegram ID, **Role**
  (Admin / User, each with one line saying what it means), and **Model**
  ("Their choice" or a pinned alias; not offered for admins). One **Save**.
  A clash names who has it: "That email is already Paul's". Changing a role
  says: "They'll be signed out and sign in again with the new role."
- **Signing in**: **Set a new password** for when they forgot it (signs them
  out everywhere), and **Sign out everywhere**, "for a lost or shared
  device".
- **Invite**: the getting-started message (sign-in address, their username,
  and the Telegram steps when Telegram is on) with **Copy invite**. Never the
  password.
- **Remove from Eggy**, last, set apart, in the destructive colour, with a
  confirmation that says what happens: "Lauren can no longer sign in. Her
  conversations and memory are kept but nobody can see them, and her
  username can't be given to anyone else."

The owner's row offers none of the writes to another admin; it reads "The
owner's sign-in is set in the deployment environment."

**Adding a person.** **Add person** opens the form at the top of the list:

- **Name**, then **Username** suggested from the name as you type ("Lauren
  Tan" suggests `lauren`), then **Email**;
- **Role**, defaulting to **User**;
- **Temporary password** with **Generate** (a strong random one, made in the
  browser) and **Copy**, hinting "They can change it in My account after
  signing in";
- **Telegram ID (optional)**: "Or they can link Telegram themselves after
  signing in."

After adding, the person opens with **Invite** first, and a reminder to send
the password separately. "Immutable" goes; if someone tries a removed
person's username, the form says "That username belonged to someone who was
removed, so it can't be reused."

### What moves

- **Expected Google account** moves to **Customize → Connectors → Google**,
  beside the connection it constrains: same setting, same config write.
- **Settings → Signed in** becomes part of **My account**.
- The legacy single-owner conversion form is unchanged and shown only before
  conversion.

## API

- `GET /api/config/accounts` (admin) rows gain `username`, `email`, `role`,
  `owner`, and `active_sessions` (a count replacing `signed_in`).
- `POST /api/config/accounts` (admin) requires `name`, `username`, `email`,
  `role`, `password`; `telegram_user_id` optional. The new `id` is the
  canonical username.
- `PATCH /api/config/accounts/{id}` (admin) takes `name`, `username`,
  `email`, `telegram_user_id`, `role`, `model` (empty = their choice). `{id}` is the permanent id, so a
  rename does not change the route.
- `GET`/`PATCH /api/me/profile` (personal): `name`, `username`, `email`.
  The account is the session's; nothing in the path or body names one.
- `POST /api/me/password` (personal) replaces the self branch of
  `/api/config/accounts/{id}/password`, which becomes admin-only and refuses
  your own id.
- Telegram and Discord link and unlink move under `/api/me/…` for yourself;
  the `/api/accounts/{id}/…` forms stay for admins.
- Validation failures are 400s naming the field, and (for admins) who it
  collides with, so the form can say it in place.

## Risks accepted

- **No re-authentication yet.** An admin's session on a borrowed laptop can
  manage people for as long as it lives (up to 30 days unused). Mitigation:
  My account → Where you're signed in, and an admin's **Sign out
  everywhere**. Re-authentication before sensitive actions is in the login
  hardening spec.
- **Usernames and emails are visible to admins** on People. They are not
  shown to users, who see only display names in refusals.

## AGENTS.md

- Replace *Accounts are ownership, not roles* with **Accounts own records;
  roles gate the deployment**: the two roles, the owner rule, that a role
  never reaches another account's private records, and the declaration tests
  as the enforcement.
- Amend "Every account holds every capability" in *Boundaries* and the
  `settings` tool paragraph to say which actions are admin-only.
- Record the reversal in `docs/decisions/README.md`.

## Cost

- Production lines: about 1,200 — roughly 600 Go (fields, canonicalisation,
  validation, migration, login lookup, the principal's role at four
  ingresses, route/command/tool declarations, `/api/me/*`) and 600 SPA
  (People rebuilt as list plus detail, the add flow, My account, hiding
  admin surfaces, moving the Google setting).
- Config keys: `accounts[].role`, `accounts[].username`, `accounts[].email`,
  `accounts[].model`.
- Database: none. Background loops: none. Tool schemas: none new;
  `agent_runner` leaves users' catalogs, so their turns get slightly cheaper.

## Testing

- `internal/config`: canonicalisation; username format; uniqueness across
  username, email and id; the environment alias reserved; the owner forced
  admin and its email defaulted; migration (no roles anywhere: all admin,
  saved on next write; any role present: no promotion); `SetOwnProfile`
  cannot change role or Telegram ID.
- `internal/panel`: every mounted pattern declares an access level; a user
  gets 403 on every admin route; the owner is untouchable by another admin;
  sign-in by username, email and environment alias, case-insensitive; an id
  that is no longer a username does not sign in; a rename keeps sessions; a
  role change ends them; add saves the name (the bug); `/api/me/*` acts only
  on the session's account; a user's clash message names nobody.
- `internal/commands`: every command declares; `/restart`, `/code run`,
  `/mcp add` refused for a user with the admins named; `settings add_model`
  refused before any approval is raised.
- Bootstrap: a user's turn catalog leaves out `agent_runner`; an admin's
  keeps it. Each ingress fills `Admin`.
- SPA: a user's Settings shows only My settings and My account, and Customize
  only Skills; row status priority; username suggested from a name;
  generated passwords meet the 12-character floor; adding lands on Invite;
  your own row opens My account; Expected Google account renders under
  Google.
- `make fmt vet race build`, `make smoke` with Docker, and
  `bun run audit:mobile` for the new layouts.

## Out of scope

- Login hardening: Argon2id, persistent lockout, re-authentication, TOTP,
  the audit log (`2026-12-06-roles-and-login-hardening-design.md`).
- Requiring a new person to change their temporary password on first
  sign-in (also there, as `must_change_password`).
- More than two roles, custom permissions, or per-connector restrictions.
- Email delivery of any kind. Eggy has no mail sender.
- Profile photos.
