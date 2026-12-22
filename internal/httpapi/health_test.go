package httpapi_test

import (
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/nikitasomik/go-meet-service/internal/accesstoken"
	"github.com/nikitasomik/go-meet-service/internal/httpapi"
	"github.com/nikitasomik/go-meet-service/internal/livekit"
	"github.com/nikitasomik/go-meet-service/internal/meeting"
	"github.com/nikitasomik/go-meet-service/internal/monolith"
	"github.com/nikitasomik/go-meet-service/internal/postgres"
)

func TestHealthAnswers200WhenTheDatabaseAnswers(t *testing.T) {
	t.Parallel()

	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Fatal("TEST_DATABASE_URL is not set: run `make up` and `make test`")
	}

	if got := getHealth(t, url); got != http.StatusOK {
		t.Errorf("got %d, want %d", got, http.StatusOK)
	}
}

func TestHealthAnswers503WhenTheDatabaseIsDown(t *testing.T) {
	t.Parallel()

	listener := listen(t)
	addr := listener.Addr().String()
	if err := listener.Close(); err != nil {
		t.Fatalf("free the port: %v", err)
	}

	if got := getHealth(t, "postgres://meet:secret@"+addr+"/meet"); got != http.StatusServiceUnavailable {
		t.Errorf("got %d, want %d", got, http.StatusServiceUnavailable)
	}
}

func TestHealthAnswers503WhenTheDatabaseAcceptsAndSaysNothing(t *testing.T) {
	t.Parallel()

	listener := listen(t)
	t.Cleanup(func() { _ = listener.Close() })

	if got := getHealth(t, "postgres://meet:secret@"+listener.Addr().String()+"/meet"); got != http.StatusServiceUnavailable {
		t.Errorf("got %d, want %d", got, http.StatusServiceUnavailable)
	}
}

func getHealth(t *testing.T, databaseURL string) int {
	t.Helper()

	pool, err := pgxpool.New(t.Context(), databaseURL)
	if err != nil {
		t.Fatalf("database pool: %v", err)
	}
	t.Cleanup(pool.Close)

	now := time.Now
	unreachableMonolith := monolith.NewAccess(&url.URL{Scheme: "http", Host: "monolith.invalid"}, serviceToken, monolithAnswersWithin)
	meetings := postgres.NewMeetings(pool, meetingIsWaitedForAtMost)
	reader := meeting.NewReader(unreachableMonolith, meetings)
	liveKit := &fakeLiveKit{}
	webhooks := livekit.NewWebhooks(livekit.Server{APIKey: liveKitsAPIKey, APISecret: liveKitsAPISecret})
	ender := meeting.NewEnder(reader, meetings, liveKit, now, slog.New(slog.DiscardHandler))
	tracks := meeting.NewTrackKeeper(meetings, postgres.NewRecordedTracks(pool), liveKit, now, slog.New(slog.DiscardHandler))
	rounds := meeting.NewRounds(ender, tracks, slog.New(slog.DiscardHandler))
	server := httptest.NewServer(httpapi.NewRouter(
		pool,
		accesstoken.NewVerifier(&newSigningKey(t).PublicKey, now),
		meeting.NewStarter(unreachableMonolith, meetings, now),
		reader,
		meeting.NewJoiner(reader, meetings, liveKit, slog.New(slog.DiscardHandler)),
		ender,
		meeting.NewWebhookTaker(webhooks, ender, tracks, rounds),
		applicationOrigin,
		slog.New(slog.DiscardHandler),
	))
	t.Cleanup(server.Close)

	request, err := http.NewRequestWithContext(t.Context(), http.MethodGet, server.URL+"/health", http.NoBody)
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	response, err := server.Client().Do(request)
	if err != nil {
		t.Fatalf("GET /health: %v", err)
	}
	if err := response.Body.Close(); err != nil {
		t.Fatalf("close the body: %v", err)
	}
	return response.StatusCode
}

func listen(t *testing.T) net.Listener {
	t.Helper()

	var config net.ListenConfig
	listener, err := config.Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	return listener
}
