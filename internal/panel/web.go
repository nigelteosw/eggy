package panel

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io/fs"
	"net/http"
	"strings"
	"time"

	"github.com/nigelteosw/eggy/internal/auth/session"
	"github.com/nigelteosw/eggy/internal/commands"
	"github.com/nigelteosw/eggy/internal/config"
	"github.com/nigelteosw/eggy/internal/core/events"
	"github.com/nigelteosw/eggy/internal/panel/webui"
	"github.com/nigelteosw/eggy/internal/ports"
)

// WebUIConfig holds what NewWebHandler needs beyond the config file path:
// the credential store and the environment login binding every session
// starts from, plus the chat wiring:
// ChatHub/Enqueue/Memory are only read by the /api/chat/* routes and may be
// left zero-valued in tests that only exercise login/config routes.
// MCPLoginStarter begins an OAuth authorization for one configured MCP
// server and returns the provider URL to send the owner to.
type MCPLoginStarter interface {
	BeginLogin(ctx context.Context, server string) (string, error)
}

type WebUIConfig struct {
	Now func() time.Time
	// RestartPending reports whether config.yaml has changed since this process
	// loaded it, so the panel can offer one restart for everything waiting on
	// it. Nil means the process cannot tell, and nothing is reported as pending.
	RestartPending func() bool
	// Auth, Sessions and Accounts are the login's three authorities: the
	// credential and link records, the session rows, and the configured
	// membership. All three are required for any way in to exist; with any
	// missing the panel reports login as unavailable.
	Auth     ports.AccountAuthStore
	Sessions SessionStore
	Accounts AccountDirectory
	// PasswordAccountID is the account bound to the environment credentials
	// when this process started; EnvironmentAlias is the username that
	// stands for it, and EnvironmentPasswordHash the configured password
	// prehashed into the stored-password format so a wrong guess against it
	// costs what a wrong local password does. None of the three is
	// persisted, and the hash is never sent anywhere.
	PasswordAccountID       string
	EnvironmentAlias        string
	EnvironmentPasswordHash string
	InitializeAccount       func(string) error
	// IdentityLinks mints and cancels the single-use tokens that bind a
	// chat sender to an account, for every connection. Nil when no chat
	// connection is enabled.
	IdentityLinks       IdentityLinkStore
	TelegramBotUsername string
	// DiscordLinking mounts the Discord link routes; DiscordApplicationID
	// lets the card offer a direct DM link; DiscordRunning reports whether
	// this process holds a live bot connection.
	DiscordLinking       bool
	DiscordApplicationID string
	DiscordRunning       bool
	// Connections is the sealed credential store bot tokens are saved into
	// from the panel. Nil without an encryption key, in which case the
	// Discord card explains what to set.
	Connections ConnectionCredentials
	// PublicBaseURL is the deployment's public origin, which the CSRF
	// same-origin check accepts alongside the request's own Host.
	PublicBaseURL string
	ChatHub       ChatStream
	Enqueue       func(context.Context, events.Event) error
	// Stop cancels the running turn of the account's conversation in the
	// destination on the context. Nil means no turn runner, so nothing runs.
	Stop    func(context.Context) bool
	Memory  HistoryReader
	Threads ThreadDirectory
	// MCP is the running MCP manager, or nil when no server is configured.
	// The web panel edits MCP config through internal/config like every other
	// section; this is only the part config cannot do -- starting an OAuth
	// flow against a live connection.
	MCP MCPLoginStarter
	// MCPPreview lists a server's tools for the enable review. Nil when there is no
	// running MCP manager, which leaves the preview route unmounted.
	MCPPreview MCPPreviewer
	// Skills is the owner's view of the skills directory. Skills are core, so
	// bootstrap always supplies it; nil leaves the skills routes unmounted.
	Skills SkillsAdmin
	// SlashCommands is the one slash list (commands and enabled skills) the
	// chat composer offers, the same list Telegram's / menu is built from.
	// Nil leaves the route unmounted.
	SlashCommands func(context.Context) []commands.Suggestion
	// Tools is the live tool registry, listed read-only by the panel.
	Tools ToolCatalog
	// Approvals lists what is waiting on the owner. Deciding one goes
	// through the existing chat approve route, not a second path.
	Approvals ApprovalDirectory
	// ApprovalMode is which of the three approval modes is in force, the
	// panel's half of the /mode command.
	ApprovalMode ApprovalModeSwitch
	// Agent is the model and reasoning-effort selection behind /model, which
	// the chat composer reads and writes. Nil leaves those routes answering
	// 404 and the composer drawing no model controls.
	Agent AgentSwitch
	// GoogleActions is what each Google product can do, keyed by product.
	// Bootstrap fills it from the adapter, because the panel must not carry a
	// second copy of a list that changes whenever a product gains an action --
	// and because a require_approval entry naming an action that does not
	// exist fails at startup, which for a config edit means the owner lands in
	// safe mode over a typo the form could have refused.
	GoogleActions map[string]GoogleProductActions
	// GoogleConnection reports whose account the shared grant is, so the
	// card can show the verified address against the expected one. Nil when
	// Google is disabled.
	GoogleConnection GoogleConnectionReader
	// GoogleLogin starts the Connect button's login. Nil unless the running
	// adapter's login completes at the callback.
	GoogleLogin GoogleLoginStarter
	// ModelDiscovery browses a provider's catalog so the models card can offer
	// what is on sale instead of asking the owner to type an ID from memory.
	// Nil leaves the route answering 404 and the card's browse control absent,
	// which is also what every provider opting out of discovery produces.
	ModelDiscovery ModelDiscoverer
	// Documents are the context documents the panel edits: the watch list and
	// SOUL.md. Nil leaves their routes answering 404 and the cards absent.
	Documents ContextDocuments
	// Traces is the recorded turn log: every model call with the prompt that
	// produced it, every tool call with its arguments and output. Nil when
	// tracing is switched off, which leaves the routes unmounted and the
	// panel's Traces view absent rather than empty.
	Traces TraceDirectory
	// Images serves what a model drew, which is kept under its turn's trace.
	// Nil exactly when Traces is: with tracing off nothing is kept, and the
	// route is absent.
	Images ImageReader
	// Finance is the expense tracker, shared with the model's finance tool, or
	// nil when finance.enabled is off. Nil leaves its routes unmounted and
	// keeps "finance" out of the session's feature list, so the panel draws no
	// Finance tab: an absent capability is absent, not empty.
	Finance FinanceService
	// Marketplace is the plugin marketplace, or nil when marketplace.enabled is
	// off. Nil mounts no routes, reports no feature, and leaves the settings card
	// absent, the same rule as Finance.
	Marketplace MarketplaceService
	// AgentRunner is the coding-run extension. Nil unless agent_runner.enabled,
	// and then the page and its routes exist; nil mounts nothing.
	AgentRunner AgentRunnerService
	// Terminal is the terminal extension, or nil when terminal.enabled is off
	// or the sandbox probe failed. Nil mounts no routes and reports no feature.
	Terminal TerminalService
	// EggyFlow is the recording/transcription extension, or nil when
	// eggyflow.enabled is off. Nil mounts no routes and reports no feature.
	EggyFlow EggyFlowService
	// VoiceModels lists OpenRouter STT models for the Models card. Nil leaves
	// the voice model picker empty rather than failing the section.
	VoiceModels VoiceModelCatalog
	// Weather is the shared live-weather report for the home page. Bootstrap
	// always supplies it; nil leaves the report route unmounted.
	Weather WeatherService
	// Schedules lists and cancels cron jobs for the panel. Creating one
	// stays conversational, so this is deliberately not a full CRUD surface.
	Schedules ScheduleDirectory
	// Restarter rebuilds the daemon around the config on disk, the panel's
	// half of /restart. Every write this package acknowledges says a restart
	// is needed; this is how the owner performs it without leaving the page
	// they wrote it from.
	Restarter commands.Restarter
	// Getenv resolves the *_env variables a config names when the raw editor
	// validates a replacement. It defaults to os.Getenv: unlike safe mode,
	// which is handed one because it never loaded a config, the running
	// daemon already holds the environment its current config came from.
	Getenv func(string) string
	// TrustedProxyHops is how many reverse proxies Eggy is deployed behind
	// (server.trusted_proxy_hops). It is the login throttle's whole notion
	// of client identity: at 0 the throttle keys on RemoteAddr and
	// X-Forwarded-For is ignored, because a header anyone can spoof would
	// let an attacker mint a fresh throttle bucket per attempt. Set it to
	// the real hop count -- 1 behind Railway -- and the throttle keys on the
	// address that proxy observed instead of on the proxy itself.
	TrustedProxyHops int
}

const (
	webSessionCookie = "eggy_session"
	// webSessionIdle is how long a session lasts without being used. Using
	// it renews it, so a person who opens Eggy at least once a month stays
	// signed in; sign-out, a password change and revocation still end it at
	// once.
	webSessionIdle = 30 * 24 * time.Hour
	// sessionRenewAfter is how stale a session's expiry may get before a
	// request renews it: at most one write per session a day.
	sessionRenewAfter = 24 * time.Hour
)

type webResult struct {
	State        string     `json:"state"`
	Title        string     `json:"title,omitempty"`
	Detail       string     `json:"detail,omitempty"`
	Fields       []webField `json:"fields,omitempty"`
	TableHeaders []string   `json:"table_headers,omitempty"`
	TableRows    [][]string `json:"table_rows,omitempty"`
	Lines        []string   `json:"lines,omitempty"`
	Next         []string   `json:"next,omitempty"`
}

type webField struct {
	Label string `json:"label"`
	Value string `json:"value"`
}

const (
	webSuccess = "success"
	webInfo    = "info"
	webError   = "error"
)

// GoogleConnection is the shared grant as the panel shows it: never a token,
// only whose account it is and whose it should be.
type GoogleConnection struct {
	Authorized    bool
	Email         string
	ExpectedEmail string
}

// GoogleLoginStarter begins the Google login the Connect button redirects to.
// Bootstrap hands one over only for a Web client: a Desktop client's login
// comes back by paste, which only /google login can receive.
type GoogleLoginStarter interface {
	// Renew refreshes a grant that still works, without consent; an error
	// means only the consent screen can fix it.
	Renew(ctx context.Context) error
	BeginLogin(ctx context.Context) (string, error)
}

// GoogleConnectionReader is bootstrap's handoff of the live connection state.
type GoogleConnectionReader interface {
	Connection() (GoogleConnection, error)
}

// The two shapes the HTTP surface can take. The web app asks for this before
// anything else, because in safe mode every other route it would call is
// either absent or reporting the startup failure -- it needs to know which
// screen to render, not to discover it one failed request at a time. The probe
// is unauthenticated: it says whether Eggy started, which is already visible
// from /readyz, and nothing about why.
const (
	modeNormal = "normal"
	modeSafe   = "safe"
)

// What /api/mode says about the way in: the username/password form, or
// nothing -- safe mode without a database or identity to check against.
const (
	loginPassword    = "password"
	loginUnavailable = "unavailable"
)

func loginKind(webConfig WebUIConfig) string {
	if loginAvailable(webConfig) {
		return loginPassword
	}
	return loginUnavailable
}

// writeMode answers the unauthenticated probe the UI makes before anything
// else. It carries the theme as well as the mode because this is the only
// response that arrives before first paint: serving the theme any later means
// the panel renders light and then flips to charcoal, and serving it behind
// the session means the login page cannot honour it at all. A theme name is
// not a secret, so there is nothing here for an anonymous caller to learn.
//
// Login says whether a way in exists -- the password form, or nothing in a
// safe mode that cannot identify anyone -- so the login page renders the
// right screen before anyone has a session. That is not a secret: the login
// route answers the same question to anyone who posts to it.
func writeMode(mode string, theme func() string, login string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		name := config.ThemeSystem
		if theme != nil {
			name = theme()
		}
		body, err := json.Marshal(struct {
			Mode  string `json:"mode"`
			Theme string `json:"theme"`
			Login string `json:"login"`
		}{Mode: mode, Theme: name, Login: login})
		if err != nil {
			writeWebError(w, http.StatusInternalServerError, "could not encode mode")
			return
		}
		_, _ = w.Write(body)
	}
}

// NewWebHandler serves Eggy's embedded web configuration UI and its small
// JSON API. Config routes call internal/config directly: the authenticated
// web panel is the runtime administration surface, while Telegram commands
// remain conversational.
// configPath may be empty in tests that only exercise login/session/logout.
func NewWebHandler(configPath string, webConfig WebUIConfig) http.Handler {
	mux := http.NewServeMux()
	mountWebRoutes(configPath, webConfig, mux)
	return mux
}

// routeMux is where routes land: the ServeMux, or a test's recorder.
type routeMux interface {
	Handle(pattern string, handler http.Handler)
}

// mountWebRoutes mounts every route on mux and returns the routes with the
// access level each declared.
func mountWebRoutes(configPath string, webConfig WebUIConfig, mux routeMux) webRoutes {
	now := webConfig.Now
	if now == nil {
		now = time.Now
	}
	r := webRoutes{mux: mux, levels: map[string]access{}, configPath: configPath, web: webConfig, now: now, limiter: newVerifyLimiter()}
	r.mountLogin()
	r.mountSettings()
	r.mountAccounts()
	r.mountIntegrations()
	r.mountChat()
	r.mountAgent()
	r.mountFeatures()
	r.mount("POST /api/restart", admin, newRestartHandler(webConfig.Restarter, configPath, webConfig.Getenv, webConfig.Accounts))
	return r
}

// webRoutes is what every route group mounts with.
type webRoutes struct {
	mux routeMux
	// levels is every mounted pattern's declared access, for the test that
	// requires one on every route.
	levels     map[string]access
	configPath string
	web        WebUIConfig
	now        func() time.Time
	// limiter throttles password checks, shared by login and the routes that
	// re-verify a password before changing one.
	limiter verifyLimiter
}

// guard requires a signed-in account. Every route outside mountLogin's
// credential endpoints is owner-only, so a route that is not guarded visibly
// says so rather than happening to miss an argument.
func (r webRoutes) guard(next http.HandlerFunc) http.Handler {
	return requireAccountSession(r.web, r.now, next)
}

// mountLogin is the page itself, the public mode probe, and signing in and
// out.
func (r webRoutes) mountLogin() {
	web := r.web
	throttle := session.NewLoginThrottle(r.now)
	r.mount("GET /", public, webUIHandler().ServeHTTP)
	r.mount("GET /api/mode", public, writeMode(modeNormal, configuredTheme(r.configPath), loginKind(web)))
	r.mount("POST /api/login", public, handlePasswordLogin(r.configPath, web, throttle, r.limiter, dummyPasswordHash(), r.now))
	r.mount("POST /api/login/link", public, handleWebLoginLinkRedeem(r.configPath, web, throttle, r.now))
	// Any other method on the credential routes is 405, not the asset
	// server's 404: a GET with a password in the query string must not be
	// mistaken for a missing page.
	for _, method := range []string{http.MethodGet, http.MethodHead, http.MethodPut, http.MethodPatch, http.MethodDelete} {
		r.mount(method+" /api/login", public, methodNotAllowed)
		r.mount(method+" /api/login/link", public, methodNotAllowed)
	}
	r.mount("POST /api/logout", personal, handleAccountLogout(web))
	r.mount("GET /api/me/sessions", personal, mySessionsRoute(web, r.now))
	r.mount("POST /api/me/sessions/revoke-others", personal, myRevokeOtherSessionsRoute(web))
	r.mount("POST /api/me/sessions/{id}/revoke", personal, myRevokeSessionRoute(web, r.now))
	// What the running process has switched on rides on the authenticated
	// session, not on the public mode probe: whether a deployment tracks
	// spending is not for an anonymous caller to learn.
	r.mount("GET /api/session", personal, handleAccountSession(web.Accounts, enabledFeatures(web), web.RestartPending))
}

// enabledFeatures names the optional capabilities this process has, so the
// panel shows a tab only for one that exists.
func enabledFeatures(web WebUIConfig) []string {
	features := []string{}
	if web.Finance != nil {
		features = append(features, "finance")
	}
	if web.AgentRunner != nil {
		features = append(features, "agent_runner")
	}
	if web.Marketplace != nil {
		features = append(features, "marketplace")
	}
	if web.Terminal != nil {
		features = append(features, "terminal")
	}
	if web.EggyFlow != nil {
		features = append(features, "eggyflow")
	}
	return features
}

// mountSettings is the settings cards: one route pair per config section,
// models, the raw document, and the weather card's settings.
func (r webRoutes) mountSettings() {
	path, web := r.configPath, r.web
	for name, section := range configSections {
		r.mount("GET /api/config/"+name, admin, webConfigGetRoute(path, section, web))
		r.mount("POST /api/config/"+name, admin, webConfigSetRoute(path, name, section, web))
	}
	r.mount("GET /api/config/models/available", admin, newModelDiscoveryHandler(web.ModelDiscovery))
	if web.VoiceModels != nil {
		r.mount("GET /api/config/models/voice", admin, newVoiceModelsHandler(web.VoiceModels))
	}
	r.mount("DELETE /api/config/models/{alias}", admin, webModelRemoveRoute(path))
	r.mount("GET /api/config/raw", admin, rawConfigGetRoute(path))
	r.mount("POST /api/config/raw", admin, rawConfigSetRoute(path, web.Getenv, nil))
	r.mount("GET /api/config/weather", admin, weatherSettingsGetRoute(path, web))
	r.mount("POST /api/config/weather", admin, weatherSettingsSetRoute(path, web))
	r.mount("DELETE /api/config/weather/key", admin, weatherKeyClearRoute(web))
}

// mountAccounts is the accounts card and each person's chat links. Every
// write is a config mutation; the routes add only who-may-do-what and the
// live enrollment and session state.
func (r webRoutes) mountAccounts() {
	path, web := r.configPath, r.web
	r.mount("GET /api/config/accounts", admin, accountsGetRoute(path, web, r.now))
	r.mount("POST /api/config/accounts", admin, accountAddRoute(path, web, r.limiter))
	r.mount("POST /api/config/accounts/convert", admin, accountsConvertRoute(path, web))
	r.mount("PATCH /api/config/accounts/{id}", admin, accountEditRoute(path, web))
	r.mount("DELETE /api/config/accounts/{id}", admin, accountRemoveRoute(path, web))
	r.mount("POST /api/config/accounts/{id}/password", admin, accountPasswordRoute(path, web, r.limiter))
	r.mount("POST /api/config/accounts/{id}/revoke-sessions", admin, accountRevokeSessionsRoute(path, web))
	r.mountMe()
	r.mount("POST /api/config/telegram/enabled", admin, telegramEnabledRoute(path, web))
	if web.IdentityLinks != nil && web.TelegramBotUsername != "" {
		r.mount("POST /api/accounts/{id}/telegram/pairing", personal, telegramPairingCreateRoute(web.Accounts, web.IdentityLinks, web.TelegramBotUsername, cryptoRead, r.now))
	}
	r.mount("DELETE /api/accounts/{id}/telegram", personal, telegramUnlinkRoute(web.Accounts, path, web.IdentityLinks))
	if web.IdentityLinks != nil && web.DiscordLinking {
		r.mount("POST /api/accounts/{id}/discord/link", personal, discordLinkCreateRoute(web.Accounts, web.IdentityLinks, web.DiscordApplicationID, cryptoRead, r.now))
	}
	r.mount("DELETE /api/accounts/{id}/discord", personal, discordUnlinkRoute(web.Accounts, path, web.IdentityLinks))
	// The Discord card: config plus the one credential set from the panel.
	r.mount("GET /api/config/discord", admin, discordGetRoute(path, web))
	r.mount("POST /api/config/discord", admin, discordSetRoute(path, web))
	r.mount("DELETE /api/config/discord/token", admin, discordTokenClearRoute(web))
}

// mountIntegrations is MCP servers and the shared Google connection.
func (r webRoutes) mountIntegrations() {
	path, web := r.configPath, r.web
	var mcpOwnerOf func(string) string
	if web.Marketplace != nil {
		mcpOwnerOf = web.Marketplace.OwnerOf
	}
	r.mount("GET /api/config/mcp", admin, webMCPListRoute(path, mcpOwnerOf))
	r.mount("POST /api/config/mcp", admin, webMCPSetRoute(path))
	r.mount("DELETE /api/config/mcp/{name}", admin, webMCPRemoveRoute(path))
	registerMCPApprovalRoutes(r.mount, path, web.MCPPreview)
	// Starting an OAuth flow is owner-only: an anonymous visitor who could
	// reach this would bind their own account as Eggy's credential for that
	// server. The matching callback is deliberately not session-gated -- it is
	// the provider's redirect, authenticated by the state parameter it carries.
	if web.MCP != nil {
		r.mount("GET /auth/mcp/{server}", admin, webMCPLoginRoute(web.MCP))
	}
	if web.GoogleLogin != nil {
		r.mount("GET "+googleLoginPath, admin, webGoogleLoginRoute(web.GoogleLogin))
	}
	r.mount("POST /api/config/google/expected-email", admin, expectedEmailSetRoute(path))
}

// mountChat is web chat: threads, their live stream, and approvals decided
// from a chat.
func (r webRoutes) mountChat() {
	web := r.web
	r.mount("GET /api/chat/threads", personal, newThreadListHandler(web.Threads))
	if web.SlashCommands != nil {
		list := web.SlashCommands
		r.mount("GET /api/chat/commands", personal, func(w http.ResponseWriter, req *http.Request) {
			writeJSON(w, map[string]any{"commands": list(req.Context())})
		})
	}
	r.mount("POST /api/chat/threads", personal, newThreadCreateHandler(web.Threads, r.now))
	r.mount("PATCH /api/chat/threads/{id}", personal, newThreadRenameHandler(web.Threads))
	r.mount("DELETE /api/chat/threads/{id}", personal, newThreadDeleteHandler(web.Threads))
	r.mount("GET /api/chat/threads/{id}/history", personal, newThreadHistoryHandler(web.Threads, web.Memory, web.Traces))
	r.mount("GET /api/chat/threads/{id}/stream", personal, newThreadStreamHandler(web.ChatHub, web.Threads, sessionRevalidator(web, r.now)))
	r.mount("POST /api/chat/threads/{id}/send", personal, newThreadSendHandler(web.Enqueue, web.Threads))
	r.mount("POST /api/chat/threads/{id}/stop", personal, newThreadStopHandler(web.Stop, web.Threads))
	r.mount("POST /api/chat/approve", personal, newChatApproveHandler(web.Enqueue))
}

// mountAgent is how Eggy behaves for the signed-in person: tools, approvals
// and their mode, model, look, heartbeat, and the documents it reads.
func (r webRoutes) mountAgent() {
	web := r.web
	agent, mode := web.Agent, web.ApprovalMode
	r.mount("GET /api/tools", personal, newToolListHandler(web.Tools))
	r.mount("GET /api/approvals", personal, newApprovalListHandler(web.Approvals, r.now))
	r.mount("GET /api/approvals/mode", personal, newApprovalModeHandler(mode, false))
	r.mount("POST /api/approvals/mode", personal, newApprovalModeHandler(mode, true))
	r.mount("GET /api/agent", personal, newAgentHandler(agent, mode))
	r.mount("POST /api/agent/model", personal, newAgentModelHandler(agent, mode))
	r.mount("POST /api/agent/effort", personal, newAgentEffortHandler(agent, mode))
	r.mount("POST /api/agent/thinking", personal, newAgentThinkingHandler(agent, mode))
	r.mount("POST /api/agent/memory-notes", personal, newAgentMemoryNotesHandler(agent, mode))
	r.mount("POST /api/agent/theme", personal, newAgentThemeHandler(agent, mode))
	r.mount("POST /api/agent/look", personal, newAgentLookHandler(agent, mode))
	r.mount("POST /api/agent/themes", personal, newAgentThemeSaveHandler(agent, mode))
	r.mount("DELETE /api/agent/themes/{name}", personal, newAgentThemeDeleteHandler(agent, mode))
	r.mount("POST /api/agent/heartbeat", personal, newAgentHeartbeatHandler(agent, mode))
	r.mount("GET /api/context/watch", personal, newWatchGetRoute(web.Documents))
	r.mount("POST /api/context/watch", personal, newWatchSetRoute(web.Documents))
	r.mount("GET /api/context/memory", personal, newMemoryGetRoute(web.Documents))
	r.mount("POST /api/context/memory", personal, newMemorySetRoute(web.Documents))
	r.mount("GET /api/context/soul", personal, newSoulGetRoute(web.Documents))
	r.mount("POST /api/context/soul", admin, newSoulSetRoute(web.Documents))
	r.mount("GET /api/schedules", personal, newScheduleListHandler(web.Schedules))
	r.mount("DELETE /api/schedules/{id}", personal, newScheduleDeleteHandler(web.Schedules))
}

// mountFeatures is each optional capability's own routes, mounted only when
// the process has it: an absent feature has no route at all.
func (r webRoutes) mountFeatures() {
	web := r.web
	if web.Skills != nil {
		r.mount("GET /api/skills", personal, skillsListRoute(web.Skills))
		r.mount("POST /api/skills", personal, skillsCreateRoute(web.Skills))
		r.mount("GET /api/skills/{name}", personal, skillsGetRoute(web.Skills))
		r.mount("PUT /api/skills/{name}", personal, skillsUpdateRoute(web.Skills))
		r.mount("DELETE /api/skills/{name}", personal, skillsDeleteRoute(web.Skills))
	}
	if web.Finance != nil {
		r.mount("GET /api/finance/entries", personal, newFinanceListHandler(web.Finance))
		r.mount("POST /api/finance/entries", personal, newFinanceCreateHandler(web.Finance))
		r.mount("PATCH /api/finance/entries/{id}", personal, newFinanceUpdateHandler(web.Finance))
		r.mount("DELETE /api/finance/entries/{id}", personal, newFinanceDeleteHandler(web.Finance))
		r.mount("GET /api/finance/summary", personal, newFinanceSummaryHandler(web.Finance))
		r.mount("PUT /api/finance/categories/{name}", personal, newFinanceCategoryHandler(web.Finance))
	}
	if web.Weather != nil {
		r.mount("GET /api/weather", personal, newWeatherHandler(web.Weather))
	}
	if web.Marketplace != nil {
		registerMarketplaceRoutes(r.mount, web.Marketplace, r.configPath, web.Accounts)
	}
	if web.Terminal != nil {
		mountTerminalRoutes(r.mount, web, web.Terminal, sessionRevalidator(web, r.now))
	}
	if web.EggyFlow != nil {
		mountEggyFlowRoutes(r.mount, web.EggyFlow)
	}
	if web.AgentRunner != nil {
		mountAgentRunnerRoutes(r.mount, r.configPath, web.AgentRunner, web.Restarter, web.Getenv)
	}
	if web.Traces != nil {
		r.mount("GET /api/traces", personal, newTraceListHandler(web.Traces))
		r.mount("GET /api/traces/{id}", personal, newTraceDetailHandler(web.Traces))
	}
	if web.Images != nil {
		r.mount("GET /api/images/{id}", personal, newImageHandler(web.Images))
	}
}

func methodNotAllowed(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Allow", http.MethodPost)
	writeWebError(w, http.StatusMethodNotAllowed, "method not allowed")
}

func webUIHandler() http.Handler {
	return webUIHandlerFor(webui.Assets())
}

// The panel's own files are cached by what they are. Vite names everything
// under assets/ by its content, so a name never means two different files and
// those are kept for a year without revalidating. The shell that names them is
// revalidated on every open against an ETag taken once from the bundle, so a
// deploy is seen at once and an unchanged shell is a 304. Embedded files have
// no modification time, so without the ETag there was nothing to revalidate
// against. Icons and the manifest change rarely and are kept for a day.
const (
	cacheImmutable = "public, max-age=31536000, immutable"
	cacheShell     = "no-cache"
	cacheStatic    = "public, max-age=86400"
)

func webUIHandlerFor(assets fs.FS) http.Handler {
	fileServer := http.FileServer(http.FS(assets))
	shellTag := ""
	if index, err := fs.ReadFile(assets, "index.html"); err == nil {
		sum := sha256.Sum256(index)
		shellTag = `"` + hex.EncodeToString(sum[:8]) + `"`
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		appRoute := r.Method == http.MethodGet && isApplicationRoute(r.URL.Path)
		switch {
		case strings.HasPrefix(r.URL.Path, "/assets/"):
			// Only a file that exists is marked immutable: a 404 kept for a
			// year would outlive the deploy that fixed it.
			if _, err := fs.Stat(assets, strings.TrimPrefix(r.URL.Path, "/")); err == nil {
				w.Header().Set("Cache-Control", cacheImmutable)
			}
		case r.URL.Path == "/" || appRoute:
			w.Header().Set("Cache-Control", cacheShell)
			if shellTag != "" {
				w.Header().Set("ETag", shellTag)
			}
		default:
			w.Header().Set("Cache-Control", cacheStatic)
		}
		if appRoute {
			if r.URL.Path == "/auth/link" {
				// The login token rides in this page's fragment. The
				// fragment never reaches the server, but the page must not
				// be cached with it in a history entry, nor leak its URL
				// as a referrer to anything the shell loads.
				w.Header().Set("Cache-Control", "no-store")
				w.Header().Del("ETag")
				w.Header().Set("Referrer-Policy", "no-referrer")
			}
			request := r.Clone(r.Context())
			request.URL.Path = "/"
			fileServer.ServeHTTP(w, request)
			return
		}
		fileServer.ServeHTTP(w, r)
	})
}

func isApplicationRoute(path string) bool {
	if strings.HasPrefix(path, "/chat/") {
		rest := strings.TrimSuffix(strings.TrimPrefix(path, "/chat/"), "/")
		return rest != "" && !strings.Contains(rest, "/")
	}
	switch path {
	case "/home", "/home/", "/settings", "/settings/", "/traces", "/traces/", "/scheduled", "/scheduled/", "/customize", "/customize/", "/finance", "/finance/", "/extensions", "/extensions/", "/auth/link":
		return true
	default:
		return false
	}
}

func webModelRemoveRoute(configPath string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		alias := r.PathValue("alias")
		if err := config.RemoveModelAlias(configPath, alias); err != nil {
			writeConfigWriteError(w, err)
			return
		}
		writeWebResult(w, webResult{State: webSuccess, Title: "Removed model " + alias + ".", Detail: restartToApply})
	}
}

// splitList reads a comma-separated form field into a list. The web form
// carries flat strings, so a multi-valued field arrives as one of these rather
// than as JSON; empty entries are dropped so a trailing comma is not a product
// named "".

func writeWebResult(w http.ResponseWriter, result webResult) {
	body, err := json.Marshal(result)
	if err != nil {
		writeWebError(w, http.StatusInternalServerError, "failed to render response")
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(httpStatusForState(result.State))
	_, _ = w.Write(body)
}

func writeWebError(w http.ResponseWriter, status int, message string) {
	body, _ := json.Marshal(webResult{State: webError, Title: message})
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write(body)
}

// maxJSONBodyBytes bounds a JSON request body. The panel's bodies are small
// forms, so a larger one is a mistake or an attempt to exhaust memory.
const maxJSONBodyBytes = 1 << 20

// decodeJSONBody reads one JSON body into into, refusing one over
// maxJSONBodyBytes.
func decodeJSONBody(w http.ResponseWriter, r *http.Request, into any) error {
	return json.NewDecoder(http.MaxBytesReader(w, r.Body, maxJSONBodyBytes)).Decode(into)
}

// decodeStrictJSONBody is decodeJSONBody for routes that refuse any field the
// struct does not know. That is what keeps an account, an owner or a
// destination out of a body: the struct has no place for one, so sending it is
// an error rather than something quietly ignored.
func decodeStrictJSONBody(w http.ResponseWriter, r *http.Request, into any) error {
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxJSONBodyBytes))
	decoder.DisallowUnknownFields()
	return decoder.Decode(into)
}

func httpStatusForState(state string) int {
	switch state {
	case webError:
		return http.StatusBadRequest
	default:
		return http.StatusOK
	}
}
