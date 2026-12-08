# Staying signed in, and seeing where you are

Status: design, awaiting review. Date: 2026-12-08.

## Why

Every web session ends 12 hours after sign-in, whatever happens in between.
Nothing extends it, so a person using the panel all day is signed out in the
middle of it, and a phone that opens Eggy once a day signs in every time. The
complaint is "I sign in too often", and it is the whole reason for this change.

Longer sessions raise the cost of a lost or borrowed device, and today nobody
can see where they are signed in or end one device's session: the only control
is the People card's "revoke sessions", which ends every session of an account,
the one in use included. So this change pairs longer sessions with a list of
your own sessions and a way to end them one at a time.

### Account security review (2026-12-08)

What holds, and stays unchanged: session tokens are 32 random bytes, stored only
as a SHA-256 hash and compared in constant time; passwords are PBKDF2-SHA256 at
600,000 iterations with a 12-byte floor, and a wrong guess against the
environment account costs the same as against a local one; a password change or
reset advances the credential generation and deletes every session and `/web`
link in the same transaction; a removed account's sessions are revoked on its
next request; every write needs the per-session CSRF header and passes the
Origin check; the cookie is `HttpOnly`, `Secure`, `SameSite=Lax`; a Telegram
`/web` link is single-use, lives 5 minutes, is bound to the sender and the
generation, and is redeemed by a POST rather than by opening the URL.

Gaps, and where each is handled:

| Gap | Where |
|---|---|
| No way to see or end one device's session | this spec |
| Changing your own password signs this device out too | this spec |
| The login throttle is in memory, so a restart grants a fresh burst | roles and login hardening spec |
| No two-factor; cookie not `__Host-` prefixed | roles and login hardening spec |

The cookie rename stays with the hardening spec: renaming it signs everyone out
once, which this change exists to avoid.

## Rolling sessions

- Every way in -- password, environment credentials, a Telegram `/web` link --
  issues a session that expires **30 days after it was last used**
  (`webSessionIdle`), replacing the fixed 12 hours (`webSessionTTL`).
- `requireAccountSession` renews a session whose expiry is more than a day
  behind a full 30 days (`sessionRenewAfter = 24h`): it moves `expires_at` to
  now + 30 days and re-sends the cookie with the new `Expires`, from the token
  the browser just presented. At most one write per session per day.
- Renewal is conditional on the row still being unexpired, so a revoked or
  expired session is never brought back. A failed renewal is logged and the
  request continues: the session is still valid for up to 29 more days.
- The stream keepalive (`sessionRevalidator`) stays read-only. A tab that only
  streams is renewed by the requests it also makes; a chat that streams for a
  month without one request is not a case to serve.
- There is no absolute cap. Sign-out, a password change or reset, "revoke
  sessions", account removal, and the new per-device sign-out all end a
  session at once.
- Sessions that exist at upgrade are 12-hour sessions; their first request
  after it renews them, so nobody is signed out by the release.

### Interaction with the roles and login hardening spec

That spec keeps the 12-hour absolute lifetime and adds a 2-hour idle timeout.
Both are replaced by this rule, and that spec is amended to say so. Its
re-authentication for sensitive actions (a password confirmed in the last 10
minutes for restart, raw config, People writes, username and email changes)
is where friction belongs: a long session for reading and chatting, a fresh
password for what can lock others out.

## Your signed-in devices

Settings → the personal card gains **Signed in on**: one row per session of
the signed-in account, newest use first.

- Each row shows the device and browser, read from the `User-Agent` recorded
  at sign-in and summarised in the panel ("Safari on iPhone"), how it signed
  in (password, deployment credentials, Telegram link), when it signed in, and
  when it was last used. The current session is marked "This device".
- **Sign out** on any other row ends that session. **Sign out other devices**
  ends every session but this one. Ending this device is the existing sign-out.
- "Last used" is derived, not stored: `expires_at - 30 days` is the last
  renewal, accurate to a day, which is what renewal costs.

### Data

Additive, so no `MachineStateVersion` bump and a rollback stays possible:

- `sessions` gains `user_agent TEXT NOT NULL DEFAULT ''` (truncated to 512
  bytes) and `method TEXT NOT NULL DEFAULT ''` (`password`, `environment`,
  `telegram_link`), added with the existing add-column-if-missing helper in
  `accounts_migration.go`. Pre-existing rows show "Unknown device".
- A session is named in the API by a derived ID, `sha256("device:" + hash)`
  truncated to 16 bytes of hex, the way the CSRF token is derived. The hash is
  the store key and never leaves the server; the derived ID is meaningless
  without the account's own session list and cannot be presented as a cookie.

### Routes

All three take the account from the session alone, never from the path or
body, matching the hardening spec's `/api/me/…` shape:

- `GET /api/me/sessions` -- the list above.
- `POST /api/me/sessions/{id}/revoke` -- ends one of the caller's own sessions;
  an ID that is not one of them is 404. Revoking the current session is
  refused (use sign-out).
- `POST /api/me/sessions/revoke-others` -- ends every session of the caller's
  but the presenting one.

Both writes close the account's open streams afterwards, as logout does today;
the surviving sessions' tabs reconnect on their own.

### Store

- `CreateAuthenticatedSession` and `RedeemWebLoginLink` take the user agent and
  method and write them with the row.
- `SessionAccount` also returns `expires_at`; `RenewSession(hash, expiresAt,
  now)` updates only an unexpired row.
- `AccountSessions(accountID, now)` lists unexpired sessions;
  `RevokeOtherSessions(accountID, keepHash)` deletes all but one.

## Staying signed in after a password change

Changing your **own** password (the self path of
`POST /api/config/accounts/{id}/password`, which already requires the current
password) advances the generation and ends every session, as now, and in the
same transaction issues a fresh session for the presenting device at the new
generation, carrying its user agent and method. The response sets the new
cookie and returns the new CSRF token; the panel re-reads `/api/session`
instead of returning to sign-in.

A reset of someone else's password, and "revoke sessions", still end every
session of that account. The environment-bound account's password is changed
in the environment, as now, so this does not apply to it.

## Cost

- Production lines: about 250, roughly 120 Go (renewal, store methods, three
  routes, the password transaction) and 130 SPA (the device list and its
  user-agent summary).
- Config keys: none. Tool schemas: none. Background loops: none.
- SQLite: two additive columns on `sessions`.

## Testing

- Store: renewal updates an unexpired row and refuses an expired or deleted one;
  the session list returns only the account's unexpired rows with their user
  agent and method; revoke-others keeps exactly the named session; the password
  transaction leaves exactly one session, at the new generation.
- Panel: a fresh session is not renewed and sends no cookie; a day-old session
  is renewed and its cookie's `Expires` moves; a session idle 30 days is
  refused; a failed renewal does not fail the request; every sign-in path starts
  at 30 days and records its method; `/api/me/sessions/{id}/revoke` refuses
  another account's session and the current one; a self password change keeps
  the presenting device signed in with a new CSRF token and signs out the rest;
  an admin reset still signs the target out everywhere.
- SPA: the user-agent summary for the common browsers; the device list marks
  this device and hides its Sign out button.
- `make fmt vet race build`.

## Out of scope

- "Keep me signed in" as a choice at sign-in, and an absolute session cap.
- Naming devices, or notifying a person of a new sign-in.
- Everything the roles and login hardening spec covers: roles, two-factor,
  re-authentication, the persistent throttle, the `__Host-` cookie.
