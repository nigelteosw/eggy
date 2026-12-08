# People and profiles

Status: design, awaiting review. Date: 2026-12-08.

## Why

Every person on an Eggy should have a name, a username, a password, an email,
and (if they use it) Telegram. Today a person is an immutable `id` that doubles
as the username, an optional name, a password, and a Telegram ID. There is no
email, and a username can never change. The People card that manages all this
grew one action at a time, and now reads like an admin console:

- A row is a wall of five text buttons (Getting started, Edit, Reset password,
  Revoke sessions, Remove), all the same weight, Remove included.
- The status line is jargon: "Password set · Not signed in · Telegram
  1907657231 · /web available".
- The add form is always open at the bottom, warns that a username is
  "Immutable", and **drops the name you type** (the add route never passes it
  on).
- The page says "People" three times: the title, a second heading, and a long
  paragraph.
- "Expected Google account" sits at the bottom of People, though it is about
  Eggy's Google connection, not about people.

This spec gives every person a full profile, and rebuilds the People card
around what someone actually does there.

## Who uses this, and for what

The person on this page runs an Eggy for a household or a small team, and
trusts everyone on it (there are no roles: anyone signed in can manage anyone,
see *Out of scope*). What they come here to do, most frequent first:

1. **See who's here and whether they're set up.** "Has Lauren actually
   signed in yet? Is Paul's Telegram linked?"
2. **Add someone, and get them in.** Choose their details, hand over a
   password and a link, and be done.
3. **Fix someone's access.** A forgotten password, a lost phone, a new
   Telegram account.
4. **Change their own details.** A new email, a nicer username, a new
   password.
5. **Remove someone.** Rare, and should feel deliberate.

Each design choice below is in service of one of these.

## The profile

Every account has:

| Field | Required | Notes |
|---|---|---|
| Name | yes, for new people | What Eggy and the panel call them. |
| Username | yes | What they type to sign in. Can be changed. |
| Email | yes, for new people | Can also be typed to sign in. Eggy sends no mail. |
| Password | yes | Hashed in the database, never in YAML. |
| Telegram ID | no | Not everyone uses Telegram; they can link it themselves. |

Existing accounts load as they are: a missing name shows the username, and a
missing email shows "No email" on their row until someone adds one.

### Data (`internal/config`)

`AccountConfig` gains two fields; `id` stays, hidden from people, as the
permanent key everything is stored under (conversations, memory, workspaces,
SQLite ownership):

```go
Username string `yaml:"username,omitempty"` // empty means the id
Email    string `yaml:"email,omitempty"`
```

- A new person's `id` is their username at the moment they were added. After
  that the username can change and the `id` never does, so renaming someone
  moves nothing on disk.
- `config.applyDefaults` canonicalises once, the way Google product names are:
  `Username` trimmed and lowercased, empty becoming `ID`; `Email` trimmed and
  lowercased; `Name` trimmed.
- Validation:
  - a username is 3–64 characters of `a-z 0-9 . _ - @`;
  - an email passes the existing `validEmail` check;
  - usernames, emails and ids are distinct **across** accounts: one account's
    username may not be another's email or id, so whatever someone types at
    sign-in matches exactly one person. (An account's own username equalling
    its own id is the default and fine.)
  - nobody but the environment-bound account may use `EGGY_UI_USER_EMAIL` as a
    username or email.
- The environment-bound account's email defaults to `EGGY_UI_USER_EMAIL` when
  it has none, so the owner has an email without anyone typing it.
- `AccountInput` carries `Name`, `Username`, `Email`, `TelegramUserID`.
  `AddAccount` and `EditAccount` take it whole; both run under the one config
  lock with the same validation, as every config write does.

No database change, no `MachineStateVersion` bump.

### Signing in

The login form's field becomes **Username or email**. `resolveUsername` looks
up, case-insensitively and in this order: the environment alias (the
environment-bound account), a username, an email. The `id` stops being a
sign-in name unless it is also the username, which it is for everyone today,
so nobody's sign-in changes. The dummy-hash timing for an unknown name is
unchanged.

Renaming someone does not sign them out: sessions are keyed by `id`.

## The People page

### Header

One title, one line: **People** — "Everyone who can use this Eggy. Anyone here
can manage anyone, including passwords." An **Add person** button sits on the
title's line, the one primary action on the page.

### The list (jobs 1 and 3)

One row per person, in a grouped list like the other settings pages:

- an avatar with the initial of their name;
- **their name** (and "you" on your own row), and under it
  `@username · email`;
- on the right, **one** plain-language status, the most useful thing to know,
  in this order of priority:
  - "Password not set" (setup failed partway; needs attention);
  - "Hasn't signed in yet";
  - "Signed in on 2 devices";
- a small Telegram mark when Telegram is linked, and a chevron.

The row is the button: clicking anywhere opens that person's detail in place,
under the row. There are no actions on the row itself.

### A person's detail (jobs 3, 4 and 5)

Opening a row shows, in this order:

**Profile.** Name, Username, Email and Telegram ID as one form with one
**Save**. Editing your own row is the same form. Changing a username says,
under the field, "They'll sign in with the new username. They stay signed in
where they are." Errors are said where they happen: "That username is taken
by Paul", "That email is already Lauren's".

**Telegram and Discord.** If Telegram is on for this Eggy: "Linked" with
**Unlink**, or, on your own row, **Link Telegram** (the existing pairing
flow); on someone else's row, "Not linked. They can link it from their own
Settings, or you can type their Telegram ID above." Discord the same, when it
is on.

**Signing in.**
- Password: on your own row, **Change password** (asks for the current one;
  your other devices are signed out and this one stays, as shipped in
  2026-12-08-staying-signed-in). On someone else's, **Set a new password** for
  "they forgot it" (signs them out everywhere).
- **Sign out everywhere** (today's "Revoke sessions"), with what it means
  under it: "Use this if they lost a device." On your own row, a link to
  **Settings → Signed in** to pick devices one at a time instead.
- The environment-bound account shows instead: "Signs in with the password in
  the deployment environment (`EGGY_UI_PASSWORD`). Change it there and restart
  Eggy." Its username and email are still editable.

**Invite.** The getting-started message (sign-in address, username, and the
Telegram steps if Telegram is on), with **Copy invite**. Never the password.

**Remove from Eggy**, last and set apart, in the destructive colour, with a
confirmation that names the person and says what happens: "Lauren can no
longer sign in. Her conversations and memory are kept but no one can see
them, and her username can't be given to anyone else." Not offered on your
own row or the environment-bound account's, as today.

### Adding a person (job 2)

**Add person** opens the form at the top of the list, not as a permanent
fixture at the bottom:

- **Name**, then **Username**, suggested from the name as you type ("Lauren
  Tan" suggests `lauren`), editable, then **Email**.
- **Temporary password**, with a **Generate** button that fills in a strong
  random one (generated in the browser) and a **Copy** beside it, because the
  usual next step is pasting it into a message. The hint says "They can change
  it after signing in."
- **Telegram ID (optional)**, with "Or they can link Telegram themselves after
  signing in."
- **Add person** / **Cancel**.

After adding, the new person's detail opens with the **Invite** section
first, so handing over access is one copy away: the invite text, plus a
reminder to send the password separately.

The word "Immutable" goes. A removed person's username still cannot be
reissued (their old records stay keyed to it), and the form says so only if
someone tries: "That username belonged to someone who was removed, so it
can't be reused."

### What moves out

**Expected Google account** moves to **Customize → Google**, beside the
Google connection it constrains. It is the same setting, through the same
config write; only where it lives changes.

The legacy single-owner conversion form is unchanged, and only shown when the
deployment has not converted to accounts.

## API

- `GET /api/config/accounts` rows gain `username`, `email`, and
  `active_sessions` (a count, replacing the `signed_in` boolean);
  `web_link_available` stays.
- `POST /api/config/accounts` takes `name`, `username`, `email`,
  `telegram_user_id`, `password`; the new `id` is the canonical username.
  Name, username and email are required here.
- `PATCH /api/config/accounts/{id}` takes `name`, `username`, `email`,
  `telegram_user_id`. `{id}` is the permanent id, so a rename does not change
  the route.
- Validation failures come back as 400s whose title names the field and the
  person it collides with, so the form can show them in place.

## Cost

- Production lines: about 450 -- roughly 150 Go (two fields, canonicalisation,
  validation, sign-in lookup, routes) and 300 SPA (the People card rebuilt as
  list plus detail, the add flow, the moved Google setting).
- Config keys: `accounts[].username`, `accounts[].email`.
- Database: none. Tool schemas, background loops: none.

## Testing

- `internal/config`: canonicalisation; username format; uniqueness across
  username, email and id (including one account's username against another's
  email); the environment alias reserved; the environment-bound account's
  email defaulting; an existing config with no usernames or emails loading
  and saving unchanged apart from nothing.
- `internal/panel`: sign-in by username, by email, by the environment alias,
  all case-insensitive; an id that is no longer anyone's username does not
  sign in; a rename keeps the person's sessions; add requires name, username
  and email and saves the name (the bug); add and edit report a collision with
  the colliding person named.
- SPA: row status priority; username suggestion from a name; generated
  passwords meet the 12-character floor; the add flow lands on the invite;
  Remove absent on your own row and the environment-bound row; Expected
  Google account renders under Google and not under People.
- `make fmt vet race build`; `bun run audit:mobile` for the new layout.

## Relation to the roles and login hardening spec

That spec designs `username`, `email` and `AccountForUsername` as part of
roles. This spec ships that profile part on its own, as designed there,
without roles; that spec is amended to say so. Roles, the separate
self-service `/api/me/profile` route, and its re-authentication before
username and email changes stay there.

## Out of scope

- Roles and admin-only actions (roles spec).
- Email delivery of any kind: invites, password resets, notifications. Eggy
  has no mail sender.
- Profile photos.
- Requiring a password change on first sign-in (roles spec,
  `must_change_password`).
