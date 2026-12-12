package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"dna-vault/api/internal/status"
)

// labKinds are the jobs handed to the lab: storing a design (write), reading
// a sequence back for a recovery (read), and deleting the sequence of a
// package whose verification failed (discard).
var labKinds = []string{"write", "read", "discard"}

// ErrNoReadsWanted means reads were sent for a job that has none to send: a
// discard job deletes, it does not read.
var ErrNoReadsWanted = errors.New("a discard job takes no reads")

// ErrNotAWriteJob means the design was asked for a job that has none to give:
// only a write job comes with a design.
var ErrNotAWriteJob = errors.New("only a write job has a design")

// ReadInfo says how the lab made the read of a recovery.
type ReadInfo struct {
	ErrorRate float64 // the share of letters it damaged, 0.01 for 1%
	Seed      uint32  // the seed of its random generator
}

// LabJob is what the lab is told about a job: what to write and how big it
// is. No file name, no owner, no storage key.
type LabJob struct {
	ID          string
	Kind        string
	PackageID   string
	StrandCount int
	// A discard job: why the sequence is to be deleted (the reason the
	// package failed), for the operator who decides. Nil for other kinds.
	Reason    *string
	CreatedAt time.Time
	ClaimedAt time.Time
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
			          CASE WHEN j.kind = 'discard' THEN p.failure_reason END,
			          j.created_at, j.claimed_at`,
			labKinds, actorLab,
		).Scan(&job.ID, &job.Kind, &job.PackageID, &job.StrandCount, &job.Reason, &job.CreatedAt, &job.ClaimedAt)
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
	recoveryID              *string // read jobs: the request they belong to
}

// lockLabJob reads a job and locks its row until the transaction ends.
//
// A job of another kind (the worker's encode, for example) is reported as not
// found: as far as the lab is concerned, it does not exist.
func lockLabJob(ctx context.Context, tx pgx.Tx, jobID string) (labJob, error) {
	var job labJob
	err := tx.QueryRow(ctx, `
		SELECT kind, status, package_id::text, reads_key, recovery_request_id::text FROM jobs
		WHERE id = $1 AND kind = ANY($2)
		FOR UPDATE`, jobID, labKinds,
	).Scan(&job.kind, &job.status, &job.packageID, &job.readsKey, &job.recoveryID)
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
		if job.kind != "write" {
			return ErrNotAWriteJob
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

// LabJobKind returns the kind of a job the lab holds ("write" or "read"),
// without changing anything. The reads endpoint asks before accepting a body.
func (s *Store) LabJobKind(ctx context.Context, jobID string) (string, error) {
	var kind string
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		job, err := lockLabJob(ctx, tx, jobID)
		if err != nil {
			return err
		}
		if job.status != "claimed" {
			return &JobStatusError{Status: job.status}
		}
		kind = job.kind
		return nil
	})
	return kind, err
}

// SetLabJobReads records where the lab's read was stored. Sending again
// replaces the previous one, as long as the job is still claimed.
//
// For a read job, read says how the read was made, and it is written on the
// recovery request. For a write job (the read-back at 0% errors) it is nil.
func (s *Store) SetLabJobReads(ctx context.Context, jobID, key string, read *ReadInfo) error {
	return s.inTx(ctx, func(tx pgx.Tx) error {
		job, err := lockLabJob(ctx, tx, jobID)
		if err != nil {
			return err
		}
		if job.status != "claimed" {
			return &JobStatusError{Status: job.status}
		}
		if job.kind == "discard" {
			return ErrNoReadsWanted
		}
		if _, err := tx.Exec(ctx, `UPDATE jobs SET reads_key = $2 WHERE id = $1`, jobID, key); err != nil {
			return fmt.Errorf("record reads: %w", err)
		}

		detail := map[string]any{"job_id": jobID}
		if job.kind == "read" {
			if read == nil || job.recoveryID == nil {
				return errors.New("the read of a recovery needs its error rate and seed")
			}
			_, err := tx.Exec(ctx, `
				UPDATE recovery_requests SET error_rate = $2, read_seed = $3 WHERE id = $1`,
				*job.recoveryID, read.ErrorRate, int64(read.Seed))
			if err != nil {
				return fmt.Errorf("record read info: %w", err)
			}
			detail["error_rate"], detail["seed"] = read.ErrorRate, read.Seed
		}
		return audit(ctx, tx, actorLab, job.packageID, "reads.received", detail)
	})
}

// CompleteLabJob records that the lab did a job, in one transaction.
//
// A write job: the job is done, the package moves to written, a verify job
// is queued for the worker, and the audit trail says so.
//
// A read job: the job is done and a decode job is queued for the worker. The
// package stays recovery_requested: whether the customer gets the file back
// is decided by the decode, not by the lab.
//
// A discard job: the job is done, and that is all. The package was failed
// before the job existed and stays failed; the audit trail now says its
// sequence is gone from the vault.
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

		// A discard has nothing to send back: there is no read of a
		// sequence that was just deleted.
		if job.readsKey == nil && job.kind != "discard" {
			return ErrReadsMissing
		}

		if _, err := tx.Exec(ctx, `UPDATE jobs SET status = 'done', finished_at = now() WHERE id = $1`, jobID); err != nil {
			return fmt.Errorf("finish lab job: %w", err)
		}

		if job.kind == "discard" {
			return audit(ctx, tx, actorLab, job.packageID, "package.discarded", map[string]any{"job_id": jobID})
		}

		if job.kind == "read" {
			// The decode job belongs to the same recovery request and
			// points at the read the lab just sent.
			_, err = tx.Exec(ctx, `
				INSERT INTO jobs (package_id, kind, recovery_request_id, reads_key)
				VALUES ($1, 'decode', $2, $3)`,
				job.packageID, job.recoveryID, *job.readsKey)
			if err != nil {
				return fmt.Errorf("queue decode job: %w", err)
			}
			var rate *float64
			var seed *int64
			err = tx.QueryRow(ctx, `SELECT error_rate, read_seed FROM recovery_requests WHERE id = $1`, job.recoveryID).Scan(&rate, &seed)
			if err != nil {
				return fmt.Errorf("read recovery request: %w", err)
			}
			return audit(ctx, tx, actorLab, job.packageID, "recovery.read", map[string]any{
				"job_id": jobID, "recovery_id": job.recoveryID, "error_rate": rate, "seed": seed,
			})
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

// FailLabJob records that the operator refused a job, or that the lab could
// not do it.
//
// A write job: the job and the package fail with the given reason.
//
// A read job: the job and the RECOVERY REQUEST fail with the given reason,
// and the package returns to vaulted. It is not failed: the DNA is still in
// the vault, and the customer can ask again.
//
// A discard job: only the job fails, with the operator's reason. The package
// is failed already and keeps its own reason; the sequence stays in the
// vault because a person decided so, and the audit trail records why.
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

		if job.kind == "read" {
			_, err = tx.Exec(ctx, `
				UPDATE recovery_requests SET status = 'failed', failure_reason = $2, finished_at = now()
				WHERE id = $1 AND status = 'requested'`, job.recoveryID, reason)
			if err != nil {
				return fmt.Errorf("fail recovery request: %w", err)
			}
			if err := movePackage(ctx, tx, job.packageID, status.Vaulted, nil); err != nil {
				return err
			}
			return audit(ctx, tx, actorLab, job.packageID, "recovery.failed", map[string]any{
				"step": "read", "reason": reason, "job_id": jobID, "recovery_id": job.recoveryID,
			})
		}

		if job.kind == "discard" {
			return audit(ctx, tx, actorLab, job.packageID, "discard.rejected", map[string]any{
				"reason": reason, "job_id": jobID,
			})
		}

		if err := movePackage(ctx, tx, job.packageID, status.Failed, &reason); err != nil {
			return err
		}
		return audit(ctx, tx, actorLab, job.packageID, "package.failed", map[string]any{
			"step": job.kind, "reason": reason, "job_id": jobID,
		})
	})
}
