// Package station is the heart of the lab: the list of jobs waiting for the
// operator, and the two things that can happen to a job, approve or reject.
//
// Rule 4 lives here: no write happens in the lab without operator approval.
// Polling only ever ADDS a job to the waiting list. The one function that
// fetches a design and writes to the vault is Approve, and the one caller of
// Approve is the operator's button.
package station

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"dna-vault/lab/internal/platform"
)

// ErrNotWaiting means no job with that id is waiting for a decision.
var ErrNotWaiting = errors.New("no such job is waiting")

// ErrBusy means a decision on that job is already being carried out.
var ErrBusy = errors.New("this job is already being processed")

// Platform is what the station needs from the platform's API.
type Platform interface {
	Claim(ctx context.Context) (job platform.Job, found bool, err error)
	Design(ctx context.Context, jobID string) (io.ReadCloser, error)
	SendReads(ctx context.Context, jobID string, reads io.Reader, size int64) error
	Complete(ctx context.Context, jobID string) error
	Fail(ctx context.Context, jobID, reason string) error
}

// Vault is what the station needs from the vault.
type Vault interface {
	Save(packageID string, design io.Reader) (int64, error)
	Read(packageID string) (reads io.ReadCloser, size int64, err error)
}

// Waiting is one job on the operator's list.
type Waiting struct {
	Job       platform.Job
	Busy      bool   // a decision is being carried out right now
	LastError string // why the last attempt failed, if it did
}

// Station holds the waiting list.
//
// GO (the goroutine + mutex shape): two things run at the same time in the
// lab. One goroutine polls the platform on a timer and ADDS jobs. The HTTP
// server runs each request of the operator page in its own goroutine, and
// those READ the list and REMOVE jobs. They all share the `waiting` map.
//
// A Go map must not be touched by two goroutines at once: the program would
// crash, or worse, quietly corrupt the map. The mutex is the lock on the door:
// Lock() lets one goroutine in, the others wait at Lock() until Unlock().
//
// Two habits keep this simple and safe:
//
//  1. The mutex sits right above the fields it protects, and every access to
//     them goes through a small method that locks, touches the map, unlocks.
//  2. The lock is NEVER held during slow work (a network call, a file write).
//     Approve takes the lock for a microsecond to mark the job busy, lets go,
//     does the slow work, and takes it again to record the outcome. Holding
//     it throughout would freeze the page and the poller for as long as a
//     download lasts.
type Station struct {
	platform Platform
	vault    Vault
	stateDir string // one small file per waiting job, to survive a restart

	mu      sync.Mutex
	waiting map[string]*Waiting // by job id; protected by mu
}

// New builds a station and reloads the jobs that were waiting when the lab
// last stopped.
//
// Why keep them on disk: once a job is claimed, the platform never hands it
// out again. A lab that forgot its waiting list at every restart would leave
// those packages stuck forever.
func New(p Platform, v Vault, stateDir string) (*Station, error) {
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		return nil, fmt.Errorf("open state folder: %w", err)
	}
	s := &Station{platform: p, vault: v, stateDir: stateDir, waiting: map[string]*Waiting{}}

	files, err := filepath.Glob(filepath.Join(stateDir, "*.json"))
	if err != nil {
		return nil, err
	}
	for _, file := range files {
		data, err := os.ReadFile(file)
		if err != nil {
			return nil, fmt.Errorf("read waiting job: %w", err)
		}
		var job platform.Job
		if err := json.Unmarshal(data, &job); err != nil || job.ID == "" {
			slog.Warn("ignoring an unreadable waiting job", "file", file)
			continue
		}
		s.waiting[job.ID] = &Waiting{Job: job}
	}
	return s, nil
}

// Run polls the platform at a regular interval until ctx is cancelled.
func (s *Station) Run(ctx context.Context, every time.Duration) {
	ticker := time.NewTicker(every)
	defer ticker.Stop()
	for {
		if n, err := s.Poll(ctx); err != nil {
			// The platform being down is not fatal: try again next tick.
			if ctx.Err() == nil {
				slog.Warn("could not ask the platform for work", "error", err)
			}
		} else if n > 0 {
			slog.Info("new jobs are waiting for the operator", "count", n)
		}

		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// Poll asks the platform for jobs until it has none left, and puts each one
// on the waiting list. It returns how many were added.
//
// This is the whole of what happens without the operator: the job is noted.
// No design is fetched and nothing is written.
func (s *Station) Poll(ctx context.Context) (int, error) {
	added := 0
	for {
		job, found, err := s.platform.Claim(ctx)
		if err != nil {
			return added, err
		}
		if !found {
			return added, nil
		}
		if err := s.remember(job); err != nil {
			return added, err
		}
		added++
	}
}

// Waiting returns a copy of the waiting list, oldest claim first.
//
// A copy, because the caller (the page) reads it after the lock is released;
// handing out the map itself would let it be read while the poller writes.
func (s *Station) Waiting() []Waiting {
	s.mu.Lock()
	list := make([]Waiting, 0, len(s.waiting))
	for _, w := range s.waiting {
		list = append(list, *w) // *w copies the struct
	}
	s.mu.Unlock()

	sort.Slice(list, func(a, b int) bool {
		if !list[a].Job.ClaimedAt.Equal(list[b].Job.ClaimedAt) {
			return list[a].Job.ClaimedAt.Before(list[b].Job.ClaimedAt)
		}
		return list[a].Job.ID < list[b].Job.ID
	})
	return list
}

// Approve carries out a write job: fetch the design, store it in the vault,
// read it back and send that read, tell the platform. It is called only by the operator's Approve button.
func (s *Station) Approve(ctx context.Context, jobID string) error {
	job, err := s.begin(jobID)
	if err != nil {
		return err
	}
	// From here the job is marked busy, and the lock is NOT held.
	err = s.write(ctx, job)
	s.finish(jobID, err)
	return err
}

// write does the slow part of an approval.
func (s *Station) write(ctx context.Context, job platform.Job) error {
	if job.Kind != "write" {
		return fmt.Errorf("this lab cannot do %q jobs yet", job.Kind)
	}

	design, err := s.platform.Design(ctx, job.ID)
	if err != nil {
		return fmt.Errorf("fetch the design: %w", err)
	}
	defer design.Close()

	// The design is streamed straight from the network into the vault.
	size, err := s.vault.Save(job.PackageID, design)
	if err != nil {
		return fmt.Errorf("store in the vault: %w", err)
	}
	slog.Info("sequence stored in the vault", "package", job.PackageID, "bytes", size)

	// Read the sequence back FROM THE VAULT and send that. Not the bytes
	// that just came over the network: those would only prove the download
	// worked. The platform decodes this read and compares checksums before
	// it deletes its own copies, so it must be what the vault really holds.
	reads, readSize, err := s.vault.Read(job.PackageID)
	if err != nil {
		return fmt.Errorf("read back from the vault: %w", err)
	}
	defer reads.Close()
	if err := s.platform.SendReads(ctx, job.ID, reads, readSize); err != nil {
		return fmt.Errorf("send the read-back: %w", err)
	}

	// Only now is the platform told the job is done. If any call above or
	// this one fails, the job stays on the list and Approve can be pressed
	// again: every step gives the same result the second time.
	if err := s.platform.Complete(ctx, job.ID); err != nil {
		return fmt.Errorf("report to the platform: %w", err)
	}
	return nil
}

// Reject refuses a job: the platform is told, with the operator's reason.
// Nothing is fetched and nothing is written.
func (s *Station) Reject(ctx context.Context, jobID, reason string) error {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return errors.New("a reason is required to reject a job")
	}
	job, err := s.begin(jobID)
	if err != nil {
		return err
	}
	err = s.platform.Fail(ctx, job.ID, reason)
	if err != nil {
		err = fmt.Errorf("report to the platform: %w", err)
	}
	s.finish(jobID, err)
	return err
}

// begin marks a waiting job as busy and returns it. Checking and marking
// happen under one lock, so of two clicks arriving together exactly one gets
// through and the other gets ErrBusy.
func (s *Station) begin(jobID string) (platform.Job, error) {
	s.mu.Lock()
	// GO: defer runs Unlock when the function returns, whichever return it
	// takes. For short methods like this one it is the safest way to never
	// forget it.
	defer s.mu.Unlock()

	w, found := s.waiting[jobID]
	if !found {
		return platform.Job{}, ErrNotWaiting
	}
	if w.Busy {
		return platform.Job{}, ErrBusy
	}
	w.Busy = true
	w.LastError = ""
	return w.Job, nil
}

// finish records the outcome: on success the job leaves the list for good;
// on failure it stays, with the reason, for another try.
func (s *Station) finish(jobID string, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if err != nil {
		if w, found := s.waiting[jobID]; found {
			w.Busy = false
			w.LastError = err.Error()
		}
		return
	}
	delete(s.waiting, jobID)
	if rmErr := os.Remove(s.stateFile(jobID)); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
		slog.Error("could not forget a decided job", "job", jobID, "error", rmErr)
	}
}

// remember puts a newly claimed job on the list and on disk.
func (s *Station) remember(job platform.Job) error {
	data, err := json.Marshal(job)
	if err != nil {
		return err
	}
	// Written before the job is shown: a job on the page is a job that
	// survives a restart.
	if err := os.WriteFile(s.stateFile(job.ID), data, 0o600); err != nil {
		return fmt.Errorf("remember job: %w", err)
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	s.waiting[job.ID] = &Waiting{Job: job}
	return nil
}

// stateFile is where a waiting job is kept on disk. filepath.Base strips any
// folder part, so a strange job id cannot point outside the state folder.
func (s *Station) stateFile(jobID string) string {
	return filepath.Join(s.stateDir, filepath.Base(jobID)+".json")
}
