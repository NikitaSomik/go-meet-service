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
	"strings"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/nikitasomik/go-meet-service/internal/accesstoken"
	"github.com/nikitasomik/go-meet-service/internal/config"
	"github.com/nikitasomik/go-meet-service/internal/httpapi"
	"github.com/nikitasomik/go-meet-service/internal/livekit"
	"github.com/nikitasomik/go-meet-service/internal/meeting"
	"github.com/nikitasomik/go-meet-service/internal/monolith"
	"github.com/nikitasomik/go-meet-service/internal/postgres"
)

const (
	readHeaderWithin = 5 * time.Second
	shutDownWithin   = 10 * time.Second

	// Every start, read and join of a meeting waits on the monolith; past this, Meet answers 503
	// instead of holding the request.
	monolithAnswersWithin = 2 * time.Second

	// The first join of a meeting waits on LiveKit while it holds the meeting; past this,
	// Meet answers 503 and lets the next join try.
	liveKitAnswersWithin = 2 * time.Second

	// A join that finds another one opening the room waits for it; this is a little more
	// than LiveKit is given, so that a room which opens just in time lets the waiting join
	// in. Past it, Meet answers 503 and gives the database connection back.
	joinsWaitForARoomAtMost = 3 * time.Second

	migrateCommand = "migrate"
)

func main() {
	if err := run(context.Background(), os.Args[1:], os.LookupEnv, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "meet:", err)
		os.Exit(1)
	}
}

// run serves Meet when it is given no command, and brings the database to the newest
// migration when the command is "migrate".
func run(ctx context.Context, command []string, lookupEnv func(string) (string, bool), logs io.Writer) error {
	logger := slog.New(slog.NewJSONHandler(logs, nil))

	switch {
	case len(command) == 0:
		return serve(ctx, lookupEnv, logger)
	case len(command) == 1 && command[0] == migrateCommand:
		return migrate(ctx, lookupEnv, logger)
	default:
		return fmt.Errorf("unknown command %q: meet takes no command, or %q", strings.Join(command, " "), migrateCommand)
	}
}

func migrate(ctx context.Context, lookupEnv func(string) (string, bool), logger *slog.Logger) error {
	databaseURL, err := config.DatabaseURLFromEnv(lookupEnv)
	if err != nil {
		return err
	}
	if err := postgres.Migrate(ctx, databaseURL); err != nil {
		return err
	}
	logger.InfoContext(ctx, "the database is at the newest migration")
	return nil
}

func serve(ctx context.Context, lookupEnv func(string) (string, bool), logger *slog.Logger) error {
	cfg, err := config.FromEnv(lookupEnv)
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()

	// The pool connects on first use, so Meet starts while the database is still down and
	// /health reports it.
	db, err := pgxpool.New(ctx, cfg.DatabaseURL)
	if err != nil {
		return fmt.Errorf("DATABASE_URL: %w", err)
	}
	defer db.Close()

	access := monolith.NewAccess(cfg.MonolithURL, cfg.MonolithServiceToken, monolithAnswersWithin)
	meetings := postgres.NewMeetings(db, joinsWaitForARoomAtMost)
	reader := meeting.NewReader(access, meetings)
	rooms := livekit.NewRooms(livekit.Server{
		URL:       cfg.LiveKitURL,
		PublicURL: cfg.LiveKitPublicURL,
		APIKey:    cfg.LiveKitAPIKey,
		APISecret: cfg.LiveKitAPISecret,
	}, liveKitAnswersWithin)
	server := &http.Server{
		Addr: cfg.ListenAddr,
		Handler: httpapi.NewRouter(
			db,
			accesstoken.NewVerifier(cfg.AccessTokenPublicKey, time.Now),
			meeting.NewStarter(access, meetings, time.Now),
			reader,
			meeting.NewJoiner(reader, meetings, rooms, logger),
			logger,
		),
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
