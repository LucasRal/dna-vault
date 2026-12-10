package store

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"dna-vault/api/internal/status"
)

// PackageStatusError says a package exists but is not in a status that allows
// what was asked. The handler turns it into a 409.
type PackageStatusError struct {
	Status string
}

func (e *PackageStatusError) Error() string {
	return fmt.Sprintf("the package is %s", e.Status)
}

// RequestRecovery records that a customer asked for a file back, in one
// transaction: a recovery request, the package moved to recovery_requested, a
// read job queued for the lab, and an audit event.
//
// # WHY RECOVERY IS GATED
//
// A request is all this does. It reads nothing. The sequence is in the lab's
// vault, which the platform cannot reach (rule 2), and the lab reads only
// when its operator approves (rule 4). So three independent things must line
// up before any letter leaves the vault:
//
//  1. the customer's token, to make the request;
//  2. a person inside the lab, to approve the read;
//  3. the customer's key, in the browser, to make sense of what comes back.
//
// Someone who steals the customer's token can ask, but the operator sees the
// request and what comes out is still encrypted. Someone who takes over the
// platform can queue a read job, but cannot make the lab act on it. No single
// party, and no single stolen secret, turns the vault into readable files.
//
// The status rule adds a fourth, simpler gate: only a package that is in the
// vault (vaulted, or already restored once) can be requested. Before that
// there is nothing to read; while a request is open, a second one is refused.
func (s *Store) RequestRecovery(ctx context.Context, owner, id string) (Recovery, error) {
	var recovery Recovery
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		// Lock the package row: two requests arriving together are handled
		// one after the other, and the second sees the first one's status.
		var current string
		err := tx.QueryRow(ctx, `
			SELECT status FROM packages WHERE id = $1 AND owner = $2 FOR UPDATE`,
			id, owner).Scan(&current)
		if errors.Is(err, pgx.ErrNoRows) {
			// Unknown, or someone else's: the same answer for both.
			return ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("read package: %w", err)
		}
		if !status.CanMove(status.Status(current), status.RecoveryRequested) {
			return &PackageStatusError{Status: current}
		}

		// Asked again while an earlier restored file still waits: that copy
		// is due for deletion now, not at the end of its hour.
		if current == string(status.Restored) {
			_, err := tx.Exec(ctx, `
				UPDATE recovery_requests SET expires_at = now()
				WHERE package_id = $1 AND result_key IS NOT NULL`, id)
			if err != nil {
				return fmt.Errorf("end waiting download: %w", err)
			}
		}

		recovery = Recovery{PackageID: id}
		err = tx.QueryRow(ctx, `
			INSERT INTO recovery_requests (package_id, requested_by) VALUES ($1, $2)
			RETURNING id::text, status, created_at`,
			id, owner).Scan(&recovery.ID, &recovery.Status, &recovery.CreatedAt)
		if err != nil {
			return fmt.Errorf("insert recovery request: %w", err)
		}
		if err := movePackage(ctx, tx, id, status.RecoveryRequested, nil); err != nil {
			return err
		}
		// The lab finds this job the next time it asks for work, and shows
		// it to its operator.
		_, err = tx.Exec(ctx, `
			INSERT INTO jobs (package_id, kind, recovery_request_id) VALUES ($1, 'read', $2)`,
			id, recovery.ID)
		if err != nil {
			return fmt.Errorf("queue read job: %w", err)
		}
		return audit(ctx, tx, "customer:"+owner, id, "recovery.requested", map[string]any{"recovery_id": recovery.ID})
	})
	if err != nil {
		return Recovery{}, err
	}
	return recovery, nil
}
