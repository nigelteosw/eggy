package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/nigelteosw/eggy/internal/ports"
)

var (
	ErrUnknownTool = errors.New("model requested an unknown tool")
	// ErrToolStepLimit is the runaway guard, not a work cap: a turn that
	// keeps making progress compacts its context and continues, so reaching
	// this means the model is calling tools without ever answering.
	ErrToolStepLimit = errors.New("assistant tool-step limit reached")
)

type ModelTarget struct {
	Model   ports.Model
	ModelID string
	// ProviderRouting is the alias's routing preference in its provider's own
	// wire shape, passed through to every request unread.
	ProviderRouting json.RawMessage
}

// Event is one observable moment in a turn: the model spoke, a tool started,
// a tool returned, or a tool failed. There is one event stream for every
// turn, because there is one loop -- editing a repository is not a different
// kind of turn, it is a turn whose thread has a writable workspace attached.
type Event struct {
	Kind    string
	Call    ports.ToolCall
	Output  string
	Err     error
	Message ports.Message
}

const (
	EventAssistantMessage = "assistant_message"
	EventToolStart        = "tool_start"
	EventToolEnd          = "tool_end"
	EventToolError        = "tool_error"
)

type RunOptions struct {
	// AllowedTools names the tools a turn may reach. An entry may also be
	// scoped to one action of a multi-action tool as "name:action", which
	// grants only calls whose "action" argument matches. That is what lets a
	// read-only turn see what is scheduled without being able to change it,
	// now that the whole scheduling subject is one tool.
	AllowedTools map[string]bool
	// OnEvent, if set, fires for every step of the turn so a caller can render
	// live progress.
	OnEvent func(Event)
	// PendingInput, if set, is drained at each step boundary and appended to
	// the messages the next model call sees. It is how an owner steers a turn
	// that is already running: the message joins the turn in progress instead
	// of starting a competing one. The loop never blocks on it -- a turn with
	// nothing pending proceeds exactly as before.
	PendingInput func() []ports.Message
	// OutputModalities is what every model call of the turn may answer with
	// besides text. The turn sets it for a model whose provider says it draws;
	// the loop only passes it on.
	OutputModalities []ports.Modality
}

type RunResult struct {
	Message ports.Message
	Usage   ports.ModelUsage
	// ReasoningContent is the chain-of-thought behind Message, from whichever
	// model turn produced the final answer, when the provider returns one.
	ReasoningContent string
	// Checkpoint is what the turn did, as a caller can hand it to the turn's
	// next leg: the folded checkpoint plus the live steps, summarized. It is
	// the record of the turn's work, not a transcript.
	Checkpoint string
}

// ToolSource is where a turn's tools come from. There is exactly one per
// loop: the loop does not know, and must not know, that some of those tools
// arrive from a registry and others from a live MCP catalog. Composing those
// is the source's job -- see services.ToolRegistry, which holds the rule that
// a registered tool always wins a name collision.
//
// It is read once per turn, so a source whose contents change while the
// process runs (a reconnected MCP server, a reloaded catalog, a logout) takes
// effect on the next turn without rebuilding the loop.
type ToolSource interface {
	Tools() []ports.Tool
}

// StaticTools is a ToolSource over a fixed slice, for callers that have no
// live catalog at all.
type StaticTools []ports.Tool

func (s StaticTools) Tools() []ports.Tool { return s }

// ToolSourceFunc adapts a function to ToolSource.
type ToolSourceFunc func() []ports.Tool

func (f ToolSourceFunc) Tools() []ports.Tool { return f() }

type Loop struct {
	source   ToolSource
	selected map[string]ModelTarget
	policy   ContextPolicy
}

// NewSelectedLoop builds the one loop. policy is a context budget rather
// than a work cap: a turn that runs long compacts and continues.
func NewSelectedLoop(models map[string]ModelTarget, source ToolSource, policy ContextPolicy) *Loop {
	targets := make(map[string]ModelTarget, len(models))
	for alias, target := range models {
		targets[alias] = target
	}
	return &Loop{
		source:   source,
		selected: targets,
		policy:   policy.normalized(),
	}
}

// resolve snapshots the source. Callers take one snapshot per turn so a
// catalog that changes mid-turn cannot make a tool the model was just offered
// disappear before it is called.
//
// A duplicate name here resolves first-wins, but that is a backstop rather
// than the rule: the source is expected to have already settled precedence
// (ToolRegistry rejects duplicate registrations outright and drops a provider
// tool that collides with one).
func (l *Loop) resolve() (map[string]ports.Tool, []ports.ToolDefinition) {
	if l.source == nil {
		return nil, nil
	}
	available := l.source.Tools()
	tools := make(map[string]ports.Tool, len(available))
	definitions := make([]ports.ToolDefinition, 0, len(available))
	for _, tool := range available {
		definition := tool.Definition()
		if _, exists := tools[definition.Name]; exists {
			continue
		}
		tools[definition.Name] = tool
		definitions = append(definitions, definition)
	}
	return tools, definitions
}

// Run drives one turn to completion. The model finishes by returning a reply
// instead of another tool call; no tool has special termination semantics.
//
// A tool that fails does not end the turn: the error is handed back as that
// tool's result so the model can react to it, which is the whole reason a
// failed patch is recoverable without a new run.
//
// Nor does running long end the turn. When the exchange the loop itself
// produced outgrows the context policy, the oldest steps are folded into a
// checkpoint summary the model keeps reading, and the turn continues -- the
// history and the owner's input are never compacted away: the instructions
// and the actual request
// are the last thing a long turn should lose.
func (l *Loop) Run(ctx context.Context, alias, effort string, input ports.Message, history []ports.Message, options RunOptions) (RunResult, error) {
	target, ok := l.selected[alias]
	if !ok || target.Model == nil || target.ModelID == "" {
		return RunResult{}, fmt.Errorf("model alias %q is not configured", alias)
	}
	tools, definitions := l.filteredTools(ctx, options)
	messages := append([]ports.Message(nil), history...)
	if strings.TrimSpace(input.Content) != "" || len(input.Parts) > 0 {
		input.Role = ports.RoleUser
		messages = append(messages, input)
	}
	emit := newEmitter(options.OnEvent)
	// preserved is everything the caller handed in: instructions, durable
	// context, recent conversation, and the request itself. Compaction only
	// ever touches what the loop appended after it.
	window := newContextWindow(l.policy, messages)
	// overhead is what the request carries besides messages. The tool
	// catalog is snapshotted once per turn, so it is counted once too.
	overhead := DefinitionChars(definitions)
	result := RunResult{}
	steps := 0
	// interim is what the model said beside its tool calls, kept apart from
	// the window so compaction cannot fold it away before it is needed.
	var interim []string
	for {
		// The step boundary is also where a stopped turn actually stops.
		// Checking here rather than relying on the model adapter or a tool to
		// notice ctx means /stop is honoured even by a tool that ignores it.
		if err := ctx.Err(); err != nil {
			return result, err
		}
		// The step boundary is where steering lands: after any tool results
		// from the previous step are in the live history, before the model is
		// asked what to do next. Once a step is folded away the steer is kept
		// verbatim rather than summarized -- see contextWindow.
		if options.PendingInput != nil {
			window.tail = append(window.tail, options.PendingInput()...)
		}
		// The step boundary is also the compaction checkpoint: the live
		// window is brought back inside its budget here, never mid-step.
		if err := window.fit(overhead); err != nil {
			return result, err
		}
		response, err := target.Model.Generate(ctx, ports.ModelRequest{
			Model: target.ModelID, Messages: window.messages(), Tools: definitions,
			ReasoningEffort: effort, ProviderRouting: target.ProviderRouting,
			OutputModalities: options.OutputModalities,
		})
		if err != nil {
			return result, err
		}
		result.Usage = result.Usage.Add(response.Usage)
		assistant := response.Message
		if len(assistant.ToolCalls) == 0 {
			// A model that wrote its answer beside a tool call -- the lesson,
			// then a memory note that it was sent -- often ends with nothing
			// more to say. That answer is the reply; dropping it delivered
			// only the "Noted" line, for a turn that had written the message.
			if strings.TrimSpace(assistant.Content) == "" && len(assistant.Parts) == 0 && len(interim) > 0 {
				assistant.Content = strings.Join(interim, "\n\n")
			}
			result.Message = assistant
			result.ReasoningContent = response.ReasoningContent
			result.Checkpoint = window.handoff()
			return result, nil
		}
		if l.policy.MaxSteps > 0 && steps >= l.policy.MaxSteps {
			return result, ErrToolStepLimit
		}
		if text := strings.TrimSpace(assistant.Content); text != "" {
			interim = append(interim, text)
		}
		window.tail = append(window.tail, assistant)
		emit.event(Event{Kind: EventAssistantMessage, Message: assistant})
		// A response cut off at the output limit may have truncated arguments.
		// Nothing in it runs; each call is answered with an error so the model
		// issues it again, complete.
		if response.Truncated {
			window.tail = append(window.tail, truncatedCallResults(assistant.ToolCalls)...)
			steps++
			continue
		}
		resolved, err := resolveCalls(tools, options, assistant.ToolCalls)
		if err != nil {
			return result, err
		}
		window.tail = append(window.tail, l.runCalls(ctx, assistant.ToolCalls, resolved, emit)...)
		steps++
	}
}

// emitter serializes events to the caller's observer. Tool calls in a step
// finish concurrently, and the observer -- the progress indicator, the
// trace -- is written as a plain callback, so events are serialized here
// rather than at every consumer.
type emitter struct {
	mu      sync.Mutex
	observe func(Event)
}

func newEmitter(observe func(Event)) *emitter { return &emitter{observe: observe} }

func (e *emitter) event(event Event) {
	if e.observe == nil {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.observe(event)
}

// resolveCalls finds the tool for every call in a step before any of them
// runs: an unknown or disallowed name fails the step outright, and it should
// not have half the step's side effects behind it.
func resolveCalls(tools map[string]ports.Tool, options RunOptions, calls []ports.ToolCall) ([]ports.Tool, error) {
	resolved := make([]ports.Tool, len(calls))
	for i, call := range calls {
		tool, ok := tools[call.Name]
		if !ok || !allowsCall(options, call) {
			return nil, fmt.Errorf("%w: %s", ErrUnknownTool, call.Name)
		}
		resolved[i] = tool
	}
	return resolved, nil
}

// runCalls runs one step's calls concurrently. The model batched them because
// none depends on another's result -- a memory update and a web search, say --
// so waiting on them one at a time only adds their latencies. The results come
// back in the order the model issued the calls, which is the order providers
// expect them.
func (l *Loop) runCalls(ctx context.Context, calls []ports.ToolCall, tools []ports.Tool, emit *emitter) []ports.Message {
	results := make([]ports.Message, len(calls))
	var wg sync.WaitGroup
	for i, call := range calls {
		emit.event(Event{Kind: EventToolStart, Call: call})
		wg.Add(1)
		go func(i int, call ports.ToolCall, tool ports.Tool) {
			defer wg.Done()
			results[i] = l.runCall(ctx, call, tool, emit)
		}(i, call, tools[i])
	}
	wg.Wait()
	return results
}

// runCall runs one tool call. A failure is the call's result, as a JSON
// error the model reads, not the step's: the other calls still stand.
func (l *Loop) runCall(ctx context.Context, call ports.ToolCall, tool ports.Tool, emit *emitter) ports.Message {
	output, toolErr := tool.Execute(ctx, call.Arguments)
	kind := EventToolEnd
	if toolErr != nil {
		output, _ = json.Marshal(map[string]string{"error": toolErr.Error()})
		kind = EventToolError
	}
	// Bounded here rather than at compaction time: the newest step is never
	// folded away, so an unbounded result would otherwise be the one input
	// that can evade the budget entirely.
	message := ports.Message{Role: ports.RoleTool, Name: call.Name, ToolCallID: call.ID, Content: l.policy.boundToolResult(string(output))}
	emit.event(Event{Kind: kind, Call: call, Output: string(output), Err: toolErr, Message: message})
	return message
}

// truncatedCallResults answers each call of a response the output limit cut
// off. They are errors, so the model reads them as a failed call and re-issues it.
func truncatedCallResults(calls []ports.ToolCall) []ports.Message {
	messages := make([]ports.Message, 0, len(calls))
	for _, call := range calls {
		content, _ := json.Marshal(map[string]string{"error": fmt.Sprintf(
			"tool call %q was not executed: the response hit the output token limit, so its arguments may be truncated. Re-issue the call with complete arguments.", call.Name)})
		messages = append(messages, ports.Message{Role: ports.RoleTool, Name: call.Name, ToolCallID: call.ID, Content: string(content)})
	}
	return messages
}

// ToolDefinitions is the exact tool set a turn run with options would send to
// the model. It is what /capabilities and /context report on, so the manifest
// stays "only the tools actually available to the current turn".
func (l *Loop) ToolDefinitions(ctx context.Context, options RunOptions) []ports.ToolDefinition {
	_, definitions := l.filteredTools(ctx, options)
	return definitions
}

// ToolNames returns the tools available for a turn after applying the same
// allowlist filter used for the model request.
func (l *Loop) ToolNames(ctx context.Context, options RunOptions) []string {
	_, definitions := l.filteredTools(ctx, options)
	names := make([]string, 0, len(definitions))
	for _, definition := range definitions {
		names = append(names, definition.Name)
	}
	return names
}

// filteredTools is the exact tool set one turn runs on: the live catalog
// narrowed by the principal's role and the turn's allowlist. Executable tools
// and the definitions sent to the model come from the same snapshot, so they
// can never disagree.
func (l *Loop) filteredTools(ctx context.Context, options RunOptions) (map[string]ports.Tool, []ports.ToolDefinition) {
	tools, defs := l.resolve()

	// An admin-only tool is not offered to anyone else, by any allowlist:
	// neither its schema nor its executable reaches the turn. No principal is
	// not an admin.
	if !ports.IsAdmin(ctx) && slices.ContainsFunc(defs, func(d ports.ToolDefinition) bool { return d.AdminOnly }) {
		kept := make(map[string]ports.Tool, len(tools))
		for name, tool := range tools {
			kept[name] = tool
		}
		defs = slices.DeleteFunc(slices.Clone(defs), func(d ports.ToolDefinition) bool {
			if d.AdminOnly {
				delete(kept, d.Name)
			}
			return d.AdminOnly
		})
		tools = kept
	}

	// Without an allowlist the turn runs on the full catalog, which never
	// includes a tool scoped to another kind of turn.
	if options.AllowedTools == nil {
		defs = slices.DeleteFunc(slices.Clone(defs), func(d ports.ToolDefinition) bool { return d.TurnScoped })
	}
	// Apply explicit tool allowlist.
	if options.AllowedTools != nil {
		filtered := make([]ports.ToolDefinition, 0, len(defs))
		for _, d := range defs {
			switch {
			case options.AllowedTools[d.Name]:
				filtered = append(filtered, d)
			case len(allowedActions(options, d.Name)) > 0:
				// Only some actions are granted, so the model is shown a
				// definition describing only those: a turn should never be
				// offered a capability its allowlist would then refuse.
				filtered = append(filtered, narrowDefinition(tools[d.Name], d, allowedActions(options, d.Name)))
			}
		}
		defs = filtered
	}

	return tools, defs
}

// ScopedTool is a tool whose actions can be granted one at a time. A tool that
// covers a whole subject behind an "action" argument implements it so a
// restricted turn can be handed the read-only slice of it and nothing else.
type ScopedTool interface {
	DefinitionForActions(actions []string) ports.ToolDefinition
}

func allowsCall(options RunOptions, call ports.ToolCall) bool {
	if options.AllowedTools == nil || options.AllowedTools[call.Name] {
		return true
	}
	action := callAction(call)
	if action == "" {
		return false
	}
	return options.AllowedTools[call.Name+":"+action]
}

// callAction reads the "action" argument a scoped grant is checked against.
// Arguments that do not parse have no action, and a scoped grant denies them.
func callAction(call ports.ToolCall) string {
	var arguments struct {
		Action string `json:"action"`
	}
	if err := json.Unmarshal(call.Arguments, &arguments); err != nil {
		return ""
	}
	return strings.TrimSpace(arguments.Action)
}

func allowedActions(options RunOptions, name string) []string {
	actions := make([]string, 0, 2)
	for entry, allowed := range options.AllowedTools {
		if !allowed {
			continue
		}
		if action, found := strings.CutPrefix(entry, name+":"); found && action != "" {
			actions = append(actions, action)
		}
	}
	slices.Sort(actions)
	return actions
}

func narrowDefinition(tool ports.Tool, definition ports.ToolDefinition, actions []string) ports.ToolDefinition {
	if scoped, ok := tool.(ScopedTool); ok {
		return scoped.DefinitionForActions(actions)
	}
	return definition
}
