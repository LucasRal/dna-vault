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
	DesignKey *string // where the package's design is
	ReadsKey  *string // verify and decode jobs: where the lab's read is
	SHA256    string  // of the encrypted file, as recorded at upload
	Verified  bool    // the read-back was already checked, on an earlier attempt

	RecoveryID *string // decode jobs: the recovery request they belong to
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
		RETURNING j.id::text, j.package_id::text, j.kind, j.attempts, p.upload_key,
		          p.design_key, j.reads_key, p.sha256, p.verified_at IS NOT NULL,
		          j.recovery_request_id::text`,
		worker, kinds)

	var job Job
	err := row.Scan(&job.ID, &job.PackageID, &job.Kind, &job.Attempts, &job.UploadKey,
		&job.DesignKey, &job.ReadsKey, &job.SHA256, &job.Verified, &job.RecoveryID)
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

// VerifyResult identifies a verify job in the worker's reports.
type VerifyResult struct {
	JobID     string
	PackageID string
	Worker    string
}

// MarkVerified records that the read-back decoded to the uploaded checksum.
// Nothing else changes: the package stays `written` and keeps its files.
//
// This is written BEFORE the first delete. It is the durable note that makes
// the purge safe to retry: see the verify job in the worker.
func (s *Store) MarkVerified(ctx context.Context, r VerifyResult) error {
	return s.inTx(ctx, func(tx pgx.Tx) error {
		if err := holdsJob(ctx, tx, r.JobID, r.Worker); err != nil {
			return err
		}
		// COALESCE keeps the first timestamp if this somehow runs twice.
		_, err := tx.Exec(ctx, `
			UPDATE packages SET verified_at = COALESCE(verified_at, now()), updated_at = now()
			WHERE id = $1`, r.PackageID)
		if err != nil {
			return fmt.Errorf("mark verified: %w", err)
		}
		return audit(ctx, tx, actorWorker, r.PackageID, "package.verified", map[string]any{"job_id": r.JobID})
	})
}

// CompleteVerify records the purge, in one transaction: the job is done, every
// pointer to a deleted object is cleared, purged_at is set, and the package
// moves to vaulted.
//
// The worker calls it only after the object store confirmed each delete. The
// database then enforces rule 3 on its side: the `packages_purged_when_vaulted`
// constraint refuses a vaulted package that still points at a file.
func (s *Store) CompleteVerify(ctx context.Context, r VerifyResult) error {
	return s.inTx(ctx, func(tx pgx.Tx) error {
		if err := finishJob(ctx, tx, r.JobID, r.Worker, "done", nil); err != nil {
			return err
		}

		// A purge without a recorded check must never be accepted.
		var verified bool
		err := tx.QueryRow(ctx, `SELECT verified_at IS NOT NULL FROM packages WHERE id = $1 FOR UPDATE`, r.PackageID).Scan(&verified)
		if err != nil {
			return fmt.Errorf("read package: %w", err)
		}
		if !verified {
			return fmt.Errorf("package %s was not verified: refusing to record a purge", r.PackageID)
		}

		_, err = tx.Exec(ctx, `
			UPDATE packages SET upload_key = NULL, design_key = NULL, purged_at = now()
			WHERE id = $1`, r.PackageID)
		if err != nil {
			return fmt.Errorf("clear package keys: %w", err)
		}
		if _, err := tx.Exec(ctx, `UPDATE jobs SET reads_key = NULL WHERE package_id = $1`, r.PackageID); err != nil {
			return fmt.Errorf("clear reads keys: %w", err)
		}
		if err := audit(ctx, tx, actorWorker, r.PackageID, "package.purged", map[string]any{
			"job_id": r.JobID, "deleted": []string{"upload", "design", "reads"},
		}); err != nil {
			return err
		}

		if err := movePackage(ctx, tx, r.PackageID, status.Vaulted, nil); err != nil {
			return err
		}
		return audit(ctx, tx, actorWorker, r.PackageID, "package.vaulted", map[string]any{})
	})
}

// VerifyFailure is what a worker reports when the read-back did not check out.
type VerifyFailure struct {
	JobID     string
	PackageID string
	Worker    string
	Reason    string // for the customer: short, no internals
	Detail    string // for us: the two checksums, or the codec's stderr
}

// FailVerify records a failed verification: the job and the package fail,
// and a discard job is queued for the lab.
//
// No key is cleared, because nothing was deleted: the platform's files stay
// for whoever looks into it, until the failed package's retention is over.
//
// # THE DISCARD JOB, AND WHY IT IS IN THIS TRANSACTION
//
// By the time a read-back is verified, the lab has written the sequence to
// its vault. A failed verification therefore leaves a sequence in the vault
// for a package that will never be vaulted. The platform cannot go and
// delete it (rule 2: it has no way into the lab), so it leaves a job for the
// lab to pull.
//
// The job is inserted in the same transaction as the failure. Either both
// are recorded or neither is: there can be no failed package whose sequence
// nobody was asked to remove, and no discard for a package that did not fail.
func (s *Store) FailVerify(ctx context.Context, f VerifyFailure) error {
	return s.inTx(ctx, func(tx pgx.Tx) error {
		if err := finishJob(ctx, tx, f.JobID, f.Worker, "failed", &f.Detail); err != nil {
			return err
		}
		if err := movePackage(ctx, tx, f.PackageID, status.Failed, &f.Reason); err != nil {
			return err
		}
		err := audit(ctx, tx, actorWorker, f.PackageID, "package.failed", map[string]any{
			"step": "verify", "reason": f.Reason, "detail": f.Detail, "job_id": f.JobID,
		})
		if err != nil {
			return err
		}
		return queueDiscard(ctx, tx, f.PackageID, f.JobID)
	})
}

// queueDiscard asks the lab to delete a package's sequence from the vault.
// It runs inside the transaction that fails the package. becauseOf is the
// verify job that failed.
func queueDiscard(ctx context.Context, tx pgx.Tx, packageID, becauseOf string) error {
	var jobID string
	err := tx.QueryRow(ctx, `
		INSERT INTO jobs (package_id, kind) VALUES ($1, 'discard') RETURNING id::text`,
		packageID).Scan(&jobID)
	if err != nil {
		return fmt.Errorf("queue discard job: %w", err)
	}
	return audit(ctx, tx, actorWorker, packageID, "discard.requested", map[string]any{
		"job_id": jobID, "after_job": becauseOf,
	})
}

// holdsJob checks that a job is still claimed by this worker, and locks it.
func holdsJob(ctx context.Context, tx pgx.Tx, jobID, worker string) error {
	var one int
	err := tx.QueryRow(ctx, `
		SELECT 1 FROM jobs WHERE id = $1 AND status = 'claimed' AND claimed_by = $2
		FOR UPDATE`, jobID, worker).Scan(&one)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrJobLost
	}
	if err != nil {
		return fmt.Errorf("check job: %w", err)
	}
	return nil
}

// RequeueStaleJobs looks for jobs of the given kinds that were claimed longer
// ago than staleAfter, which means the worker that took them is gone. Each one
// goes back to the queue, unless it has already been tried maxAttempts times:
// then the job fails, and with it its package, or, for a decode job, its
// recovery request (the package returns to vaulted).
//
// ONE EXCEPTION: the job of a VERIFIED package is requeued for ever. Once
// verified_at is set, the worker may have started deleting the platform's
// copies, so the vault may hold the only one. Giving up there would mark a
// good, stored sequence as failed. What is left to do is a purge, which is
// safe to repeat, so it is repeated until it succeeds.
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
			SELECT j.id::text, j.kind, j.package_id::text, j.attempts, j.recovery_request_id::text,
			       p.verified_at IS NOT NULL AND p.status = 'written'
			FROM jobs j JOIN packages p ON p.id = j.package_id
			WHERE j.status = 'claimed' AND j.kind = ANY($1)
			  AND j.claimed_at < now() - $2 * interval '1 second'
			ORDER BY j.claimed_at
			FOR UPDATE OF j SKIP LOCKED`,
			kinds, staleAfter.Seconds())
		if err != nil {
			return fmt.Errorf("find stale jobs: %w", err)
		}
		type staleJob struct {
			id, packageID string
			attempts      int
			kind          string
			recoveryID    *string
			purging       bool // its package is verified: only the purge is left
		}
		// pgx.CollectRows reads every row into a slice and closes the result.
		// The result must be fully read before the same connection can run
		// the updates below.
		stale, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (staleJob, error) {
			var j staleJob
			err := row.Scan(&j.id, &j.kind, &j.packageID, &j.attempts, &j.recoveryID, &j.purging)
			return j, err
		})
		if err != nil {
			return fmt.Errorf("read stale jobs: %w", err)
		}

		for _, job := range stale {
			detail := map[string]any{"job_id": job.id, "attempts": job.attempts}

			if job.attempts < maxAttempts || job.purging {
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
			detail["reason"] = reason
			action := "package.failed"
			if job.recoveryID != nil {
				// A decode job: the recovery fails, not the package. Nothing
				// was delivered, and the DNA is still in the vault.
				if err := failRecovery(ctx, tx, *job.recoveryID, job.packageID, reason, nil); err != nil {
					return err
				}
				action = "recovery.failed"
			} else if err := movePackage(ctx, tx, job.packageID, status.Failed, &reason); err != nil {
				return err
			}
			if err := audit(ctx, tx, actorWorker, job.packageID, action, detail); err != nil {
				return err
			}
			// A verify job that was given up on: the package failed
			// without ever being checked, and its sequence is in the
			// vault all the same. Ask the lab to remove it, as FailVerify
			// does.
			if job.kind == "verify" {
				if err := queueDiscard(ctx, tx, job.packageID, job.id); err != nil {
					return err
				}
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
	var verified bool
	err := tx.QueryRow(ctx, `SELECT status, verified_at IS NOT NULL FROM packages WHERE id = $1 FOR UPDATE`, packageID).Scan(&current, &verified)
	if err != nil {
		return fmt.Errorf("read package status: %w", err)
	}
	if !status.CanMove(status.Status(current), to) {
		return fmt.Errorf("package %s cannot move from %s to %s", packageID, current, to)
	}
	// A verified package never fails: see RequeueStaleJobs. Checked here so
	// that every path to "failed" passes through it; the database has a
	// CHECK constraint saying the same.
	if to == status.Failed && verified {
		return fmt.Errorf("package %s is verified: it cannot be failed", packageID)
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
