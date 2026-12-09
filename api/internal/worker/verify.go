package worker

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"

	"dna-vault/api/internal/codec"
	"dna-vault/api/internal/store"
)

// verify is the last step before a package is vaulted. It checks that the
// sequence the lab read back from its vault decodes to the customer's file,
// and only then deletes the platform's own copies (rule 3).
//
// # WHY VERIFY BEFORE DELETE
//
// After the purge, the vault holds the ONLY copy. Deleting is the one step
// here that cannot be undone, so it comes last, and only on evidence. "The
// lab said done" is not evidence. The evidence is the lab's read-back, run
// through the real decoder, giving bytes whose SHA-256 equals the one
// recorded at upload. If the write went wrong in any way (a truncated file, a
// wrong package, a bug in the encoder), this is where it shows, while the
// platform still has the file and the customer can simply try again.
//
// So the two outcomes are deliberately lopsided:
//
//   - any doubt   -> the package fails and NOTHING is deleted;
//   - a match     -> everything is deleted, and only then is it "vaulted".
//
// IDEMPOTENCY: SAFE TO RUN AGAIN
//
// The worker can die at any line. The stale-claim rule then hands the same
// job to another attempt, which runs this function again from the top. Every
// step is therefore written so that repeating it is harmless:
//
//  1. check the read      skipped if job.Verified says it already passed
//  2. record "verified"   one row update, in a transaction
//  3. delete 3 objects    deleting a missing object succeeds
//  4. record the purge    one transaction: all of it or none of it
//
// Step 2 is what makes step 3 safe to repeat. Once a delete has happened the
// check could no longer be redone (its inputs may be gone), so the fact that
// it passed is written down first. Without that note, a crash between two
// deletes would leave a package that can neither be verified nor vaulted.
func (w *Worker) verify(ctx context.Context, job store.Job) error {
	result := store.VerifyResult{JobID: job.ID, PackageID: job.PackageID, Worker: w.Name}

	if !job.Verified {
		failure, err := w.checkRead(ctx, job)
		if err != nil {
			return err // could not find out: leave the job to be retried
		}
		if failure != nil {
			// The check ran and said no. Nothing is deleted.
			slog.Warn("verification failed", "package", job.PackageID, "detail", failure.Detail)
			return w.Jobs.FailVerify(ctx, *failure)
		}
		// Written down before the first delete. If this fails, nothing has
		// been deleted yet and the next attempt simply checks again.
		if err := w.Jobs.MarkVerified(ctx, result); err != nil {
			return err
		}
	}

	// The purge. The order does not matter for safety any more; it is the
	// customer's file first because that is the most sensitive of the three.
	// A failure here is returned as it is: the job stays claimed, goes stale
	// and is retried, and the deletes already done are simply found done.
	for _, key := range []*string{job.UploadKey, job.DesignKey, job.ReadsKey} {
		if key == nil {
			continue
		}
		if err := w.Objects.Delete(ctx, *key); err != nil {
			return fmt.Errorf("purge: %w", err)
		}
	}

	// Only now that the object store confirmed every delete does the
	// database say so.
	return w.Jobs.CompleteVerify(ctx, result)
}

// checkRead downloads the lab's read-back, decodes it and compares checksums.
// It returns a failure to record when the read does not check out, and an
// error when the check itself could not be carried out.
func (w *Worker) checkRead(ctx context.Context, job store.Job) (*store.VerifyFailure, error) {
	if job.ReadsKey == nil {
		return nil, errors.New("the verify job has no read to check")
	}
	failed := func(reason, detail string) *store.VerifyFailure {
		return &store.VerifyFailure{
			JobID: job.ID, PackageID: job.PackageID, Worker: w.Name,
			Reason: reason, Detail: detail,
		}
	}

	dir, err := os.MkdirTemp(w.TempDir, "job-*")
	if err != nil {
		return nil, fmt.Errorf("create temp folder: %w", err)
	}
	defer os.RemoveAll(dir)

	in := filepath.Join(dir, "read.fasta")
	out := filepath.Join(dir, "decoded.bin")
	if err := w.download(ctx, *job.ReadsKey, in); err != nil {
		return nil, err
	}

	err = w.Codec.Decode(ctx, in, out)
	var codecErr *codec.Error
	if errors.As(err, &codecErr) {
		return failed("The sequence read back from the vault could not be decoded.", failureDetail(codecErr)), nil
	}
	if err != nil {
		return nil, err
	}

	// The codec already checks the checksum it embedded in the sequence.
	// This is a second, independent check against what the BROWSER sent at
	// upload: it would also catch a design that was built from the wrong
	// bytes in the first place.
	got, err := sha256File(out)
	if err != nil {
		return nil, err
	}
	if got != job.SHA256 {
		return failed("The sequence read back from the vault does not match the file.",
			fmt.Sprintf("sha256 of the decoded read: %s; recorded at upload: %s", got, job.SHA256)), nil
	}
	return nil, nil
}

// sha256File returns the SHA-256 of a file as 64 hex characters, reading it
// in small pieces.
func sha256File(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", fmt.Errorf("open decoded file: %w", err)
	}
	defer file.Close()

	// A hash is an io.Writer: copying the file into it feeds it.
	hasher := sha256.New()
	if _, err := io.Copy(hasher, file); err != nil {
		return "", fmt.Errorf("read decoded file: %w", err)
	}
	return hex.EncodeToString(hasher.Sum(nil)), nil
}
