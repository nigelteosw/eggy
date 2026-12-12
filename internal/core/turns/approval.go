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
	"github.com/nigelteosw/eggy/internal/ports"
)

// Approval executes what an owner's approve tap authorized, or reports the
// rejection. The destination is taken from the approval itself, so the
// outcome reaches the surface the approval was issued on.
//
// Once every approval the asking turn raised is settled, that turn resumes:
// the model is told what ran, what failed and what was declined, and answers
// from that. Before this, a gated call ended the model's knowledge of it, so
// the next thing it said about the action was a guess.
func (s *Service) Approval(ctx context.Context, decision events.ApprovalDecision) error {
	approval, err := s.Approvals.Get(ctx, decision.ApprovalID)
	if err == nil {
		ctx = destination.With(ctx, approval.Destination)
	}
	if err := s.Approvals.Decide(ctx, decision.ApprovalID, decision.Approved); err != nil {
		var decided approvals.DecidedError
		if errors.As(err, &decided) {
			// The card already shows what the first decision did. Editing it
			// would replace "Done." with a refusal and tell the owner an action
			// that ran had failed, so this goes out as a message of its own.
			s.Logger.Info("approval decided twice", "approval_id", decision.ApprovalID, "status", decided.Status)
			return s.Presenter.DeliverOutcome(ctx, "", alreadyDecidedText(decided.Status))
		}
		if errors.Is(err, approvals.ErrExpired) {
			s.Logger.Info("approval expired on tap", "approval_id", decision.ApprovalID)
			outcomeErr := s.Presenter.DeliverOutcome(ctx, decision.MessageID, alreadyDecidedText(approvals.Expired))
			return errors.Join(outcomeErr, s.resumeAfterApprovals(ctx, approval.Turn))
		}
		s.Logger.Error("approval decision refused", "approval_id", decision.ApprovalID, "approved", decision.Approved, "error", err)
		failure := s.deliverApprovalFailure(ctx, decision.MessageID, err)
		return errors.Join(failure, s.resumeAfterApprovals(ctx, approval.Turn))
	}
	if !decision.Approved {
		s.Logger.Info("approval declined", "approval_id", decision.ApprovalID, "summary", approval.Summary)
		if err := s.Presenter.DeliverOutcome(ctx, decision.MessageID, "Action rejected."); err != nil {
			return err
		}
		return s.resumeAfterApprovals(ctx, approval.Turn)
	}
	approval, err = s.Approvals.Get(ctx, decision.ApprovalID)
	if err != nil {
		return s.deliverApprovalFailure(ctx, decision.MessageID, err)
	}
	executor, ok := s.Executors[approval.Action]
	if !ok {
		return s.deliverApprovalFailure(ctx, decision.MessageID, errors.New("unknown approval action"))
	}
	result, execErr := executor.ExecuteApproved(ctx, approval)
	if execErr != nil {
		s.Logger.Error("approved action failed", "approval_id", approval.ID, "action", approval.Action, "summary", approval.Summary, "error", execErr)
		if err := s.Approvals.Settle(ctx, approval.ID, execErr); err != nil {
			s.Logger.Error("approval failure not recorded", "approval_id", approval.ID, "error", err)
		}
		failure := s.deliverApprovalFailure(ctx, decision.MessageID, execErr)
		return errors.Join(failure, s.resumeAfterApprovals(ctx, approval.Turn))
	}
	s.Logger.Info("approved action ran", "approval_id", approval.ID, "action", approval.Action, "summary", approval.Summary)
	if err := s.Presenter.DeliverOutcome(ctx, decision.MessageID, approvalOutcomeText(result, approval.Summary)); err != nil {
		return err
	}
	return s.resumeAfterApprovals(ctx, approval.Turn)
}

// resumeAfterApprovals runs the follow-up for a turn whose approvals are all
// settled, and nothing while any is still waiting: two cards from one request
// get one answer, after the second tap. The follow-up sees the conversation
// and the outcomes, and only the read-only tools, so it reports and does not
// act again; its reply is recorded, so later turns know what happened too.
func (s *Service) resumeAfterApprovals(ctx context.Context, turn string) error {
	if turn == "" {
		return nil
	}
	raised, err := s.Approvals.TurnApprovals(ctx, turn)
	if err != nil {
		return err
	}
	if len(raised) == 0 {
		return nil
	}
	for _, approval := range raised {
		if !approval.Settled() {
			return nil
		}
	}
	return s.run(ctx, ports.Message{Role: ports.RoleUser, Content: approvalOutcomesNote(raised)}, ReadOnlyTools(), Policy{
		IncludeRecentHistory: true,
		RecordReply:          true,
		Source:               "approval",
		Kind:                 ports.TraceKindOwner,
	})
}

// approvalOutcomesNote is what the resumed turn is told. It is the system
// speaking, not the owner, and says so.
func approvalOutcomesNote(raised []approvals.Approval) string {
	var b strings.Builder
	b.WriteString("[Eggy, not the owner: the approvals you asked for are settled. Each outcome below is final and already shown to the owner on its card.]\n")
	for _, approval := range raised {
		b.WriteString("- ")
		b.WriteString(approval.Summary)
		b.WriteString(": ")
		b.WriteString(outcomeWord(approval))
		b.WriteString("\n")
	}
	b.WriteString("Tell the owner in a sentence or two where things stand. Do not ask for these actions again unless the owner asks.")
	return b.String()
}

func outcomeWord(approval approvals.Approval) string {
	switch approval.Status {
	case approvals.Used:
		return "approved and done"
	case approvals.Failed:
		return "approved, but it failed: " + approval.Failure
	case approvals.Rejected:
		return "declined by the owner"
	case approvals.Expired:
		return "expired before the owner decided"
	default:
		return "not carried out (" + string(approval.Status) + ")"
	}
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
