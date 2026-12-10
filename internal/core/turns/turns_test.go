package turns

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nigelteosw/eggy/internal/core/agent"
	"github.com/nigelteosw/eggy/internal/core/approvals"
	"github.com/nigelteosw/eggy/internal/core/destination"
	"github.com/nigelteosw/eggy/internal/core/services"
	"github.com/nigelteosw/eggy/internal/ports"
)

// These are the tests that could not exist while this code lived in
// internal/bootstrap: which turns are unprompted, and what each kind of turn
// may reach, are now properties of a core package with a core test.

type fakeLoop struct {
	ctx     context.Context
	options agent.RunOptions
	history []ports.Message
	input   ports.Message
	// inputs is every input across runs, for the turns that run more than
	// once: an undrained steer becomes a second Run on the same loop.
	inputs []ports.Message
	reply  string
	// onRun stands in for a tool call: it runs inside Run, which is the only
	// point at which a real tool could reach the turn's context.
	onRun func(context.Context)
	err   error
	// images are what the model drew alongside reply.
	images []ports.ContentPart
	// events are replayed through the turn's OnEvent, as a real loop's tool
	// calls would be.
	events []agent.Event
	// tools, when set, is the catalog ToolNames reports, as a real loop's
	// would be for a turn without an allowlist.
	tools []string
}

type blockingPreparationContext struct {
	mu      sync.Mutex
	blocked bool
	started chan struct{}
	release chan struct{}
}

func (s *blockingPreparationContext) Load(context.Context) (ports.AgentContext, error) {
	s.mu.Lock()
	first := !s.blocked
	s.blocked = true
	s.mu.Unlock()
	if first {
		close(s.started)
		<-s.release
	}
	return ports.AgentContext{}, nil
}
func (*blockingPreparationContext) AddEntry(context.Context, ports.ContextDocument, string) error {
	return nil
}
func (*blockingPreparationContext) ReplaceEntry(context.Context, ports.ContextDocument, string, string) error {
	return nil
}
func (*blockingPreparationContext) RemoveEntry(context.Context, ports.ContextDocument, string) error {
	return nil
}
func (*blockingPreparationContext) ReplaceDocument(context.Context, ports.ContextDocument, string) error {
	return nil
}

type admissionLoop struct {
	mu      sync.Mutex
	inputs  []ports.Message
	pending []ports.Message
}

func (l *admissionLoop) Run(_ context.Context, _, _ string, input ports.Message, _ []ports.Message, options agent.RunOptions) (agent.RunResult, error) {
	l.mu.Lock()
	l.inputs = append(l.inputs, input)
	l.mu.Unlock()
	if options.PendingInput != nil {
		pending := options.PendingInput()
		l.mu.Lock()
		l.pending = append(l.pending, pending...)
		l.mu.Unlock()
		if repeated := options.PendingInput(); len(repeated) != 0 {
			l.mu.Lock()
			l.pending = append(l.pending, repeated...)
			l.mu.Unlock()
		}
	}
	return agent.RunResult{Message: ports.Message{Role: ports.RoleAssistant, Content: "done"}}, nil
}

func (*admissionLoop) ToolNames(context.Context, agent.RunOptions) []string { return nil }

func TestAdmissionMakesPreparationAndOwnershipAtomic(t *testing.T) {
	preparation := &blockingPreparationContext{started: make(chan struct{}), release: make(chan struct{})}
	loop := &admissionLoop{}
	service := New(Options{
		Registry: services.NewActiveTurns(), Conversation: &fakeConversation{}, Context: preparation,
		Store: fakeStore{}, Runtime: fakeRuntime{}, Skills: fakeSkills{}, Loop: loop,
		Channel: &fakeChannel{}, Now: func() time.Time { return time.Unix(0, 0).UTC() },
	})
	ctx := ports.WithPrincipal(destination.With(context.Background(), destination.Destination{Kind: destination.Web, ThreadID: "thread-a"}), ports.Principal{AccountID: "42"})
	firstDone := make(chan error, 1)
	secondDone := make(chan error, 1)
	go func() { firstDone <- service.OwnerMessage(ctx, ports.Message{Content: "original"}, "web") }()
	<-preparation.started
	go func() { secondDone <- service.OwnerMessage(ctx, ports.Message{Content: "follow-up"}, "web") }()
	if err := <-secondDone; err != nil {
		t.Fatal(err)
	}
	close(preparation.release)
	if err := <-firstDone; err != nil {
		t.Fatal(err)
	}

	loop.mu.Lock()
	defer loop.mu.Unlock()
	if len(loop.inputs) != 1 || loop.inputs[0].Content != "original" {
		t.Fatalf("loop inputs=%#v, want only the original owner request", loop.inputs)
	}
	if len(loop.pending) != 1 || loop.pending[0].Content != "follow-up" {
		t.Fatalf("pending=%#v, want the follow-up exactly once", loop.pending)
	}
}

func (l *fakeLoop) Run(ctx context.Context, _, _ string, input ports.Message, history []ports.Message, options agent.RunOptions) (agent.RunResult, error) {
	l.ctx, l.options, l.history, l.input = ctx, options, history, input
	l.inputs = append(l.inputs, input)
	if l.onRun != nil {
		l.onRun(ctx)
	}
	for _, event := range l.events {
		if options.OnEvent != nil {
			options.OnEvent(event)
		}
	}
	return agent.RunResult{Message: ports.Message{Role: ports.RoleAssistant, Content: l.reply, Parts: l.images}}, l.err
}

func (l *fakeLoop) ToolNames(_ context.Context, options agent.RunOptions) []string {
	if l.tools != nil {
		return l.tools
	}
	names := make([]string, 0, len(options.AllowedTools))
	for name := range options.AllowedTools {
		names = append(names, name)
	}
	return names
}

type fakeRegistry struct {
	steered bool
	// undrained is what release reports once: a steer the turn accepted and
	// never read. Once, so a test sees exactly one follow-up turn rather than
	// an endless chain of them.
	undrained []ports.Message
}

func (r *fakeRegistry) Admit(ctx context.Context, _ ports.Message, _ bool) (services.TurnAdmission, error) {
	if r.steered {
		return services.TurnAdmission{Context: ctx}, nil
	}
	return services.TurnAdmission{Context: ctx, Owner: true}, nil
}
func (r *fakeRegistry) Pending(context.Context) []ports.Message { return nil }
func (r *fakeRegistry) Release(context.Context) []ports.Message {
	undrained := r.undrained
	r.undrained = nil
	return undrained
}
func (r *fakeRegistry) Active() bool { return false }

type fakeConversation struct{ recorded []ports.Message }

func (c *fakeConversation) Record(_ context.Context, _ string, message ports.Message, _ string) error {
	c.recorded = append(c.recorded, message)
	return nil
}
func (c *fakeConversation) RecentMessages(context.Context, string) ([]ports.Message, error) {
	return nil, nil
}
func (c *fakeConversation) SessionID(context.Context, string) (string, error) { return "", nil }

type fakeContextStore struct{ watch, user string }

func (s fakeContextStore) Load(context.Context) (ports.AgentContext, error) {
	return ports.AgentContext{Watch: s.watch, User: s.user}, nil
}
func (fakeContextStore) AddEntry(context.Context, ports.ContextDocument, string) error { return nil }
func (fakeContextStore) ReplaceEntry(context.Context, ports.ContextDocument, string, string) error {
	return nil
}
func (fakeContextStore) RemoveEntry(context.Context, ports.ContextDocument, string) error { return nil }
func (fakeContextStore) ReplaceDocument(context.Context, ports.ContextDocument, string) error {
	return nil
}

type fakeStore struct{}

func (fakeStore) Load(context.Context) (ports.State, error) { return ports.State{}, nil }
func (fakeStore) Update(context.Context, func(*ports.State) error) (ports.State, error) {
	return ports.State{}, nil
}

type fakeRuntime struct{ hideMemoryNotes bool }

func (fakeRuntime) SelectedModel(context.Context) (string, error)   { return "alias", nil }
func (fakeRuntime) ReasoningEffort(context.Context) (string, error) { return "medium", nil }
func (fakeRuntime) ShowThinking(context.Context) (bool, error)      { return false, nil }
func (r fakeRuntime) ShowMemoryNotes(context.Context) (bool, error) {
	return !r.hideMemoryNotes, nil
}
func (fakeRuntime) RecordUsage(context.Context, string, ports.ModelUsage) error {
	return nil
}

type fakeSkills struct{}

func (fakeSkills) Enabled(context.Context) ([]ports.SkillSummary, error) { return nil, nil }

type fakeChannel struct{ delivered []string }

func (c *fakeChannel) Deliver(_ context.Context, text string) error {
	c.delivered = append(c.delivered, text)
	return nil
}
func (c *fakeChannel) DeliverApproval(context.Context, approvals.Approval) error { return nil }

type countingCommands struct{ calls int }

func (c *countingCommands) Execute(context.Context, string) (string, bool, error) {
	c.calls++
	return "command output", true, nil
}

func newTestService(loop *fakeLoop, channel *fakeChannel) *Service {
	return newTestServiceWithWatch(loop, channel, "")
}

// newTestServiceWithWatch is newTestService with a watch document, for the
// heartbeat tests that need one.
func newTestServiceWithWatch(loop *fakeLoop, channel *fakeChannel, watch string) *Service {
	return New(Options{
		Registry: &fakeRegistry{}, Conversation: &fakeConversation{}, Context: fakeContextStore{watch: watch},
		Store: fakeStore{}, Runtime: fakeRuntime{}, Skills: fakeSkills{}, Loop: loop,
		Channel: channel, Now: func() time.Time { return time.Unix(0, 0).UTC() },
	})
}

// A steered message joins the running turn and says nothing on its own. The
// running turn's reply is the only acknowledgement that can describe what the
// steer actually did, so a canned one here would be a second notification
// making a claim ahead of the turn that has to honour it.
func TestSteeredMessageIsRecordedWithoutDeliveringAnything(t *testing.T) {
	channel := &fakeChannel{}
	conversation := &fakeConversation{}
	loop := &fakeLoop{reply: "should not run"}
	service := New(Options{
		Registry: &fakeRegistry{steered: true}, Conversation: conversation, Context: fakeContextStore{},
		Store: fakeStore{}, Runtime: fakeRuntime{}, Skills: fakeSkills{}, Loop: loop,
		Channel: channel, Now: func() time.Time { return time.Unix(0, 0).UTC() },
	})

	if err := service.OwnerMessage(context.Background(), ports.Message{Content: "actually, skip the tests"}, "telegram"); err != nil {
		t.Fatal(err)
	}
	if len(channel.delivered) != 0 {
		t.Fatalf("delivered=%#v, want nothing", channel.delivered)
	}
	if len(conversation.recorded) != 1 || conversation.recorded[0].Content != "actually, skip the tests" {
		t.Fatalf("recorded=%#v", conversation.recorded)
	}
	if loop.ctx != nil {
		t.Fatal("steered message started a competing turn")
	}
}

// A steer that arrives after the turn's last step boundary is accepted and
// never read. It runs as a turn of its own once the first one has delivered,
// so the owner gets an answer instead of silence.
func TestUndrainedSteerRunsAsItsOwnTurn(t *testing.T) {
	channel := &fakeChannel{}
	conversation := &fakeConversation{}
	loop := &fakeLoop{reply: "done"}
	registry := &fakeRegistry{undrained: []ports.Message{{Role: ports.RoleUser, Content: "and push it"}}}
	service := New(Options{
		Registry: registry, Conversation: conversation, Context: fakeContextStore{},
		Store: fakeStore{}, Runtime: fakeRuntime{}, Skills: fakeSkills{}, Loop: loop,
		Channel: channel, Now: func() time.Time { return time.Unix(0, 0).UTC() },
	})

	if err := service.OwnerMessage(context.Background(), ports.Message{Content: "ship it"}, "telegram"); err != nil {
		t.Fatal(err)
	}
	if len(loop.inputs) != 2 || loop.inputs[0].Content != "ship it" || loop.inputs[1].Content != "and push it" {
		t.Fatalf("loop inputs=%#v", loop.inputs)
	}
	if len(channel.delivered) != 2 {
		t.Fatalf("delivered=%#v, want a reply from each turn", channel.delivered)
	}
	// The steered message was recorded when it was steered, so the follow-up
	// turn records only its own reply: "and push it" must appear once.
	steers := 0
	for _, message := range conversation.recorded {
		if message.Content == "and push it" {
			steers++
		}
	}
	if steers != 0 {
		t.Fatalf("follow-up turn re-recorded the steered message: %#v", conversation.recorded)
	}
	if len(conversation.recorded) != 3 {
		t.Fatalf("recorded=%#v, want the first input plus both replies", conversation.recorded)
	}
}

// A failed turn stops there. Its error is what the owner needs to see, and
// answering the steer on top of it would bury that.
func TestUndrainedSteerIsNotRunAfterAFailedTurn(t *testing.T) {
	loop := &fakeLoop{reply: "done", err: errors.New("model unavailable")}
	registry := &fakeRegistry{undrained: []ports.Message{{Role: ports.RoleUser, Content: "and push it"}}}
	service := New(Options{
		Registry: registry, Conversation: &fakeConversation{}, Context: fakeContextStore{},
		Store: fakeStore{}, Runtime: fakeRuntime{}, Skills: fakeSkills{}, Loop: loop,
		Channel: &fakeChannel{}, Now: func() time.Time { return time.Unix(0, 0).UTC() },
	})

	if err := service.OwnerMessage(context.Background(), ports.Message{Content: "ship it"}, "telegram"); err == nil {
		t.Fatal("want the turn's error")
	}
	if len(loop.inputs) != 1 {
		t.Fatalf("loop inputs=%#v, want only the original turn", loop.inputs)
	}
}

func TestOwnerImageBypassesCommandsAndPersistsOnlyAMarker(t *testing.T) {
	loop := &fakeLoop{reply: "seen"}
	commands := &countingCommands{}
	conversation := &fakeConversation{}
	service := New(Options{
		Commands: commands, Registry: &fakeRegistry{}, Conversation: conversation, Context: fakeContextStore{},
		Store: fakeStore{}, Runtime: fakeRuntime{}, Skills: fakeSkills{}, Loop: loop,
		Channel: &fakeChannel{}, Now: func() time.Time { return time.Unix(0, 0).UTC() },
	})
	input := ports.Message{Content: "/status", Parts: []ports.ContentPart{{Type: ports.ModalityImage, MediaType: "image/png", Data: []byte("png")}}}

	if err := service.OwnerMessage(context.Background(), input, "telegram"); err != nil {
		t.Fatal(err)
	}
	if commands.calls != 0 {
		t.Fatalf("command calls=%d, want none", commands.calls)
	}
	if len(loop.input.Parts) != 1 || string(loop.input.Parts[0].Data) != "png" {
		t.Fatalf("loop input=%#v", loop.input)
	}
	if len(conversation.recorded) != 2 || conversation.recorded[0].Content != "/status\n[image attached]" || len(conversation.recorded[0].Parts) != 0 {
		t.Fatalf("recorded=%#v", conversation.recorded)
	}
}

func TestCaptionlessImagePersistsOnlyAMarker(t *testing.T) {
	conversation := &fakeConversation{}
	service := New(Options{
		Registry: &fakeRegistry{}, Conversation: conversation, Context: fakeContextStore{},
		Store: fakeStore{}, Runtime: fakeRuntime{}, Skills: fakeSkills{}, Loop: &fakeLoop{reply: "seen"},
		Channel: &fakeChannel{}, Now: func() time.Time { return time.Unix(0, 0).UTC() },
	})
	input := ports.Message{Content: "Describe this image.", Parts: []ports.ContentPart{{Type: ports.ModalityImage, MediaType: "image/png", Data: []byte("png")}}}

	if err := service.OwnerMessage(context.Background(), input, "telegram"); err != nil {
		t.Fatal(err)
	}
	if conversation.recorded[0].Content != "[image attached]" || len(conversation.recorded[0].Parts) != 0 {
		t.Fatalf("recorded=%#v", conversation.recorded)
	}
}

// Every unprompted turn is read-only. Repository mutation and shell tools are
// absent from Eggy entirely, not merely hidden from one kind of turn.
func TestUnpromptedTurnsRunWithARestrictedAllowlist(t *testing.T) {
	t.Run("scheduled turns are read-only", func(t *testing.T) {
		loop := &fakeLoop{}
		if err := newTestService(loop, &fakeChannel{}).ScheduledTurn(context.Background(), "improve something"); err != nil {
			t.Fatal(err)
		}
		if loop.options.AllowedTools == nil {
			t.Fatal("a scheduled turn ran with the unrestricted tool set")
		}
		for _, tool := range []string{"terminal", "workspace_edit", "propose_change", "patch", "write_file"} {
			if loop.options.AllowedTools[tool] {
				t.Fatalf("scheduled turn reached repository mutation or shell tool %q", tool)
			}
		}
	})

	t.Run("owner messages carry everything", func(t *testing.T) {
		loop := &fakeLoop{}
		if err := newTestService(loop, &fakeChannel{}).OwnerMessage(context.Background(), ports.Message{Content: "hi"}, "telegram"); err != nil {
			t.Fatal(err)
		}
		if loop.options.AllowedTools != nil {
			t.Fatalf("an owner turn was restricted to %v", loop.options.AllowedTools)
		}
	})
}

// No allowlist names an MCP tool, so an unprompted turn reaches none however
// many servers are configured. The name shape is guaranteed by
// normalizeToolName, so the prefix test is the whole class.
func TestNoUnpromptedAllowlistNamesAnMCPTool(t *testing.T) {
	for name, options := range map[string]agent.RunOptions{"read-only": ReadOnlyTools(), "scheduled": ScheduledTools()} {
		for tool := range options.AllowedTools {
			if strings.Contains(tool, "__") {
				t.Fatalf("%s allowlist names MCP tool %q", name, tool)
			}
		}
	}
}

// chattyConversation has a recent window, so a turn that carries no ambient
// history is proved by the absence of these rather than by an empty store.
type chattyConversation struct{ fakeConversation }

func (chattyConversation) RecentMessages(context.Context, string) ([]ports.Message, error) {
	return []ports.Message{{Role: ports.RoleUser, Content: "earlier owner chat"}}, nil
}

// The whole feature: a heartbeat that has nothing to say says nothing. A
// recurring scheduled turn cannot do this, which is why the heartbeat is a
// separate mechanism rather than a cron entry.
func TestHeartbeatTurnDeliversOnlyWhenItHasSomethingToSay(t *testing.T) {
	for name, tt := range map[string]struct {
		reply string
		want  []string
	}{
		"bare sentinel":       {reply: agent.HeartbeatSentinel, want: nil},
		"trailing pleasantry": {reply: agent.HeartbeatSentinel + " — all quiet!", want: nil},
		"leading sentinel":    {reply: "HEARTBEAT_OK\n\nNothing to report.", want: nil},
		"empty reply":         {reply: "   ", want: nil},
		// Models trained on other harnesses reach for NO_REPLY unprompted;
		// an unrecognised sentinel would be delivered as a notification.
		"alias sentinel":          {reply: "NO_REPLY", want: nil},
		"alias with a pleasantry": {reply: "NO_REPLY — nothing new.", want: nil},
		"a real finding":          {reply: "The deploy has been failing for an hour.", want: []string{"The deploy has been failing for an hour."}},
		// The leniency only applies once the model has declared nothing to
		// report, so a genuine short alert is never swallowed.
		"short alert without the sentinel": {reply: "Disk is full.", want: []string{"Disk is full."}},
	} {
		t.Run(name, func(t *testing.T) {
			channel := &fakeChannel{}
			if _, err := newTestService(&fakeLoop{reply: tt.reply}, channel).HeartbeatTurn(context.Background(), "check in", false); err != nil {
				t.Fatal(err)
			}
			if len(channel.delivered) != len(tt.want) {
				t.Fatalf("delivered=%v, want %v", channel.delivered, tt.want)
			}
			for i, want := range tt.want {
				if channel.delivered[i] != want {
					t.Fatalf("delivered[%d]=%q, want %q", i, channel.delivered[i], want)
				}
			}
		})
	}
}

// A heartbeat inherits ScheduledTurn's isolation by construction: the same
// read-only allowlist, and no ambient conversation history, so an owner's
// earlier chat cannot steer a turn they are not present for.
func TestHeartbeatTurnIsIsolatedLikeAScheduledTurn(t *testing.T) {
	loop := &fakeLoop{reply: "a finding"}
	service := New(Options{
		Registry: &fakeRegistry{}, Conversation: &chattyConversation{}, Context: fakeContextStore{},
		Store: fakeStore{}, Runtime: fakeRuntime{}, Skills: fakeSkills{}, Loop: loop,
		Channel: &fakeChannel{}, Now: func() time.Time { return time.Unix(0, 0).UTC() },
	})
	if _, err := service.HeartbeatTurn(context.Background(), "check in", false); err != nil {
		t.Fatal(err)
	}
	if loop.options.AllowedTools == nil {
		t.Fatal("a heartbeat ran with the unrestricted tool set")
	}
	for _, tool := range []string{"terminal", "workspace_edit", "propose_change", "patch", "write_file"} {
		if loop.options.AllowedTools[tool] {
			t.Fatalf("heartbeat reached repository mutation or shell tool %q", tool)
		}
	}
	for _, message := range loop.history {
		if strings.Contains(message.Content, "earlier owner chat") {
			t.Fatal("a heartbeat carried ambient conversation history")
		}
	}
}

func TestCapabilityManifestConvertsEnabledSkillsToDescriptors(t *testing.T) {
	manifest := New(Options{}).capabilityManifest(ports.State{}, "deepseek-pro", []ports.SkillSummary{
		{Name: "fix-flaky-tests", Description: "Use when a test intermittently fails"},
	})
	if len(manifest.Skills) != 1 || manifest.Skills[0].Name != "fix-flaky-tests" || manifest.Skills[0].Description != "Use when a test intermittently fails" {
		t.Fatalf("skills=%#v", manifest.Skills)
	}
}

func TestTruncateThreadTitleBoundsLongFirstMessages(t *testing.T) {
	if got := truncateThreadTitle("  short  "); got != "short" {
		t.Fatalf("got %q", got)
	}
	long := ""
	for range 100 {
		long += "a"
	}
	got := truncateThreadTitle(long)
	if len([]rune(got)) != 61 || got[len(got)-len("…"):] != "…" {
		t.Fatalf("got %q (%d runes)", got, len([]rune(got)))
	}
}

// TestApprovedOutcomeReadsAsASentenceWhenTheToolWroteOne is the owner-facing
// half of an approve tap. A tool that can describe what it just did carries the
// sentence in its own result; everything else -- an MCP tool this repository
// cannot write a sentence for -- still reports the record, because a message
// nobody can read is better than no message at all.
func TestApprovedOutcomeReadsAsASentenceWhenTheToolWroteOne(t *testing.T) {
	created := `{"id":"180f11b61b3d","instruction":"a long instruction the owner already wrote","summary":"Reminder set for Wed 5 Aug 2026, 8:00 PM +08. Cancel with id 180f11b61b3d."}`
	outcome := approvalOutcomeText(created, "")
	if !strings.HasPrefix(outcome, "Done. Reminder set for Wed 5 Aug 2026") {
		t.Fatalf("outcome=%q", outcome)
	}
	if strings.Contains(outcome, "instruction") {
		t.Fatalf("the summary did not replace the record: %q", outcome)
	}

	for name, result := range map[string]any{
		"no summary field": `{"deployed":true}`,
		"blank summary":    `{"summary":"   "}`,
		"not json at all":  "plain text",
		"not a string":     42,
	} {
		if outcome := approvalOutcomeText(result, ""); !strings.HasPrefix(outcome, "Approved action completed:") {
			t.Fatalf("%s: outcome=%q", name, outcome)
		}
	}
}

// When the tool wrote no summary of its own, the owner still reads what ran:
// the sentence they approved, in the past tense, rather than the raw result.
func TestApprovedOutcomeFallsBackToTheApprovedSentence(t *testing.T) {
	outcome := approvalOutcomeText(`{"id":"m-1"}`, "Send an email to \"sam@example.com\", subject \"Friday\".")
	if outcome != "Done. Send an email to \"sam@example.com\", subject \"Friday\"." {
		t.Fatalf("outcome=%q", outcome)
	}
}

// notify:false is silence with a memory -- the point of the whole stage.
func TestHeartbeatRespondSilenceDeliversNothing(t *testing.T) {
	channel := &fakeChannel{}
	loop := &fakeLoop{reply: "I looked and annotated the list.", onRun: func(ctx context.Context) {
		response := services.HeartbeatResponseFromContext(ctx)
		response.Responded, response.Notify = true, false
	}}
	if _, err := newTestServiceWithWatch(loop, channel, "# Eggy Watch\n\nPR #18\n").HeartbeatTurn(context.Background(), "check in", false); err != nil {
		t.Fatal(err)
	}
	if len(channel.delivered) != 0 {
		t.Fatalf("delivered=%v", channel.delivered)
	}
}

func TestHeartbeatRespondNotificationDeliversItsText(t *testing.T) {
	channel := &fakeChannel{}
	loop := &fakeLoop{reply: agent.HeartbeatSentinel, onRun: func(ctx context.Context) {
		response := services.HeartbeatResponseFromContext(ctx)
		response.Responded, response.Notify = true, true
		response.Text = "PR #18 has been open three days"
	}}
	if _, err := newTestServiceWithWatch(loop, channel, "# Eggy Watch\n\nPR #18\n").HeartbeatTurn(context.Background(), "check in", false); err != nil {
		t.Fatal(err)
	}
	if len(channel.delivered) != 1 || channel.delivered[0] != "PR #18 has been open three days" {
		t.Fatalf("delivered=%v", channel.delivered)
	}
}

// The structured decision wins: a model that both calls the tool and pads its
// prose must not deliver the prose.
func TestHeartbeatStructuredResponseBeatsTheTextReply(t *testing.T) {
	channel := &fakeChannel{}
	loop := &fakeLoop{reply: "Everything looks fine, here is a long essay about it.", onRun: func(ctx context.Context) {
		response := services.HeartbeatResponseFromContext(ctx)
		response.Responded, response.Notify = true, false
	}}
	if _, err := newTestServiceWithWatch(loop, channel, "# Eggy Watch\n\nPR #18\n").HeartbeatTurn(context.Background(), "check in", false); err != nil {
		t.Fatal(err)
	}
	if len(channel.delivered) != 0 {
		t.Fatalf("delivered=%v", channel.delivered)
	}
}

// A model that ignores the tool still gets the v1 protocol.
func TestHeartbeatFallsBackToTheSentinelWhenTheToolIsNotCalled(t *testing.T) {
	channel := &fakeChannel{}
	loop := &fakeLoop{reply: agent.HeartbeatSentinel}
	if _, err := newTestServiceWithWatch(loop, channel, "# Eggy Watch\n\nPR #18\n").HeartbeatTurn(context.Background(), "check in", false); err != nil {
		t.Fatal(err)
	}
	if len(channel.delivered) != 0 {
		t.Fatalf("delivered=%v", channel.delivered)
	}
}

func TestHeartbeatCarriesTheWatchDocument(t *testing.T) {
	loop := &fakeLoop{reply: agent.HeartbeatSentinel}
	if _, err := newTestServiceWithWatch(loop, &fakeChannel{}, "# Eggy Watch\n\nPR #18 open since Aug 20\n").HeartbeatTurn(context.Background(), "check in", false); err != nil {
		t.Fatal(err)
	}
	var found bool
	for _, message := range loop.history {
		if strings.Contains(message.Content, "PR #18 open since Aug 20") {
			found = true
		}
	}
	if !found {
		t.Fatal("the watch document never reached the model")
	}
}

// The watch list is the heartbeat's own working memory. An owner turn must
// neither pay for its bytes nor have its prompt prefix churned by it.
func TestOwnerTurnDoesNotCarryTheWatchDocument(t *testing.T) {
	loop := &fakeLoop{reply: "sure"}
	if err := newTestServiceWithWatch(loop, &fakeChannel{}, "# Eggy Watch\n\nPR #18 open since Aug 20\n").OwnerMessage(context.Background(), ports.Message{Content: "hello"}, "telegram"); err != nil {
		t.Fatal(err)
	}
	for _, message := range loop.history {
		if strings.Contains(message.Content, "PR #18 open since Aug 20") {
			t.Fatal("the watch document leaked into an owner turn")
		}
	}
}

func TestHeartbeatAllowsOnlyReadOnlyToolsPlusRespond(t *testing.T) {
	if ReadOnlyTools().AllowedTools[services.HeartbeatRespondToolName] {
		t.Fatal("heartbeat_respond must not be in the shared read-only floor")
	}
	options := HeartbeatTools()
	if !options.AllowedTools[services.HeartbeatRespondToolName] {
		t.Fatal("heartbeat_respond is missing from the heartbeat allowlist")
	}
	for name := range options.AllowedTools {
		if strings.Contains(name, "__") {
			t.Fatalf("heartbeat allowlist names an MCP tool: %q", name)
		}
	}
	for _, tool := range []string{"memory", "schedule", "terminal", "workspace_edit", "write_file"} {
		if options.AllowedTools[tool] {
			t.Fatalf("heartbeat allowlist names mutation tool %q", tool)
		}
	}
}

// The isolation invariant: an owner's earlier chat must not silently steer a
// turn they are not present for. Relaxing it is opt-in, and the default keeps
// it intact.
func TestHeartbeatCarriesRecentHistoryOnlyWhenAskedTo(t *testing.T) {
	for name, tt := range map[string]struct {
		includeHistory bool
		wantHistory    bool
	}{
		"isolated by default":       {includeHistory: false, wantHistory: false},
		"opted into recent history": {includeHistory: true, wantHistory: true},
	} {
		t.Run(name, func(t *testing.T) {
			loop := &fakeLoop{reply: agent.HeartbeatSentinel}
			service := New(Options{
				Registry: &fakeRegistry{}, Conversation: &chattyConversation{}, Context: fakeContextStore{watch: "# Eggy Watch\n\nPR #18\n"},
				Store: fakeStore{}, Runtime: fakeRuntime{}, Skills: fakeSkills{}, Loop: loop,
				Channel: &fakeChannel{}, Now: func() time.Time { return time.Unix(0, 0).UTC() },
			})
			if _, err := service.HeartbeatTurn(context.Background(), "check in", tt.includeHistory); err != nil {
				t.Fatal(err)
			}
			var found bool
			for _, message := range loop.history {
				if strings.Contains(message.Content, "earlier owner chat") {
					found = true
				}
			}
			if found != tt.wantHistory {
				t.Fatalf("recent history present=%v want %v", found, tt.wantHistory)
			}
		})
	}
}

// History changes what a beat knows, never what it can do.
func TestHeartbeatWithHistoryStaysReadOnly(t *testing.T) {
	loop := &fakeLoop{reply: agent.HeartbeatSentinel}
	if _, err := newTestServiceWithWatch(loop, &fakeChannel{}, "# Eggy Watch\n\nPR #18\n").HeartbeatTurn(context.Background(), "check in", true); err != nil {
		t.Fatal(err)
	}
	for _, tool := range []string{"memory", "schedule", "terminal", "workspace_edit", "write_file"} {
		if loop.options.AllowedTools[tool] {
			t.Fatalf("a history-carrying heartbeat reached mutation tool %q", tool)
		}
	}
}

// A model that has said it cannot take image input must never be handed one:
// the provider that silently substitutes a placeholder turns a vision failure
// into an answer the owner cannot tell apart from a model that never looked.
// The turn says so on the surface instead of calling the model.
func TestImageTurnIsRefusedWhenTheModelCannotSeeImages(t *testing.T) {
	channel := &fakeChannel{}
	loop := &fakeLoop{reply: "should not run"}
	service := New(Options{
		Registry: &fakeRegistry{}, Conversation: &fakeConversation{}, Context: fakeContextStore{},
		Store: fakeStore{}, Runtime: fakeRuntime{}, Skills: fakeSkills{}, Loop: loop,
		Channel: channel, Now: func() time.Time { return time.Unix(0, 0).UTC() },
		PartSupport: func(context.Context, string, ports.Modality) (bool, bool) { return false, true },
	})
	err := service.OwnerMessage(context.Background(), ports.Message{
		Content: "Describe this image.",
		Parts:   []ports.ContentPart{{Type: ports.ModalityImage, MediaType: "image/png", Data: []byte{1}}},
	}, "telegram")
	if err != nil {
		t.Fatal(err)
	}
	if len(loop.inputs) != 0 {
		t.Fatalf("the model must not be called: %#v", loop.inputs)
	}
	if len(channel.delivered) != 1 || !strings.Contains(channel.delivered[0], "does not accept images") {
		t.Fatalf("delivered=%#v", channel.delivered)
	}
}

// A file is gated by its own answer, not the image one: a model may see
// images and still not take PDFs, and the refusal names files.
func TestDocumentTurnIsRefusedWhenTheModelCannotReadFiles(t *testing.T) {
	channel := &fakeChannel{}
	loop := &fakeLoop{reply: "should not run"}
	var asked []ports.Modality
	service := New(Options{
		Registry: &fakeRegistry{}, Conversation: &fakeConversation{}, Context: fakeContextStore{},
		Store: fakeStore{}, Runtime: fakeRuntime{}, Skills: fakeSkills{}, Loop: loop,
		Channel: channel, Now: func() time.Time { return time.Unix(0, 0).UTC() },
		PartSupport: func(_ context.Context, _ string, kind ports.Modality) (bool, bool) {
			asked = append(asked, kind)
			return kind == ports.ModalityImage, true
		},
	})
	err := service.OwnerMessage(context.Background(), ports.Message{
		Content: "Read this file.",
		Parts:   []ports.ContentPart{{Type: ports.ModalityFile, MediaType: "application/pdf", Filename: "list.pdf", Data: []byte{1}}},
	}, "telegram")
	if err != nil {
		t.Fatal(err)
	}
	if len(asked) != 1 || asked[0] != ports.ModalityFile || len(loop.inputs) != 0 {
		t.Fatalf("asked=%v inputs=%#v", asked, loop.inputs)
	}
	if len(channel.delivered) != 1 || !strings.Contains(channel.delivered[0], "does not accept files") {
		t.Fatalf("delivered=%#v", channel.delivered)
	}
}

// A provider that never says what a model takes -- DeepSeek among them -- is
// still sent the part, and its refusal is what answers the question. The owner
// gets the same sentence the known-refusal path gives, not a deserialization
// error, and the turn itself does not fail.
func TestPartRejectedByTheProviderIsReportedAsUnsupported(t *testing.T) {
	cases := []struct {
		name  string
		parts []ports.ContentPart
		want  string
	}{
		{"image", []ports.ContentPart{{Type: ports.ModalityImage, MediaType: "image/jpeg", Data: []byte{1}}}, "does not accept images"},
		{"file", []ports.ContentPart{{Type: ports.ModalityFile, MediaType: "application/pdf", Filename: "a.pdf", Data: []byte{1}}}, "does not accept files"},
		{"both", []ports.ContentPart{
			{Type: ports.ModalityImage, MediaType: "image/jpeg", Data: []byte{1}},
			{Type: ports.ModalityFile, MediaType: "application/pdf", Filename: "a.pdf", Data: []byte{1}},
		}, "does not accept images or files"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			channel := &fakeChannel{}
			loop := &fakeLoop{err: fmt.Errorf("%w: provider rejected request (HTTP 400): unknown variant `image_url`", ports.ErrUnsupportedInput)}
			service := New(Options{
				Registry: &fakeRegistry{}, Conversation: &fakeConversation{}, Context: fakeContextStore{},
				Store: fakeStore{}, Runtime: fakeRuntime{}, Skills: fakeSkills{}, Loop: loop,
				Channel: channel, Now: func() time.Time { return time.Unix(0, 0).UTC() },
			})
			if err := service.OwnerMessage(context.Background(), ports.Message{Content: "look", Parts: tc.parts}, "telegram"); err != nil {
				t.Fatalf("the turn failed instead of answering: %v", err)
			}
			if len(channel.delivered) != 1 || !strings.Contains(channel.delivered[0], tc.want) {
				t.Fatalf("delivered=%#v", channel.delivered)
			}
		})
	}
}

// Support that is absent, unknown, or confirmed all fall through to the model
// call. Only a positive "no" blocks, so a provider that does not report
// modalities keeps working exactly as before.
func TestImageTurnProceedsUnlessTheModelIsKnownToRefuseImages(t *testing.T) {
	cases := map[string]func(context.Context, string, ports.Modality) (bool, bool){
		"supported": func(context.Context, string, ports.Modality) (bool, bool) { return true, true },
		"unknown":   func(context.Context, string, ports.Modality) (bool, bool) { return false, false },
		"unwired":   nil,
	}
	for name, support := range cases {
		t.Run(name, func(t *testing.T) {
			channel := &fakeChannel{}
			loop := &fakeLoop{reply: "looked at it"}
			service := New(Options{
				Registry: &fakeRegistry{}, Conversation: &fakeConversation{}, Context: fakeContextStore{},
				Store: fakeStore{}, Runtime: fakeRuntime{}, Skills: fakeSkills{}, Loop: loop,
				Channel: channel, Now: func() time.Time { return time.Unix(0, 0).UTC() },
				PartSupport: support,
			})
			err := service.OwnerMessage(context.Background(), ports.Message{
				Content: "Describe this image.",
				Parts:   []ports.ContentPart{{Type: ports.ModalityImage, MediaType: "image/png", Data: []byte{1}}},
			}, "telegram")
			if err != nil {
				t.Fatal(err)
			}
			if len(loop.inputs) != 1 {
				t.Fatalf("the model must be called once: %#v", loop.inputs)
			}
			if len(channel.delivered) != 1 || channel.delivered[0] != "looked at it" {
				t.Fatalf("delivered=%#v", channel.delivered)
			}
		})
	}
}

// The heartbeat line reaches only a person who switched check-ins on: telling
// anyone else to feed a watch list nobody reads would be a promise Eggy does
// not keep.
func TestCapabilityManifestKeepsTheHeartbeatLineOnlyWhenSwitchedOn(t *testing.T) {
	service := New(Options{Manifest: agent.CapabilityManifest{Heartbeat: "heartbeat: every 3h"}})
	if got := service.capabilityManifest(ports.State{}, "m", nil).Heartbeat; got != "" {
		t.Fatalf("switched-off account got %q", got)
	}
	on := ports.State{Agent: ports.AgentRuntimeState{Heartbeat: true}}
	if got := service.capabilityManifest(on, "m", nil).Heartbeat; got != "heartbeat: every 3h" {
		t.Fatalf("switched-on account got %q", got)
	}
}

// A web thread is redrawn from the conversation record after every reply, so a
// command and its answer must be recorded there or they vanish. Telegram keeps
// its own history and records nothing.
func TestCommandsAreRecordedOnlyInWebThreads(t *testing.T) {
	for _, tc := range []struct {
		kind string
		want int
	}{{destination.Web, 2}, {destination.Telegram, 0}} {
		conversation := &fakeConversation{}
		service := New(Options{
			Commands: &countingCommands{}, Registry: &fakeRegistry{}, Conversation: conversation, Context: fakeContextStore{},
			Store: fakeStore{}, Runtime: fakeRuntime{}, Skills: fakeSkills{}, Loop: &fakeLoop{},
			Channel: &fakeChannel{}, Now: func() time.Time { return time.Unix(0, 0).UTC() },
		})
		ctx := destination.With(context.Background(), destination.Destination{Kind: tc.kind, ThreadID: "t1"})
		if err := service.OwnerMessage(ctx, ports.Message{Content: "/status"}, "web"); err != nil {
			t.Fatal(err)
		}
		if len(conversation.recorded) != tc.want {
			t.Fatalf("%s: recorded=%#v, want %d", tc.kind, conversation.recorded, tc.want)
		}
		if tc.want == 2 && (conversation.recorded[0].Content != "/status" || conversation.recorded[1].Content != "command output") {
			t.Fatalf("recorded=%#v", conversation.recorded)
		}
	}
}

// A recurring schedule only stays fresh if the next run can see what the last
// one said: a daily lesson that cannot read yesterday's repeats it. So the
// reply is recorded, as a reminder's is, and the owner's plain "yes" afterwards
// is read against it. The instruction is not: the owner never typed it then.
func TestScheduledTurnRecordsOnlyItsDeliveredReply(t *testing.T) {
	conversation := &fakeConversation{}
	channel := &fakeChannel{}
	service := New(Options{
		Registry: &fakeRegistry{}, Conversation: conversation, Context: fakeContextStore{},
		Store: fakeStore{}, Runtime: fakeRuntime{}, Skills: fakeSkills{}, Loop: &fakeLoop{reply: "Today's topic is duration."},
		Channel: channel, Now: func() time.Time { return time.Unix(0, 0).UTC() },
	})
	if err := service.ScheduledTurn(context.Background(), "teach me one finance topic"); err != nil {
		t.Fatal(err)
	}
	if len(conversation.recorded) != 1 || conversation.recorded[0].Role != ports.RoleAssistant || conversation.recorded[0].Content != "Today's topic is duration." {
		t.Fatalf("recorded=%#v", conversation.recorded)
	}
}

// A scheduled turn can look back and leave itself a note, and nothing more:
// memory is granted only as an append, so it cannot rewrite SOUL.md or remove
// what the owner wrote. A heartbeat keeps the read-only floor.
func TestScheduledTurnCanRecallAndAppendToMemory(t *testing.T) {
	loop := &fakeLoop{}
	if err := newTestService(loop, &fakeChannel{}).ScheduledTurn(context.Background(), "lesson"); err != nil {
		t.Fatal(err)
	}
	allowed := loop.options.AllowedTools
	for _, tool := range []string{"recall_conversation", "current_time", "memory:add"} {
		if !allowed[tool] {
			t.Fatalf("scheduled allowlist lacks %q: %v", tool, allowed)
		}
	}
	for _, tool := range []string{"memory", "memory:replace", "memory:remove", "finance", "schedule", "schedule:create"} {
		if allowed[tool] {
			t.Fatalf("scheduled allowlist names %q", tool)
		}
	}
	if HeartbeatTools().AllowedTools["memory:add"] {
		t.Fatal("a heartbeat may append to memory")
	}
}

// memoryWrite is the event stream of one memory tool call that succeeded.
func memoryWrite(arguments string) agent.Event {
	return agent.Event{Kind: agent.EventToolEnd, Call: ports.ToolCall{Name: "memory", Arguments: json.RawMessage(arguments)}, Output: `{"updated":true}`}
}

// What Eggy wrote down about someone is shown to them in one quiet line under
// the reply, drawn by the turn rather than written by the model: the model is
// told not to announce writes, and the person still sees what was kept and can
// correct it. SOUL.md is announced by the model itself, and WATCH.md is the
// heartbeat's working notes, so neither gets a line; nor does a write that
// failed or is waiting on an approval.
func TestATurnThatRemembersSomethingSaysWhatItNoted(t *testing.T) {
	events := []agent.Event{
		memoryWrite(`{"action":"add","file":"user","text":"Prefers  amounts in SGD"}`),
		memoryWrite(`{"action":"replace","file":"memory","old_text":"bonds","text":"Finance lessons covered: bonds, yield to maturity"}`),
		memoryWrite(`{"action":"remove","file":"memory","old_text":"Lives in Penang"}`),
		memoryWrite(`{"action":"replace","file":"soul","text":"# Soul"}`),
		memoryWrite(`{"action":"add","file":"watch","text":"PR #18"}`),
		{Kind: agent.EventToolEnd, Call: ports.ToolCall{Name: "memory", Arguments: json.RawMessage(`{"action":"add","file":"user","text":"awaiting"}`)}, Output: `{"status":"awaiting_approval"}`},
		{Kind: agent.EventToolError, Call: ports.ToolCall{Name: "memory", Arguments: json.RawMessage(`{"action":"add","file":"user","text":"failed"}`)}, Err: errors.New("full")},
	}
	want := "Sure.\n\n📝 Noted: Prefers amounts in SGD · Finance lessons covered: bonds, yield to maturity · Forgot: Lives in Penang"
	for name, tt := range map[string]struct {
		hide bool
		want string
	}{
		"shown by default": {want: want},
		"switched off":     {hide: true, want: "Sure."},
	} {
		t.Run(name, func(t *testing.T) {
			channel, conversation := &fakeChannel{}, &fakeConversation{}
			service := New(Options{
				Registry: &fakeRegistry{}, Conversation: conversation, Context: fakeContextStore{},
				Store: fakeStore{}, Runtime: fakeRuntime{hideMemoryNotes: tt.hide}, Skills: fakeSkills{},
				Loop: &fakeLoop{reply: "Sure.", events: events}, Channel: channel,
				Now: func() time.Time { return time.Unix(0, 0).UTC() },
			})
			if err := service.OwnerMessage(context.Background(), ports.Message{Content: "I use SGD"}, "telegram"); err != nil {
				t.Fatal(err)
			}
			if len(channel.delivered) != 1 || channel.delivered[0] != tt.want {
				t.Fatalf("delivered=%q", channel.delivered)
			}
			// The web thread is redrawn from the record, so the line is
			// recorded with the reply or it would flash and vanish.
			if got := conversation.recorded[len(conversation.recorded)-1].Content; got != tt.want {
				t.Fatalf("recorded=%q", got)
			}
		})
	}
}

func TestANoteLineIsBoundedAndATurnWithoutWritesHasNone(t *testing.T) {
	long := strings.Repeat("a", 300)
	events := []agent.Event{
		memoryWrite(`{"action":"add","file":"user","text":"` + long + `"}`),
		memoryWrite(`{"action":"add","file":"user","text":"two"}`),
		memoryWrite(`{"action":"add","file":"user","text":"three"}`),
		memoryWrite(`{"action":"add","file":"user","text":"four"}`),
	}
	channel := &fakeChannel{}
	if err := newTestService(&fakeLoop{reply: "ok", events: events}, channel).OwnerMessage(context.Background(), ports.Message{Content: "hi"}, "telegram"); err != nil {
		t.Fatal(err)
	}
	line := channel.delivered[0]
	if !strings.Contains(line, strings.Repeat("a", 80)+"…") || strings.Contains(line, strings.Repeat("a", 81)) || !strings.HasSuffix(line, "three · and 1 more") {
		t.Fatalf("line=%q", line)
	}
	channel = &fakeChannel{}
	if err := newTestService(&fakeLoop{reply: "ok"}, channel).OwnerMessage(context.Background(), ports.Message{Content: "hi"}, "telegram"); err != nil {
		t.Fatal(err)
	}
	if channel.delivered[0] != "ok" {
		t.Fatalf("delivered=%q", channel.delivered)
	}
}

// Someone Eggy knows nothing about gets a first conversation: their request
// first, then getting to know them. It is keyed to USER.md being empty rather
// than to a stored flag, so it ends the moment Eggy writes anything down, costs
// nothing for anyone it already knows, and comes back after a reset. It needs
// the memory tool, because getting to know someone it cannot write down is
// only an interrogation; and an unprompted turn never runs it.
func TestFirstConversationIsOfferedOnlyToSomeoneEggyDoesNotKnowYet(t *testing.T) {
	const marker = "First conversation"
	for name, tt := range map[string]struct {
		user      string
		tools     []string
		scheduled bool
		want      bool
	}{
		"new person":                    {user: "# Eggy User\n", tools: []string{"memory"}, want: true},
		"blank file":                    {user: "  \n", tools: []string{"memory"}, want: true},
		"known person":                  {user: "# Eggy User\n- Prefers SGD\n", tools: []string{"memory"}},
		"no memory tool":                {user: "", tools: []string{"status"}},
		"scheduled turn for a newcomer": {user: "", tools: []string{"memory"}, scheduled: true},
	} {
		t.Run(name, func(t *testing.T) {
			loop := &fakeLoop{reply: "hi", tools: tt.tools}
			service := New(Options{
				Registry: &fakeRegistry{}, Conversation: &fakeConversation{}, Context: fakeContextStore{user: tt.user},
				Store: fakeStore{}, Runtime: fakeRuntime{}, Skills: fakeSkills{}, Loop: loop,
				Channel: &fakeChannel{}, Now: func() time.Time { return time.Unix(0, 0).UTC() },
			})
			var err error
			if tt.scheduled {
				err = service.ScheduledTurn(context.Background(), "lesson")
			} else {
				err = service.OwnerMessage(context.Background(), ports.Message{Content: "hello"}, "telegram")
			}
			if err != nil {
				t.Fatal(err)
			}
			got := false
			for _, message := range loop.history {
				if strings.Contains(message.Content, marker) {
					got = true
				}
			}
			if got != tt.want {
				t.Fatalf("first conversation offered=%v, want %v", got, tt.want)
			}
		})
	}
}

// A scheduled turn sends what it gave schedule_deliver, not the text it ended
// on; and a run that gave neither says so instead of sending a bare note.
func TestScheduledTurnSendsWhatItDelivered(t *testing.T) {
	t.Run("the delivered message wins", func(t *testing.T) {
		channel := &fakeChannel{}
		loop := &fakeLoop{reply: "", onRun: func(ctx context.Context) {
			tool := services.NewScheduleDeliverTool()
			if _, err := tool.Execute(ctx, json.RawMessage(`{"message":"Today's lesson: ETFs."}`)); err != nil {
				t.Fatal(err)
			}
		}}
		if err := newTestService(loop, channel).ScheduledTurn(context.Background(), "daily fintech lesson"); err != nil {
			t.Fatal(err)
		}
		if len(channel.delivered) != 1 || channel.delivered[0] != "Today's lesson: ETFs." {
			t.Fatalf("delivered=%q", channel.delivered)
		}
	})
	t.Run("nothing to send is reported", func(t *testing.T) {
		channel := &fakeChannel{}
		if err := newTestService(&fakeLoop{reply: " "}, channel).ScheduledTurn(context.Background(), "daily fintech lesson"); err != nil {
			t.Fatal(err)
		}
		if len(channel.delivered) != 1 || !strings.Contains(channel.delivered[0], "produced no message") || !strings.Contains(channel.delivered[0], "daily fintech lesson") {
			t.Fatalf("delivered=%q", channel.delivered)
		}
	})
}
