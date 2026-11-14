package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/nikitasomik/go-meet-service/internal/config"
	"github.com/nikitasomik/go-meet-service/internal/httpapi"
)

const (
	readHeaderWithin = 5 * time.Second
	shutDownWithin   = 10 * time.Second
)

func main() {
	if err := run(context.Background(), os.LookupEnv, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "meet:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, lookupEnv func(string) (string, bool), logs io.Writer) error {
	cfg, err := config.FromEnv(lookupEnv)
	if err != nil {
		return err
	}
	logger := slog.New(slog.NewJSONHandler(logs, nil))

	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()

	// The pool connects on first use, so Meet starts while the database is still down and
	// /health reports it.
	db, err := pgxpool.New(ctx, cfg.DatabaseURL)
	if err != nil {
		return fmt.Errorf("DATABASE_URL: %w", err)
	}
	defer db.Close()

	server := &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           httpapi.NewRouter(db, logger),
		ReadHeaderTimeout: readHeaderWithin,
	}

	serving := make(chan error, 1)
	go func() { serving <- server.ListenAndServe() }()
	logger.InfoContext(ctx, "meet is listening", "addr", cfg.ListenAddr)

	select {
	case err := <-serving:
		return fmt.Errorf("serve on %s: %w", cfg.ListenAddr, err)
	case <-ctx.Done():
	}

	shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), shutDownWithin)
	defer cancel()
	if err := server.Shutdown(shutdownCtx); err != nil {
		return fmt.Errorf("shut down: %w", err)
	}
	if err := <-serving; !errors.Is(err, http.ErrServerClosed) {
		return fmt.Errorf("serve on %s: %w", cfg.ListenAddr, err)
	}
	return nil
}
