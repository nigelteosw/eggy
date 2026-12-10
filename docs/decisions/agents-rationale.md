# Why AGENTS.md says what it says

The reasoning behind the rules in `AGENTS.md`, moved here word for word on
2026-12-10 when AGENTS.md was cut to the rules alone. Read it before relaxing a
rule. Where this file and AGENTS.md disagree, AGENTS.md is current: two facts
below changed in the same commit (approvals are now rows of their own and
resume the turn that asked; `schedule_deliver` is a second turn-scoped tool).

---

## Eggy development guidance (as of 2026-12-10)

Eggy is a Go 1.26 ports-and-adapters modular monolith.

This file holds what outlives any one change: design defaults, boundaries, and
safety invariants. Defaults and invariants are not the same strength. Design
defaults are how
Eggy is usually built, and a change may depart from one by saying why in the
change itself. Safety invariants are not defaults: relaxing one is a decision to
accept a named risk, argued on its own. Past design arguments live in
`docs/decisions/README.md`.
`TODO.md` holds unfinished work only. If something here stops being true, change
it here — do not restate it in `TODO.md`.

## Design defaults

- **A capability that is not configured costs nothing at runtime** — no tool
  schema, no goroutine, no store, no HTTP route, no prompt bytes.
- **One way to do a job.** A second implementation of something that already
  exists is a defect, not a feature.
- **Cheapest place first.** Before a capability becomes a core tool, consider
  extending existing code, a command plus a skill, a tool gated off when
  unconfigured, or an MCP server. A core tool ships its schema on every API call
  for every owner, so a new one says why it earns that.
- **Say what a feature costs.** A proposal notes roughly what it adds —
  production lines, config keys, tools, durable records, background loops — so
  the cost is visible when deciding. It informs the decision; it is not a gate.
- **Durable forms.** By default: YAML for startup config, Markdown for
  owner-facing documents, SQLite for everything machine-managed. Another form is
  fine where it clearly fits better; say why.
- **One runtime administration authority.** Every config write goes through
  `internal/config` under one file lock with the same validation; Telegram and
  the web panel are views onto it, never second implementations of it. A future
  desktop app is a third view, not a third authority.
- Production runs as one `eggyd` server process and one replica today. Clients
  beyond the browser and Telegram — a desktop app is planned — talk to that
  server through the panel's API. A second server process or replica is a design
  change to argue, not a ban.

## Boundaries

- `internal/core/services` is the base core-service package;
  `internal/core/services/repo` holds read-only repository and workspace
  inspection. The dependency is one-way — `repo` may
  import `services`, never the reverse — so anything `repo` needs from the base
  package must be exported there (see `services.DecodeToolInput`). Test fakes
  are duplicated across the two rather than shared through an exported
  package: a fake is not API.
- Keep `internal/core` and `internal/ports` provider-neutral. They must not import Telegram, DeepSeek, Codex, GitHub, YAML, JSON-file persistence, Docker, or Railway packages. `internal/architecture`'s test enforces this and the `config` <- `panel` <- `bootstrap` direction below from the import graph: core and ports may depend only on the standard library, each other and `internal/themes`, so widening that list is a change to argue, not a test to update.
- Provider request/response types and credentials stay inside their adapter packages.
- Register adapters and tools only through `internal/bootstrap`. Bootstrap is the composition root and nothing else: it wires adapters into services and owns the event loop. Config parsing and mutation belong in `internal/config`, the direct Telegram commands in `internal/commands`, and the HTTP surface in `internal/panel`. The dependency direction is one-way — `config` <- `panel` <- `bootstrap` — so neither config nor panel may import `internal/bootstrap`.
- Treat configured repositories as trusted, but keep path, environment, timeout, output, and process-group restrictions intact.
- Never reintroduce repository mutation or shipping through a generic tool or Telegram selection. The agent runner's push and pull request are the one exception, and they run only from a mandate created at a trusted ingress (see the safety invariants). Any other protected mutation must use an independent approval check.
- Any protected mutation keeps one `approvals.Action`, one executor, and one payload-bound approval per operation; consolidating tools is fine, consolidating their approvals is not. `services.ApprovalToolCall` is the mechanism's one registered action: a tool named under an MCP server's `require_approval` is gated by `services.NewApprovalGatedToolIf` at the provider boundary in bootstrap, and `services.ApprovalToolExecutor` authorizes and runs it. A server without `require_approval` is still trusted wholesale at configuration time, which is the default. Every native tool is wrapped by `services.NewApprovalGatedToolIf` at registration in `registerGated`, reads included — the mode is durable runtime state that changes without a restart, so which tools carry a gate cannot depend on what it was at boot. What a wrapped call actually does is decided per call by the mode and by `services.RuleFor`, which reads the tool's own `ports.ToolEffect`. The rule is a filter on one mechanism, never a second one: an ungated call runs inline exactly as it would unwrapped. **A tool declares its own effect**, in the file whoever adds an action is already editing; the zero value means it writes, so forgetting to classify costs a prompt rather than an unguarded mutation. `ports.ReadOnlyTool()` and `ports.InternalTool()` are the only two claims that let a call through in `normal`, and `strict` still gates both. `InternalTool()` exists for three tools, each of whose writes land only in records the calling account owns, can read, and can correct itself, and nowhere else. `memory`: its writes land in USER.md and MEMORY.md, documents the owner already reads in the prompt and can edit directly. `heartbeat_respond`, turn-scoped to the heartbeat: it writes WATCH.md, which the owner also reads and edits directly. `finance`: its entries land in the calling account's own finance records, which no other account can see and which that account reads and edits in its own Finance window. Asking per remembered fact or per logged coffee is the training-to-tap-approve failure the gate exists to avoid, for a write nobody outside Eggy can observe. Nothing that reaches outside Eggy may claim it — "small blast radius" is not the test, "only the owner can observe it" is. `finance` is not turn-scoped, but an unprompted turn still cannot reach it: those turns run on the explicit allowlists in `turns.ReadOnlyTools()` and `turns.ScheduledTools()`, which do not name it, and a bootstrap test pins that. `memory` also rewrites SOUL.md, whole, when the owner asks for a change in how Eggy behaves, and that write is the one recorded exception to the test: SOUL.md is shared, so other accounts observe it. It keeps the claim because every account already holds the capability to edit SOUL.md directly in the panel, the policy has the agent announce the change rather than curate it silently, and no unprompted turn can rewrite it: a scheduled turn is granted memory's `add` alone, and a heartbeat no part of it. Nothing else extends the exception. The `settings` tool is the agent's view of `/model`, `/mode`, `/heartbeat` and the shared check-in schedule, calling the same runtime and `internal/config` helpers, and `settings show` is how a turn answers questions about Eggy itself. Its `select_model`, `set_effort`, `set_thinking` and `set_theme` actions are ungated by the same test: they write only the calling account's own choices, which `/model` or the panel's Appearance card shows and undoes. A look is data, never code: colour tokens the stylesheet already defines and a font from a fixed list, checked once in `services.AgentRuntime.SetLook` for every caller, with no CSS text, selector or URL, so it can recolour the panel and do nothing else. `set_mode` and `set_checkins` ask, because how much a person is asked and whether Eggy may message them unprompted are theirs to decide on a card; `set_mode` refuses `auto` outright, since a tool call is exactly the "on the owner's behalf" the `/mode` rule below forbids. `add_model` and `set_checkin_schedule` write the shared config.yaml and restart Eggy, so they ask. Connectors, channels, providers, people and anything that widens what Eggy can reach stay panel-only. MCP is the deliberate exception and leaves `Effect` alone: a remote catalog cannot be classified from here, so an MCP server stays governed by its own `require_approval` and `normal` does not second-guess it — `strict` still gates it. For Google, `google.Mutations()` sits beside the switch statements with `google.Reads()` as its complement, and `google.Actions()` is derived from the two rather than written a third time: an action left out of both is missing from `Actions()`, so the bootstrap test comparing it against the tool schemas fails and whoever added it must say which kind it is before it can ship. `google.require_approval` narrows or widens that through `google.Reclassified`, never through a second gate.
- A tool that belongs to one kind of turn declares `TurnScoped` on its definition, and the full catalog an owner turn runs on leaves it out; only an allowlist that names it offers it. `heartbeat_respond` is the one user. An owner turn must not pay a schema it can only fail on.
- A feature extension lives in `internal/extensions/<name>/`, which is for nothing else; it is not an adapter. One `<name>.enabled` config key gates all of it: bootstrap constructs it only when enabled and otherwise passes nil, so a disabled extension has no tool schema, no route, no goroutine and no prompt bytes. Its records go through a narrow port in `internal/ports` into SQLite, the table added `IF NOT EXISTS` with the other schemas — additive, so no `MachineStateVersion` bump and a rollback stays possible. The service is the one write path, and the extension's tool and the panel are both thin callers of it. The panel declares its own small interface for that service and never imports the extension; it mounts the routes only when the interface is non-nil, and lists the capability in `/api/session`'s `features`, which is what the SPA reads to draw its sidebar entry. `/api/mode` is unauthenticated and must not carry it. There is no shared extension interface, because a lifecycle interface whose only caller is bootstrap needs the argument asked for below. The first is `finance`; a second extension that needs something the first did not is the moment to argue for shared structure, not before. An extension's files in the shared packages (`ports`, `config`, `storage/sqlite`, `panel`, `bootstrap`, `commands`) are named `ext_<name>.go`, and its web panel code lives under `website/src/extensions/<name>/`, so the core code and the extension code can be told apart by filename and folder.
- Restarting is a request, not an exit. `App.Restart` makes `App.Run` return `bootstrap.ErrRestart`, and `cmd/eggyd`'s supervisor loop — the same one safe mode uses — builds a fresh App from the current `config.yaml`. The port stays open
  throughout: `cmd/eggyd`'s `frontDoor` is the one HTTP server for the life
  of the process, each App, safe mode and setup mode is installed behind it
  in turn, and a request that arrives between two is held for the next rather
  than refused. A mode must never own its own server again: a graceful
  shutdown waits on chat streams that never end, and its timeout ended the
  process. Run must keep draining in-flight turns rather than cancelling them, because the turn that asked for the restart still owes its reply; and `commands.Restart` must keep loading the config before signalling, so a bad file is refused instead of landing the owner in safe mode. `/restart` and `POST /api/restart` both go through that one function; a second restart path that skipped the pre-flight would be a way to break Eggy the other surface refuses.
- `/mode` (`state.ApprovalMode`) is the one setting deciding how much the owner is asked: `strict` gates every tool call, `normal` gates what writes, `auto` gates nothing. `normal` is the default and the rung that has to be right -- gating everything trains the owner to approve without reading, and gating nothing is a bypass. `auto` is a deliberate, durable bypass named by `/status`; it must never become the default, and nothing may select it on the owner's behalf. `approvals.mode` in config decides only where a fresh deployment starts: a stored choice always wins, or `/mode` would be undone by the next restart. The retired `state.ApprovalAutoMode` boolean is read once to carry an existing bypass into `auto` and never written again. The agent runner's coding tools never reach this gate, because they are not in the owner's registry: a coding run is authorized by its mandate, which no `/mode` changes. `/mode` still governs the owner-facing `agent_runner` tool like any other tool.

## Adding a new adapter (open for extension, closed for modification)

Packages are grouped by capability family, after DeepSeek Harness: a provider
lives at `internal/<family>/<provider>/` (`internal/llm/openaicompat`,
`internal/channel/telegram`, `internal/storage/sqlite`), and a capability with
one provider is its own family (`internal/mcp`, `internal/google`). Contracts
stay in `internal/ports`; `internal/core` is the provider-neutral agent, turn,
and service code. There is no `extensions/` directory: the name is reserved for owner-addable
feature extensions, not adapters.

A new provider (model backend, chat channel, repository host, runner, etc.)
should only ever add a new package under
`internal/<family>/<provider>/` plus a wiring change in
`internal/bootstrap`. It should never require changing `internal/core`,
`internal/ports`, or an existing adapter package.

1. Find the port(s) your provider must satisfy in `internal/ports`
   (`Model`, `Channel`, `ContextStore`, `StateStore`, `Scheduler`, `Runner`,
   `RepositoryCheckout`, `RepositoryReader`, `Tool`, ...); `ports.go` lists
   which file holds which contract.
   Do not change the
   interface's method signatures to fit one new provider — every existing
   adapter implements them and would break.
2. If the capability is genuinely new (no existing port fits), add a small,
   narrowly-scoped interface to `ports.go` rather than widening an existing
   one, and keep it provider-neutral (no provider-specific types, no
   credentials in the signature).
3. Implement the interface in the new adapter package. Keep that provider's
   wire types, HTTP/CLI calls, and credentials entirely inside the package —
   `internal/core` and `internal/ports` must never import it.
4. Wire construction only in `internal/bootstrap` (`app.go`'s `NewApp` for
   constructing the adapter and handing it to the relevant core service
   constructor, or `registry.Register` for a new `Tool`). This is the one
   place allowed to know every adapter exists. New config or secret fields go
   in `internal/config` (`config.go`), not in bootstrap.
5. Prefer branching on an existing selector over hardcoding one adapter. Two
   `ProviderConfig.Adapter` (`internal/config/config.go`) is in the config
   for exactly this: it is meant to pick a model adapter per provider instead
   of `app.go` always calling `openaicompat.New`. Route new provider kinds
   through that switch rather than adding another special case.
6. Add adapter-level tests against a fake HTTP server or fake subprocess in
   the new package, plus a `FakeAdapters`-mode path in `app.go` if the
   adapter needs one for `make smoke`/integration tests.

## Workflow

- Add or change behavior test-first and run the focused test before the full suite.
- Prefer the standard library and small interfaces; see *Think twice before introducing*.
- While iterating, run only the packages you touched (`go test ./internal/<pkg>/...`). Run `make fmt vet race build` once before committing a change, not after every step of a plan: `race` runs every test, so `test` adds nothing to it locally (CI still runs both). Run `make smoke` when Docker is available; report an unavailable Docker daemon as an environment blocker, not a passing smoke test.
- Preserve `/data/eggy.db` compatibility or introduce an explicit migration and raise `sqlite.MachineStateVersion`. Machine-managed records -- runtime state, approvals, schedules, sealed OAuth grants -- live only there; a boot import moves a pre-consolidation home and archives its `state.json`, `cron/`, and `auth.json` rather than deleting them.

## Think twice before introducing

Each of these needs a short argument in the change that introduces it: what it
removes or makes possible that the standard library and the current code do not.

- a runtime-loaded plugin system — and any plugin or mod that runs code stays
  out of the owner's session and the approval surface (see the safety
  invariants);
- a DI, agent, web, or ORM framework, or a second database;
- build tags for ordinary feature selection;
- package splits that export internals only to satisfy directory boundaries;
- generic feature/module lifecycle interfaces whose only caller is bootstrap.

## Safety invariants

- Telegram keeps webhook authentication, sender allowlisting (numeric IDs
  mapped to accounts, private chats only), and update deduplication.
- Discord is private DMs only: one bot, linked users mapped to accounts through
  single-use tokens, one-to-one DMs verified against the recipient. Guild
  channels, threads, group DMs, bots, and webhooks never enter the harness,
  and a Discord destination is delivered to Discord or not at all -- never
  redirected to Telegram. The SDK is confined to
  `internal/channel/discord/client.go` behind a fakeable transport.
- Any protected mutation retains an independent payload-bound approval, with one
  `approvals.Action` and one executor per operation. Consolidating tools never
  consolidates their approvals. A marketplace install is the one owner
  exception: its payload-bound approval is the digest review described under
  *Security decisions*, not an `approvals.Action`, because no model tool call
  is involved.
- Generic Telegram selections can never satisfy an approval, authorize a
  mutation, or be read as approve/reject. Discord has no decision surface at
  all: an approval raised there is a notice pointing at the web panel.
- Chat-connection credentials an owner sets from the panel (a Discord bot
  token today) live sealed in `internal/auth/connections`, keyed by
  connection, never in `config.yaml`. The environment variable is an
  operator override, not a boot requirement.
- Eggy has no merge, approval, tag, ref-deletion or force-push capability, and no
  repository write outside the agent runner. The agent runner may push one
  branch, `eggy/<run-id>`, and open one pull request per run, and only under a
  mandate that a verified web session or a verified private Telegram `/code run`
  created: a 24-hour, account-bound, generation-bound authority that no model
  output, repository text, schedule or heartbeat can create or widen. Pushes
  and pull requests are re-checked against that mandate immediately before
  each call. Protected and default branches, `.github/**`, and anything
  outside the run's own repository are refused, and protection the publisher
  cannot confirm fails closed.
- Unprompted turns cannot use MCP or mutate anything, with one argued
  exception: a scheduled turn may append an entry (`memory:add`, nothing
  else) to the account's own USER.md, MEMORY.md or WATCH.md. A recurring
  schedule that cannot note what it covered repeats itself, and those
  documents only the account reads and can correct. It cannot replace,
  remove, or touch SOUL.md, and a heartbeat cannot do even that. A scheduled
  turn's delivered reply is recorded in the conversation, as a reminder's is.
- Heartbeats are per account and off until the account switches its own on (`/heartbeat on`, or the panel's personal settings). `heartbeat.interval` sets the deployment's cadence and nothing more; nothing may switch a person's heartbeat on for them.
- Unprompted output -- heartbeat check-ins, scheduled turns, reminders -- goes
  only to the deployment's `config.ProactiveChannel` (Telegram today), and per
  account only through bootstrap's `proactiveDestination`, which the handler
  decides itself and never takes from the event. An account with no channel
  is skipped and logged, never redirected to another surface. A new
  proactive channel is a case in those two functions.
- Durable context retains active-secret filtering.
- Config and owner-facing files retain locking and atomic writes.
- Configured repositories and stdio MCP servers are trusted code running as
  Eggy's user; timeouts and environment allowlists are not a sandbox.
  `internal/sandbox` is the one place a sandbox is claimed: the agent runner's
  commands and the terminal extension's herdr-core both run in it as the
  owning account's own uid, in that account's workspace
  (`/data/workspace/<account>/`), under Landlock (`coder` remains only for
  runs from before the workspace and for the probe), and bash and terminals are offered only after a startup
  probe proves the confinement (terminals have their own probe, run only when
  enabled). Without a passing probe, neither is offered.
  Terminal mode adds pty and randomness devices and nothing else, and the
  probe checks it denies exactly what command mode does. A terminal has no
  model tool, no git credential and no push: shipping stays with the mandate.

### Invariants that cost a defect to learn

- The agent runner's sandbox probe decides whether `bash` exists. A probe that
  treats a missing file or the entry point's own failure as "denied" passes a
  broken sandbox, so the denial checks must fail with an ordinary exit, and the
  exec check must succeed first. The data directory is locked before the probe,
  and a failed lock refuses every command.
- `os.Environ()` is never passed to a sandboxed command or to a git process.
  The agent runner builds both environments from nothing, because the parent
  process holds every secret Eggy has.
- The publisher never runs git inside the agent's workspace. The agent controls
  `ws/.git/config`, and git would run it as root. The change set is computed
  from files alone.
- A sandboxed command writes into a pipe `sandbox.Run` owns, never an
  `io.Writer` exec copies into. With a writer, `Wait` also waits for every
  holder of the pipe, so a backgrounded child ran to completion before the
  group kill, free to write into the workspace while the publisher read it.
- Each account's terminals run as that account's own uid (from 200000, read
  back from its `home/`'s owner), never `coder`. Landlock grants all of
  `/dev/pts` and cannot tell one pty from another, so with one shared uid any
  account could read another's keystrokes; ownership is what stops it, and
  it makes the per-uid process limit per account. The hashed directory name
  is defence in depth, not the boundary.
- A run in an account's workspace shares the account's `home/` and `tmp/`
  (so it can use the logins the owner made in a terminal) and its own run
  directory, and nothing else: Landlock keeps it out of the account's `ws/`
  working copies and other runs. The probe proves both.
- Nothing walks a terminal subtree as root once it exists: its programs
  outlive restarts, and a chown walk over a tree a running program controls
  can be raced through a symlink. `LockDataDir` skips them and
  `PrepareTerminalDir` chowns only the three directories it creates.
- The terminal's `PATH` puts `~/.local/bin` last, and the launcher runs
  `/usr/bin/hc` by path: an install must never replace bash or herdr-core.
  Debian's `/etc/profile` resets `PATH` in every login shell, so
  `/etc/profile.d/eggy.sh` (`deploy/eggy-profile.sh`, also sourced by zsh's
  zprofile) puts the image's tools back and `~/.local/bin` last, and reads
  `~/.bashrc` when the account has no profile of its own. Without it, what
  an account installs in its home is there after a redeploy but not found.

- Owner-facing documents load their built-in default when missing, blank, or
  unreadable, and the default is never written into the owner's file. Writing
  `initialSoul` on first read meant an improved soul never reached an existing
  deployment, an emptied SOUL.md left Eggy with no identity, and an unreadable
  one failed every turn. Reads are lenient; writes stay strict and refuse to
  overwrite a file they cannot read.

- Google product names are canonicalized once, in `config.applyDefaults`.
  Validation accepts any casing, so when scope selection matched exactly and the
  adapter matched case-insensitively, `products: ["Gmail"]` registered the tool
  and requested no scope — every call 403'd, reading as a broken API.
- `Secrets.Values()` is the only list of live credentials. Bootstrap built a
  second one for the durable-context secret guard and it drifted: the Google
  client secret and the MCP OAuth client secrets were absent, so those two alone
  could reach `MEMORY.md` and recall unmasked. A reflection test now fails when a
  field is added to `Secrets` but not to `Values`.
- Either OAuth flow must keep: forced consent so a refresh token is really
  issued, granted-scope recording, the pending window, the redirect matching
  byte for byte between authorization and exchange, a callback route that
  refuses a request without state (only a paste may omit it), and per-record
  associated data binding a grant to the server it was issued for. Google's
  redirect is the loopback constant for a Desktop client and
  `/auth/google/callback` under `server.public_base_url` for a Web client;
  `google.client_type` picks one, and both end in the same exchange and
  identity check.
  MCP OAuth also keeps the RFC 9207 issuer check (a present `iss` must equal
  the recorded issuer, and one the server advertises must be present) and
  re-registers its client when discovery finds a different issuer; the
  2026-07-28 MCP spec makes both mandatory for clients.

## Security decisions

Argued once and kept for the same reason as the safety invariants: each closes a
way for a credential, an identity or an install to go somewhere it should not.

**Google's authorization and token endpoints stay unexported in
`internal/google`.** They are `var` rather than `const` only so tests can
point the exchange at an `httptest` server, and the question of promoting them
to `Config` or an exported `Endpoints` type is settled: no. An operator-settable
token host is a credential exfiltration primitive — it redirects the client
secret and every authorization code to whatever address the config names, and it
would look like an ordinary configurability improvement in review. Keeping them
unexported and package-scoped makes that the compiler's job rather than a review
convention: nothing in `internal/config` or `internal/bootstrap` can reach them.
Google's endpoints are fixed for every owner, so there is no legitimate caller to
serve. This is the counterpart to MCP, where endpoints *are* discovered per
server because they genuinely vary.

**Accounts are ownership, not roles.** A deployment names its people in
`accounts:`; each signs in with a private username and password (hashes,
sessions, and single-use `/web` links in `eggy.db` through `internal/auth/session`
and the SQLite store; the environment-bound account signs in with
`EGGY_UI_USER_EMAIL`/`EGGY_UI_PASSWORD`) and owns private conversations,
memory, watch list, schedules, traces, approvals, and `/mode` and `/model`
choices. Every account holds every capability — config, restart, MCP, the
shared Google connection — and the only authorization question anywhere is
"does this account own this record". A role field, a member tier, or an RBAC
layer was considered and deliberately not added: it would be a second
authorization mechanism protecting nothing the ownership check does not. The
principal is `ports.Principal`, resolved once at a trusted ingress (a verified
session, a verified Telegram sender, a schedule's stored owner) and put on the
context by the dispatcher or the session guard; every private store fails closed
without one, and nothing downstream — JSON body, URL, tool argument, message
text — may choose the acting account. `/mode` is account-scoped for the same
reason: one person's `auto` must not switch off the gate for another. `memory`
keeps `InternalTool()` under accounts because its writes still land only in the
calling account's own USER.md and MEMORY.md, which nobody else reads.

**Eggy's Google identity is its own.** The one shared grant belongs to a
Workspace user provisioned for Eggy, named by `google.expected_email`; the
outbound adapter verifies whose account a new token is through Google's
identity endpoint before storing it and refuses any other address, leaving the
existing grant untouched. Eggy never holds a grant on a person's own Google
account, there is no domain-wide delegation, and no service account. What Eggy
can see through that grant — its inbox, what is shared with it — is visible to
every Eggy user, and the panel says so beside the connection. The grant carries
a generation that advances on every reconnect or disconnect, and approvals bind
to it, so a reconnect cannot execute what was approved against the old identity.

**Owner authentication stays separate from outbound authorization.**
`internal/auth/session` answers "who may talk to Eggy"; the OAuth grants held by
`internal/google` and `internal/mcp` answer "what may Eggy do on the owner's behalf". They point in
opposite directions of trust, and one "auth" package owning both is a security
god-object. Telegram's webhook-secret and owner-allowlist checks are the only
things that may later join `session`.

**Marketplaces are read, reviewed, and never automatic.** Eggy installs skills and
remote MCP servers from Claude Code marketplaces and SKILL.md repositories on
GitHub through one path: the owner reads a plan at one commit SHA, and the
install writes exactly that plan, refused if the digest no longer matches. Nothing
installs or updates on a schedule; the model cannot install; a stdio MCP server,
which runs a downloaded program, is listed and skipped; no credential is sent on
catalog traffic. Eggy publishes no catalog of its own. Source:
`docs/superpowers/specs/2026-10-16-marketplace-design.md`.
The owner's review is the approval for a marketplace install. It is a payload-bound
review of the digest, not an `approvals.Action`: it is an owner action at a verified
ingress, not a model tool call. It happens either in the web panel or in chat:
`/plugin install` in a private Telegram chat or web chat shows a review card for
one plan at one commit, and `/plugin approve <code>`, typed by the same account
within 30 minutes, installs exactly that digest. The code is random, single-use,
account-bound and held in memory only; it is typed, never a button, so the
generic-selection rule still holds, and Discord can read a card but not approve
one. The accepted risk is that a phone-sized card invites approving without
reading a skill in full, which `/plugin show` mitigates rather than removes. A
plan with conflicts needs renames, and those happen only in the panel's review. For an update, the choice to
replace an owner-edited skill is made in the same review but is not part of the
digest; it can only overwrite a skill the owner already edited, and what is written
is still the reviewed content. Enabling a catalog MCP server pins its
`tool_filter.include` to the tools the owner reviewed, so a tool the server adds
later stays off until it is reviewed: `require_approval` alone names only the tools
it protects, and would let a new one run unasked. Such a server carries
`review_required` until that review, and every other enable path refuses it.

## Previously declined — open to revisiting

Comparable projects (OpenClaw, Hermes Agent, Herdr) have each of these, and Eggy
declined them while it was one server for a few people. They are open again.
Whatever lands keeps the safety invariants; for each, the line below is what a
design must answer. The original reasoning is in `docs/decisions/README.md`.

- **A desktop app** (planned), or a TUI or companion nodes. A client of the one
  `eggyd`: it signs in like the web panel with a verified session, never holds
  provider, Google or GitHub credentials, and raises approvals into the same
  payload-bound flow.
- **Subagent delegation and multi-agent routing.** A child turn inherits the
  parent's principal and `/mode`, can never create or widen a mandate, approval
  or account, and a child of an unprompted turn stays read-only.
- **Runtime plugins and mods.** Code a plugin runs never holds the owner's
  session or reaches the approval surface;
  `docs/superpowers/specs/2026-11-13-themes-and-mods-design.md` is one design.
- **More channels.** Each keeps sender verification mapped to an account,
  private conversations only, update deduplication, and no way for a generic
  selection to satisfy an approval.
- **Pluggable memory providers, profiles, multi-instance isolation.** Open; the
  durable-forms default applies.
