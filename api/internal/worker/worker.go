// Package worker is the codec worker: it takes jobs from the queue and runs
// the codec on them. It has no HTTP server. It only talks to the database and
// the object store.
package worker

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"dna-vault/api/internal/codec"
	"dna-vault/api/internal/store"
)

// kinds are the jobs this worker takes: encode (file to design), verify
// (check the lab's read-back, then purge) and decode (a recovery's noisy read
// back to the file). The lab's kinds (write, read) are never listed here.
var kinds = []string{"encode", "verify", "decode"}

// JobStore is what the worker needs from the database.
type JobStore interface {
	ClaimJob(ctx context.Context, worker string, kinds []string) (store.Job, error)
	CompleteEncode(ctx context.Context, r store.EncodeResult) error
	FailEncode(ctx context.Context, f store.EncodeFailure) error
	MarkVerified(ctx context.Context, r store.VerifyResult) error
	CompleteVerify(ctx context.Context, r store.VerifyResult) error
	FailVerify(ctx context.Context, f store.VerifyFailure) error
	RequeueStaleJobs(ctx context.Context, kinds []string, staleAfter time.Duration, maxAttempts int) (requeued, failed int, err error)

	CompleteDecode(ctx context.Context, r store.DecodeResult) error
	FailDecode(ctx context.Context, f store.DecodeFailure) error
	FinishedReads(ctx context.Context) ([]string, error)
	ForgetReads(ctx context.Context, key string) error
	ExpiredRestores(ctx context.Context) ([]store.ExpiredRestore, error)
	ExpireRestore(ctx context.Context, recoveryID string) error
	FailedToPurge(ctx context.Context, retention time.Duration) ([]store.FailedPackage, error)
	PurgeFailed(ctx context.Context, packageID string) error
}

// ObjectStore is what the worker needs from the object store.
type ObjectStore interface {
	Get(ctx context.Context, key string) (io.ReadCloser, error)
	Put(ctx context.Context, key string, body io.Reader) error
	Delete(ctx context.Context, key string) error
}

// Codec is what the worker needs from the codec program.
type Codec interface {
	Encode(ctx context.Context, in, out string) error
	Decode(ctx context.Context, in, out string) error
	DecodeWithReport(ctx context.Context, in, out string) (*codec.Report, error)
}

// Worker holds the worker's dependencies and settings.
type Worker struct {
	Jobs    JobStore
	Objects ObjectStore
	Codec   Codec

	Name        string        // written on the jobs it claims
	TempDir     string        // where job folders are created; "" for the system default
	PollEvery   time.Duration // how often to look for work
	StaleAfter  time.Duration // a claim older than this is considered abandoned
	MaxAttempts int           // a job claimed this many times and abandoned fails
	JobTimeout  time.Duration // the longest one job may take, start to finish
	RestoreTTL  time.Duration // how long a restored file waits to be downloaded
	// How long a failed package keeps its files before they are deleted.
	FailedRetention time.Duration
}

// Run looks for work on a timer until ctx is cancelled, then returns nil.
func (w *Worker) Run(ctx context.Context) error {
	// GO (the ticker loop): a Ticker sends a value on its channel `C` at a
	// regular interval. Stop it when done, to release its timer.
	ticker := time.NewTicker(w.PollEvery)
	defer ticker.Stop()

	slog.Info("worker started", "name", w.Name, "poll_every", w.PollEvery.String())

	for {
		w.tick(ctx)

		// GO (select): wait for whichever comes first. ctx.Done() is a channel
		// that is closed when the context is cancelled, which is how a
		// shutdown request reaches this loop. Without it the loop would sleep
		// until the next tick and never notice.
		select {
		case <-ctx.Done():
			slog.Info("worker stopping")
			return nil
		case <-ticker.C:
		}
	}
}

// tick does one round: free abandoned jobs, then work until the queue is
// empty or a stop was requested.
func (w *Worker) tick(ctx context.Context) {
	requeued, failed, err := w.Jobs.RequeueStaleJobs(ctx, kinds, w.StaleAfter, w.MaxAttempts)
	if err != nil {
		slog.Error("could not look for stale jobs", "error", err)
	} else if requeued > 0 || failed > 0 {
		slog.Warn("stale jobs handled", "requeued", requeued, "failed", failed)
	}

	// Reads that are no longer needed, restored files nobody came for.
	w.cleanUp(ctx)

	// ctx.Err() is nil until the context is cancelled. Checking it between
	// jobs means: finish the one in hand, but do not start another.
	for ctx.Err() == nil {
		worked, err := w.RunOnce(ctx)
		if err != nil {
			// One bad round must not stop the worker. Log it and wait for the
			// next tick, so a database outage does not become a busy loop.
			slog.Error("job round failed", "error", err)
			return
		}
		if !worked {
			return // the queue is empty
		}
	}
}

// RunOnce claims one job and processes it. It reports whether there was a job.
//
// An error means the worker could not do its part (the database or the object
// store did not answer). A codec failure is NOT an error here: it is a result,
// recorded on the job and the package.
func (w *Worker) RunOnce(ctx context.Context) (bool, error) {
	job, err := w.Jobs.ClaimJob(ctx, w.Name, kinds)
	if errors.Is(err, store.ErrNoJob) {
		return false, nil
	}
	if err != nil {
		return false, err
	}

	// GO (context cancellation, and when NOT to follow it): once a job is
	// claimed, it should be finished even if a shutdown is requested halfway.
	// Dropping it would leave it claimed until it goes stale, minutes later.
	// So the job runs on a context that ignores the shutdown signal but has
	// its own time limit. The loop above still sees the shutdown and stops
	// taking new jobs.
	jobCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), w.JobTimeout)
	defer cancel()

	log := slog.With("job", job.ID, "package", job.PackageID, "attempt", job.Attempts)
	log.Info("job claimed", "kind", job.Kind)

	// GO (switch): no `break` needed, each case ends by itself.
	switch job.Kind {
	case "encode":
		err = w.encode(jobCtx, job)
	case "verify":
		err = w.verify(jobCtx, job)
	case "decode":
		err = w.decode(jobCtx, job)
	default:
		err = fmt.Errorf("no code for %q jobs", job.Kind)
	}
	if err != nil {
		return true, fmt.Errorf("job %s: %w", job.ID, err)
	}
	log.Info("job finished")
	return true, nil
}

// encode turns a package's encrypted file into a DNA design.
func (w *Worker) encode(ctx context.Context, job store.Job) error {
	if job.UploadKey == nil {
		return errors.New("the package has no uploaded file")
	}

	// A private folder for this job. The deferred RemoveAll runs however the
	// function ends: success, failure or panic. Temp files are always
	// cleaned up, which matters here because they hold customer data.
	dir, err := os.MkdirTemp(w.TempDir, "job-*")
	if err != nil {
		return fmt.Errorf("create temp folder: %w", err)
	}
	defer os.RemoveAll(dir)

	in := filepath.Join(dir, "encrypted.bin")
	out := filepath.Join(dir, "design.fasta")

	if err := w.download(ctx, *job.UploadKey, in); err != nil {
		return err
	}

	err = w.Codec.Encode(ctx, in, out)

	// Is it the codec saying no (a result to record), or did it not run at
	// all (our problem, to retry)?
	var codecErr *codec.Error
	if errors.As(err, &codecErr) {
		return w.Jobs.FailEncode(ctx, store.EncodeFailure{
			JobID:     job.ID,
			PackageID: job.PackageID,
			Worker:    w.Name,
			Reason:    "The file could not be encoded.",
			Detail:    failureDetail(codecErr),
		})
	}
	if err != nil {
		return err
	}

	strands, err := countStrands(out)
	if err != nil {
		return err
	}

	designKey := "designs/" + job.PackageID + ".fasta"
	if err := w.upload(ctx, out, designKey); err != nil {
		return err
	}

	err = w.Jobs.CompleteEncode(ctx, store.EncodeResult{
		JobID:       job.ID,
		PackageID:   job.PackageID,
		Worker:      w.Name,
		DesignKey:   designKey,
		StrandCount: strands,
	})
	if err != nil {
		// The design is stored but no row points at it. Same rule as for
		// uploads: an object with no owner is deleted.
		if delErr := w.Objects.Delete(ctx, designKey); delErr != nil {
			slog.Error("could not delete an orphan design", "key", designKey, "error", delErr)
		}
		return err
	}
	return nil
}

// download copies an object from the store into a local file.
func (w *Worker) download(ctx context.Context, key, path string) error {
	body, err := w.Objects.Get(ctx, key)
	if err != nil {
		return err
	}
	defer body.Close()

	// 0o600: readable and writable by this user only.
	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o600)
	if err != nil {
		return fmt.Errorf("create %s: %w", path, err)
	}
	// io.Copy streams from the reader to the writer in small pieces.
	if _, err := io.Copy(file, body); err != nil {
		file.Close()
		return fmt.Errorf("download %s: %w", key, err)
	}
	// Close can fail when the last bytes are written to disk, so its error
	// is checked, not deferred and ignored.
	if err := file.Close(); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	return nil
}

// upload stores a local file in the object store.
func (w *Worker) upload(ctx context.Context, path, key string) error {
	file, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("open %s: %w", path, err)
	}
	defer file.Close()
	return w.Objects.Put(ctx, key, file)
}

// countStrands counts the title lines of a FASTA file.
func countStrands(path string) (int, error) {
	file, err := os.Open(path)
	if err != nil {
		return 0, fmt.Errorf("open design: %w", err)
	}
	defer file.Close()

	// A Scanner reads a file line by line without loading it whole.
	count := 0
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		if strings.HasPrefix(scanner.Text(), ">") {
			count++
		}
	}
	if err := scanner.Err(); err != nil {
		return 0, fmt.Errorf("read design: %w", err)
	}
	return count, nil
}

// maxDetail limits how much of the codec's stderr is kept.
const maxDetail = 4000

// failureDetail is what gets saved about a codec failure, for us.
func failureDetail(e *codec.Error) string {
	detail := strings.TrimSpace(e.Stderr)
	if e.TimedOut {
		detail = strings.TrimSpace("the codec timed out and was stopped\n" + detail)
	}
	if detail == "" {
		detail = fmt.Sprintf("the codec exited with code %d and printed nothing", e.ExitCode)
	}
	if len(detail) > maxDetail {
		detail = detail[:maxDetail] + "... (cut)"
	}
	return detail
}
