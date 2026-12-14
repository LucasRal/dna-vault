// Command api is the platform API server.
//
// GO: a folder under cmd/ with `package main` and a `func main` is a program.
// Everything else in this module is a library that this file wires together.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"dna-vault/api/internal/config"
	"dna-vault/api/internal/httpapi"
	"dna-vault/api/internal/objectstore"
	"dna-vault/api/internal/store"
	"dna-vault/api/internal/usertoken"
	"dna-vault/api/migrations"
)

func main() {
	// main only decides the exit code. The work is in run, which returns an
	// error like any other function and is therefore easy to reason about.
	if err := run(); err != nil {
		slog.Error("the api stopped", "error", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.Load(os.Getenv)
	if err != nil {
		return err
	}

	// This context is cancelled when the process is asked to stop: Ctrl+C
	// (SIGINT) or `docker stop` (SIGTERM). Everything started with it learns
	// about the shutdown.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// Start-up work gets one minute in total, not forever.
	startCtx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()

	// Bring the database to the current schema before serving anything.
	if err := migrations.Run(startCtx, cfg.DatabaseURL); err != nil {
		return err
	}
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
	if err := objects.EnsureBucket(startCtx); err != nil {
		return err
	}

	// When users sign in, their tokens are checked against the provider's
	// public keys. Nothing is fetched here: the keys are read at the first
	// token, so the API starts even if the provider is not up yet.
	var users httpapi.UserVerifier
	if cfg.AuthMode == "oidc" {
		users = usertoken.New(usertoken.Settings{
			Issuer:      cfg.OIDCIssuer,
			InternalURL: cfg.OIDCInternalURL,
			Audience:    cfg.OIDCAudience,
		})
	}
	slog.Info("customer routes", "auth_mode", cfg.AuthMode)

	server := &http.Server{
		Addr: cfg.ListenAddr,
		Handler: httpapi.NewRouter(httpapi.Deps{
			Store:          st,
			Objects:        objects,
			Users:          users,
			CustomerToken:  cfg.CustomerToken,
			LabToken:       cfg.LabToken,
			MaxUploadBytes: cfg.MaxUploadBytes,
		}),
		// A client that opens a connection and sends nothing is dropped.
		ReadHeaderTimeout: 10 * time.Second,
	}

	// GO (goroutines and channels): `go f()` runs f at the same time as the
	// rest of the function. A channel is how the two talk: the goroutine
	// sends the server's error into it, and the code below receives it.
	serverErr := make(chan error, 1)
	go func() {
		slog.Info("listening", "addr", cfg.ListenAddr, "max_upload_bytes", cfg.MaxUploadBytes)
		serverErr <- server.ListenAndServe()
	}()

	// GO (select): wait for whichever happens first.
	select {
	case err := <-serverErr:
		// The server stopped by itself, for example because the port is taken.
		return fmt.Errorf("http server: %w", err)
	case <-ctx.Done():
		// We were asked to stop.
		slog.Info("shutting down")
	}

	// Let requests in progress finish, for up to 15 seconds. The old context
	// is already cancelled, so the shutdown needs a new one.
	shutdownCtx, cancelShutdown := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancelShutdown()
	if err := server.Shutdown(shutdownCtx); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return fmt.Errorf("shutdown: %w", err)
	}
	return nil
}
