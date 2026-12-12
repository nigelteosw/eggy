# UX & Design-Thinking Audit TODO

Audited 2026-12-12 from a user-needs perspective across onboarding, web panel, Telegram/Discord, core agent loops, and extensions. Each item is an actionable candidate with file references; check off as resolved.

Status key: `[ ]` open · `[x]` done · `[-]` declined

---

## P1 — Trust Breakers & Broken Safety Nets

*User need: "When something goes wrong, tell me clearly and let me recover."*

- [ ] **Fix Safe Mode & Advanced raw config save (missing CSRF header).** `saveRawConfig` in `website/src/lib/api.ts:223-238` omits `X-Eggy-CSRF`, causing `POST /api/config/raw` (`internal/panel/session.go:234-239`, `internal/panel/safemode.go:80,122`) to fail with `403`.
- [ ] **Add Sign Out to Safe Mode for non-owners.** Any valid account can sign in during Safe Mode (`internal/panel/safemode.go:88-97`), hits `403` on `/api/safemode` and `/api/config/raw`, and has no Sign Out control in `website/src/app/SafeModePage.tsx`.
- [ ] **Poll `/api/mode` on restart and Safe Mode recovery instead of fixed timeouts.** Replace `setTimeout(..., 3000/4000)` in `website/src/app/RestartBar.tsx:19` and `website/src/app/SafeModePage.tsx:43` with `/api/mode` polling (matching `SetupPage.tsx:104-112`) and surface errors instead of swallowing them.
- [ ] **Report unhandled turn/model errors to the user.** `reportFailure` in `internal/core/turns/run.go:328-355` drops provider 5xxs, rate limits, timeouts, and bad API keys to server logs only (`internal/bootstrap/run.go:94-96`), leaving the user with a stopped typing indicator and no reply.
- [ ] **Pass bounded tool output into post-approval resumption.** `resumeAfterApprovals` and `approvalOutcomeText` in `internal/core/turns/approval.go:78-164` omit raw tool output (especially breaking `strict` mode and MCP read tools lacking a `"summary"` field).
- [ ] **Preserve composer input on send failure and revert failed approval clicks.**
  - `website/src/chat/Composer.tsx:468-470` clears `draft` and `files` before `handleSend` resolves; `website/src/chat/ChatPage.tsx:760-762` leaves failed bubbles stranded with no retry and never clears stale `error` on the next send.
  - `website/src/chat/ChatPage.tsx:788-797` removes the approval card and records `"Approved"`/`"Declined"` optimistically without reverting on API error.
- [ ] **Hydrate pending approvals when loading a chat thread.** `ChatPage.tsx:691-696` only receives approvals via live SSE; refreshing or switching threads drops inline `ApprovalCard`s until the user visits Home.
- [ ] **Match session cookie `Secure` flag to HTTPS / `PublicBaseURL`.** `internal/panel/session.go:254` hardcodes `Secure: true` (unlike `internal/panel/setup.go:85`), causing a silent login loop over LAN HTTP or Safari `localhost`.
- [ ] **Fix unauthenticated Setup page state.** `consumeSetupFragment` (`website/src/lib/api.ts:201-203`) returns `undefined` when `#setup=<token>` is absent, causing `website/src/auth/SetupPage.tsx:97-98` to render the form as authorized and fail with `401` on submit. Show instructions to copy the one-time setup URL from `eggyd` logs.
- [ ] **Unhide required fields in `ProvidersCard`.** `website/src/settings/ProvidersCard.tsx:54-62` places `required` inputs (`base_url`, `api_key_env`) inside a collapsed `<details>`, causing silent browser validation failures on submit.

---

## P2 — Multi-User Boundaries & Omnichannel Cohesion

*User need: "Show me only what belongs to me, and behave honestly across Telegram, Discord, and Web."*

### Personal vs. Shared Separation
- [ ] **Move shared `HeartbeatCard` out of Personal `Check-ins`.** `website/src/settings/ConfigPage.tsx:236-260` renders `HeartbeatCard` (`config.yaml`) inside the `"Only you"` section, causing a `403` error for non-admin accounts.
- [ ] **Gate `RestartBar` on `admin`.** `website/src/app/App.tsx:389` and `SettingsDialog.tsx:65` show `RestartBar` ("Changes to your settings...") to non-admins; clicking it silently fails.
- [ ] **Fix `Customize`, `Skills`, and `Plugins` visibility and ownership copy.**
  - Tailor `website/src/customize/CustomizePage.tsx:113-117` subtitle when non-admins only see Skills.
  - Replace `"Yours"` / `"Your skills"` in `website/src/customize/SkillsPanel.tsx:64` and `SkillDetail.tsx:116` with shared wording.
  - Align Marketplace non-admin access: backend routes (`internal/panel/ext_marketplace.go:167-175`) allow non-admins via `/plugin`, while `CustomizePage.tsx:46-49` hides the **Plugins** tab.
  - Label `"Save this theme for everyone"` in `website/src/settings/AppearanceCard.tsx:179` with a clear shared badge (or gate on admin).
- [ ] **Fix non-admin `/soul` prompt and outdated "no roles" copy.**
  - Only invite admins to edit `SOUL.md` in `internal/commands/personal.go:28-29`.
  - Remove outdated "no roles" wording in `config.example.yaml:20` and `website/src/settings/ConfigPage.tsx:57`.
- [ ] **Improve second-person onboarding.** Add a first-login password change prompt (or clearer notice) and streamline the two-step password + invite copy flow in `website/src/settings/AccountsCard.tsx:51-63`.

### Omnichannel Honesty & Continuity
- [ ] **Render text fallbacks for `/menu` and `/settings` on Discord and Web Chat.** `internal/bootstrap/events.go:73-82` only intercepts them for Telegram; `internal/commands/menu.go:78-128` drops button labels containing setting values on other surfaces.
- [ ] **Warn or refuse enabling check-ins when an account has no proactive channel.** `internal/commands/personal.go:60-76` and `settings_tool.go:699-710` allow Discord/Web-only accounts to enable check-ins even though `App.proactiveDestination` (`internal/bootstrap/events.go:167-175`) only delivers to Telegram.
- [ ] **Record heartbeat notifications in conversation history.** Set `Policy.RecordReply: true` on `HeartbeatTurn` (`internal/core/turns/turns.go:107-116`) so immediate replies to a check-in have context.
- [ ] **Scope `telegram_select` to Telegram turns only.** `internal/channel/telegram/select.go:123-153` is currently offered on Discord and Web turns, where it fails at runtime.
- [ ] **Fix Discord parity paper cuts.**
  - Implement `DeleteMessage` on `discord.Channel` (`internal/channel/discord/channel.go:15-19`) or avoid leaving permanent `"Reading memory..."` progress lines above every tool-using reply.
  - Don't offer `/plugin approve <code>` in Discord output (`internal/commands/ext_marketplace.go:406,438-440`); point to the web panel instead.
  - Preserve accompanying text or explain clearly when rejecting Discord attachments (`internal/channel/discord/handler.go:189-191`).
- [ ] **Gate Telegram-specific hints on actual surface/config.** Fix hardcoded Telegram copy in `website/src/auth/LoginPage.tsx:88`, `website/src/settings/CheckinsToggleCard.tsx:36`, `internal/commands/commands.go:187-189`, `help.go:103-107`, and `settings_tool.go:470,688`.
- [ ] **Unify vocabulary across web, chat, and config.**
  - Reconcile `strict`/`normal`/`auto` vs `Manual`/`Read`/`Auto` (`internal/commands/mode.go:50-70` — avoid `"Read"` for `normal`).
  - Reconcile `Marketplace` vs `Plugins` vs `/plugin` (fix nonexistent `Customize → Marketplace` pointer in `internal/commands/ext_marketplace.go:330`).
  - Reconcile `/heartbeat` vs `Check-ins` and clarify `Extensions` (use) vs `Customize → Extensions` (configure).

---

## P3 — Time-to-Value, IA & Everyday Polish

*User need: "Get me from zero to working quickly, make memory visible, and keep interactions predictable."*

### First-Run, Integrations & Extensions
- [ ] **Smooth first-run setup.**
  - Add a timezone selector (instead of hardcoding `Asia/Singapore` in `internal/config/setup.go:61-65`).
  - Include `TELEGRAM_BOT_TOKEN` / `TELEGRAM_WEBHOOK_SECRET` in the validation checklist when Telegram is toggled on (`cmd/eggyd/main.go:177-182`).
  - Auto-sign in the owner after setup completes (or explain the transition to `LoginPage`).
  - Clarify `"Username or email"` on `website/src/auth/LoginPage.tsx:54` and add a `"Your session expired"` banner when redirected on `401` (`App.tsx:223-245`).
- [ ] **Fix Google & MCP web panel management.**
  - Add **Disconnect / Logout** buttons to `website/src/customize/GoogleCard.tsx` and `McpCard.tsx` (with matching panel routes).
  - Merge `ExpectedGoogleAccount` (`GoogleCard.tsx:326-365`) into the main Google config form and default `clientType` to `"web"` in the browser (`GoogleCard.tsx:114`).
  - Show live MCP server status (`ready`, `login_required`, `error`, tool count) and env-var presence in `McpCard.tsx` (matching `/mcp list`), plus Edit/Disable controls.
  - Fix stale `/google` help text (`internal/commands/google.go:205`) that claims Web OAuth clients cannot authorize.
- [ ] **Reduce Agent Runner & Terminal friction.**
  - Link directly from `website/src/extensions/agent-runner/AgentRunnerPage.tsx:610` to the GitHub PAT field in `Settings → Preferences` (or surface PAT status inline).
  - Replace free-text model/provider inputs with dropdowns in `AgentRunnerCard.tsx:63-72` and `ModelsCard.tsx:411-423`.
  - Add an answer/jump action to `waiting_for_user` runs in `website/src/extensions/terminal/TerminalPage.tsx:189-191`.
  - Fix wrong tab name (`"Agent Runner"` → `"Overview"`) in `website/src/extensions/agent-runner/AgentRunsView.tsx:128`.
- [ ] **Improve Marketplace web UI.** Add auto-detect to `website/src/extensions/marketplace/SourcesCard.tsx:42-56` (matching `/plugin marketplace add`), plus search, loading states, and installed badges in `DiscoverView.tsx` and `InstalledView.tsx`.
- [ ] **Make Weather optional/configurable.** Allow hiding or disabling the Singapore-only `data.gov.sg` Home widget (`website/src/weather/WeatherCard.tsx:231-232`) and move its settings out of `Customize → Connectors`.

### Memory, Navigation & Chat Polish
- [x] **Expose `USER.md` and `MEMORY.md` in the web panel and unify `WATCH.md`.** Give users a single place to inspect/edit durable memory, consolidate the duplicate `WATCH.md` editors (`HomePage.tsx:225-299` vs `WatchCard.tsx:71-82`), and include `watch` additions in `"📝 Noted:"` (`internal/core/turns/notes.go:53`).
- [x] **Fix root `/` dead-end, thread URLs, and Traces discovery.**
  - Give `/` an actionable empty state with a "New chat" CTA and mobile sidebar trigger (`website/src/app/App.tsx:435-439`).
  - Add thread IDs to chat URLs so refreshing older chats stays on the thread.
  - Link directly from a reply's `TurnActivity` (`ChatPage.tsx:322-392`) to `Traces`, and replace the `config.yaml` instruction in `TracesPage.tsx:776` with a link to `Settings → Advanced → Tracing`.
  - Add a `"New schedule in chat"` starter button on `website/src/schedules/SchedulesPage.tsx:14`.
- [x] **Standardize destructive confirmations & mobile `SaveBar`.**
  - Add confirmation before `Reset to built-in soul` (`SoulCard.tsx:90-97`), `Remove` MCP server (`McpCard.tsx:83-91`), and `Delete` custom theme (`AppearanceCard.tsx:162-172`).
  - Pick one confirmation pattern (drop the redundant confirm modal where an Undo toast already exists in `ThreadSidebar.tsx:399-405`).
  - Add `SaveBar` to `WatchCard.tsx`, `AdvancedCard.tsx`, and `ExpectedGoogleAccount`.
- [x] **Polish Chat Composer & Approvals UX.**
  - Keep the **Stop** button visible while typing a steering message (`Composer.tsx:359-361`) and mark queued steers visually.
  - Replace the 1-item `+` dropdown (`Composer.tsx:234-266`) with a direct upload button, show supported types/limits upfront, preserve thumbnails/filenames in history, and warn before dropping attached files on thread switch.
  - Display the 30-min expiry on approval cards, avoid broken `"(see details)"` on Telegram/Discord (`internal/core/services/approval_gate.go:369-371`), and reconcile expired multi-approval turns cleanly (`approval_service.go:100-117`, `approval.go:39,172`).
- [x] **Fix minor copy, feedback, and dead-code paper cuts.**
  - Replace `"this page updates when it's done"` in `website/src/settings/account-controls.tsx:69,131` (or poll for link completion).
  - Show a toast when tapping a stale Telegram `/menu` button (`internal/channel/telegram/control.go:133-136`).
  - Show confirmation when adding a backdated Finance entry (`website/src/extensions/finance/FinancePage.tsx:545-558`) and add a `"Current month"` jump button.
  - Fix stale UI copy in `ToolsCard.tsx:81-82`, `AdvancedCard.tsx:75`, `.env.example:35-36`, and `SetupPage.tsx:74`; use human units (days/MB) in `TracingCard.tsx:13,80,89`.
  - Fix dead `/model remove` branch (`internal/commands/model.go:48-67`), surface `/soul` and `/plugin` in top-level `/help` (`help.go:100-111`), stop mentioning `"workspace"` on `/stop` when no workspace is open (`internal/core/turns/run.go:336`), and humanize Telegram media errors (`internal/channel/telegram/handler.go:337`).
