package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"dna-vault/api/internal/status"
)

// labKinds are the jobs handed to the lab. Read jobs join the list with
// recovery (block D4); until then the lab is only ever given write jobs.
var labKinds = []string{"write"}

// LabJob is what the lab is told about a job: what to write and how big it
// is. No file name, no owner, no storage key.
type LabJob struct {
	ID          string
	Kind        string
	PackageID   string
	StrandCount int
	CreatedAt   time.Time
	ClaimedAt   time.Time
}

// JobStatusError says a job exists but is not in a status that allows what
// was asked. The handler turns it into a 409.
//
// GO: an error type with a field, like codec.Error: the caller recognises it
// with errors.As and can read the status.
type JobStatusError struct {
	Status string
}

func (e *JobStatusError) Error() string {
	return fmt.Sprintf("the job is %s, not claimed by the lab", e.Status)
}

// ClaimLabJob takes the oldest queued lab job, or returns ErrNoJob.
//
// It is the same single statement as the worker's claim (FOR UPDATE SKIP
// LOCKED), so two calls never receive the same job. The package does not
// move: claiming is the lab saying "I have seen it", not the operator saying
// yes.
func (s *Store) ClaimLabJob(ctx context.Context) (LabJob, error) {
	var job LabJob
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `
			WITH next AS (
				SELECT id FROM jobs
				WHERE status = 'queued' AND kind = ANY($1)
				ORDER BY created_at
				LIMIT 1
				FOR UPDATE SKIP LOCKED
			)
			UPDATE jobs j
			SET status = 'claimed', claimed_by = $2, claimed_at = now(), attempts = j.attempts + 1
			FROM next, packages p
			WHERE j.id = next.id AND p.id = j.package_id
			RETURNING j.id::text, j.kind, j.package_id::text, COALESCE(p.strand_count, 0),
			          j.created_at, j.claimed_at`,
			labKinds, actorLab,
		).Scan(&job.ID, &job.Kind, &job.PackageID, &job.StrandCount, &job.CreatedAt, &job.ClaimedAt)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNoJob
		}
		if err != nil {
			return fmt.Errorf("claim lab job: %w", err)
		}
		return audit(ctx, tx, actorLab, job.PackageID, job.Kind+".claimed", map[string]any{"job_id": job.ID})
	})
	return job, err
}

// ErrReadsMissing means the lab reported a write job done without sending
// what it read back from the vault first.
var ErrReadsMissing = errors.New("the reads were not sent")

// labJob is a lab job as locked inside a transaction.
type labJob struct {
	kind, status, packageID string
	readsKey                *string
}

// lockLabJob reads a job and locks its row until the transaction ends.
//
// A job of another kind (the worker's encode, for example) is reported as not
// found: as far as the lab is concerned, it does not exist.
func lockLabJob(ctx context.Context, tx pgx.Tx, jobID string) (labJob, error) {
	var job labJob
	err := tx.QueryRow(ctx, `
		SELECT kind, status, package_id::text, reads_key FROM jobs
		WHERE id = $1 AND kind = ANY($2)
		FOR UPDATE`, jobID, labKinds,
	).Scan(&job.kind, &job.status, &job.packageID, &job.readsKey)
	if errors.Is(err, pgx.ErrNoRows) {
		return labJob{}, ErrNotFound
	}
	if err != nil {
		return labJob{}, fmt.Errorf("read lab job: %w", err)
	}
	return job, nil
}

// LabJobDesignKey returns where the design of a claimed write job is stored,
// and records that the lab fetched it.
func (s *Store) LabJobDesignKey(ctx context.Context, jobID string) (string, error) {
	var key string
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		job, err := lockLabJob(ctx, tx, jobID)
		if err != nil {
			return err
		}
		if job.status != "claimed" {
			return &JobStatusError{Status: job.status}
		}

		var designKey *string
		err = tx.QueryRow(ctx, `SELECT design_key FROM packages WHERE id = $1`, job.packageID).Scan(&designKey)
		if err != nil {
			return fmt.Errorf("read design key: %w", err)
		}
		if designKey == nil {
			return fmt.Errorf("package %s has a write job but no design", job.packageID)
		}
		key = *designKey
		return audit(ctx, tx, actorLab, job.packageID, "design.fetched", map[string]any{"job_id": jobID})
	})
	return key, err
}

// CheckLabJobClaimed says whether the lab holds this job, without changing
// anything. The reads endpoint asks before accepting a body.
func (s *Store) CheckLabJobClaimed(ctx context.Context, jobID string) error {
	return s.inTx(ctx, func(tx pgx.Tx) error {
		job, err := lockLabJob(ctx, tx, jobID)
		if err != nil {
			return err
		}
		if job.status != "claimed" {
			return &JobStatusError{Status: job.status}
		}
		return nil
	})
}

// SetLabJobReads records where the lab's read-back was stored. Sending again
// replaces the previous one, as long as the job is still claimed.
func (s *Store) SetLabJobReads(ctx context.Context, jobID, key string) error {
	return s.inTx(ctx, func(tx pgx.Tx) error {
		job, err := lockLabJob(ctx, tx, jobID)
		if err != nil {
			return err
		}
		if job.status != "claimed" {
			return &JobStatusError{Status: job.status}
		}
		if _, err := tx.Exec(ctx, `UPDATE jobs SET reads_key = $2 WHERE id = $1`, jobID, key); err != nil {
			return fmt.Errorf("record reads: %w", err)
		}
		return audit(ctx, tx, actorLab, job.packageID, "reads.received", map[string]any{"job_id": jobID})
	})
}

// CompleteLabJob records that the lab did a write job, in one transaction:
// the job is done, the package moves to written, a verify job is queued for
// the worker, and the audit trail says so.
//
// The platform cannot see the operator. It trusts the lab's report that a
// person approved (rule 4 is enforced in the lab's code). What it does NOT
// take on trust is that the write worked: the lab must have sent what it read
// back from the vault, and the verify job checks that read before the
// platform deletes anything.
func (s *Store) CompleteLabJob(ctx context.Context, jobID string) error {
	return s.inTx(ctx, func(tx pgx.Tx) error {
		job, err := lockLabJob(ctx, tx, jobID)
		if err != nil {
			return err
		}
		// The lab may report twice: it sent "done", we recorded it, and our
		// answer got lost on the way back. Saying yes again is harmless and
		// lets the lab stop retrying.
		if job.status == "done" {
			return nil
		}
		if job.status != "claimed" {
			return &JobStatusError{Status: job.status}
		}

		if job.readsKey == nil {
			return ErrReadsMissing
		}

		if _, err := tx.Exec(ctx, `UPDATE jobs SET status = 'done', finished_at = now() WHERE id = $1`, jobID); err != nil {
			return fmt.Errorf("finish lab job: %w", err)
		}
		if err := movePackage(ctx, tx, job.packageID, status.Written, nil); err != nil {
			return err
		}
		// The verify job carries the pointer to the read, so the worker
		// finds everything it needs on the job it claims.
		_, err = tx.Exec(ctx, `
			INSERT INTO jobs (package_id, kind, reads_key) VALUES ($1, 'verify', $2)`,
			job.packageID, *job.readsKey)
		if err != nil {
			return fmt.Errorf("queue verify job: %w", err)
		}
		return audit(ctx, tx, actorLab, job.packageID, "package.written", map[string]any{"job_id": jobID})
	})
}

// FailLabJob records that the operator refused a write job, or that the lab
// could not do it: the job and the package fail with the given reason.
func (s *Store) FailLabJob(ctx context.Context, jobID, reason string) error {
	return s.inTx(ctx, func(tx pgx.Tx) error {
		job, err := lockLabJob(ctx, tx, jobID)
		if err != nil {
			return err
		}
		if job.status == "failed" {
			return nil // reported twice, as in CompleteLabJob
		}
		if job.status != "claimed" {
			return &JobStatusError{Status: job.status}
		}

		_, err = tx.Exec(ctx, `
			UPDATE jobs SET status = 'failed', failure_reason = $2, finished_at = now()
			WHERE id = $1`, jobID, reason)
		if err != nil {
			return fmt.Errorf("fail lab job: %w", err)
		}
		if err := movePackage(ctx, tx, job.packageID, status.Failed, &reason); err != nil {
			return err
		}
		return audit(ctx, tx, actorLab, job.packageID, "package.failed", map[string]any{
			"step": job.kind, "reason": reason, "job_id": jobID,
		})
	})
}
