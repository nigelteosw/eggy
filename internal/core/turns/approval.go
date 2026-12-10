package turns

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/nigelteosw/eggy/internal/core/approvals"
	"github.com/nigelteosw/eggy/internal/core/destination"
	"github.com/nigelteosw/eggy/internal/core/events"
)

// Approval executes what an owner's approve tap authorized, or reports the
// rejection. The destination is taken from the approval itself, so the
// outcome reaches the surface the approval was issued on.
func (s *Service) Approval(ctx context.Context, decision events.ApprovalDecision) error {
	preState, err := s.Store.Load(ctx)
	if err != nil {
		return err
	}
	ctx = destination.With(ctx, preState.Approvals[decision.ApprovalID].Destination)
	if err := s.Approvals.Decide(ctx, decision.ApprovalID, decision.Approved); err != nil {
		var decided approvals.DecidedError
		if errors.As(err, &decided) {
			// The card already shows what the first decision did. Editing it
			// would replace "Done." with a refusal and tell the owner an action
			// that ran had failed, so this goes out as a message of its own.
			return s.Presenter.DeliverOutcome(ctx, "", alreadyDecidedText(decided.Status))
		}
		return s.deliverApprovalFailure(ctx, decision.MessageID, err)
	}
	if !decision.Approved {
		return s.Presenter.DeliverOutcome(ctx, decision.MessageID, "Action rejected.")
	}
	state, err := s.Store.Load(ctx)
	if err != nil {
		return s.deliverApprovalFailure(ctx, decision.MessageID, err)
	}
	approval := state.Approvals[decision.ApprovalID]
	executor, ok := s.Executors[approval.Action]
	if !ok {
		return s.deliverApprovalFailure(ctx, decision.MessageID, errors.New("unknown approval action"))
	}
	result, err := executor.ExecuteApproved(ctx, approval)
	if err != nil {
		return s.deliverApprovalFailure(ctx, decision.MessageID, err)
	}
	return s.Presenter.DeliverOutcome(ctx, decision.MessageID, approvalOutcomeText(result, approval.Summary))
}

// approvalOutcomeText renders what the owner reads after an approve tap.
//
// A tool that can say what it just did says it in its own result, under
// "summary" -- in the file whoever added the action was already editing, the
// same reason a tool declares its own effect there rather than in a table here.
// Anything else falls back to the record itself, which is right for an MCP tool
// this repository cannot write a sentence for, and wrong enough for the tools
// it can that they should carry a summary.
//
// Failing both, the owner reads the approval's own sentence in the past tense,
// so the outcome names what ran instead of printing the raw result. The raw
// form is kept only when there is no sentence to fall back on.
func approvalOutcomeText(result any, sentence string) string {
	text, isText := result.(string)
	if !isText {
		return fallbackOutcome(fmt.Sprintf("%v", result), sentence)
	}
	var payload struct {
		Summary string `json:"summary"`
	}
	if err := json.Unmarshal([]byte(text), &payload); err == nil && strings.TrimSpace(payload.Summary) != "" {
		return "Done. " + payload.Summary
	}
	return fallbackOutcome(text, sentence)
}

func fallbackOutcome(raw, sentence string) string {
	if s := strings.TrimSpace(sentence); s != "" {
		return "Done. " + s
	}
	return "Approved action completed: " + raw
}

// deliverApprovalFailure tells the owner an approve/reject tap didn't go
// through, instead of leaving execErr to only reach the server log. Without
// this, a tap that produces no visible outcome at all is indistinguishable
// from a broken button, and the owner has no way to learn what actually
// failed. Still returns execErr so the failure remains logged server-side.
func (s *Service) deliverApprovalFailure(ctx context.Context, messageID string, execErr error) error {
	if deliverErr := s.Presenter.DeliverOutcome(ctx, messageID, fmt.Sprintf("Action failed: %v", execErr)); deliverErr != nil {
		return errors.Join(execErr, deliverErr)
	}
	return execErr
}

// alreadyDecidedText answers a tap on an approval that was decided before it:
// nothing ran this time, and the sentence says what the first decision was.
func alreadyDecidedText(status approvals.Status) string {
	switch status {
	case approvals.Approved, approvals.Used:
		return "That one was already approved, so nothing ran a second time."
	case approvals.Rejected:
		return "That one was already declined. Ask again if you want it done."
	case approvals.Expired:
		return "That approval expired before it was decided. Ask again if you still want it."
	default:
		return "That approval can no longer be used. Ask again if you still want it."
	}
}
