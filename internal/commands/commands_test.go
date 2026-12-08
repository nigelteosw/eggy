package commands

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nigelteosw/eggy/internal/ports"
)

type fakeTurns struct{ stopped bool }

func (f *fakeTurns) Stop(context.Context) bool {
	f.stopped = true
	return true
}

type fakeModels struct {
	selected  string
	heartbeat bool
	hideNotes bool
	theme     string
	look      ports.LookChange
}

func (f *fakeModels) Theme(context.Context) (string, error) { return f.theme, nil }
func (f *fakeModels) SetTheme(_ context.Context, theme string) error {
	f.theme = theme
	return nil
}
func (f *fakeModels) Look(context.Context) (ports.LookView, error) {
	view := ports.LookView{Look: "eggshell", TextFont: "Geist", CodeFont: "JetBrains Mono"}
	if f.look.Look != nil {
		view.Look = *f.look.Look
	}
	if f.look.Custom != nil {
		view.Look, view.Overrides, view.HasCustom = "custom", *f.look.Custom, true
	}
	if f.look.TextFont != nil {
		view.TextFont = *f.look.TextFont
	}
	return view, nil
}
func (f *fakeModels) SetLook(_ context.Context, change ports.LookChange) error {
	f.look = change
	return nil
}

func (*fakeModels) ReasoningEfforts(string) []string                    { return nil }
func (*fakeModels) ReasoningEffort(context.Context) (string, error)     { return "", nil }
func (*fakeModels) SelectReasoningEffort(context.Context, string) error { return nil }
func (*fakeModels) ShowThinking(context.Context) (bool, error)          { return true, nil }
func (*fakeModels) SetShowThinking(context.Context, bool) error         { return nil }
func (f *fakeModels) ShowMemoryNotes(context.Context) (bool, error)     { return !f.hideNotes, nil }
func (f *fakeModels) SetShowMemoryNotes(_ context.Context, show bool) error {
	f.hideNotes = !show
	return nil
}

func (f *fakeModels) Heartbeat(context.Context) (bool, error) { return f.heartbeat, nil }
func (f *fakeModels) SetHeartbeat(_ context.Context, on bool) error {
	f.heartbeat = on
	return nil
}

func (f *fakeModels) SelectedModel(context.Context) (string, error) { return f.selected, nil }
func (f *fakeModels) SelectModel(_ context.Context, alias string) error {
	f.selected = alias
	return nil
}

// The command surface stays small and enumerated. /mcp and /google are the
// administration commands, and they are here because what they reach lives on
// the Eggy runtime -- an owner on a phone has no other way to authorize a
// server or a Google grant.
func TestTelegramCommandsAreAdvertised(t *testing.T) {
	names := func(list []Suggestion) string {
		out := []string{}
		for _, s := range list {
			out = append(out, s.Name)
		}
		return strings.Join(out, " ")
	}
	off := names(New(Options{}).Suggestions(t.Context()))
	if strings.Contains(off, "code") || strings.Contains(off, "plugin") {
		t.Fatalf("extensions that are off are offered: %s", off)
	}
	on := New(Options{Code: &fakeCode{}, Marketplace: &fakeMarketplace{}, Skills: fakeSkillList{
		{Name: "pdf-tools", Description: "Read PDFs"}, {Name: "off", Disabled: true}, {Name: "bad", Invalid: "x"},
	}})
	got := on.Suggestions(t.Context())
	all := names(got)
	for _, want := range []string{"plugin", "code", "pdf-tools"} {
		if !strings.Contains(all, want) {
			t.Fatalf("%s missing: %s", want, all)
		}
	}
	if strings.Contains(all, "off") || strings.Contains(all, "bad") {
		t.Fatalf("disabled or invalid skill offered: %s", all)
	}
	if menu := names(TelegramMenu(got)); !strings.Contains(menu, "pdf_tools") || strings.Contains(menu, "pdf-tools") {
		t.Fatalf("telegram menu = %s", menu)
	}
	// /<skill> goes to the model, in either spelling.
	for _, input := range []string{"/pdf-tools read this", "/pdf_tools"} {
		if _, handled, _ := on.Execute(t.Context(), input); handled {
			t.Fatalf("%s was handled as a command", input)
		}
	}
	if _, handled, _ := on.Execute(t.Context(), "/off"); !handled {
		t.Fatal("a disabled skill reached the model")
	}
}

type fakeSkillList []ports.SkillSummary

func (f fakeSkillList) List(context.Context) ([]ports.SkillSummary, error) { return f, nil }

func TestUnknownSlashCommandGetsHelpAndProseFallsThrough(t *testing.T) {
	service := New(Options{})
	if output, handled, err := service.Execute(context.Background(), "hello"); err != nil || handled || output != "" {
		t.Fatalf("prose output=%q handled=%v err=%v", output, handled, err)
	}
	output, handled, err := service.Execute(context.Background(), "/repositories")
	if err != nil || !handled || !strings.Contains(output, "/help") {
		t.Fatalf("command output=%q handled=%v err=%v", output, handled, err)
	}
}

func TestMenuDoesNotRepeatWhatItsButtonsSay(t *testing.T) {
	// The menu's buttons already name every control; a footer that lists the
	// same commands again under the buttons is noise on a phone screen.
	service := New(Options{})
	output, _, err := service.Execute(context.Background(), "/menu")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(output, "Telegram provides buttons") {
		t.Fatalf("menu repeats its controls: %q", output)
	}
}

func TestStartGreetsTheOwnerInsteadOfCallingItUnknown(t *testing.T) {
	// Telegram sends a bare /start the first time anyone opens the bot. It is
	// the first thing a new owner sends, so it gets a welcome, not an error.
	service := New(Options{})
	output, handled, err := service.Execute(context.Background(), "/start")
	if err != nil || !handled {
		t.Fatalf("output=%q handled=%v err=%v", output, handled, err)
	}
	if strings.Contains(output, "Unknown command") || !strings.Contains(output, "/menu") || !strings.Contains(output, "/web") {
		t.Fatalf("welcome=%q", output)
	}
}

func TestStopAndModelDispatchDirectly(t *testing.T) {
	turns := &fakeTurns{}
	models := &fakeModels{selected: "fast"}
	service := New(Options{Turns: turns, AgentRuntime: models, DefaultModel: "fast", ModelAliases: []string{"fast", "smart"}})
	if _, handled, err := service.Execute(context.Background(), "/stop"); err != nil || !handled || !turns.stopped {
		t.Fatalf("handled=%v stopped=%v err=%v", handled, turns.stopped, err)
	}
	if output, handled, err := service.Execute(context.Background(), "/model smart"); err != nil || !handled || output != "Model set to smart." || models.selected != "smart" {
		t.Fatalf("output=%q handled=%v selected=%q err=%v", output, handled, models.selected, err)
	}
}

type fakeApprovalGate struct {
	mode  ports.ApprovalMode
	saved []ports.ApprovalMode
}

func (g *fakeApprovalGate) Mode(context.Context) (ports.ApprovalMode, error) {
	if g.mode == "" {
		return ports.ModeNormal, nil
	}
	return g.mode, nil
}

func (g *fakeApprovalGate) SetMode(_ context.Context, mode ports.ApprovalMode) error {
	g.mode = mode
	g.saved = append(g.saved, mode)
	return nil
}

// Bare /mode reports without changing anything. With three modes, a toggle
// that advanced to whichever came next would be a way to reach auto without
// having asked for it.
func TestModeCommandReportsAndSets(t *testing.T) {
	gate := &fakeApprovalGate{}
	service := New(Options{Approvals: gate})
	output, handled, err := service.Execute(context.Background(), "/mode")
	if err != nil || !handled {
		t.Fatalf("handled=%v err=%v", handled, err)
	}
	if !strings.HasPrefix(output, "When I ask: Read.") || len(gate.saved) != 0 {
		t.Fatalf("a bare /mode changed something: output=%q saved=%v", output, gate.saved)
	}

	output, _, err = service.Execute(context.Background(), "/mode strict")
	if err != nil {
		t.Fatal(err)
	}
	if gate.mode != ports.ModeStrict || !strings.HasPrefix(output, "When I ask: Manual.") {
		t.Fatalf("mode=%q output=%q", gate.mode, output)
	}

	// An unrecognized mode changes nothing and says what the three are, rather
	// than falling back to one of them.
	output, _, err = service.Execute(context.Background(), "/mode readonly")
	if err != nil {
		t.Fatal(err)
	}
	if gate.mode != ports.ModeStrict || !strings.Contains(output, "/mode strict") {
		t.Fatalf("mode=%q output=%q", gate.mode, output)
	}
	if len(gate.saved) != 1 {
		t.Fatalf("expected one write, got %v", gate.saved)
	}
}

type fakeRestarter struct{ restarts int }

func (f *fakeRestarter) Restart() { f.restarts++ }

func restartEnv(key string) string {
	if key == "DEEPSEEK_API_KEY" {
		return "test-key"
	}
	return ""
}

// /restart is the chat-side answer to "restart Eggy for this to take effect",
// so it must actually reach the supervisor rather than only saying it did.
func TestRestartCommandAsksTheDaemonToRebuild(t *testing.T) {
	restarter := &fakeRestarter{}
	service := New(Options{ConfigPath: mcpTestConfig(t), Restarter: restarter, Getenv: restartEnv})
	output := run(t, service, "/restart")
	if restarter.restarts != 1 {
		t.Fatalf("restarts=%d", restarter.restarts)
	}
	if !strings.Contains(output, "Restarting") {
		t.Fatalf("output=%q", output)
	}
}

// The pre-flight is the point of the command being safe to fire from a phone:
// a config that would not load sends the daemon to safe mode, where Telegram
// is gone. Refusing keeps the working Eggy and reports why.
func TestRestartRefusesAConfigThatWouldNotLoad(t *testing.T) {
	restarter := &fakeRestarter{}
	path := mcpTestConfig(t)
	if err := os.WriteFile(path, []byte("agent:\n  default_model: \"missing\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	service := New(Options{ConfigPath: path, Restarter: restarter, Getenv: restartEnv})
	output := run(t, service, "/restart")
	if restarter.restarts != 0 {
		t.Fatalf("restarted into a broken config: restarts=%d", restarter.restarts)
	}
	if !strings.Contains(output, "Not restarting") {
		t.Fatalf("output=%q", output)
	}
}

// With three modes, silence no longer identifies one state, so /status names
// whichever is in force -- and still calls out the bypass as the one worth
// noticing.
func TestStatusReportsTheApprovalMode(t *testing.T) {
	gate := &fakeApprovalGate{}
	service := New(Options{Approvals: gate})
	output, _, err := service.Execute(context.Background(), "/status")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(output, "Read") {
		t.Fatalf("status did not name the mode: %q", output)
	}
	gate.mode = ports.ModeAuto
	output, _, err = service.Execute(context.Background(), "/status")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(output, "Auto") || !strings.Contains(output, "/mode normal") {
		t.Fatalf("status did not report the bypass or the way out: %q", output)
	}
}

type fakeDiscovery struct {
	providers []string
	models    []ports.CatalogModel
	err       error
	asked     string
}

func (d *fakeDiscovery) DiscoverableProviders() []string { return d.providers }

func (d *fakeDiscovery) DiscoverModels(_ context.Context, provider string) ([]ports.CatalogModel, error) {
	d.asked = provider
	return d.models, d.err
}

func modelBrowseService(t *testing.T, discovery ModelDiscoverer, aliases []string) (*CommandService, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(browsableConfig()), 0o600); err != nil {
		t.Fatal(err)
	}
	return New(Options{
		ConfigPath: path, AgentRuntime: &fakeModels{selected: "fast"}, DefaultModel: "fast",
		ModelAliases: aliases, ModelDiscovery: discovery,
	}), path
}

func TestModelAvailableListsAndFiltersACatalog(t *testing.T) {
	discovery := &fakeDiscovery{
		providers: []string{"openrouter"},
		models: []ports.CatalogModel{
			{ID: "anthropic/claude-sonnet-5", Reasoning: &ports.CatalogReasoning{Efforts: []string{"high", "low"}}}, {ID: "openai/gpt-5"}, {ID: "meta-llama/llama-4"},
		},
	}
	service, _ := modelBrowseService(t, discovery, []string{"fast"})

	output, handled, err := service.Execute(context.Background(), "/model available openrouter")
	if err != nil || !handled || discovery.asked != "openrouter" {
		t.Fatalf("output=%q handled=%v asked=%q err=%v", output, handled, discovery.asked, err)
	}
	for _, want := range []string{"anthropic/claude-sonnet-5  (efforts: high,low)", "openai/gpt-5", "/model add"} {
		if !strings.Contains(output, want) {
			t.Fatalf("output missing %q:\n%s", want, output)
		}
	}

	filtered, _, err := service.Execute(context.Background(), "/model available openrouter gpt")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(filtered, "openai/gpt-5") || strings.Contains(filtered, "claude-sonnet-5") {
		t.Fatalf("filtered output:\n%s", filtered)
	}
}

// Browsing must never look like selecting: a provider that will not answer is
// a credential or an outage, and the owner needs to be told which.
func TestModelAvailableReportsProviderFailure(t *testing.T) {
	service, _ := modelBrowseService(t, &fakeDiscovery{providers: []string{"openrouter"}, err: errors.New("provider authentication failed (HTTP 401)")}, []string{"fast"})
	output, _, err := service.Execute(context.Background(), "/model available openrouter")
	if err != nil || !strings.Contains(output, "authentication failed") {
		t.Fatalf("output=%q err=%v", output, err)
	}
}

func TestModelAddWritesAnAliasAndAsksForARestart(t *testing.T) {
	service, path := modelBrowseService(t, &fakeDiscovery{providers: []string{"openrouter"}}, []string{"fast"})
	output, handled, err := service.Execute(context.Background(), "/model add sonnet openrouter anthropic/claude-sonnet-5")
	if err != nil || !handled {
		t.Fatalf("output=%q handled=%v err=%v", output, handled, err)
	}
	if !strings.Contains(output, "/restart") {
		t.Fatalf("output must point at /restart:\n%s", output)
	}
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), "anthropic/claude-sonnet-5") {
		t.Fatalf("alias was not written:\n%s", body)
	}
	// Routing keys follow the positional words and land in the alias's
	// openrouter block.
	output, _, err = service.Execute(context.Background(), "/model add routed openrouter anthropic/claude-sonnet-5 low,high openrouter_order=anthropic,amazon-bedrock openrouter_sort=price openrouter_allow_fallbacks=false")
	if err != nil || !strings.Contains(output, "Added **routed**") {
		t.Fatalf("output=%q err=%v", output, err)
	}
	body, _ = os.ReadFile(path)
	for _, want := range []string{"order:", "- anthropic", "- amazon-bedrock", "sort: price", "allow_fallbacks: false"} {
		if !strings.Contains(string(body), want) {
			t.Fatalf("routing %q was not written:\n%s", want, body)
		}
	}
	if unknown, _, _ := service.Execute(context.Background(), "/model add x openrouter m openrouter_colour=blue"); !strings.Contains(unknown, "unknown field") {
		t.Fatalf("output=%q, want an unknown-field rejection", unknown)
	}
	// A rejected write must say so rather than report success.
	rejected, _, err := service.Execute(context.Background(), "/model add nope missing anthropic/claude-sonnet-5")
	if err != nil || !strings.Contains(rejected, "Could not add nope") {
		t.Fatalf("output=%q err=%v", rejected, err)
	}
}

// /model has one grammar: its subcommand words are never aliases, so a new
// alias may not take one, and /model effort always means the setting.
func TestModelSubcommandWordsAreReserved(t *testing.T) {
	service, _ := modelBrowseService(t, &fakeDiscovery{providers: []string{"openrouter"}}, []string{"fast"})
	for _, word := range []string{"effort", "thinking", "add", "default"} {
		output, _, err := service.Execute(context.Background(), "/model add "+word+" openrouter some/model")
		if err != nil || !strings.Contains(output, "Could not add "+word) {
			t.Fatalf("%s: output=%q err=%v", word, output, err)
		}
	}
}

func TestModelProvidersSaysWhichCanBeBrowsed(t *testing.T) {
	service, _ := modelBrowseService(t, &fakeDiscovery{providers: []string{"openrouter"}}, []string{"fast"})
	output, _, err := service.Execute(context.Background(), "/model providers")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(output, "openrouter (browsable") || !strings.Contains(output, "quiet (cannot be browsed)") {
		t.Fatalf("output:\n%s", output)
	}
}

func browsableConfig() string {
	return `server:
  listen: ":8080"
  public_base_url: "https://eggy.example"
data_dir: "./data"
owner:
  id: "12345"
agent:
  default_model: "fast"
  timezone: "UTC"
providers:
  openrouter:
    adapter: "openai_compatible"
    base_url: "https://openrouter.ai/api/v1"
    api_key_env: "OPENROUTER_API_KEY"
  quiet:
    adapter: "openai_compatible"
    base_url: "https://api.example/v1"
    api_key_env: "QUIET_API_KEY"
    discover_models: false
models:
  fast:
    provider: "openrouter"
    model: "openai/gpt-5"
runner:
  root: "./data/work"
`
}

// Without an address there is nothing to send, and saying so beats sending a
// link to nowhere.
func TestWebCommandWithoutAPublicAddress(t *testing.T) {
	reply, handled, err := New(Options{}).Execute(context.Background(), "/web")
	if err != nil || !handled || !strings.Contains(reply, "public_base_url") {
		t.Fatalf("reply=%q handled=%v err=%v", reply, handled, err)
	}
}

func TestWebCommandWithoutAMinterSendsTheBareAddress(t *testing.T) {
	reply, _, err := New(Options{PublicBaseURL: "https://eggy.test"}).Execute(WithWebLoginSender(context.Background(), "123"), "/web")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(reply, "/auth/link") || !strings.Contains(reply, "https://eggy.test") || !strings.Contains(reply, "username and password") {
		t.Fatalf("reply=%q", reply)
	}
}

type fakeSoul struct{ soul string }

func (f fakeSoul) Load(context.Context) (ports.AgentContext, error) {
	return ports.AgentContext{Soul: f.soul}, nil
}

func TestSoulCommandShowsTheSoulAndHowToChangeIt(t *testing.T) {
	service := New(Options{Soul: fakeSoul{soul: "# Eggy Soul\n\nTerse.\n"}})
	reply, handled, err := service.Execute(context.Background(), "/soul")
	if err != nil || !handled || !strings.Contains(reply, "Terse.") || !strings.Contains(reply, "/web") {
		t.Fatalf("reply=%q handled=%v err=%v", reply, handled, err)
	}
}

// The heartbeat is personal and off until its owner turns it on; turning it
// on in a deployment with no cadence says so rather than implying it runs.
func TestHeartbeatCommandSwitchesThePersonalHeartbeat(t *testing.T) {
	models := &fakeModels{}
	service := New(Options{AgentRuntime: models, HeartbeatCadence: "every 3h"})
	ctx := context.Background()
	if reply, _, _ := service.Execute(ctx, "/heartbeat"); !strings.Contains(reply, "off") {
		t.Fatalf("bare reply=%q", reply)
	}
	if reply, _, _ := service.Execute(ctx, "/heartbeat on"); !models.heartbeat || !strings.Contains(reply, "every 3h") {
		t.Fatalf("on reply=%q heartbeat=%v", reply, models.heartbeat)
	}
	if reply, _, _ := service.Execute(ctx, "/heartbeat off"); models.heartbeat || !strings.Contains(reply, "off") {
		t.Fatalf("off reply=%q heartbeat=%v", reply, models.heartbeat)
	}
	if reply, _, _ := service.Execute(ctx, "/heartbeat maybe"); models.heartbeat || !strings.Contains(reply, "Usage") {
		t.Fatalf("bad argument reply=%q", reply)
	}
	unconfigured := New(Options{AgentRuntime: models})
	if reply, _, _ := unconfigured.Execute(ctx, "/heartbeat on"); !strings.Contains(reply, "how often I check") {
		t.Fatalf("unconfigured reply=%q", reply)
	}
}

// A person already linked who opens a pairing link gets a plain answer: the
// link was not used, and this Telegram stays linked as it is.
func TestStartWithALinkFromALinkedAccountSaysItWasNotUsed(t *testing.T) {
	output := run(t, New(Options{}), "/start c29tZS10b2tlbg")
	if !strings.Contains(output, "already linked") || !strings.Contains(output, "not used") {
		t.Fatalf("output=%q", output)
	}
	if output := run(t, New(Options{}), "/start"); strings.Contains(output, "already linked") {
		t.Fatalf("bare /start talks about links: %q", output)
	}
}
