package worker

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"

	"dna-vault/api/internal/codec"
	"dna-vault/api/internal/store"
)

// decode is the recovery: it turns the lab's noisy read back into the
// customer's encrypted file, or records a clean failure.
//
// # RULE 5, STEP BY STEP
//
// "A failed decode is a failure; corrupted data is never delivered." No single
// check carries that rule. It holds because every step, on its own, refuses
// to pass on bytes it is not sure of:
//
//  1. The codec repairs each block or gives up on it. One block beyond repair
//     and it exits with an error and writes NO output file.
//  2. The codec then checks the SHA-256 it embedded in the sequence, in case
//     a block was "repaired" into other valid bytes.
//  3. Here, the worker hashes the output again and compares it with the
//     SHA-256 the BROWSER sent at upload. That one never went through the
//     codec, so it also catches a codec that is wrong in a consistent way.
//  4. Only after that is anything stored for download. On a failure there
//     is no Put at all: nothing "partially recovered" ever exists.
//  5. The database accepts a file pointer only on a request marked restored.
//  6. The download re-checks the bytes it is about to send (see the handler).
//  7. In the browser, decryption authenticates the bytes with the key.
//
// So a wrong byte has to get past seven independent refusals. The outcome is
// binary by construction: the exact file, or a failure with a reason.
//
// The read is always deleted afterwards, success or failure: it is a copy of
// the vault's content and has no reason to stay on the platform. It is
// deleted AFTER the outcome is recorded, so a crash in between leaves a read
// that the next tick finds and deletes (see cleanUp), never a decided
// recovery whose evidence vanished before the decision was written.
func (w *Worker) decode(ctx context.Context, job store.Job) error {
	if job.ReadsKey == nil || job.RecoveryID == nil {
		return errors.New("the decode job has no read or no recovery request")
	}

	dir, err := os.MkdirTemp(w.TempDir, "job-*")
	if err != nil {
		return fmt.Errorf("create temp folder: %w", err)
	}
	defer os.RemoveAll(dir)

	in := filepath.Join(dir, "read.fasta")
	out := filepath.Join(dir, "restored.bin")
	if err := w.download(ctx, *job.ReadsKey, in); err != nil {
		return err
	}

	report, err := w.Codec.DecodeWithReport(ctx, in, out)

	// Steps 1 and 2: the codec said no. A result to record, with its numbers.
	var codecErr *codec.Error
	if errors.As(err, &codecErr) {
		return w.failDecode(ctx, job, decodeFailureReason(report), failureDetail(codecErr), report)
	}
	if err != nil {
		return err // the codec did not run: nothing is decided, try again
	}

	// Step 3: the independent check against the upload's checksum.
	got, err := sha256File(out)
	if err != nil {
		return err
	}
	if got != job.SHA256 {
		return w.failDecode(ctx, job,
			"The decoded file does not match the checksum recorded at upload. Nothing was delivered.",
			fmt.Sprintf("sha256 of the decoded read: %s; recorded at upload: %s", got, job.SHA256), report)
	}

	// Step 4: only now does a restored file exist on the platform.
	resultKey := "restored/" + *job.RecoveryID + ".bin"
	if err := w.upload(ctx, out, resultKey); err != nil {
		return err
	}
	err = w.Jobs.CompleteDecode(ctx, store.DecodeResult{
		JobID: job.ID, RecoveryID: *job.RecoveryID, PackageID: job.PackageID, Worker: w.Name,
		ResultKey: resultKey, Report: toStoreReport(report), TTL: w.RestoreTTL,
	})
	if err != nil {
		// Stored but not recorded: no row points at it, so nothing would
		// ever delete it. Same rule as everywhere: an orphan is removed.
		if delErr := w.Objects.Delete(ctx, resultKey); delErr != nil {
			slog.Error("could not delete an orphan restored file", "key", resultKey, "error", delErr)
		}
		return err
	}

	w.deleteFinishedReads(ctx)
	return nil
}

// failDecode records a failed recovery, then deletes the read.
func (w *Worker) failDecode(ctx context.Context, job store.Job, reason, detail string, report *codec.Report) error {
	slog.Warn("recovery failed", "package", job.PackageID, "detail", detail)
	err := w.Jobs.FailDecode(ctx, store.DecodeFailure{
		JobID: job.ID, RecoveryID: *job.RecoveryID, PackageID: job.PackageID, Worker: w.Name,
		Reason: reason, Detail: detail, Report: toStoreReport(report),
	})
	if err != nil {
		return err
	}
	w.deleteFinishedReads(ctx)
	return nil
}

// decodeFailureReason is the sentence the customer reads when the codec
// could not repair the read.
func decodeFailureReason(report *codec.Report) string {
	if report == nil || report.FailedBlocks == 0 {
		return "The read could not be decoded. Nothing was delivered."
	}
	return fmt.Sprintf("The read had too many errors: %d of %d blocks could not be repaired. Nothing was delivered.",
		report.FailedBlocks, report.Blocks)
}

// toStoreReport converts the codec's report into the store's type.
func toStoreReport(report *codec.Report) *store.DecodeReport {
	if report == nil {
		return nil
	}
	// GO (struct conversion): two struct types with the same fields in the
	// same order convert into each other with T(value). The two packages
	// stay independent: neither imports the other.
	converted := store.DecodeReport(*report)
	return &converted
}

// cleanUp deletes what has no reason to stay on the platform any more. It
// runs on every tick, so anything a crash left behind is found again.
func (w *Worker) cleanUp(ctx context.Context) {
	w.deleteFinishedReads(ctx)
	w.deleteExpiredRestores(ctx)
	w.deleteFailedPackages(ctx)
}

// deleteFailedPackages deletes the files of packages that have been failed
// for longer than FAILED_RETENTION: the upload, the design and the lab's read.
// A missing object counts as deleted. The record is written only once every
// delete of the package was confirmed; otherwise the package stays on the
// list and the next tick starts it again.
func (w *Worker) deleteFailedPackages(ctx context.Context) {
	due, err := w.Jobs.FailedToPurge(ctx, w.FailedRetention)
	if err != nil {
		slog.Error("could not list failed packages to clean up", "error", err)
		return
	}
	// GO (labels): `continue packages` jumps to the next round of the OUTER
	// loop, from inside the inner one.
packages:
	for _, failed := range due {
		for _, key := range failed.Keys {
			if err := w.Objects.Delete(ctx, key); err != nil {
				slog.Error("could not delete a failed package's file", "package", failed.PackageID, "key", key, "error", err)
				continue packages
			}
		}
		if err := w.Jobs.PurgeFailed(ctx, failed.PackageID); err != nil {
			slog.Error("could not record a failed package's clean-up", "package", failed.PackageID, "error", err)
			continue
		}
		slog.Info("failed package cleaned up", "package", failed.PackageID, "files", len(failed.Keys))
	}
}

// deleteFinishedReads deletes the reads of recovery requests that are over.
//
// Delete first, forget after: if the delete fails, the database still points
// at the read and the next tick tries again. The other order could forget a
// read that is still there.
func (w *Worker) deleteFinishedReads(ctx context.Context) {
	keys, err := w.Jobs.FinishedReads(ctx)
	if err != nil {
		slog.Error("could not list finished reads", "error", err)
		return
	}
	for _, key := range keys {
		if err := w.Objects.Delete(ctx, key); err != nil {
			slog.Error("could not delete a read", "key", key, "error", err)
			continue
		}
		if err := w.Jobs.ForgetReads(ctx, key); err != nil {
			slog.Error("could not forget a read", "key", key, "error", err)
		}
	}
}

// deleteExpiredRestores deletes the restored files nobody downloaded in time
// (RESTORE_TTL), and returns their packages to vaulted. A restored file is
// the customer's data, encrypted: it does not wait on the platform forever.
func (w *Worker) deleteExpiredRestores(ctx context.Context) {
	expired, err := w.Jobs.ExpiredRestores(ctx)
	if err != nil {
		slog.Error("could not list expired restored files", "error", err)
		return
	}
	for _, e := range expired {
		if err := w.Objects.Delete(ctx, e.Key); err != nil {
			slog.Error("could not delete an expired restored file", "key", e.Key, "error", err)
			continue
		}
		if err := w.Jobs.ExpireRestore(ctx, e.RecoveryID); err != nil {
			slog.Error("could not record an expired restored file", "recovery", e.RecoveryID, "error", err)
			continue
		}
		slog.Info("restored file expired and was deleted", "recovery", e.RecoveryID)
	}
}
