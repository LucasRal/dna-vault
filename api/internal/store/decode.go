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

// ErrRestoreGone means a package is marked restored but its file can no
// longer be downloaded: its time is over.
var ErrRestoreGone = errors.New("the restored file is no longer available")

// DecodeReport is what the codec says about a decode: three counts, never a
// byte of the file.
//
// GO (struct tags): the text in backquotes after a field is a tag. The
// encoding/json package reads it to name the field in JSON, which is how
// CorrectedBytes becomes "corrected_bytes".
type DecodeReport struct {
	Blocks         int `json:"blocks"`          // blocks of 255 bytes in the sequence
	CorrectedBytes int `json:"corrected_bytes"` // wrong bytes found and corrected
	FailedBlocks   int `json:"failed_blocks"`   // blocks beyond repair; above 0, the decode failed
}

// reportColumn turns a report into a value for a jsonb column: JSON bytes, or
// nil (NULL) when there is no report.
func reportColumn(r *DecodeReport) (any, error) {
	if r == nil {
		return nil, nil
	}
	encoded, err := json.Marshal(r)
	if err != nil {
		return nil, fmt.Errorf("encode report: %w", err)
	}
	return encoded, nil
}

// DecodeResult is what a worker reports after a decode whose result matched
// the checksum recorded at upload.
type DecodeResult struct {
	JobID      string
	RecoveryID string
	PackageID  string
	Worker     string
	ResultKey  string        // where the restored file is in the object store
	Report     *DecodeReport // what the codec corrected
	TTL        time.Duration // how long the restored file stays available
}

// CompleteDecode records a successful recovery, in one transaction: the job is
// done, the request is restored with its file, its report and its end date,
// and the package moves to restored.
//
// RULE 5 IN THE DATABASE: this is the only statement in the code base that
// writes a result_key, and it sets status = 'restored' in the same breath. A
// CHECK constraint refuses a result_key on any other status, so "a failed
// request with a file to download" cannot be stored, even by mistake.
func (s *Store) CompleteDecode(ctx context.Context, r DecodeResult) error {
	report, err := reportColumn(r.Report)
	if err != nil {
		return err
	}
	return s.inTx(ctx, func(tx pgx.Tx) error {
		if err := finishJob(ctx, tx, r.JobID, r.Worker, "done", nil); err != nil {
			return err
		}
		// The end date is computed by the database's clock, the same clock
		// that later decides whether it has passed.
		var rate *float64
		err := tx.QueryRow(ctx, `
			UPDATE recovery_requests
			SET status = 'restored', result_key = $2, report = $3, finished_at = now(),
			    expires_at = now() + $4 * interval '1 second'
			WHERE id = $1 AND status = 'requested'
			RETURNING error_rate`,
			r.RecoveryID, r.ResultKey, report, r.TTL.Seconds()).Scan(&rate)
		if err != nil {
			return fmt.Errorf("restore recovery request: %w", err)
		}
		if err := movePackage(ctx, tx, r.PackageID, status.Restored, nil); err != nil {
			return err
		}
		return audit(ctx, tx, actorWorker, r.PackageID, "recovery.restored", map[string]any{
			"job_id": r.JobID, "recovery_id": r.RecoveryID, "error_rate": rate, "report": r.Report,
		})
	})
}

// DecodeFailure is what a worker reports when a read could not be turned back
// into the customer's file.
type DecodeFailure struct {
	JobID      string
	RecoveryID string
	PackageID  string
	Worker     string
	Reason     string        // for the customer: clear, no internals
	Detail     string        // for us: the codec's stderr, or the two checksums
	Report     *DecodeReport // what the codec counted, if it got that far
}

// FailDecode records a failed recovery, in one transaction: the job and the
// request fail, with the reason and the report, and the package returns to
// vaulted. No file is recorded, because none was stored.
//
// The package is not failed. The read was bad; the DNA in the vault is what it
// was, and another read may well succeed.
func (s *Store) FailDecode(ctx context.Context, f DecodeFailure) error {
	report, err := reportColumn(f.Report)
	if err != nil {
		return err
	}
	return s.inTx(ctx, func(tx pgx.Tx) error {
		if err := finishJob(ctx, tx, f.JobID, f.Worker, "failed", &f.Detail); err != nil {
			return err
		}
		if err := failRecovery(ctx, tx, f.RecoveryID, f.PackageID, f.Reason, report); err != nil {
			return err
		}
		return audit(ctx, tx, actorWorker, f.PackageID, "recovery.failed", map[string]any{
			"step": "decode", "reason": f.Reason, "detail": f.Detail,
			"job_id": f.JobID, "recovery_id": f.RecoveryID, "report": f.Report,
		})
	})
}

// failRecovery ends an open request as failed and returns its package to
// vaulted.
func failRecovery(ctx context.Context, tx pgx.Tx, recoveryID, packageID, reason string, report any) error {
	tag, err := tx.Exec(ctx, `
		UPDATE recovery_requests
		SET status = 'failed', failure_reason = $2, report = $3, finished_at = now()
		WHERE id = $1 AND status = 'requested'`, recoveryID, reason, report)
	if err != nil {
		return fmt.Errorf("fail recovery request: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("recovery request %s is not open", recoveryID)
	}
	return movePackage(ctx, tx, packageID, status.Vaulted, nil)
}

// FinishedReads lists the reads that are no longer needed: those of recovery
// requests that are over, however they ended. The worker deletes each one
// from the object store, then calls ForgetReads.
func (s *Store) FinishedReads(ctx context.Context) ([]string, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT DISTINCT j.reads_key
		FROM jobs j JOIN recovery_requests r ON r.id = j.recovery_request_id
		WHERE j.reads_key IS NOT NULL AND r.status <> 'requested'`)
	if err != nil {
		return nil, fmt.Errorf("list finished reads: %w", err)
	}
	// pgx.RowTo[string] reads the single column of each row as a string.
	keys, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("read finished reads: %w", err)
	}
	return keys, nil
}

// ForgetReads clears every pointer to a read that was deleted.
func (s *Store) ForgetReads(ctx context.Context, key string) error {
	if _, err := s.pool.Exec(ctx, `UPDATE jobs SET reads_key = NULL WHERE reads_key = $1`, key); err != nil {
		return fmt.Errorf("forget reads: %w", err)
	}
	return nil
}

// RestoredFile is what the download needs: where the restored file is, and
// what it must be.
type RestoredFile struct {
	RecoveryID string
	Key        string // where it is in the object store
	FileName   string // as given at upload
	SHA256     string // of the uploaded file: what the bytes must hash to
	SizeBytes  int64
}

// RestoredFile finds the file a customer may download.
//
// It answers ErrNotFound for an unknown package or someone else's, a
// *PackageStatusError when the package is not restored, and ErrRestoreGone
// when the file's time is over (even if the worker has not deleted it yet).
func (s *Store) RestoredFile(ctx context.Context, owner, id string) (RestoredFile, error) {
	var file RestoredFile
	var current string
	err := s.pool.QueryRow(ctx, `
		SELECT status, file_name, sha256, size_bytes FROM packages WHERE id = $1 AND owner = $2`,
		id, owner).Scan(&current, &file.FileName, &file.SHA256, &file.SizeBytes)
	if errors.Is(err, pgx.ErrNoRows) {
		return RestoredFile{}, ErrNotFound
	}
	if err != nil {
		return RestoredFile{}, fmt.Errorf("read package: %w", err)
	}
	// The gate: a file is handed out in exactly one status, and a package
	// only reaches it through CompleteDecode.
	if current != string(status.Restored) {
		return RestoredFile{}, &PackageStatusError{Status: current}
	}

	var live bool
	err = s.pool.QueryRow(ctx, `
		SELECT id::text, result_key, expires_at > now() FROM recovery_requests
		WHERE package_id = $1 AND status = 'restored' AND result_key IS NOT NULL
		ORDER BY finished_at DESC LIMIT 1`, id).Scan(&file.RecoveryID, &file.Key, &live)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && !live) {
		return RestoredFile{}, ErrRestoreGone
	}
	if err != nil {
		return RestoredFile{}, fmt.Errorf("read recovery request: %w", err)
	}
	return file, nil
}

// FinishDownload records that the restored file was delivered and deleted: the
// request forgets its file and the package returns to vaulted. Calling it
// again changes nothing.
func (s *Store) FinishDownload(ctx context.Context, recoveryID string) error {
	return s.inTx(ctx, func(tx pgx.Tx) error {
		return releaseRestore(ctx, tx, recoveryID, "downloaded_at = now()", "recovery.downloaded", "")
	})
}

// ExpiredRestore is a restored file whose time is over.
type ExpiredRestore struct {
	RecoveryID string
	Key        string
}

// ExpiredRestores lists the restored files past their end date. The worker
// deletes each one from the object store, then calls ExpireRestore.
func (s *Store) ExpiredRestores(ctx context.Context) ([]ExpiredRestore, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id::text, result_key FROM recovery_requests
		WHERE result_key IS NOT NULL AND expires_at <= now()
		ORDER BY expires_at`)
	if err != nil {
		return nil, fmt.Errorf("list expired restores: %w", err)
	}
	expired, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (ExpiredRestore, error) {
		var e ExpiredRestore
		err := row.Scan(&e.RecoveryID, &e.Key)
		return e, err
	})
	if err != nil {
		return nil, fmt.Errorf("read expired restores: %w", err)
	}
	return expired, nil
}

// ExpireRestore records that an unclaimed restored file was deleted: the
// request forgets its file and the package returns to vaulted. Calling it
// again changes nothing.
func (s *Store) ExpireRestore(ctx context.Context, recoveryID string) error {
	return s.inTx(ctx, func(tx pgx.Tx) error {
		return releaseRestore(ctx, tx, recoveryID, "downloaded_at = downloaded_at", "recovery.expired", actorWorker)
	})
}

// releaseRestore is the shared end of a restored file, downloaded or expired.
// set is an extra column assignment; actor is who did it ("" means the
// customer who made the request).
func releaseRestore(ctx context.Context, tx pgx.Tx, recoveryID, set, action, actor string) error {
	var packageID, requestedBy string
	// set is one of two constants written in this file, never outside input.
	err := tx.QueryRow(ctx, `
		UPDATE recovery_requests SET result_key = NULL, `+set+`
		WHERE id = $1 AND result_key IS NOT NULL
		RETURNING package_id::text, requested_by`, recoveryID).Scan(&packageID, &requestedBy)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil // already released: nothing to do
	}
	if err != nil {
		return fmt.Errorf("release restored file: %w", err)
	}
	if actor == "" {
		actor = "customer:" + requestedBy
	}

	// Back to vaulted, unless the package has moved on: the customer may
	// have asked for it again in the meantime.
	var current string
	err = tx.QueryRow(ctx, `SELECT status FROM packages WHERE id = $1 FOR UPDATE`, packageID).Scan(&current)
	if err != nil {
		return fmt.Errorf("read package status: %w", err)
	}
	if current == string(status.Restored) {
		if err := movePackage(ctx, tx, packageID, status.Vaulted, nil); err != nil {
			return err
		}
	}
	return audit(ctx, tx, actor, packageID, action, map[string]any{"recovery_id": recoveryID})
}
