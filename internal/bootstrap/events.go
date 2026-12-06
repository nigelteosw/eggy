package bootstrap

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"

	"github.com/nigelteosw/eggy/internal/commands"
	"github.com/nigelteosw/eggy/internal/config"
	"github.com/nigelteosw/eggy/internal/core/destination"
	"github.com/nigelteosw/eggy/internal/core/events"
	"github.com/nigelteosw/eggy/internal/ports"
)

// App's runtime behavior once NewApp has wired it is split across three
// files: this one is event dispatch (HandleEvent/Enqueue/processEvent), run.go
// is the daemon loop (Run) and the schedule tick, and heartbeat.go is the
// periodic check-in. What happens *inside* a turn -- the tool allowlists, the
// context it is built from, and the owner/scheduled distinction -- is
// internal/core/turns, which these files only route into. See app.go for
// construction, and turn_presenter.go for the surface-side rendering that
// package asks for.

func (a *App) HandleEvent(ctx context.Context, event events.Event) error {
	return a.dispatcher.Handle(ctx, event)
}

// Enqueue hands an event to the loop without blocking: a web request or a
// webhook must not park waiting for queue space.
//
// ctx is checked explicitly rather than as a third select case. With default
// present, a `case <-ctx.Done()` can never fire -- select takes default the
// moment no other case is ready -- so a cancelled context reported "event
// queue is full", which is both wrong and misleading when debugging.
func (a *App) Enqueue(ctx context.Context, event events.Event) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	select {
	case a.eventQueue <- event:
		return nil
	default:
		return errors.New("event queue is full")
	}
}

func (a *App) processEvent(ctx context.Context, event events.Event) error {
	switch event.Type {
	case events.TypeMessage:
		// Ingress is where a destination is checked, so a producer that
		// stamped something undeliverable fails here rather than after a
		// model call whose reply then has nowhere honest to go.
		if err := event.Destination.Validate(); err != nil {
			return err
		}
		message, err := decodeMessage(event)
		if err != nil {
			return err
		}
		source := strings.TrimSpace(event.Source)
		if source == "" {
			source = "telegram"
		}
		// A verified Telegram sender may ask /web for a browser login.
		// The mark needs all three: an explicit Telegram source, an
		// explicit Telegram destination, and the sender the webhook
		// verified. The empty-source default above is a delivery fallback,
		// not evidence of where anything came from.
		if event.Source == "telegram" && event.Destination.Kind == destination.Telegram && event.SenderID != "" {
			ctx = commands.WithWebLoginSender(ctx, event.SenderID)
			fields := strings.Fields(message.Text)
			if len(fields) == 1 && a.telegramControls != nil {
				command := strings.SplitN(fields[0], "@", 2)[0]
				if command == "/menu" || command == "/settings" {
					return a.telegramControls.Show(destination.With(ctx, event.Destination), strings.TrimPrefix(command, "/"), "")
				}
			}
		}
		return a.turnService.OwnerMessage(destination.With(ctx, event.Destination), ports.Message{
			Role: ports.RoleUser, Content: message.Prompt(), Parts: message.Parts,
		}, source)
	case events.TypeControl:
		if event.Source != "telegram" || event.Destination.Kind != destination.Telegram || event.SenderID == "" || a.telegramControls == nil {
			return errors.New("control surface unavailable")
		}
		var request events.ControlRequest
		if err := json.Unmarshal(event.Payload, &request); err != nil {
			return err
		}
		ctx = commands.WithWebLoginSender(ctx, event.SenderID)
		return a.telegramControls.Callback(destination.With(ctx, event.Destination), request.Data, request.MessageID, request.CallbackID)
	case events.TypeSchedule:
		message, err := decodeMessage(event)
		if err != nil {
			return err
		}
		unprompted, reachable := a.unpromptedContext(ctx, event)
		if !reachable {
			return nil
		}
		return a.turnService.ScheduledTurn(unprompted, message.Text)
	case events.TypeScheduledMessage:
		// A deterministic, pre-rendered notification (a reminder or
		// watchdog-style check-in): delivered verbatim with no model call at
		// all, as distinct from TypeSchedule above.
		message, err := decodeMessage(event)
		if err != nil {
			return err
		}
		unprompted, reachable := a.unpromptedContext(ctx, event)
		if !reachable {
			return nil
		}
		if err := a.channel.Deliver(unprompted, message.Text); err != nil {
			return err
		}
		// Recorded only once delivered: the owner's next plain reply
		// ("yeah just submitted") is read against this history, and it must
		// not refer to a reminder that never arrived.
		return a.conversation.Record(ctx, destination.FromContext(unprompted).ConversationID(), ports.Message{Role: ports.RoleAssistant, Content: message.Text}, "schedule")
	case events.TypeApproval:
		var decision events.ApprovalDecision
		if err := json.Unmarshal(event.Payload, &decision); err != nil {
			return err
		}
		return a.turnService.Approval(ctx, decision)
	default:
		return errors.New("unsupported event type")
	}
}

// unpromptedContext addresses an unprompted event to where its owner can be
// reached. The destination is decided here, never taken from the event: an
// event naming a web thread must not turn a reminder into a push to it. An
// owner with no channel is skipped, which is not a failure.
func (a *App) unpromptedContext(ctx context.Context, event events.Event) (context.Context, bool) {
	dest, reachable := a.proactiveDestination(event.Owner)
	if !reachable {
		slog.Warn("skipping unprompted output: the account has no channel for it", "event_id", event.ID, "account", event.Owner)
		return ctx, false
	}
	return destination.With(ctx, dest), true
}

func decodeMessage(event events.Event) (events.Message, error) {
	var message events.Message
	if err := json.Unmarshal(event.Payload, &message); err != nil {
		return events.Message{}, err
	}
	return message, nil
}

// proactiveDestination is where unprompted output for an account goes --
// heartbeat check-ins, scheduled turns and reminders -- or false when it can
// be reached nowhere. The deployment's channel is config.ProactiveChannel;
// this adds the per-account half, read from the live account list so a link
// made since boot counts. A new channel is a case here and one there.
//
// This is a decision, not a default. Every proactive path stamps it on ctx
// explicitly instead of relying on destination.FromContext's Telegram
// fallback, so no path silently falls through to a channel the account is
// not on.
func (a *App) proactiveDestination(accountID string) (destination.Destination, bool) {
	switch a.config.ProactiveChannel() {
	case config.TelegramConnection:
		if record, ok := a.accountRecord(accountID); ok && record.TelegramUserID != 0 {
			return destination.Destination{Kind: destination.Telegram}, true
		}
	}
	return destination.Destination{}, false
}

func newRunID() string {
	data := make([]byte, 6)
	_, _ = rand.Read(data)
	return hex.EncodeToString(data)
}
