package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"dna-vault/api/internal/status"
)

// ErrNoJob is returned by ClaimJob when nothing is waiting. It is the normal
// answer most of the time, not a failure.
var ErrNoJob = errors.New("no job waiting")

// ErrJobLost is returned when a worker reports on a job it no longer holds:
// its claim went stale and the job was handed to someone else, or failed.
var ErrJobLost = errors.New("the job is no longer claimed by this worker")

// Job is a claimed piece of work, with what the worker needs to do it.
type Job struct {
	ID        string
	PackageID string
	Kind      string
	Attempts  int     // how many times it has been claimed, this time included
	UploadKey *string // where the package's encrypted file is
}

// ClaimJob takes the oldest queued job of the given kinds for one worker, or
// returns ErrNoJob.
//
// The whole claim is ONE statement, so there is no moment between "find a
// job" and "mark it mine" where another worker could slip in:
//
//   - the inner SELECT finds the oldest queued job;
//   - FOR UPDATE locks that row until the statement ends;
//   - SKIP LOCKED makes a second worker, arriving at the same instant, pass
//     over the locked row and take the next one instead of waiting;
//   - the UPDATE marks it claimed and counts the attempt.
func (s *Store) ClaimJob(ctx context.Context, worker string, kinds []string) (Job, error) {
	row := s.pool.QueryRow(ctx, `
		WITH next AS (
			SELECT id FROM jobs
			WHERE status = 'queued' AND kind = ANY($2)
			ORDER BY created_at
			LIMIT 1
			FOR UPDATE SKIP LOCKED
		)
		UPDATE jobs j
		SET status = 'claimed', claimed_by = $1, claimed_at = now(), attempts = j.attempts + 1
		FROM next, packages p
		WHERE j.id = next.id AND p.id = j.package_id
		RETURNING j.id::text, j.package_id::text, j.kind, j.attempts, p.upload_key`,
		worker, kinds)

	var job Job
	err := row.Scan(&job.ID, &job.PackageID, &job.Kind, &job.Attempts, &job.UploadKey)
	if errors.Is(err, pgx.ErrNoRows) {
		return Job{}, ErrNoJob
	}
	if err != nil {
		return Job{}, fmt.Errorf("claim job: %w", err)
	}
	return job, nil
}

// EncodeResult is what a worker reports after a successful encode.
type EncodeResult struct {
	JobID       string
	PackageID   string
	Worker      string
	DesignKey   string // where the design is in the object store
	StrandCount int
}

// CompleteEncode records a successful encode, in one transaction: the job is
// done, the package moves to encoded and then to awaiting_write, a write job
// is queued for the lab, and both moves are written to the audit trail.
func (s *Store) CompleteEncode(ctx context.Context, r EncodeResult) error {
	// GO: inTx takes a function as its argument. Everything inside runs in one
	// transaction, committed if the function returns nil, undone otherwise.
	return s.inTx(ctx, func(tx pgx.Tx) error {
		if err := finishJob(ctx, tx, r.JobID, r.Worker, "done", nil); err != nil {
			return err
		}

		// Two moves, each checked against the lifecycle. `encoded` is a status
		// the package passes through: the audit trail shows it, but nothing
		// waits there, because the design goes straight to the lab's queue.
		if err := movePackage(ctx, tx, r.PackageID, status.Encoded, nil); err != nil {
			return err
		}
		if err := movePackage(ctx, tx, r.PackageID, status.AwaitingWrite, nil); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `
			UPDATE packages SET design_key = $2, strand_count = $3 WHERE id = $1`,
			r.PackageID, r.DesignKey, r.StrandCount)
		if err != nil {
			return fmt.Errorf("record design: %w", err)
		}

		// The lab will find this job the next time it asks for work.
		if _, err := tx.Exec(ctx, `INSERT INTO jobs (package_id, kind) VALUES ($1, 'write')`, r.PackageID); err != nil {
			return fmt.Errorf("queue write job: %w", err)
		}

		detail := map[string]any{"strand_count": r.StrandCount, "job_id": r.JobID}
		if err := audit(ctx, tx, actorWorker, r.PackageID, "package.encoded", detail); err != nil {
			return err
		}
		return audit(ctx, tx, actorWorker, r.PackageID, "package.awaiting_write", map[string]any{})
	})
}

// EncodeFailure is what a worker reports when the codec could not encode.
type EncodeFailure struct {
	JobID     string
	PackageID string
	Worker    string
	Reason    string // for the customer: short, no internals
	Detail    string // for us: what the codec printed on stderr
}

// FailEncode records a failed encode, in one transaction: the job and the
// package are failed, and the codec's stderr is kept on the job and in the
// audit trail.
func (s *Store) FailEncode(ctx context.Context, f EncodeFailure) error {
	return s.inTx(ctx, func(tx pgx.Tx) error {
		if err := finishJob(ctx, tx, f.JobID, f.Worker, "failed", &f.Detail); err != nil {
			return err
		}
		if err := movePackage(ctx, tx, f.PackageID, status.Failed, &f.Reason); err != nil {
			return err
		}
		return audit(ctx, tx, actorWorker, f.PackageID, "package.failed", map[string]any{
			"step": "encode", "reason": f.Reason, "stderr": f.Detail, "job_id": f.JobID,
		})
	})
}

// RequeueStaleJobs looks for jobs of the given kinds that were claimed longer
// ago than staleAfter, which means the worker that took them is gone. Each one
// goes back to the queue, unless it has already been tried maxAttempts times:
// then the job and its package fail.
//
// It returns how many were requeued and how many failed.
func (s *Store) RequeueStaleJobs(ctx context.Context, kinds []string, staleAfter time.Duration, maxAttempts int) (requeued, failed int, err error) {
	err = s.inTx(ctx, func(tx pgx.Tx) error {
		// GO: named results (requeued, failed) are ordinary variables. They are
		// reset here because inTx may run the function again after a rollback.
		requeued, failed = 0, 0

		// The database's own clock decides what is stale, so it does not
		// matter if the workers' clocks disagree. SKIP LOCKED again: if another
		// worker is already handling a row, leave it to them.
		rows, err := tx.Query(ctx, `
			SELECT id::text, package_id::text, attempts FROM jobs
			WHERE status = 'claimed' AND kind = ANY($1)
			  AND claimed_at < now() - $2 * interval '1 second'
			ORDER BY claimed_at
			FOR UPDATE SKIP LOCKED`,
			kinds, staleAfter.Seconds())
		if err != nil {
			return fmt.Errorf("find stale jobs: %w", err)
		}
		type staleJob struct {
			id, packageID string
			attempts      int
		}
		// pgx.CollectRows reads every row into a slice and closes the result.
		// The result must be fully read before the same connection can run
		// the updates below.
		stale, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (staleJob, error) {
			var j staleJob
			err := row.Scan(&j.id, &j.packageID, &j.attempts)
			return j, err
		})
		if err != nil {
			return fmt.Errorf("read stale jobs: %w", err)
		}

		for _, job := range stale {
			detail := map[string]any{"job_id": job.id, "attempts": job.attempts}

			if job.attempts < maxAttempts {
				_, err := tx.Exec(ctx, `
					UPDATE jobs SET status = 'queued', claimed_by = NULL, claimed_at = NULL
					WHERE id = $1`, job.id)
				if err != nil {
					return fmt.Errorf("requeue job: %w", err)
				}
				if err := audit(ctx, tx, actorWorker, job.packageID, "job.requeued", detail); err != nil {
					return err
				}
				requeued++
				continue
			}

			reason := fmt.Sprintf("The job was abandoned after %d attempts.", job.attempts)
			_, err := tx.Exec(ctx, `
				UPDATE jobs SET status = 'failed', failure_reason = $2, finished_at = now()
				WHERE id = $1`, job.id, reason)
			if err != nil {
				return fmt.Errorf("fail job: %w", err)
			}
			if err := movePackage(ctx, tx, job.packageID, status.Failed, &reason); err != nil {
				return err
			}
			detail["reason"] = reason
			if err := audit(ctx, tx, actorWorker, job.packageID, "package.failed", detail); err != nil {
				return err
			}
			failed++
		}
		return nil
	})
	return requeued, failed, err
}

// inTx runs fn inside a transaction: commit if it returns nil, roll back if
// it returns an error.
func (s *Store) inTx(ctx context.Context, fn func(tx pgx.Tx) error) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin transaction: %w", err)
	}
	defer tx.Rollback(ctx) // does nothing after a successful Commit

	if err := fn(tx); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit: %w", err)
	}
	return nil
}

// finishJob marks a claimed job done or failed, but only if this worker still
// holds it. If it does not, nothing is changed and ErrJobLost is returned,
// which undoes the whole transaction.
func finishJob(ctx context.Context, tx pgx.Tx, jobID, worker, newStatus string, reason *string) error {
	tag, err := tx.Exec(ctx, `
		UPDATE jobs SET status = $3, failure_reason = $4, finished_at = now()
		WHERE id = $1 AND status = 'claimed' AND claimed_by = $2`,
		jobID, worker, newStatus, reason)
	if err != nil {
		return fmt.Errorf("finish job: %w", err)
	}
	// RowsAffected says how many rows the UPDATE changed. Zero means the
	// WHERE clause did not match: the job is not ours any more.
	if tag.RowsAffected() == 0 {
		return ErrJobLost
	}
	return nil
}

// movePackage changes the status of a package, after checking the move
// against the lifecycle in the status package.
func movePackage(ctx context.Context, tx pgx.Tx, packageID string, to status.Status, failureReason *string) error {
	// FOR UPDATE locks the row: nobody else can change the status between our
	// reading it and our writing it.
	var current string
	err := tx.QueryRow(ctx, `SELECT status FROM packages WHERE id = $1 FOR UPDATE`, packageID).Scan(&current)
	if err != nil {
		return fmt.Errorf("read package status: %w", err)
	}
	if !status.CanMove(status.Status(current), to) {
		return fmt.Errorf("package %s cannot move from %s to %s", packageID, current, to)
	}
	_, err = tx.Exec(ctx, `
		UPDATE packages SET status = $2, failure_reason = $3, updated_at = now()
		WHERE id = $1`, packageID, string(to), failureReason)
	if err != nil {
		return fmt.Errorf("update package status: %w", err)
	}
	return nil
}

// Who acted, as written in the audit trail.
const (
	actorWorker = "worker"
	actorLab    = "lab"
)

// audit adds one event to the audit trail.
func audit(ctx context.Context, tx pgx.Tx, actor, packageID, action string, detail map[string]any) error {
	encoded, err := json.Marshal(detail)
	if err != nil {
		return fmt.Errorf("encode audit detail: %w", err)
	}
	_, err = tx.Exec(ctx, `
		INSERT INTO audit_events (package_id, actor, action, detail)
		VALUES ($1, $2, $3, $4)`, packageID, actor, action, encoded)
	if err != nil {
		return fmt.Errorf("insert audit event %s: %w", action, err)
	}
	return nil
}
