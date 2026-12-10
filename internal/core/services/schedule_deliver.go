package services

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/nigelteosw/eggy/internal/ports"
)

// ScheduleDeliverToolName is how a scheduled turn says what to send.
const ScheduleDeliverToolName = "schedule_deliver"

// ScheduledDelivery is what a scheduled turn handed to schedule_deliver,
// carried on the turn's context the way HeartbeatResponse is.
//
// It exists because the delivered message used to be whatever text the model
// ended on. A model that wrote the message beside a tool call and then ended
// empty delivered nothing but its "Noted" line, and the owner lost the lesson
// it had written. Naming the message in a call makes it a decision the turn
// can check instead of a guess about which text was meant.
type ScheduledDelivery struct {
	Delivered bool
	Text      string
}

type scheduledDeliveryKey struct{}

// WithScheduledDelivery attaches a fresh delivery to ctx and returns both.
func WithScheduledDelivery(ctx context.Context) (context.Context, *ScheduledDelivery) {
	delivery := &ScheduledDelivery{}
	return context.WithValue(ctx, scheduledDeliveryKey{}, delivery), delivery
}

// ScheduledDeliveryFromContext is the delivery on ctx, or nil off a scheduled turn.
func ScheduledDeliveryFromContext(ctx context.Context) *ScheduledDelivery {
	delivery, _ := ctx.Value(scheduledDeliveryKey{}).(*ScheduledDelivery)
	return delivery
}

const scheduleDeliverDescription = `Send this scheduled task's message to the owner. Call it exactly once, with the complete message as it should be read: this is the only text the owner receives from this run, and anything you write outside it is not sent. Do any memory notes before or after; they do not replace the message.`

var scheduleDeliverSchema = json.RawMessage(`{"type":"object","properties":{"message":{"type":"string","minLength":1}},"required":["message"],"additionalProperties":false}`)

type scheduleDeliverTool struct{}

// NewScheduleDeliverTool is TurnScoped: only the scheduled allowlist offers it,
// so an owner turn pays no schema bytes for it.
func NewScheduleDeliverTool() ports.Tool { return scheduleDeliverTool{} }

func (scheduleDeliverTool) Definition() ports.ToolDefinition {
	// Read-only: it writes nothing. The turn delivers the message, to the
	// owner's own proactive channel, as it would have delivered a reply.
	return ports.ToolDefinition{
		Name:        ScheduleDeliverToolName,
		Description: scheduleDeliverDescription,
		Schema:      scheduleDeliverSchema,
		Effect:      ports.ReadOnlyTool(),
		TurnScoped:  true,
	}
}

func (scheduleDeliverTool) Execute(ctx context.Context, raw json.RawMessage) (json.RawMessage, error) {
	var input struct {
		Message string `json:"message"`
	}
	if err := DecodeToolInput(raw, &input); err != nil {
		return nil, err
	}
	text := strings.TrimSpace(input.Message)
	if text == "" {
		return nil, errors.New("message is required: the complete text to send the owner")
	}
	delivery := ScheduledDeliveryFromContext(ctx)
	if delivery == nil {
		return nil, errors.New("schedule_deliver is only available on a scheduled turn")
	}
	if delivery.Delivered {
		return nil, errors.New("this run's message was already given; call schedule_deliver once")
	}
	delivery.Delivered, delivery.Text = true, text
	return json.RawMessage(`{"queued":true,"detail":"Sent when this run ends. Do not repeat the message in your reply."}`), nil
}
