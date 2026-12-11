package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// FailedPackage is a failed package whose files are due for deletion.
type FailedPackage struct {
	PackageID string
	Keys      []string // every object it still has: upload, design, reads
}

// FailedToPurge lists the failed packages that have been failed for longer
// than retention and still have files on the platform.
//
// # WHY A RETENTION, AND NOT AT ONCE
//
// A failure is the moment someone wants to look: what was uploaded, what the
// codec produced, what the lab read back. So the files stay for a while. But
// they are the customer's data, and "kept for debugging" must not quietly
// become "kept for ever": after the retention the worker deletes them,
// whatever the failure was.
//
// A failed package never changes again, so updated_at is the moment it failed.
// The database's clock decides what is due, as for stale jobs.
func (s *Store) FailedToPurge(ctx context.Context, retention time.Duration) ([]FailedPackage, error) {
	// array_remove(..., NULL) drops the keys that are not set; the sub-select
	// adds the reads of the package's jobs. `|| ` joins two arrays.
	rows, err := s.pool.Query(ctx, `
		SELECT p.id::text,
		       array_remove(ARRAY[p.upload_key, p.design_key], NULL)
		       || ARRAY(SELECT DISTINCT j.reads_key FROM jobs j
		                WHERE j.package_id = p.id AND j.reads_key IS NOT NULL)
		FROM packages p
		WHERE p.status = 'failed' AND p.purged_at IS NULL
		  AND p.updated_at <= now() - $1 * interval '1 second'
		ORDER BY p.updated_at`, retention.Seconds())
	if err != nil {
		return nil, fmt.Errorf("list failed packages: %w", err)
	}
	due, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (FailedPackage, error) {
		var f FailedPackage
		err := row.Scan(&f.PackageID, &f.Keys)
		return f, err
	})
	if err != nil {
		return nil, fmt.Errorf("read failed packages: %w", err)
	}
	return due, nil
}

// PurgeFailed records that a failed package's files were deleted: its file
// pointers are cleared and purged_at is set. The package stays failed, with
// its reason. Calling it again changes nothing.
//
// The worker calls it only after the object store confirmed every delete.
func (s *Store) PurgeFailed(ctx context.Context, packageID string) error {
	return s.inTx(ctx, func(tx pgx.Tx) error {
		var current string
		var purged bool
		err := tx.QueryRow(ctx, `
			SELECT status, purged_at IS NOT NULL FROM packages WHERE id = $1 FOR UPDATE`,
			packageID).Scan(&current, &purged)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("read package: %w", err)
		}
		// Only a failed package is cleaned up this way. Anything else still
		// needs its files, or was purged by the verify job.
		if current != "failed" {
			return fmt.Errorf("package %s is %s, not failed: refusing to purge it", packageID, current)
		}
		if purged {
			return nil
		}

		_, err = tx.Exec(ctx, `
			UPDATE packages SET upload_key = NULL, design_key = NULL, purged_at = now()
			WHERE id = $1`, packageID)
		if err != nil {
			return fmt.Errorf("clear package keys: %w", err)
		}
		if _, err := tx.Exec(ctx, `UPDATE jobs SET reads_key = NULL WHERE package_id = $1`, packageID); err != nil {
			return fmt.Errorf("clear reads keys: %w", err)
		}
		// The same action name as the purge of a vaulted package; the
		// reason tells the two apart.
		return audit(ctx, tx, actorWorker, packageID, "package.purged", map[string]any{
			"reason": "failed", "deleted": []string{"upload", "design", "reads"},
		})
	})
}
