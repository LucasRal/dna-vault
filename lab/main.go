// Command lab is the simulated lab. It asks the platform for write jobs,
// shows them to its operator, and on approval stores the DNA sequence in the
// vault.
//
// It always calls the platform; the platform never calls it (rule 2). The
// only port it opens is the operator page, for a person inside the lab.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"dna-vault/lab/internal/codec"
	"dna-vault/lab/internal/operator"
	"dna-vault/lab/internal/platform"
	"dna-vault/lab/internal/station"
	"dna-vault/lab/internal/vault"
)

func main() {
	if err := run(); err != nil {
		slog.Error("the lab stopped", "error", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := loadConfig(os.Getenv)
	if err != nil {
		return err
	}

	// Cancelled on Ctrl+C or `docker stop`.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	v, err := vault.Open(cfg.VaultDir)
	if err != nil {
		return err
	}
	// The waiting list is kept next to the sequences, on the same volume.
	// The codec program makes the noisy copy for a read. One minute is far
	// more than it needs for the largest sequence.
	reader := codec.Runner{Path: cfg.CodecPath, Timeout: time.Minute}
	st, err := station.New(platform.New(cfg.APIURL, cfg.LabToken), v, reader, filepath.Join(cfg.VaultDir, "pending"))
	if err != nil {
		return err
	}
	st.PrintDuration = cfg.PrintDuration

	// Two things now run side by side and share the station:
	//   1. the poller, in a goroutine of its own, adding jobs;
	//   2. the HTTP server, whose requests read the list and decide jobs.
	// The station's mutex is what makes that sharing safe.
	//
	// GO: a WaitGroup lets run() wait for the poller to finish before it
	// returns. wg.Go starts the function in a new goroutine and counts it.
	var wg sync.WaitGroup
	wg.Go(func() { st.Run(ctx, cfg.PollInterval) })

	server := &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           operator.New(st, v, cfg.OperatorPassword),
		ReadHeaderTimeout: 10 * time.Second,
	}
	serverErr := make(chan error, 1)
	go func() {
		slog.Info("lab started", "operator_page", cfg.ListenAddr, "vault", cfg.VaultDir, "poll_every", cfg.PollInterval.String())
		serverErr <- server.ListenAndServe()
	}()

	select {
	case err := <-serverErr:
		stop() // also stop the poller
		wg.Wait()
		return fmt.Errorf("operator page: %w", err)
	case <-ctx.Done():
		slog.Info("lab stopping")
	}

	// Let a decision in progress finish, then leave.
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := server.Shutdown(shutdownCtx); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return fmt.Errorf("shutdown: %w", err)
	}
	wg.Wait()
	return nil
}
