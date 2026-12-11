// Command worker is the codec worker: it claims encode, verify and decode
// jobs from the database and runs the Rust codec on them. It shares the database and object store
// code with the API (same Go module), but it is a separate program in a
// separate container.
package main

import (
	"context"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"dna-vault/api/internal/codec"
	"dna-vault/api/internal/config"
	"dna-vault/api/internal/objectstore"
	"dna-vault/api/internal/store"
	"dna-vault/api/internal/worker"
)

func main() {
	if err := run(); err != nil {
		slog.Error("the worker stopped", "error", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.LoadWorker(os.Getenv)
	if err != nil {
		return err
	}

	// Graceful shutdown: this context is cancelled on Ctrl+C (SIGINT) or
	// `docker stop` (SIGTERM). The worker's loop watches it: it finishes the
	// job in hand, takes no new one, and Run returns.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	startCtx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()

	// The worker does not run migrations: the API does, and Compose starts
	// the worker only once the API is healthy.
	st, err := store.Open(startCtx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer st.Close()

	objects := objectstore.New(objectstore.Settings{
		Endpoint:  cfg.S3Endpoint,
		Region:    cfg.S3Region,
		Bucket:    cfg.S3Bucket,
		AccessKey: cfg.S3AccessKey,
		SecretKey: cfg.S3SecretKey,
	})

	w := &worker.Worker{
		Jobs:        st,
		Objects:     objects,
		Codec:       codec.Runner{Path: cfg.CodecPath, Timeout: cfg.CodecTimeout},
		Name:        cfg.WorkerName,
		PollEvery:   cfg.PollInterval,
		StaleAfter:  cfg.StaleAfter,
		MaxAttempts: cfg.MaxAttempts,
		// Download, codec run and upload together get a little more than
		// the codec alone.
		JobTimeout:      cfg.CodecTimeout + time.Minute,
		RestoreTTL:      cfg.RestoreTTL,
		FailedRetention: cfg.FailedRetention,
	}
	return w.Run(ctx)
}
