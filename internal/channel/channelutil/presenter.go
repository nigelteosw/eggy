package channelutil

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/nigelteosw/eggy/internal/core/toolsteps"
	"github.com/nigelteosw/eggy/internal/ports"
)

// Presenter is the surface-side rendering internal/core/turns asks for
// (turns.Presenter). It lives here rather than in the core for two reasons:
// the core may not import a channel package, and a typing hint and an
// edited-in-place "Calling X..." message are affordances a channel either has
// or doesn't -- this package is exactly the code that degrades gracefully
// when it doesn't.
type Presenter struct {
	Channel ports.Channel
}

// StartTyping shows work-in-progress on whichever channel ctx resolves to,
// and returns the function that stops it. A no-op on a channel with no
// typing indicator.
func (p Presenter) StartTyping(ctx context.Context) func() {
	return StartTyping(ctx, p.Channel, 4*time.Second)
}

// ShowToolCalls returns a tool-call callback and a matching finish function
// that surface a live "Calling <tool>..." indicator. On a channel with a
// status line (ports.ProgressChannel -- the browser, which draws it beside
// its typing dots) the status stays out of the conversation and the final
// reply simply supersedes it. Elsewhere it is one message edited in place as
// more tools are called -- the same DeliverTrackable/EditText mechanism a
// coding run's progress uses, reused here so an ordinary tool call (e.g.
// current_time) is visible mid-turn too, not folded silently into the final
// reply. finish is always safe to call, a no-op if no tool was ever called.
func (p Presenter) ShowToolCalls(ctx context.Context) (onToolCall func(ports.ToolCall), finish func()) {
	var messageID, shown string
	var calls []string
	render := func(text string) {
		// A second call to a tool already listed leaves the line as it was.
		// Telegram refuses an edit that changes nothing, and taking that
		// refusal as a failed edit sent a second line and orphaned the first,
		// which then outlived the turn because only the newest is deleted.
		if messageID != "" && text == shown {
			return
		}
		if messageID != "" && EditText(ctx, p.Channel, messageID, text) == nil {
			shown = text
			return
		}
		if id, err := DeliverTrackable(ctx, p.Channel, text); err == nil {
			messageID, shown = id, text
		}
	}
	onToolCall = func(call ports.ToolCall) {
		calls = append(calls, call.Name)
		// A status channel gets this call alone, so the browser keeps each call
		// as its own step. The cumulative line is only for a surface that can
		// show nothing but one growing message.
		step := toolsteps.For(call.Name, call.Arguments)
		if err := ShowProgress(ctx, p.Channel, ports.Progress{Text: step.Label, Detail: step.Detail}); !errors.Is(err, ErrProgressUnsupported) {
			return
		}
		render(progressLine(calls))
	}
	finish = func() {
		// Only the message form needs settling: a status line has nothing
		// left to say once the reply that replaces it is on its way.
		if messageID == "" {
			return
		}
		// A progress line that can be removed is removed: the reply is the answer,
		// and the steps are not worth keeping in the chat. A channel that cannot
		// delete it keeps the one-line summary.
		if err := DeleteText(ctx, p.Channel, messageID); err == nil {
			return
		}
		render(progressDone(calls))
	}
	return onToolCall, finish
}

// DeliverOutcome reports an approve/reject outcome, editing the original
// message when the surface supports it.
func (p Presenter) DeliverOutcome(ctx context.Context, messageID, text string) error {
	return DeliverOutcome(ctx, p.Channel, messageID, text)
}

// progressLine is the status while a turn works: each distinct action once, in
// the order it started.
func progressLine(calls []string) string {
	return progressLabels(calls) + "…"
}

// progressDone is what remains once the turn has finished with its tools.
func progressDone(calls []string) string {
	return progressLabels(calls) + "."
}

func progressLabels(calls []string) string {
	seen := map[string]bool{}
	var labels []string
	for _, name := range calls {
		label := toolsteps.Label(name)
		if seen[label] {
			continue
		}
		seen[label] = true
		labels = append(labels, label)
	}
	return strings.Join(labels, ", ")
}
