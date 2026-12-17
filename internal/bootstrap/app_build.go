package bootstrap

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/nigelteosw/eggy/internal/auth/connections"
	"github.com/nigelteosw/eggy/internal/channel/channelutil"
	"github.com/nigelteosw/eggy/internal/channel/router"
	"github.com/nigelteosw/eggy/internal/channel/webchat"
	"github.com/nigelteosw/eggy/internal/commands"
	"github.com/nigelteosw/eggy/internal/config"
	"github.com/nigelteosw/eggy/internal/core/agent"
	"github.com/nigelteosw/eggy/internal/core/approvals"
	"github.com/nigelteosw/eggy/internal/core/events"
	"github.com/nigelteosw/eggy/internal/core/services"
	"github.com/nigelteosw/eggy/internal/core/services/repo"
	"github.com/nigelteosw/eggy/internal/core/turns"
	"github.com/nigelteosw/eggy/internal/extensions/finance"
	"github.com/nigelteosw/eggy/internal/extensions/marketplace"
	"github.com/nigelteosw/eggy/internal/panel"
	"github.com/nigelteosw/eggy/internal/ports"
	githubadapter "github.com/nigelteosw/eggy/internal/repository/github"
	schedulerlocal "github.com/nigelteosw/eggy/internal/schedule/local"
	skillsadapter "github.com/nigelteosw/eggy/internal/skills"
	"github.com/nigelteosw/eggy/internal/subprocess/localprocess"
	"github.com/nigelteosw/eggy/internal/weather"
)

// appBuilder carries what NewApp's steps hand one another. Each step reads the
// fields earlier steps set and sets its own, so the order in NewApp is the
// dependency order; a field that only one step needs stays a local there.
type appBuilder struct {
	config  config.Config
	secrets config.Secrets
	options AppOptions
	stores  stores
	app     *App
	// startedFrom is config.yaml's digest when construction began. A restart
	// is pending once the file on disk stops matching it.
	startedFrom string

	repositories  map[string]ports.Repository
	identityLinks *identityLinkCoordinator
	telegram      telegramWiring
	credentials   *connections.Store
	asker         *approvalAsker

	// runner and repositoryAdapter exist only when a repository is configured.
	runner            *localprocess.Runner
	repositoryAdapter *githubadapter.Adapter

	activeSecrets []string
	skills        *services.SkillsService
	tracer        *services.TraceRecorder
	catalog       modelCatalog
	registry      *services.ToolRegistry
	activeTurns   *services.ActiveTurns
	executors     map[approvals.Action]ApprovalExecutor

	google       *googleAdmin
	weather      *weather.Service
	finance      *finance.Service
	marketplace  *marketplace.Service
	discovery    *modelDiscovery
	mcpAdmin     *mcpAdmin
	voiceCatalog *voiceModelCatalog
}

// NewApp wires every configured adapter into the services a running daemon
// needs. Each step below builds one capability family; what a step decides
// is commented where it decides it.
func NewApp(cfg config.Config, secrets config.Secrets, options AppOptions) (app *App, err error) {
	// Taken before anything is built, so a save during construction still
	// counts as a pending restart.
	startedFrom := configDigest(options.ConfigPath)
	options.applyDefaults()
	location, err := time.LoadLocation(cfg.Agent.Timezone)
	if err != nil {
		return nil, fmt.Errorf("load owner timezone: %w", err)
	}
	opened, err := openStores(cfg, options.Logger)
	if err != nil {
		return nil, err
	}
	b := &appBuilder{config: cfg, secrets: secrets, options: options, stores: opened, startedFrom: startedFrom}
	b.app = &App{
		config: cfg, store: opened.state, context: opened.context, database: opened.database,
		scheduler: schedulerlocal.New(opened.schedules, location), location: location,
		now: options.Now, logger: options.Logger,
		eventQueue: make(chan events.Event, 64), heartbeatWake: make(chan time.Duration, 1),
		restart: make(chan struct{}),
	}
	defer func() {
		if err != nil {
			b.closeOnFailure()
		}
	}()
	for _, step := range []func() error{
		b.initializeAccounts,
		b.wireChannels,
		b.wireRepositories,
		b.wireModels,
		b.registerCoreTools,
		b.registerIntegrationTools,
		b.wireExtensions,
		b.registerScheduleTools,
		b.wireMCP,
		b.wireLoop,
		b.wireCommands,
		b.wireTurns,
		b.wireHTTP,
	} {
		if err := step(); err != nil {
			return nil, err
		}
	}
	return b.app, nil
}

// closeOnFailure releases what a failed construction already opened. On
// success the App owns them and Run closes them.
func (b *appBuilder) closeOnFailure() {
	if b.app.mcp != nil {
		_ = b.app.mcp.Close()
	}
	_ = b.stores.database.Close()
}

// gate registers native tools through the one path a native tool takes into
// the registry: wrapped by the approval gate, whatever the mode is now.
func (b *appBuilder) gate(tools ...ports.Tool) error {
	return registerGated(b.registry, b.asker, b.app.approvals, tools...)
}

func (b *appBuilder) secretGuard() *services.SecretGuard {
	return services.NewSecretGuard(b.activeSecrets)
}

// initializeAccounts syncs the configured repository list into every
// account's runtime state. The list is the same for all of them; what is
// private is the session state that hangs off it.
func (b *appBuilder) initializeAccounts() error {
	b.app.accounts = newAccountDirectory(b.options.ConfigPath, b.config)
	b.repositories = configuredRepositories(b.config)
	for _, account := range b.config.Principals() {
		if err := initializeAccountState(b.stores.state, b.repositories, account.ID); err != nil {
			return err
		}
	}
	return nil
}

func configuredRepositories(cfg config.Config) map[string]ports.Repository {
	repositories := map[string]ports.Repository{}
	for _, configured := range cfg.Repositories {
		repositories[configured.Name] = ports.Repository{
			Name: configured.Name, CloneURL: configured.CloneURL,
			BaseBranch: configured.BaseBranch, ProtectedBranches: configured.ProtectedBranches,
		}
	}
	return repositories
}

// wireChannels builds every chat surface, the router that picks one by the
// context's destination, and the approval service that asks through it.
func (b *appBuilder) wireChannels() error {
	app, cfg := b.app, b.config
	app.chatHub = webchat.NewHub()
	// One coordinator serves every chat connection's linking tokens; it
	// exists whenever any connection could redeem one.
	if cfg.TelegramEnabled() || cfg.DiscordEnabled() {
		b.identityLinks = &identityLinkCoordinator{store: b.stores.database, configPath: b.options.ConfigPath, now: b.options.Now, logger: b.options.Logger}
	}
	var consumePairing func(context.Context, string, int64) error
	if b.identityLinks != nil && cfg.TelegramEnabled() {
		consumePairing = b.identityLinks.consumeTelegram
	}
	b.telegram = newTelegramWiring(cfg, b.secrets, b.options, app.accounts, consumePairing)
	b.credentials = openConnectionCredentials(b.stores.database, b.secrets, b.options.Logger)
	app.discord = newDiscordWiring(cfg, b.secrets, b.options, app.accounts, b.credentials, app.Enqueue, b.identityLinks)
	app.channel = router.New(b.telegram.channel, webchat.New(app.chatHub), app.discord.channel)
	app.approvals = services.NewApprovalService(b.stores.state, b.options.Now, 30*time.Minute, ports.ApprovalMode(cfg.Approvals.Mode))
	// The channel is already routed by context, so an approval asked during a
	// Telegram turn arrives in Telegram and one asked in web chat arrives there.
	b.asker = &approvalAsker{service: app.approvals, channel: app.channel}
	return nil
}

// wireRepositories builds repository inspection only when a repository is
// configured. An unconfigured capability costs nothing: no runner root on the
// volume, no adapter, and no workspace sessions for the schedule tick to reap.
func (b *appBuilder) wireRepositories() error {
	if len(b.repositories) == 0 {
		return nil
	}
	cfg, options := b.config, b.options
	allowedEnvironment := append([]string(nil), cfg.Runner.AllowedEnv...)
	allowedEnvironment = append(allowedEnvironment, "GIT_ASKPASS", "EGGY_GITHUB_TOKEN", "GIT_TERMINAL_PROMPT")
	runner, err := localprocess.New(cfg.Runner.Root, allowedEnvironment, cfg.Runner.Timeout.Value(), cfg.Runner.MaxOutputBytes)
	if err != nil {
		return err
	}
	adapter := githubadapter.New(runner, b.secrets.GitHubToken, options.GitHubAPIBase, options.HTTPClient)
	if !options.FakeAdapters {
		for name, repository := range b.repositories {
			if err := adapter.ValidateCloneAccess(context.Background(), repository); err != nil {
				return fmt.Errorf("validate repository %q: %w", name, err)
			}
		}
	}
	b.runner, b.repositoryAdapter = runner, adapter
	b.app.workspaces = repo.NewWorkspaceSessions(b.stores.state, b.stores.database, runner, adapter, newRunID, options.Now, options.Logger)
	return nil
}

// wireModels builds the secret list, the trace recorder, the model catalog
// and the runtime that chooses among it.
func (b *appBuilder) wireModels() error {
	cfg, options, database := b.config, b.options, b.stores.database
	// The same list log redaction uses, rather than a second one assembled
	// here. When this was its own list it drifted: the Google client secret and
	// the MCP OAuth client secrets were absent, so every other credential was
	// kept out of durable context and recall while those two were not.
	b.activeSecrets = b.secrets.Values()
	if b.credentials != nil {
		b.activeSecrets = append(b.activeSecrets, b.credentials.Values(connectionIDs...)...)
	}
	b.skills = services.NewSkillsService(skillsadapter.Open(b.stores.layout.Skills(), 32<<10))
	b.app.conversation = services.NewConversationService(database, 20, options.Now, options.Logger)
	// The recorder is built before the model catalog because it wraps it:
	// tracing is applied at the ports.Model boundary, so every backend --
	// including one added later -- is traced by being a model, not by anyone
	// remembering to instrument it. Switched off, this is nil, no model is
	// wrapped, and nothing downstream carries a branch for it.
	if cfg.Tracing.Active() {
		b.tracer = services.NewTraceRecorder(database, b.secretGuard(), services.TraceOptions{
			Keep:         cfg.Tracing.KeepTurns,
			Retention:    cfg.Tracing.Retention.Value(),
			MaxBodyBytes: int(cfg.Tracing.MaxBodyBytes),
			Now:          options.Now,
			Logger:       options.Logger,
		})
	}
	catalog, err := buildModelCatalog(cfg, b.secrets, options)
	if err != nil {
		return err
	}
	catalog.trace(b.tracer)
	b.catalog = catalog
	b.app.runtime = services.NewAgentRuntime(b.stores.state, cfg.Agent.DefaultModel, catalog.aliases, catalog.efforts)
	// Themes people save for everyone live in eggy.db beside the built-in
	// ones, so they outlive a redeploy.
	b.app.runtime.UseThemes(database)
	// An admin's pin of someone's model is read from the config as it is now,
	// like membership, so it applies without a restart.
	pins := accountDirectory{configPath: b.options.ConfigPath, initial: b.config}
	b.app.runtime.UseModelPins(pins.ModelPin, b.adminNames)
	// One discovery, shared by both surfaces: the panel's browse control and
	// /model available must not be able to disagree about what a provider
	// serves or about which providers opted in.
	b.discovery = newModelDiscovery(cfg, catalog.providers)
	return nil
}

// adminNames is who a refusal points a user at: the admins' display names as
// config.yaml has them now. Every refusal -- model pins, chat commands, tools
// -- reads this one source.
func (b *appBuilder) adminNames() []string {
	return accountDirectory{configPath: b.options.ConfigPath, initial: b.config}.AdminNames()
}

// registerCoreTools registers the tools every deployment has, then the
// repository tools when a repository is configured. The order is the order a
// model sees them in, so it stays fixed.
func (b *appBuilder) registerCoreTools() error {
	app, state, contextStore := b.app, b.stores.state, b.stores.context
	b.registry = services.NewToolRegistry()
	app.tools = b.registry
	b.activeTurns = services.NewActiveTurns()
	tools := []ports.Tool{
		repo.NewStatusTool(state, app.scheduler),
		services.NewCurrentTimeTool(b.options.Now, app.location, b.config.Agent.Timezone),
		services.NewRecallConversationTool(b.stores.database, b.secretGuard()),
	}
	tools = append(tools, services.NewContextTools(contextStore, b.secretGuard(), b.adminNames)...)
	tools = append(tools, services.NewHeartbeatTools(contextStore, b.secretGuard())...)
	tools = append(tools, services.NewScheduleDeliverTool())
	tools = append(tools, services.NewSkillTools(b.skills)...)
	if err := b.gate(tools...); err != nil {
		return err
	}
	if b.repositoryAdapter != nil {
		if err := b.registerRepositoryTools(); err != nil {
			return err
		}
	}
	return b.gate(b.telegram.tools()...)
}

func (b *appBuilder) registerRepositoryTools() error {
	state, adapter := b.stores.state, b.repositoryAdapter
	if err := b.gate(repo.NewRepositoryTools(state)...); err != nil {
		return err
	}
	if err := b.gate(repo.NewRepositoryMetadataTools(state, adapter)...); err != nil {
		return err
	}
	if err := b.gate(b.app.workspaces.Tools()...); err != nil {
		return err
	}
	// The core-owned primitives go last: the registry rejects duplicates, so
	// an adapter that tries to shadow a primitive fails bootstrap rather than
	// silently winning. MCP tools arrive later as a live provider, where the
	// same invariant holds because a registered tool always wins the name.
	return b.gate(repo.NewPrimitiveTools(b.app.workspaces, adapter)...)
}

// registerIntegrationTools registers Google, web search, weather and finance.
// Each registers nothing when unconfigured, and so costs no schema bytes.
func (b *appBuilder) registerIntegrationTools() error {
	cfg, options := b.config, b.options
	// One grant, several products, registered like any other core tool.
	// Unlike MCP these are not a live provider: the tool set is decided by
	// config.products at startup and does not change when a login completes --
	// only whether a call succeeds does.
	googleAuth, googleWorkspace, err := newGoogleWorkspace(cfg, b.secrets, options, b.stores.auth)
	if err != nil {
		return err
	}
	b.google = newGoogleAdmin(googleAuth)
	// Approvals bind the shared connection's generation, so reconnecting
	// Google as anyone invalidates what was approved against the previous
	// identity.
	b.app.approvals.BindGeneration(b.google.generation())
	googleTools, err := googleClassifiedTools(googleWorkspace, cfg.Google, options.Now)
	if err != nil {
		return err
	}
	if err := b.gate(googleTools...); err != nil {
		return err
	}
	if err := b.gate(newTavilyTools(cfg, b.secrets, options)...); err != nil {
		return err
	}
	// The home page's weather, and the read-only tool that lets a turn say
	// "take an umbrella". One shared service, so the tool and Home read the
	// same cached report.
	b.weather = newWeather(cfg, b.credentials, options)
	if err := b.gate(weather.NewTool(b.weather)); err != nil {
		return err
	}
	// The finance extension: nil service and no tools unless finance.enabled,
	// so an owner who does not track spending pays no schema bytes and no route.
	financeService, financeTools, err := newFinance(cfg, b.stores.database, b.app.location, options.Now)
	if err != nil {
		return err
	}
	b.finance = financeService
	return b.gate(financeTools...)
}

// wireExtensions builds the marketplace, the agent runner and the terminal.
// Each is nil, with no route, tool, worker or store access, unless enabled.
func (b *appBuilder) wireExtensions() error {
	cfg, app, layout := b.config, b.app, b.stores.layout
	// The marketplace reads its sources from config on every call.
	marketplaceService, err := newMarketplace(cfg, b.options.ConfigPath, b.stores.database, b.skills, b.options.Now)
	if err != nil {
		return err
	}
	b.marketplace = marketplaceService
	// One sandbox check for every extension that runs commands in it.
	box := setupSandbox(cfg, layout)
	// The agent runner's coding tools never reach this registry; they belong
	// to the run's own loop. What registers here is the owner-facing tool.
	runner, runnerTools, err := newAgentRunner(cfg, b.secrets, b.stores.database, b.stores.auth, b.catalog.targets, layout, app.channel, box, b.options.Now)
	if err != nil {
		return err
	}
	if err := b.gate(runnerTools...); err != nil {
		return err
	}
	app.agentRunner = runner
	// The terminal has no tool: a terminal is the owner's, never the model's.
	app.terminal, err = newTerminal(cfg, b.secrets, layout, box, runner)
	if err != nil {
		return err
	}
	b.voiceCatalog = newVoiceModelCatalog(cfg, b.secrets, b.options)
	// EggyFlow is an extension, not a model tool. Enabled, it registers its
	// routes, starts one worker in Run and reads the one SQLite store.
	app.eggyFlow, _, err = newEggyFlow(cfg, b.secrets, b.stores.database, layout, b.options, app.runtime, b.catalog)
	return err
}

func (b *appBuilder) registerScheduleTools() error {
	return b.gate(services.NewScheduleTools(b.app.scheduler, b.options.Now, newRunID, b.app.location)...)
}

// wireMCP connects the configured MCP servers and offers their tools to the
// registry as a live provider rather than a fixed list.
func (b *appBuilder) wireMCP() error {
	manager, err := newMCPManager(context.Background(), b.config, b.secrets, b.options, b.stores.auth)
	if err != nil {
		return err
	}
	b.app.mcp = manager
	b.mcpAdmin = newMCPAdmin(manager)
	if manager == nil {
		return nil
	}
	// The catalog is read per turn rather than copied, so a reconnected
	// server, a reloaded catalog, or a logout changes the tools the next turn
	// sees without restarting the process. It is a provider on the one
	// registry rather than a second source on the loop: MCP supplies tools, it
	// does not modify the agent.
	//
	// The gate is applied inside the provider rather than once here, because
	// the catalog is rebuilt on every reconnect: a gate applied to the tools
	// that existed at startup would silently come off the moment a server
	// reconnected.
	//
	// Every tool is wrapped, not just the configured ones. The mode is durable
	// runtime state that changes without a restart, so a tool left unwrapped
	// because nothing gated it in normal mode would still be unwrapped when the
	// owner switched to strict -- and strict's promise is that no call runs
	// unapproved. The rule is what keeps normal mode on the server's own
	// require_approval: an unlisted tool answers "not gated" there and runs
	// inline exactly as it did unwrapped, without Eggy guessing what a remote
	// call does.
	notGated := func(json.RawMessage) bool { return false }
	b.registry.AddProvider("mcp", func() []ports.Tool {
		tools := manager.Tools()
		for index, tool := range tools {
			rule := services.ApprovalRule{}
			if !manager.RequiresApproval(tool.Definition().Name) {
				rule.Gated = notGated
			}
			tools[index] = services.NewApprovalGatedToolIf(tool, b.asker, b.app.approvals, rule)
		}
		return tools
	})
	return nil
}

// wireLoop builds the one agent loop every turn runs on, and the executor
// that runs a tool call once it is approved.
func (b *appBuilder) wireLoop() error {
	// Registered unconditionally, because every native tool carries a gate
	// that strict mode can close: there is no configuration under which an
	// approved tool call cannot arrive, so there is none under which the
	// executor may be missing.
	b.executors = map[approvals.Action]ApprovalExecutor{
		services.ApprovalToolCall: services.NewApprovalToolExecutor(b.registry, b.app.approvals),
	}
	// One context budget for one loop: a turn compacts at a checkpoint rather
	// than ending because it did a lot of work.
	b.app.loop = agent.NewSelectedLoop(b.catalog.targets, b.registry, agent.ContextPolicy{
		BudgetChars:        96000,
		RecentSteps:        16,
		OutputExcerptChars: 8192,
		RequestChars:       320000,
		ReserveChars:       16000,
		MaxSteps:           maxToolStepsPerTurn,
	})
	return nil
}

// wireCommands builds the command service behind /commands and the panel's
// actions, then the tools that are views onto it.
func (b *appBuilder) wireCommands() error {
	app, cfg, options := b.app, b.config, b.options
	app.commands = commands.New(commands.Options{
		AdminNames:     b.adminNames,
		Code:           codeRunnerFor(app.agentRunner),
		Marketplace:    commandsMarketplaceFor(b.marketplace),
		Skills:         b.skills,
		ConfigPath:     options.ConfigPath,
		MCP:            b.mcpAdmin.commandsView(),
		Google:         b.google.commandsView(),
		Turns:          b.activeTurns,
		Store:          b.stores.state,
		Approvals:      app.approvals,
		Conversation:   app.conversation,
		Restarter:      app,
		RestartPending: b.restartPending,
		Getenv:         options.Getenv,
		AgentRuntime:   app.runtime,
		Soul:           b.stores.context,
		// The same cadence the prompt's heartbeat line describes, so /heartbeat
		// and the agent cannot disagree about when check-ins run.
		HeartbeatCadence: heartbeatCadence(cfg),
		DefaultModel:     cfg.Agent.DefaultModel,
		ModelAliases:     b.catalog.aliases,
		ModelDiscovery:   b.discovery,
		PublicBaseURL:    cfg.Server.PublicBaseURL,
		WebLoginLink:     app.webLoginLinkMinter(b.stores.database, options.ConfigPath),
		Now:              options.Now,
	})
	// settings is the agent-facing half of /model, /mode and /heartbeat,
	// registered here because it is a view onto the command service above
	// rather than a collaborator of its own.
	if err := b.gate(app.commands.SettingsTool()); err != nil {
		return err
	}
	if err := b.registerImageTool(); err != nil {
		return err
	}
	app.telegramControls = b.telegram.controls(app.commands, options.Now)
	return nil
}

// registerImageTool registers generate_image only once an image model is
// chosen. It draws through the same traced adapter a turn on that alias would.
func (b *appBuilder) registerImageTool() error {
	alias := b.config.Agent.ImageModel
	if alias == "" {
		return nil
	}
	target := b.catalog.targets[alias]
	return b.gate(services.NewGenerateImageTool(services.ImageTarget{
		Alias: alias, Model: target.Model, ModelID: target.ModelID, ProviderRouting: target.ProviderRouting,
		Output:      func(ctx context.Context) []ports.Modality { return b.discovery.ImageOutput(ctx, alias) },
		RecordUsage: b.app.runtime.RecordUsage,
	}))
}

func (b *appBuilder) restartPending() bool {
	return configDigest(b.options.ConfigPath) != b.startedFrom
}

// wireTurns builds the turn orchestrator and the dispatcher that feeds it.
// Bootstrap's remaining job for a turn is to route an event type to the right
// entry point; everything the turn itself does lives in internal/core/turns.
func (b *appBuilder) wireTurns() error {
	app, database := b.app, b.stores.database
	app.turnService = turns.New(turns.Options{
		Commands: app.commands, Registry: b.activeTurns, Conversation: app.conversation,
		Context: b.stores.context, Store: b.stores.state, Runtime: app.runtime,
		Skills: b.skills, Loop: app.loop, Channel: app.channel,
		Threads: database, Approvals: app.approvals, Executors: b.executors,
		Presenter: channelutil.Presenter{Channel: app.channel},
		Traces:    b.tracer,
		// The one discovery also answers whether the active model can see
		// images, so the panel and the turn path cannot disagree.
		PartSupport: b.discovery.SupportsPart,
		// And whether it draws. A drawn image is kept under the turn's trace,
		// so the tracing retention setting decides how long it lasts.
		ImageOutput: b.discovery.ImageOutput,
		Images:      database,
		Manifest:    b.capabilityManifest(),
		Logger:      app.logger, Now: app.now,
		// The owner's timezone, not the scheduler's quiet-hours one: this is
		// what renders the turn's trusted temporal context.
		Location: app.location, Timezone: b.config.Agent.Timezone,
	})
	handle := app.processEvent
	app.dispatcher = services.NewDispatcher(func(id string) (bool, bool) {
		account, ok := app.accounts.Account(id)
		return ok, ok && account.Admin
	}, b.stores.state, map[events.Type]services.EventHandler{
		events.TypeControl: handle, events.TypeMessage: handle, events.TypeApproval: handle,
		events.TypeSchedule: handle, events.TypeScheduledMessage: handle,
	})
	return nil
}

// capabilityManifest is what the prompt says about this deployment. Its tool
// list is left empty: each turn fills it from the tools that turn actually
// runs on, which a list taken here could only disagree with.
func (b *appBuilder) capabilityManifest() agent.CapabilityManifest {
	return agent.CapabilityManifest{
		SelfRepository: selfRepository(b.config),
		Runtime:        runtimeLines(b.config),
		Heartbeat:      heartbeatLine(b.config),
	}
}

// selfRepository names the configured repository holding Eggy's own source,
// or nothing.
func selfRepository(cfg config.Config) string {
	for _, configured := range cfg.Repositories {
		if configured.Self {
			return configured.Name
		}
	}
	return ""
}

// wireHTTP builds the panel and the routes in front of it, then tells
// Telegram which commands to suggest.
func (b *appBuilder) wireHTTP() error {
	app, cfg := b.app, b.config
	webConfig, err := b.webConfig()
	if err != nil {
		return err
	}
	app.httpHandler = panel.NewHTTPHandler(panel.Routes{
		Ready: app.Ready, TelegramPath: cfg.Server.TelegramWebhookPath,
		Telegram:       b.telegram.webhook(cfg, b.secrets, app.Enqueue),
		MCPCallback:    mcpCallbackHandler(app.mcp),
		GoogleCallback: b.google.callbackRoute(),
		Web:            panel.NewWebHandler(b.options.ConfigPath, webConfig),
	})
	b.telegram.registerCommands(context.Background(), app.logger, app.commands)
	return nil
}

// webConfig is everything the panel serves, as views onto the services
// already built. It builds nothing of its own.
func (b *appBuilder) webConfig() (panel.WebUIConfig, error) {
	app, cfg, database := b.app, b.config, b.stores.database
	passwordAccountID, environmentAlias, environmentHash, err := loginConfig(cfg, b.secrets)
	if err != nil {
		return panel.WebUIConfig{}, err
	}
	webConfig := panel.WebUIConfig{
		Now:            b.options.Now,
		RestartPending: b.restartPending,
		Skills:         b.skills,
		SlashCommands:  app.commands.Suggestions,
		ChatHub:        app.chatHub, Enqueue: app.Enqueue, Stop: b.activeTurns.Stop, Memory: database, Threads: database,
		Auth: database, Sessions: database, Accounts: app.accounts,
		PasswordAccountID: passwordAccountID, EnvironmentAlias: environmentAlias, EnvironmentPasswordHash: environmentHash,
		InitializeAccount: func(id string) error {
			return initializeAccountState(b.stores.state, b.repositories, id)
		},
		PublicBaseURL:        cfg.Server.PublicBaseURL,
		MCP:                  b.mcpAdmin.webView(),
		MCPPreview:           b.mcpAdmin.previewView(),
		Tools:                b.registry,
		Schedules:            app.scheduler,
		Documents:            b.stores.context,
		Approvals:            app.approvals,
		ApprovalMode:         app.approvals,
		Agent:                app.runtime,
		ModelDiscovery:       b.discovery,
		GoogleActions:        googleActionCatalog(),
		GoogleConnection:     b.google.webView(),
		GoogleLogin:          b.google.loginView(),
		Restarter:            app,
		Getenv:               b.options.Getenv,
		TrustedProxyHops:     cfg.Server.TrustedProxyHops,
		TelegramBotUsername:  b.telegram.botUsername,
		Weather:              b.weather,
		DiscordLinking:       cfg.DiscordEnabled(),
		DiscordRunning:       app.discord.running(),
		DiscordApplicationID: cfg.Discord.ApplicationID,
	}
	if b.voiceCatalog != nil {
		webConfig.VoiceModels = b.voiceCatalog
	}
	b.addOptionalWebFeatures(&webConfig)
	return webConfig, nil
}

// addOptionalWebFeatures sets each optional panel feature only when its
// service exists. A nil pointer boxed into the panel's interface would compare
// non-nil, so the panel would mount its routes and list the feature.
func (b *appBuilder) addOptionalWebFeatures(webConfig *panel.WebUIConfig) {
	app, database := b.app, b.stores.database
	// The panel reads traces through the same nil the recorder already
	// decided, so the read side and the write side cannot disagree about
	// whether this deployment traces.
	if b.tracer != nil {
		webConfig.Traces, webConfig.Images = database, database
	}
	if b.identityLinks != nil {
		webConfig.IdentityLinks = b.identityLinks
	}
	if b.credentials != nil {
		webConfig.Connections = b.credentials
	}
	if b.finance != nil {
		webConfig.Finance = b.finance
	}
	if b.marketplace != nil {
		webConfig.Marketplace = panelMarketplace{svc: b.marketplace}
	}
	if app.agentRunner != nil {
		webConfig.AgentRunner = panelAgentRunner{service: app.agentRunner}
	}
	if app.terminal != nil {
		webConfig.Terminal = panelTerminal{svc: app.terminal}
	}
	if app.eggyFlow != nil {
		webConfig.EggyFlow = app.eggyFlow
	}
}
