# Internals cleanup — working notes

Working document for a maintainability pass. Nothing here is decided: each item
is a candidate, and the owner picks which ones to do. Each item, once audited,
gets: **finding**, **est. lines saved**, **risk**, **AGENTS.md rule touched**.

Status key: `[ ]` candidate · `[a]` audited · `[x]` done · `[-]` declined

## Process

1. Audit one area at a time, writing findings below.
2. Owner picks items.
3. One consolidation per commit, test-first, `make fmt vet race build` before
   each commit.

## Candidates

- [ ] **C1. Bootstrap does more than wire.** `app.go` (700) + `app_wiring.go`
  (553), 58 files. Find logic that belongs in `config`, `commands`, `panel`, or
  a service. *Audit area 1 — see below.*
- [a] **C2. Config split across ~2,300 lines.** `config.go`, `config_mutate.go`,
  `config_validate.go`, `accounts.go`. Check for any validation that runs on
  write but not on load (or vice versa). *Audited 2026-12-06.* A write is
  `mutate`: `LoadDocument`, apply, `Validate`. A start is `LoadConfig`:
  decode, `defaultDataDir`, defaults, `PORT`, `Validate`, secrets.
  - **Fixed** (`7118886`): `LoadDocument` defaulted an unset `data_dir` to
    `/data` while `LoadConfig` used the config's own directory. Any settings
    save wrote `data_dir: /data` into the file and moved the home at the
    next start (unseen on Railway, where the home is `/data`).
    `defaultDataDir` is now the one rule, also used by the safe-mode loader,
    which had a third copy.
  - **Decided: leave as is.** `validateSecrets` runs only at load. A save
    that names an unset `api_key_env` is accepted, and the restart pre-flight
    refuses it with the error before anything breaks.
  - **Decided: one delivery rule, warn at start.** "Heartbeat needs a
    channel" stays a setter refusal plus the existing startup warning in
    `heartbeatTicks`; it is not in `Validate`, so an existing config never
    lands in safe mode over it. Unprompted output now has one rule:
    `config.ProactiveChannel` for the deployment and bootstrap's
    `proactiveDestination` per account, used by the heartbeat, scheduled
    turns and reminders. A reminder for an account with no channel is
    skipped, logged and completed: it used to be stamped for Telegram
    regardless, failing for an unlinked account and vanishing into the
    no-op Telegram on a web-only deployment.
  - **By design:** an unknown theme loads as `system` and only
    `SetAppearance` refuses it. Reserved model aliases are refused for new
    aliases only (documented beside `ReservedModelAliases`).
- [x] **C3. `settings` tool vs commands.** `commands/settings_tool.go` (735)
  must call the same runtime/config helpers as `/model`, `/mode`,
  `/heartbeat`; check nothing is reimplemented. *Done 2026-12-06 (cfbddf4):
  every write already goes through the same AgentRuntime, Approvals, config
  setters and Restart. The tool's extra checks are deliberate, because a
  model is the caller: add_model checks the ID against the catalog, and
  set_mode refuses auto. The one duplicated rule, "default" clears a
  choice, is now `choice()`.*
- [x] **C4. Two theme homes.** `internal/themes/` (`themes.json`) vs
  `core/services/themes.go` (525). Possible "second implementation".
  *Done 2026-12-06 (7da3ede): not two implementations. themes is the data
  and services the behaviour. The scheme names system/light/dark were
  written in both config and services; they now live once in
  `themes.SchemeSystem`/`SchemeLight`/`SchemeDark` and `ValidScheme`.*
- [x] **C5. Google adapters' request plumbing.** `calendar.go`, `gmail.go`,
  `tools.go` — shared request/paging/error-mapping helper? *Done
  2026-12-06 (b31b8b4): already shared. Every product goes through
  `Workspace.call`/`callRaw`/`upload` and `googleError`, and none pages by
  hand. The count bound was written five times; it is now `resultCount`.*
- [x] **C6. Stale memory: native Calendar.** Memory says deleted 2026-07-31;
  `internal/google/calendar.go` exists. Fix whichever is wrong. *Done
  2026-12-06: the memory was wrong. Calendar is back as a product of the
  shared Google grant; the memory note now says so.*

## Inspirations from other agents (verify against primary docs first)

- [~] **I1. Tool middleware chain** (Hermes/OpenClaw style): approval gate,
  secret filter, tracing, timeout as composable layers instead of ad-hoc
  wrappers in bootstrap. *Declined 2026-12-06: the approval gate is the one
  wrapper on every tool, through `registerGated`; a chain of one is a
  framework with nothing to chain. Reopen when a second every-tool wrapper
  appears.*
- [~] **I2. One turn-context value** carrying principal, mode, tool allowlist,
  destination instead of threading each. *Declined 2026-12-06: a wide
  signature change with no defect behind it. Decide it with subagent
  delegation, where a child turn must inherit exactly the parent's
  principal and mode.*
- [~] **I3. Uniform lifecycle hooks** (pre/post turn, tool call, compaction)
  instead of bespoke callbacks. *Declined 2026-12-06: a lifecycle interface
  whose only caller is bootstrap, which AGENTS.md asks a change to argue
  for. It belongs with the plugins/mods design if that goes ahead.*
- [x] **I4. Architecture tests** that fail when `core`/`ports` import an
  adapter, or `config`/`panel` import `bootstrap`. *Done 2026-12-06:
  `internal/architecture` reads the import graph from `go list`. core and
  ports may depend only on the standard library, core, ports and themes,
  so YAML or a provider SDK fails as well as an adapter; config may not
  depend on panel or bootstrap, nor panel on bootstrap. A second test
  feeds the check a crossing of each kind.*

## Audit — area 1: `internal/bootstrap`

23 non-test files, ~4,700 lines. AGENTS.md says bootstrap "wires adapters into
services and owns the event loop" and nothing else. The event loop
(`events.go`, `run.go`) is legitimately here. The rest:

- [x] **B1. `NewApp` is 480 lines in one function** (`app.go`). Next longest is
  `Run` at 90. A long constructor is normal for a composition root, but at this
  length it is hard to see what is gated on what. Split it into
  `wireX(cfg) (…, error)` steps per capability family, as `ext_*.go`, `google.go`
  and `mcp.go` already do. *Lines saved: ~0 (it's a restructure). Risk: low
  (mechanical, covered by existing bootstrap tests). Rule: bootstrap is
  composition only.*
- [x] **B2. Heartbeat policy lives on `App`** (`heartbeat.go`, 374 lines, 18
  funcs). `clampHeartbeatWake`, `nextHeartbeatWake`, `withinActiveHours`,
  `shouldWarnEmptyWatch`, `heartbeatSwitchedOn` and the instruction text are
  domain decisions, not wiring. `core/turns` already owns the heartbeat's tool
  allowlist (`policy.go: heartbeatTools`). Move them into a
  `turns`/heartbeat scheduler type and leave bootstrap with the clock and the
  callback. *Lines moved: ~250. Risk: medium (timing logic, but pure functions
  are easy to pin in tests first). Rule: bootstrap is composition only;
  heartbeat invariants (per account, off by default) get a home with tests.*
- [x] **B3. Logging infrastructure in bootstrap** (`logging.go`, 254 lines).
  Rolling file writer, secret `redactor`, slog `teeHandler`. These are reusable
  infrastructure with their own tests; move them to `internal/logging`. Then
  check whether `redactor` and the durable-context secret guard (both fed by
  `Secrets.Values()`) can share one matcher. *Lines moved: ~250; maybe ~30
  saved if the matchers merge. Risk: low. Rule: one way to do a job (secret
  masking).*
- [x] **B4. `routedChannel` is an adapter, not wiring** (`routed_channel.go`,
  161 lines). It is a `ports.Channel` that picks Telegram, web or Discord from
  the context's destination. Move it to `internal/channel/router`. Also check
  that the Discord "never redirected to Telegram" invariant is pinned by a test
  there. *Lines moved: ~160. Risk: low. Rule: adapters under
  `internal/<family>/`; Discord safety invariant.*
- [x] **B5. `turnPresenter` is presentation logic** (`turn_presenter.go`, 141).
  Typing indicator, tool-progress labels, outcome editing. It belongs beside
  the turn runner in `core/turns`, since it only touches `ports.Channel`.
  *Lines moved: ~140. Risk: low. Rule: bootstrap is composition only.*
- [x] **B6. `identityLinkCoordinator` holds link logic** (`identity_link.go`,
  103). Single-use Telegram/Discord linking tokens are a safety-invariant
  mechanism. It should live with `internal/auth/session` or the account store,
  not in the composition root. *Lines moved: ~100. Risk: medium (auth path, so
  move the tests with it). Rule: Telegram/Discord sender-verification
  invariants.*
- [x] **B7. Login and account directory** (`login.go`, `account_directory.go`,
  ~225). `reconcileAccountAuth`, `RecoveryWeb` and the config-backed
  `accountDirectory` read and reconcile config. They are candidates for
  `internal/config` (the reads) and `internal/auth/session` (the reconcile).
  Check first: `RecoveryWeb` is the safe-mode entry, so it may need to stay
  exported from bootstrap for `cmd/eggyd`. *Risk: medium. Rule: config logic
  belongs in `internal/config`.*
- [-] **B8. Smaller items to check.** `compactDuration` is the only duration
  formatter, so it's fine where it is (moves with B2). `ext_agentrunner.go`
  (313, 26 funcs) and `ext_marketplace.go` (249, 23 funcs) have a lot of
  functions for wiring files, so they likely hold adapter shims. Audit them
  next if B1–B7 are taken up.

**Done 2026-11-21:** B3 → `internal/logging` (`logging.Scrubber` for the agent
runner); B4 → `internal/channel/router` (`router.New`); B5 →
`channelutil.Presenter`, not `core/turns`, because core may not import a channel
package. Matcher merge from B3 is not done. `SecretGuard.Redact`
(`core/services/context.go`) replaces secrets in input order, not longest
first, so a secret that contains another can leave its tail unmasked. That is
a small fix of its own, and it is a correctness issue, not cleanup. Fixed in
`58253b0`.

**B2 done 2026-11-21:** `turns.HeartbeatSchedule` + `turns.HeartbeatEligible`.
Cadence/prompt-line text (`heartbeatCadence`, `heartbeatLine`,
`compactDuration`) stays in bootstrap: it reads config, which core may not.

**B1, B6, B7 done and B8 declined 2026-12-06:**

- B1 (`7502825`): `NewApp` runs 13 named steps on an `appBuilder`
  (`app_build.go`). The longest function is now 46 lines. Tool registration
  order is unchanged. The boot-time `CapabilityManifest.Tools` was dead,
  because every turn overwrote it, so it was dropped.
- B6 (`02b46c8`), reshaped: the coordinator stays in bootstrap. It joins a
  config.yaml write to a store transaction, and moving it would make
  `session` import `config` and the store. The real duplication was the
  link-code format (minted in panel, decoded by hand in bootstrap) and the
  `"telegram"` connection ID declared twice. Now `session.NewLinkCode`,
  `session.LinkCodeHash` and `config.TelegramConnection` own them.
- B7 (`7e51f5c`), reshaped: the account directory implements
  `panel.AccountDirectory`, and `config` may not import `panel`, so it stays
  in bootstrap. The unused `getenv` parameter was dropped and the type is now
  documented.
- B8 declined: `ext_agentrunner.go` and `ext_marketplace.go` are mostly
  adapters translating extension types into panel and commands types.
  AGENTS.md requires that (the panel never imports an extension), so they
  belong at the composition root.

**Suggested order if picked:** B3 → B4 → B5 (low risk, pure moves) → B2 → B1
(the split gets easier once the others leave) → B6/B7.

## Area 2: long functions

Ranked by length (non-test Go, 2026-12-06). Splitting a function means naming
its phases, not hiding lines in helpers used once for no reason.

- [x] **L1. `turns.Service.run`, 251 lines** (`f069cd7`). Now 62 lines that
  read as the turn's phases: `runCommand`, admission, `prepare`, `execute`,
  `reportFailure`, `recordTurn`, `deliverReply`.
- [x] **L2. `panel.NewWebHandler`, 179 lines** (`2ac32aa`). Seven route
  groups (`mountLogin`, `mountSettings`, `mountAccounts`, `mountIntegrations`,
  `mountChat`, `mountAgent`, `mountFeatures`) on a `webRoutes` value. The set
  of 87 registrations was compared before and after, and it is identical.
- [x] **L3. `panel.webConfigGetRoute` (156) / `webConfigSetRoute` (123)**
  (`73092e7`). `configSections` in `config_sections.go` maps each card to its
  read and write. The routes are mounted from that table, which removes the
  third copy of the section list from `web.go`.
- [x] **L4. `marketplace.Service.Update`, 153 lines** (`eaeaa8a`).
  `reviewedPlan`, then five steps on an `update` value with one rollback.
- [x] **L5. `commands.CommandService.Control`, 152 lines** (`c4593a0`). One
  method per page on a `controlPanel` builder, plus `applyControl`.
- [x] **L6. `cmd/eggyd.migrateLocalLogin` (123), `agent.Loop.Run` (120),
  `panel.handlePasswordLogin` (118), `config.Validate` (112).** Done
  2026-12-06:
  - `Validate` (`a7da970`) is an ordered list of `validateX` methods, in the
    old order, so a document with several errors reports the same first one.
  - `Loop.Run` (`0e293de`): `resolveCalls`, `runCalls` and `runCall`, plus an
    `emitter`.
  - `handlePasswordLogin` (`0719077`, now 89 lines) keeps its security order
    and calls `readLoginCredentials`, `loginRecord`, `loginPasswordHash` and
    `createLoginSession`. Most of what is left is the comments that explain
    the order.
  - `migrateLocalLogin` (`ad602af`, now 80 lines): `startOrResumeCutover`,
    `cutover.prepareDatabase` and `cutover.rewriteConfig`. The phase switch
    stays, because it is how an interrupted run resumes.

## Next areas to audit

config (C2) · commands/settings_tool (C3) · themes (C4) · google (C5) ·
core/services
