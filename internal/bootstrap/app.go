package bootstrap

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"slices"
	"sync"
	"time"

	"github.com/nigelteosw/eggy/internal/extensions/agentrunner"
	"github.com/nigelteosw/eggy/internal/extensions/eggyflow"
	"github.com/nigelteosw/eggy/internal/extensions/terminal"

	"github.com/nigelteosw/eggy/internal/channel/telegram"
	"github.com/nigelteosw/eggy/internal/channel/webchat"
	"github.com/nigelteosw/eggy/internal/commands"
	"github.com/nigelteosw/eggy/internal/config"
	"github.com/nigelteosw/eggy/internal/core/agent"
	"github.com/nigelteosw/eggy/internal/core/events"
	"github.com/nigelteosw/eggy/internal/core/services"
	"github.com/nigelteosw/eggy/internal/core/services/repo"
	"github.com/nigelteosw/eggy/internal/core/turns"
	mcpadapter "github.com/nigelteosw/eggy/internal/mcp"
	"github.com/nigelteosw/eggy/internal/panel"
	"github.com/nigelteosw/eggy/internal/ports"
	schedulerlocal "github.com/nigelteosw/eggy/internal/schedule/local"
	sqlitestore "github.com/nigelteosw/eggy/internal/storage/sqlite"
)

// This file is App's shape and the handful of App methods thin enough to be
// pure delegation. NewApp, the composition root that wires every adapter into
// it, is in app_build.go. App's runtime behavior once constructed lives in
// events.go (event dispatch), run.go (the daemon loop and schedule tick), and
// heartbeat.go (the periodic check-in).

type AppOptions struct {
	HTTPClient       *http.Client
	TelegramBaseURL  string
	ProviderBaseURLs map[string]string
	GitHubAPIBase    string
	ConfigPath       string
	// Getenv is the daemon's environment lookup, .env included. Only the
	// config pre-flight behind /restart needs it: everything else was
	// resolved into config and secrets before NewApp was called.
	Getenv       func(string) string
	Now          func() time.Time
	Logger       *slog.Logger
	FakeAdapters bool
	// discordTransport replaces the DiscordGo client in package tests, so
	// the whole wiring -- intake, dispatch, turn, delivery -- runs over a
	// fake gateway. Unexported: it is not a supported option.
	discordTransport discordTransport
}

// maxToolStepsPerTurn is no longer a work cap. A turn that outgrows its
// context budget compacts at a checkpoint and keeps going, so this is only
// the runaway guard against a model that calls tools forever without ever
// answering.
const maxToolStepsPerTurn = 500

// App is what survives construction: the state a running daemon reads, not the
// collaborators that were needed to assemble it. Anything used only to build
// something else stays on NewApp's builder and is reachable through whatever it
// was handed to -- the agent runtime, skills service, conversation service,
// active turns, capability manifest, and approval executors all live on
// turnService or commands now, which is what owns them.
type App struct {
	config  config.Config
	store   ports.StateStore
	runtime *services.AgentRuntime
	context ports.ContextStore
	channel ports.Channel
	// agentRunner is the coding-run extension, nil unless agent_runner.enabled.
	agentRunner *agentrunner.Service
	// terminal is the terminal extension, nil unless terminal.enabled.
	terminal *terminal.Service
	// eggyFlow is the recording/transcription extension, nil unless eggyflow.enabled.
	eggyFlow    *eggyflow.Service
	chatHub     *webchat.Hub
	dispatcher  *services.Dispatcher
	httpHandler http.Handler
	loop        *agent.Loop
	// tools is the one registry the loop runs on, kept so the panel's tool
	// list and the approval executor resolve names against the same catalog a
	// turn does rather than against a second copy.
	tools       *services.ToolRegistry
	turnService *turns.Service
	// conversation records what Eggy said outside a turn, such as a reminder,
	// so the owner's next reply has the same history a turn would.
	conversation     *services.ConversationService
	commands         *commands.CommandService
	telegramControls *telegram.Control
	scheduler        *schedulerlocal.Scheduler
	approvals        *services.ApprovalService
	workspaces       *repo.WorkspaceSessions
	mcp              *mcpadapter.Manager
	database         *sqlitestore.Store
	discord          discordWiring
	accounts         panel.AccountDirectory
	now              func() time.Time
	// location is the owner's timezone, resolved once at construction. The
	// heartbeat's active-hours window is read on the owner's clock, not the
	// host's, and a deployment in UTC serving an owner elsewhere must go
	// quiet on theirs.
	location   *time.Location
	eventQueue chan events.Event
	workers    sync.WaitGroup
	readyLog   sync.Once
	// heartbeatWake carries a finished beat's next wake from the worker
	// goroutine that ran it to the daemon loop that owns the clock. Buffered
	// by one, which is always enough: one beat runs at a time and the clock
	// is not re-armed until the send lands.
	heartbeatWake chan time.Duration
	// warnedEmptyWatch keeps the empty-watch-list warning to the transition
	// into that state. A deployment that never writes a watch list would
	// otherwise log a warn line every interval forever.
	warnedEmptyWatch bool
	logger           *slog.Logger
	// restart is closed by Restart to ask the supervisor for a fresh App
	// built from the current config.yaml. A channel rather than a flag
	// because Run must notice it while parked in its select, and closed
	// rather than sent so every reader sees it once.
	restart     chan struct{}
	restartOnce sync.Once
}

// accountRecord is one account as the live account list has it.
func (a *App) accountRecord(id string) (panel.AccountRecord, bool) {
	if a.accounts != nil {
		return a.accounts.Account(id)
	}
	account, ok := a.config.Account(id)
	return accountRecord(account), ok
}

func (a *App) accountRecords() []panel.AccountRecord {
	if a.accounts != nil {
		return a.accounts.Accounts()
	}
	records := make([]panel.AccountRecord, 0, len(a.config.Principals()))
	for _, account := range a.config.Principals() {
		records = append(records, accountRecord(account))
	}
	return records
}

// ErrRestart is what Run returns when the owner asked for a restart. It is a
// request to the supervisor in cmd/eggyd, not a failure: the process stays up
// and rebuilds itself around a re-read config.
var ErrRestart = errors.New("restart requested")

// Restart asks the daemon to rebuild itself. It returns immediately, because
// the caller is usually the turn that is still owed an acknowledgement --
// Run's shutdown waits for in-flight turns, so that reply is delivered before
// anything closes.
func (a *App) Restart() {
	a.restartOnce.Do(func() { close(a.restart) })
}

// ApprovalExecutor is an alias rather than its own interface so the executor
// map bootstrap builds is the exact type turns.Options takes.
type ApprovalExecutor = turns.ApprovalExecutor

func (a *App) Handler() http.Handler { return a.httpHandler }
func (a *App) ExecuteCommand(ctx context.Context, command string) (string, bool, error) {
	return a.commands.Execute(ctx, command)
}
func (a *App) Ready() error {
	// Every account's documents are readable, creating blank ones for an
	// account that has none yet.
	for _, account := range a.accountRecords() {
		if _, err := a.context.Load(ports.WithPrincipal(context.Background(), ports.Principal{AccountID: account.ID})); err != nil {
			return err
		}
	}
	a.readyLog.Do(func() {
		alias := a.config.Agent.DefaultModel
		provider := a.config.ModelAliases[alias].Provider
		repositories := make([]string, 0, len(a.config.Repositories))
		for _, repository := range a.config.Repositories {
			repositories = append(repositories, repository.Name)
		}
		slices.Sort(repositories)
		integrations := []string{"telegram", "model_provider"}
		if len(repositories) > 0 {
			integrations = append(integrations, "github")
		}
		slices.Sort(integrations)
		a.logger.Info("agent runtime ready", "model_alias", alias, "provider", provider, "repositories", repositories, "integrations", integrations, "context_files", []string{"SOUL.md", "USER.md", "MEMORY.md"})
	})
	return nil
}

type staticModel struct{}

func (staticModel) Generate(context.Context, ports.ModelRequest) (ports.ModelResponse, error) {
	return ports.ModelResponse{Message: ports.Message{Role: ports.RoleAssistant, Content: "Eggy fake adapter ready."}}, nil
}

// configDigest fingerprints config.yaml as it is on disk. An unreadable file
// digests to the empty string, so a file that later appears counts as a change.
func configDigest(path string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}
