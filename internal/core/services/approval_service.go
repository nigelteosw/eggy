package services

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/nigelteosw/eggy/internal/core/approvals"
	"github.com/nigelteosw/eggy/internal/core/destination"
	"github.com/nigelteosw/eggy/internal/ports"
)

type ApprovalService struct {
	store ports.MachineStore
	now   func() time.Time
	ttl   time.Duration
	// defaultMode is what config.yaml asked for, used only until the owner
	// chooses at runtime. A stored choice always wins: config is where the
	// deployment starts, not a standing instruction that overrides the person
	// operating it.
	defaultMode ports.ApprovalMode
	// generation reports the current shared integration generation, bound
	// into every approval and rechecked before it is consumed. Nil means
	// no shared integration is connected and every approval is at 0.
	generation func(context.Context) uint64
}

// BindGeneration makes approvals carry and recheck the shared integration
// generation. Bootstrap wires it to the Google grant store once that exists;
// until then approvals are stamped 0 and 0 is what they are checked against.
func (s *ApprovalService) BindGeneration(generation func(context.Context) uint64) {
	s.generation = generation
}

func (s *ApprovalService) currentGeneration(ctx context.Context) uint64 {
	if s.generation == nil {
		return 0
	}
	return s.generation(ctx)
}

func NewApprovalService(store ports.MachineStore, now func() time.Time, ttl time.Duration, defaultMode ports.ApprovalMode) *ApprovalService {
	if !defaultMode.Valid() {
		defaultMode = ports.ModeNormal
	}
	return &ApprovalService{store: store, now: now, ttl: ttl, defaultMode: defaultMode}
}

func (s *ApprovalService) Request(ctx context.Context, action approvals.Action, payload any, summary string) (approvals.Approval, error) {
	canonical, digest, err := canonicalPayload(payload)
	if err != nil {
		return approvals.Approval{}, err
	}
	principal, err := ports.PrincipalFromContext(ctx)
	if err != nil {
		return approvals.Approval{}, err
	}
	now := s.now()
	approval := approvals.Approval{
		ID: randomID(), Action: action, PayloadDigest: digest, Payload: canonical, Summary: summary,
		Status: approvals.Pending, CreatedAt: now, ExpiresAt: now.Add(s.ttl),
		Destination:           destination.FromContext(ctx),
		AccountID:             principal.AccountID,
		IntegrationGeneration: s.currentGeneration(ctx),
		Turn:                  TurnIDFromContext(ctx),
	}
	return approval, s.store.CreateApproval(ctx, approval)
}

// Get is one of the calling account's approvals.
func (s *ApprovalService) Get(ctx context.Context, id string) (approvals.Approval, error) {
	return s.store.GetApproval(ctx, id)
}

// TurnApprovals is every approval the given turn raised, oldest first.
func (s *ApprovalService) TurnApprovals(ctx context.Context, turn string) ([]approvals.Approval, error) {
	if turn == "" {
		return nil, nil
	}
	all, err := s.store.ListApprovals(ctx)
	if err != nil {
		return nil, err
	}
	var raised []approvals.Approval
	now := s.now()
	for _, approval := range all {
		if approval.Turn != turn {
			continue
		}
		if approval.Status == approvals.Pending && !approval.ExpiresAt.IsZero() && !now.Before(approval.ExpiresAt) {
			if updated, updateErr := s.store.UpdateApproval(ctx, approval.ID, func(candidate *approvals.Approval) error {
				if candidate.Status == approvals.Pending && !now.Before(candidate.ExpiresAt) {
					candidate.Status = approvals.Expired
				}
				return nil
			}); updateErr == nil {
				approval = updated
			} else {
				approval.Status = approvals.Expired
			}
		}
		raised = append(raised, approval)
	}
	slices.SortFunc(raised, func(a, b approvals.Approval) int { return a.CreatedAt.Compare(b.CreatedAt) })
	return raised, nil
}

func (s *ApprovalService) Decide(ctx context.Context, id string, approved bool) error {
	// The expiry transition is committed and the error returned afterwards,
	// rather than returned from the mutation. A store discards the whole
	// update when the mutation errors, so marking the record Expired and
	// returning ErrExpired in the same breath threw the mark away: the
	// approval stayed Pending, deciding it failed again next time, and the
	// count of "approvals waiting" could only ever grow. Nothing else can
	// retire one, since Decide is the only path that checks the window.
	expired := false
	_, err := s.store.UpdateApproval(ctx, id, func(approval *approvals.Approval) error {
		if approval.Status != approvals.Pending {
			return approvals.DecidedError{Status: approval.Status}
		}
		if !s.now().Before(approval.ExpiresAt) {
			approval.Status = approvals.Expired
			expired = true
			return nil
		}
		if approved {
			approval.Status = approvals.Approved
		} else {
			approval.Status = approvals.Rejected
		}
		approval.DecidedAt = s.now()
		return nil
	})
	if errors.Is(err, ports.ErrApprovalNotFound) {
		return approvals.ErrNotAuthorized
	}
	if err != nil {
		return err
	}
	if expired {
		return approvals.ErrExpired
	}
	return nil
}

// Pending is every approval still awaiting a decision, oldest first.
//
// Expired ones are included rather than filtered out. An approval whose
// window has closed still sits in state as Pending -- that is what the status
// tool counts -- so hiding it here would leave the owner staring at a count
// they cannot reconcile with any list. Reporting it and letting the caller
// see ExpiresAt is what makes a stale approval explicable instead of a
// phantom.
func (s *ApprovalService) Pending(ctx context.Context) ([]approvals.Approval, error) {
	all, err := s.store.ListApprovals(ctx)
	if err != nil {
		return nil, err
	}
	pending := make([]approvals.Approval, 0, len(all))
	for _, approval := range all {
		if approval.Status == approvals.Pending {
			pending = append(pending, approval)
		}
	}
	slices.SortFunc(pending, func(a, b approvals.Approval) int { return a.CreatedAt.Compare(b.CreatedAt) })
	return pending, nil
}

// Mode reports how much the owner is currently being asked.
//
// The stored mode wins, the configured default fills in for state written
// before modes existed, and the retired boolean is honoured on the way past:
// an owner who left the old bypass on must not have the gate come back on
// under them because a field was renamed.
func (s *ApprovalService) Mode(ctx context.Context) (ports.ApprovalMode, error) {
	state, err := s.store.Load(ctx)
	if err != nil {
		return "", err
	}
	if state.ApprovalMode.Valid() {
		return state.ApprovalMode, nil
	}
	if state.ApprovalAutoMode {
		return ports.ModeAuto, nil
	}
	return s.defaultMode, nil
}

// SetMode changes it durably. It lives here rather than on a surface because
// the gate, the approval records, and this switch are one authority: a second
// place that decided "does this need approval" would be a second answer to the
// question the gate exists to answer.
func (s *ApprovalService) SetMode(ctx context.Context, mode ports.ApprovalMode) error {
	if !mode.Valid() {
		return fmt.Errorf("approval mode %q must be strict, normal or auto", mode)
	}
	_, err := s.store.Update(ctx, func(state *ports.State) error {
		state.ApprovalMode = mode
		// Cleared as it is superseded, so the retired field cannot come back
		// later and contradict an explicit choice.
		state.ApprovalAutoMode = false
		return nil
	})
	return err
}

// Invalidate marks a pending approval unusable without changing approvals
// that were already decided or consumed.
func (s *ApprovalService) Invalidate(ctx context.Context, id string) error {
	_, err := s.store.UpdateApproval(ctx, id, func(approval *approvals.Approval) error {
		if approval.Status != approvals.Pending {
			return approvals.ErrNotAuthorized
		}
		approval.Status, approval.DecidedAt = approvals.Invalidated, s.now()
		return nil
	})
	if errors.Is(err, ports.ErrApprovalNotFound) {
		return approvals.ErrNotAuthorized
	}
	return err
}

// Settle records how an approved call ended. Authorize marks it Used before
// it runs; a call that then failed is Failed, so a resumed turn can tell the
// model it did not happen.
func (s *ApprovalService) Settle(ctx context.Context, id string, failure error) error {
	if failure == nil {
		return nil
	}
	_, err := s.store.UpdateApproval(ctx, id, func(approval *approvals.Approval) error {
		approval.Status, approval.Failure = approvals.Failed, failure.Error()
		return nil
	})
	return err
}

func (s *ApprovalService) Authorize(ctx context.Context, action approvals.Action, payload any, approvalID string) error {
	_, digest, err := canonicalPayload(payload)
	if err != nil {
		return err
	}
	principal, err := ports.PrincipalFromContext(ctx)
	if err != nil {
		return err
	}
	generation := s.currentGeneration(ctx)
	// A refusal that changes the record (expiry, a stale generation) is
	// committed and returned afterwards: a store discards the whole update
	// when the mutation errors, so returning the error here would throw the
	// status change away and leave the approval looking usable.
	var refusal error
	_, err = s.store.UpdateApproval(ctx, approvalID, func(approval *approvals.Approval) error {
		refusal = nil
		if approval.Action != action || approval.Status != approvals.Approved {
			return approvals.ErrNotAuthorized
		}
		// The store only returned this account's approvals, so a mismatch
		// here is a record written by an older build or a bug; either way
		// it is not this account's to consume. A legacy approval carries
		// no account and is refused the same way.
		if approval.AccountID != principal.AccountID {
			return approvals.ErrNotAuthorized
		}
		if !s.now().Before(approval.ExpiresAt) {
			approval.Status = approvals.Expired
			refusal = approvals.ErrExpired
			return nil
		}
		if approval.PayloadDigest != digest {
			return approvals.ErrPayloadMismatch
		}
		if approval.IntegrationGeneration != generation {
			approval.Status = approvals.Invalidated
			approval.DecidedAt = s.now()
			refusal = approvals.ErrStaleGeneration
			return nil
		}
		approval.Status = approvals.Used
		return nil
	})
	if errors.Is(err, ports.ErrApprovalNotFound) {
		return approvals.ErrNotAuthorized
	}
	if err != nil {
		return err
	}
	return refusal
}

func canonicalPayload(payload any) (json.RawMessage, string, error) {
	data, err := json.Marshal(payload)
	if err != nil {
		return nil, "", fmt.Errorf("encode approval payload: %w", err)
	}
	var value any
	if err := json.Unmarshal(data, &value); err != nil {
		return nil, "", fmt.Errorf("canonicalize approval payload: %w", err)
	}
	canonical, err := json.Marshal(value)
	if err != nil {
		return nil, "", err
	}
	sum := sha256.Sum256(canonical)
	return canonical, hex.EncodeToString(sum[:]), nil
}

func randomID() string {
	data := make([]byte, 16)
	if _, err := rand.Read(data); err != nil {
		panic(errors.New("crypto/rand unavailable"))
	}
	return hex.EncodeToString(data)
}
