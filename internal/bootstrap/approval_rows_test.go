package bootstrap

import (
	"context"
	"sync"

	"github.com/nigelteosw/eggy/internal/core/approvals"
	"github.com/nigelteosw/eggy/internal/ports"
)

// approvalRows is an in-memory ports.ApprovalStore for this package's fakes.
type approvalRows struct {
	rowsMu sync.Mutex
	rows   map[string]approvals.Approval
}

func (r *approvalRows) CreateApproval(_ context.Context, approval approvals.Approval) error {
	r.rowsMu.Lock()
	defer r.rowsMu.Unlock()
	if r.rows == nil {
		r.rows = map[string]approvals.Approval{}
	}
	r.rows[approval.ID] = approval
	return nil
}

func (r *approvalRows) GetApproval(_ context.Context, id string) (approvals.Approval, error) {
	r.rowsMu.Lock()
	defer r.rowsMu.Unlock()
	approval, ok := r.rows[id]
	if !ok {
		return approvals.Approval{}, ports.ErrApprovalNotFound
	}
	return approval, nil
}

func (r *approvalRows) UpdateApproval(_ context.Context, id string, mutate func(*approvals.Approval) error) (approvals.Approval, error) {
	r.rowsMu.Lock()
	defer r.rowsMu.Unlock()
	approval, ok := r.rows[id]
	if !ok {
		return approvals.Approval{}, ports.ErrApprovalNotFound
	}
	if err := mutate(&approval); err != nil {
		return approvals.Approval{}, err
	}
	r.rows[id] = approval
	return approval, nil
}

func (r *approvalRows) ListApprovals(context.Context) ([]approvals.Approval, error) {
	r.rowsMu.Lock()
	defer r.rowsMu.Unlock()
	list := make([]approvals.Approval, 0, len(r.rows))
	for _, approval := range r.rows {
		list = append(list, approval)
	}
	return list, nil
}
