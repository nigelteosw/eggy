package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/nigelteosw/eggy/internal/core/approvals"
	"github.com/nigelteosw/eggy/internal/ports"
)

// The approvals table predates this file: it held the same JSON records when
// approvals were part of State and rewritten wholesale with it. Each is now
// read and written on its own, under the same single connection, so the
// table and every row in it are unchanged and a rollback still reads them.

func (s *StateStore) CreateApproval(ctx context.Context, approval approvals.Approval) error {
	account, err := accountOf(ctx)
	if err != nil {
		return err
	}
	record, err := json.Marshal(approval)
	if err != nil {
		return err
	}
	if _, err := s.db.ExecContext(ctx, `INSERT INTO approvals (id, account_id, record) VALUES (?, ?, ?)`, approval.ID, account, string(record)); err != nil {
		return fmt.Errorf("write approval %s: %w", approval.ID, err)
	}
	return nil
}

func (s *StateStore) GetApproval(ctx context.Context, id string) (approvals.Approval, error) {
	account, err := accountOf(ctx)
	if err != nil {
		return approvals.Approval{}, err
	}
	return getApproval(ctx, s.db, account, id)
}

func (s *StateStore) UpdateApproval(ctx context.Context, id string, mutate func(*approvals.Approval) error) (approvals.Approval, error) {
	account, err := accountOf(ctx)
	if err != nil {
		return approvals.Approval{}, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return approvals.Approval{}, err
	}
	defer func() { _ = tx.Rollback() }()
	approval, err := getApproval(ctx, tx, account, id)
	if err != nil {
		return approvals.Approval{}, err
	}
	if err := mutate(&approval); err != nil {
		return approvals.Approval{}, err
	}
	record, err := json.Marshal(approval)
	if err != nil {
		return approvals.Approval{}, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE approvals SET record = ? WHERE id = ? AND account_id = ?`, string(record), id, account); err != nil {
		return approvals.Approval{}, fmt.Errorf("write approval %s: %w", id, err)
	}
	return approval, tx.Commit()
}

func (s *StateStore) ListApprovals(ctx context.Context) ([]approvals.Approval, error) {
	account, err := accountOf(ctx)
	if err != nil {
		return nil, err
	}
	var list []approvals.Approval
	err = scanRows(ctx, s.db, `SELECT id, record FROM approvals WHERE account_id = ? ORDER BY id`, func(scan func(...any) error) error {
		var id, record string
		if err := scan(&id, &record); err != nil {
			return err
		}
		var approval approvals.Approval
		if err := json.Unmarshal([]byte(record), &approval); err != nil {
			return fmt.Errorf("decode approval %s: %w", id, err)
		}
		list = append(list, approval)
		return nil
	}, account)
	return list, err
}

func getApproval(ctx context.Context, source rows, account, id string) (approvals.Approval, error) {
	var record string
	err := source.QueryRowContext(ctx, `SELECT record FROM approvals WHERE id = ? AND account_id = ?`, id, account).Scan(&record)
	if errors.Is(err, sql.ErrNoRows) {
		return approvals.Approval{}, ports.ErrApprovalNotFound
	}
	if err != nil {
		return approvals.Approval{}, err
	}
	var approval approvals.Approval
	if err := json.Unmarshal([]byte(record), &approval); err != nil {
		return approvals.Approval{}, fmt.Errorf("decode approval %s: %w", id, err)
	}
	return approval, nil
}
