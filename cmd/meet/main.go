package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/nikitasomik/go-meet-service/internal/accesscache"
	"github.com/nikitasomik/go-meet-service/internal/accesssignals"
	"github.com/nikitasomik/go-meet-service/internal/accesstoken"
	"github.com/nikitasomik/go-meet-service/internal/config"
	"github.com/nikitasomik/go-meet-service/internal/httpapi"
	"github.com/nikitasomik/go-meet-service/internal/livekit"
	"github.com/nikitasomik/go-meet-service/internal/meeting"
	"github.com/nikitasomik/go-meet-service/internal/monolith"
	"github.com/nikitasomik/go-meet-service/internal/postgres"
	"github.com/nikitasomik/go-meet-service/internal/transcript"
)

const (
	readHeaderWithin = 5 * time.Second
	shutDownWithin   = 10 * time.Second

	// Every start, read and join of a meeting waits on the monolith; past this, Meet answers 503
	// instead of holding the request.
	monolithAnswersWithin = 2 * time.Second

	// The first join of a meeting and its end wait on LiveKit while they hold the meeting;
	// past this, Meet answers 503 and lets the next one try.
	liveKitAnswersWithin = 2 * time.Second

	// A join or an end that finds another one holding the meeting waits for it; this is a
	// little more than LiveKit is given, so that a room which opens just in time lets the
	// waiting join in. Past it, Meet answers 503 and gives the database connection back.
	meetingIsWaitedForAtMost = 3 * time.Second

	// LiveKit starts a recording in a process of its own, which takes it seconds when it is
	// busy. One that starts later than this is found in its list by the next round.
	recordingStartsWithin = 5 * time.Second

	// Transcript gives its own database 2 seconds to take a recording before it answers 503.
	transcriptAnswersWithin = 3 * time.Second

	// How late a meeting may end after its minutes are up, how long a track LiveKit refused
	// to record waits for the next try, and how late Meet learns that one has its file.
	roundsRunEvery = 10 * time.Second

	// How long a recording waits for its hand-over once it is ready, and for the next try
	// when Transcript did not take it.
	handOverRunsEvery = 10 * time.Second

	expiredAccessIsSweptEvery = time.Minute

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

	access := accesscache.New(monolith.NewAccess(cfg.MonolithURL, cfg.MonolithServiceToken, monolithAnswersWithin), time.Now)
	sweepTicker := time.NewTicker(expiredAccessIsSweptEvery)
	stopSweeping := access.StartSweeping(sweepTicker.C)
	defer func() {
		sweepTicker.Stop()
		stopSweeping()
	}()

	// Until the signals connect, and while they are lost, an answer is kept 5 minutes.
	signals := accesssignals.NewConsumer(
		accesssignals.NewRabbitMQ(cfg.RabbitMQURL, cfg.AccessSignalsExchange),
		access,
		rand.Int64N,
		time.After,
		time.Now,
		logger,
	)
	following, stopFollowing := context.WithCancel(ctx)
	followed := make(chan struct{})
	go func() {
		defer close(followed)
		signals.Follow(following)
	}()
	defer func() {
		stopFollowing()
		<-followed
	}()
	meetings := postgres.NewMeetings(db, meetingIsWaitedForAtMost)
	reader := meeting.NewReader(access, meetings)
	liveKit := livekit.Server{
		URL:       cfg.LiveKitURL,
		PublicURL: cfg.LiveKitPublicURL,
		APIKey:    cfg.LiveKitAPIKey,
		APISecret: cfg.LiveKitAPISecret,
	}
	rooms := livekit.NewRooms(liveKit, liveKitAnswersWithin)
	ender := meeting.NewEnder(reader, meetings, rooms, time.Now, logger)
	tracks := meeting.NewTrackKeeper(
		meetings,
		postgres.NewRecordedTracks(db),
		livekit.NewRecorder(liveKit, recordingStartsWithin, liveKitAnswersWithin),
		time.Now,
		logger,
	)
	handOver := meeting.NewHandOver(
		postgres.NewRecordings(db),
		transcript.NewTranscriber(cfg.TranscriptURL, cfg.RecordingsToken, transcriptAnswersWithin),
		time.Now,
		logger,
	)
	rounds := meeting.NewRounds(ender, tracks, logger)

	// The rounds stop with Meet, and Meet waits for the one it is in.
	running, stopRounds := context.WithCancel(ctx)
	ticker := time.NewTicker(roundsRunEvery)
	roundsDone := make(chan struct{})
	go func() {
		defer close(roundsDone)
		rounds.Run(running, ticker.C)
	}()
	defer func() {
		ticker.Stop()
		stopRounds()
		<-roundsDone
	}()

	// Beside the rounds, so that a slow Transcript does not hold back a meeting's end or a
	// recording's start.
	handingOver, stopHandingOver := context.WithCancel(ctx)
	handOverTicker := time.NewTicker(handOverRunsEvery)
	handOverDone := make(chan struct{})
	go func() {
		defer close(handOverDone)
		handOver.Run(handingOver, handOverTicker.C)
	}()
	defer func() {
		handOverTicker.Stop()
		stopHandingOver()
		<-handOverDone
	}()

	server := &http.Server{
		Addr: cfg.ListenAddr,
		Handler: httpapi.NewRouter(
			db,
			accesstoken.NewVerifier(cfg.AccessTokenPublicKey, time.Now),
			meeting.NewStarter(access, meetings, time.Now),
			reader,
			meeting.NewJoiner(reader, meetings, rooms, logger),
			ender,
			meeting.NewWebhookTaker(livekit.NewWebhooks(liveKit), ender, tracks, rounds),
			cfg.ApplicationOrigin,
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
