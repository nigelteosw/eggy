# Eggy development guidance

Eggy is a Go 1.26 ports-and-adapters modular monolith: one `eggyd` process,
one replica, SQLite. This file is the rules. The reasoning behind each one is
in `docs/decisions/agents-rationale.md` (read it before relaxing a rule) and
`docs/decisions/README.md`. `TODO.md` holds unfinished work only.

Design defaults can be departed from by saying why in the change. Safety
invariants cannot: relaxing one is a decision to accept a named risk, argued
on its own.

## Design defaults

- An unconfigured capability costs nothing: no tool schema, goroutine, store,
  route or prompt bytes.
- One way to do a job. A second implementation of an existing thing is a defect.
- Cheapest place first: extend code, then a command plus skill, then a tool
  gated off when unconfigured, then MCP. A new core tool says why it earns its
  schema on every call.
- A proposal says what it costs: production lines, config keys, tools,
  durable records, background loops.
- Durable forms: YAML for startup config, Markdown for owner-facing documents,
  SQLite for everything machine-managed.
- `internal/config` is the one config authority (one file lock, one
  validation). Telegram, the panel and any future client are views onto it.
- Clients beyond the browser and Telegram talk to `eggyd` through the panel API.

## Boundaries

- `internal/core` and `internal/ports` stay provider-neutral: standard
  library, each other and `internal/themes` only. `internal/architecture`'s
  test enforces this and `config` <- `panel` <- `bootstrap`.
- `internal/core/services/repo` may import `services`, never the reverse. Test
  fakes are duplicated, not shared.
- Provider wire types and credentials stay in their adapter package.
- `internal/bootstrap` is the composition root and nothing else. Config
  parsing lives in `internal/config`, Telegram commands in
  `internal/commands`, HTTP in `internal/panel`.
- A new provider is a package at `internal/<family>/<provider>/` plus wiring
  in bootstrap. It never changes `internal/core`, `internal/ports` or another
  adapter. Don't widen a port for one provider; add a narrow one. Branch on
  an existing selector (`ProviderConfig.Adapter`) rather than special-casing,
  and give the adapter fake-server tests plus a `FakeAdapters` path if smoke
  tests need one.
- Configured repositories are trusted, but path, environment, timeout, output
  and process-group restrictions stay intact.
- A feature extension lives in `internal/extensions/<name>/`, gated by one
  `<name>.enabled` key (nil when off). Records go through a narrow port into
  SQLite (`IF NOT EXISTS`, additive). Its service is the one write path. The
  panel declares its own interface, mounts routes only when non-nil, and lists
  it in `/api/session` features (never `/api/mode`). Files in shared packages
  are `ext_<name>.go`, and web code goes in `website/src/extensions/<name>/`.
- Restarting is a request: `App.Restart` -> `ErrRestart` -> `cmd/eggyd`'s
  supervisor builds a fresh App behind the one `frontDoor` server. `Run`
  drains in-flight turns. `commands.Restart` loads the config before
  signalling, and `/restart` and `POST /api/restart` both go through it.

## Approvals and modes

- `/mode` (`state.ApprovalMode`, per account): `strict` gates every call,
  `normal` gates writes, `auto` gates nothing. `normal` is the default. `auto`
  is never a default and nothing selects it for the owner. A stored choice
  beats `approvals.mode` in config. The agent runner's coding tools are not
  in the owner's registry: a coding run is authorized by its mandate, which no
  `/mode` changes.
- Every native tool is wrapped by `services.NewApprovalGatedToolIf` in
  `registerGated`. `services.RuleFor` reads the tool's own `ports.ToolEffect`;
  the zero value means "writes". `services.ApprovalToolCall` is the one
  action, and `services.ApprovalToolExecutor` is the one executor.
- Only `ports.ReadOnlyTool()` and `ports.InternalTool()` pass in `normal`.
  `InternalTool()` is for writes only the calling account can observe:
  `memory`, `heartbeat_respond` and `finance`. SOUL.md via `memory` is the one
  recorded exception. Nothing that reaches outside Eggy may claim it.
- `settings`: `select_model`, `set_effort`, `set_thinking` and `set_theme` are
  ungated. `set_mode` (which refuses `auto`), `set_checkins`, `add_model` and
  `set_checkin_schedule` ask. Connectors, channels, providers and people stay
  panel-only. A look is data (known tokens and fonts), never CSS.
- MCP servers are governed by their own `require_approval`; `strict` still
  gates them. Google classifies through `google.Mutations()`/`Reads()`, and
  `google.require_approval` changes that only through `google.Reclassified`.
- Approvals are rows in their own store (`ports.ApprovalStore`), each bound to
  one payload digest, account and integration generation. Each carries the
  turn that asked. When every approval a turn raised is settled, that turn
  resumes read-only with the outcomes, so the model reports what happened.
  Tapping a decided card says so and never overwrites its outcome.
- A tool for one kind of turn declares `TurnScoped`; only an allowlist that
  names it offers it. Users: `heartbeat_respond` and `schedule_deliver`.

## Workflow

- Test-first; run the focused package while iterating, then
  `make fmt vet race build` once before committing. Run `make smoke` when
  Docker is up, and report a missing Docker daemon as a blocker, not a pass.
- Keep `/data/eggy.db` compatible, or migrate and raise
  `sqlite.MachineStateVersion`.
- Think twice before adding a runtime plugin system, a DI/agent/web/ORM
  framework or second database, build tags for features, package splits that
  export internals, or a lifecycle interface only bootstrap calls. Each needs
  a short argument in the change.

## Safety invariants

- Telegram: webhook authentication, numeric-ID allowlist mapped to accounts,
  private chats only, update deduplication.
- Discord: private DMs only, users linked by single-use token, DMs verified
  against the recipient, no guilds/threads/group DMs/bots/webhooks. A Discord
  destination is never redirected. The SDK stays in
  `internal/channel/discord/client.go`.
- Every protected mutation keeps its own payload-bound approval: one
  `approvals.Action` and one executor per operation. Consolidating tools never
  consolidates approvals. A marketplace install's approval is its digest review.
- A generic Telegram selection never satisfies an approval or authorizes a
  mutation. Discord cannot decide approvals at all.
- Chat-connection credentials set in the panel live sealed in
  `internal/auth/connections`, never in `config.yaml`.
- No merge, approval, tag, ref-deletion or force-push capability, and no
  repository write outside the agent runner. The runner pushes only
  `eggy/<run-id>` and opens one PR per run, under a 24-hour, account-bound,
  generation-bound mandate created only by a verified web session or private
  Telegram `/code run`. It is rechecked before each push or PR. Protected and
  default branches, `.github/**` and other repositories are refused, and
  unconfirmed protection fails closed.
- Unprompted turns cannot use MCP or mutate. Exceptions: a scheduled turn may
  `memory:add` to its own USER.md, MEMORY.md or WATCH.md, and may call
  `schedule_deliver`. A heartbeat may not even `memory:add`.
- Heartbeats are per account and off until that account switches its own on.
- Unprompted output goes only to `config.ProactiveChannel`, per account through
  bootstrap's `proactiveDestination`. An account with no channel is skipped
  and logged, never redirected.
- Durable context keeps active-secret filtering. `Secrets.Values()` is the
  only list of live credentials, and a reflection test pins it.
- Config and owner-facing files keep locking and atomic writes.
  Owner-facing documents read leniently (falling back to the built-in default,
  never written into the file) and write strictly.
- Configured repositories and stdio MCP servers are trusted code; timeouts
  are not a sandbox. `internal/sandbox` is the one sandbox. The agent runner's
  commands and terminals run as the account's own uid (from 200000) in
  `/data/workspace/<account>/` under Landlock, offered only after a passing
  startup probe.
- Sandbox details that each cost a defect to learn (full text in the rationale):
  - Probe denial checks must fail with an ordinary exit, and the exec check
    must pass first.
  - The data directory is locked before the probe.
  - `os.Environ()` never reaches a sandboxed command or git.
  - The publisher never runs git in the agent's workspace.
  - Sandboxed output goes to a pipe `sandbox.Run` owns.
  - A run sees only its account's `home/`, `tmp/` and its own run directory.
  - Nothing walks a terminal subtree as root.
  - `~/.local/bin` is last on `PATH`, `/usr/bin/hc` is run by path, and
    `/etc/profile.d/eggy.sh` restores `PATH`.
- Google product names are canonicalized once, in `config.applyDefaults`.
- Both OAuth flows keep:
  - forced consent
  - granted-scope recording
  - the pending window
  - a byte-identical redirect
  - state required on the callback route
  - per-record associated data binding a grant to its server

  MCP also keeps the RFC 9207 issuer check and re-registers on an issuer change.

## Security decisions (settled; reasoning in the rationale file)

- Google's OAuth endpoints stay unexported in `internal/google`. An
  operator-settable token host is an exfiltration primitive.
- Accounts are ownership, not roles. The principal is resolved once at a
  trusted ingress, and nothing downstream (body, URL, tool argument, message
  text) chooses the acting account. Every private store fails closed without
  one.
- Eggy's Google identity is its own Workspace user (`google.expected_email`),
  verified before a token is stored. There is no grant on a person's own
  account, no domain-wide delegation and no service account. Approvals bind
  the grant generation.
- Owner authentication (`internal/auth/session`) and outbound authorization
  (`internal/google`, `internal/mcp`) stay separate packages.
- Marketplace installs are reviewed at one commit SHA and written only if the
  digest still matches. Nothing auto-installs, the model cannot install, and
  stdio servers are skipped. A chat install needs `/plugin approve <code>`
  typed by the same account within 30 minutes. A catalog MCP server's
  `tool_filter.include` is pinned to the reviewed tools.

## Open to revisiting

Each of these was once declined and is open again, provided the invariants
hold. The constraints are in the rationale file:

- a desktop app, TUI or nodes
- subagents
- runtime plugins
- more channels
- pluggable memory or profiles
