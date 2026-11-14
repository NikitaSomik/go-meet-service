package httpapi_test

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/nikitasomik/go-meet-service/internal/accesstoken"
	"github.com/nikitasomik/go-meet-service/internal/httpapi"
	"github.com/nikitasomik/go-meet-service/internal/meeting"
	"github.com/nikitasomik/go-meet-service/internal/monolith"
	"github.com/nikitasomik/go-meet-service/internal/postgres"
)

const (
	serviceToken = "meet-service-token-for-tests"

	// Long enough for a loopback answer under the race detector; the stand of a silent
	// monolith takes a shorter one.
	monolithAnswersWithin = 2 * time.Second
)

// stand is Meet as it runs: the real router, PostgreSQL and client of the monolith, with
// the monolith played by a fake HTTP server and access tokens signed by the test's key.
type stand struct {
	url        string
	client     *http.Client
	monolith   *fakeMonolith
	signingKey *rsa.PrivateKey
	now        time.Time
}

func newStand(t *testing.T) *stand {
	t.Helper()
	return newStandWithMonolithAnsweringWithin(t, monolithAnswersWithin)
}

func newStandWithMonolithAnsweringWithin(t *testing.T, answersWithin time.Duration) *stand {
	t.Helper()

	databaseURL := os.Getenv("TEST_DATABASE_URL")
	if databaseURL == "" {
		t.Fatal("TEST_DATABASE_URL is not set: run `make up` and `make test`")
	}
	if err := postgres.Migrate(t.Context(), databaseURL); err != nil {
		t.Fatalf("migrate the database: %v", err)
	}
	pool, err := pgxpool.New(t.Context(), databaseURL)
	if err != nil {
		t.Fatalf("database pool: %v", err)
	}
	t.Cleanup(pool.Close)

	signingKey := newSigningKey(t)
	now := time.Date(2026, time.November, 14, 10, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }

	fake := newFakeMonolith(t)
	monolithURL, err := url.Parse(fake.server.URL)
	if err != nil {
		t.Fatalf("the monolith's URL: %v", err)
	}
	access := monolith.NewAccess(monolithURL, serviceToken, answersWithin)
	meetings := postgres.NewMeetings(pool)

	server := httptest.NewServer(httpapi.NewRouter(
		pool,
		accesstoken.NewVerifier(&signingKey.PublicKey, clock),
		meeting.NewStarter(access, meetings, clock),
		meeting.NewReader(access, meetings),
		slog.New(slog.DiscardHandler),
	))
	t.Cleanup(server.Close)

	return &stand{url: server.URL, client: server.Client(), monolith: fake, signingKey: signingKey, now: now}
}

func newSigningKey(t *testing.T) *rsa.PrivateKey {
	t.Helper()

	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate a signing key: %v", err)
	}
	return key
}

// tokenOf is an access token as the monolith issues one for the user, good for five more
// minutes.
func (s *stand) tokenOf(t *testing.T, userID meeting.UserID) string {
	t.Helper()

	return signRS256(t, s.signingKey, map[string]any{
		"sub": strconv.FormatInt(int64(userID), 10),
		"iat": s.now.Add(-10 * time.Minute).Unix(),
		"exp": s.now.Add(5 * time.Minute).Unix(),
	})
}

// signRS256 builds the token by hand, so that what the tests expect does not come from
// the library Meet verifies with.
func signRS256(t *testing.T, key *rsa.PrivateKey, claims map[string]any) string {
	t.Helper()

	signed := encodeSegment(t, map[string]any{"typ": "JWT", "alg": "RS256"}) + "." + encodeSegment(t, claims)
	digest := sha256.Sum256([]byte(signed))
	signature, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, digest[:])
	if err != nil {
		t.Fatalf("sign the token: %v", err)
	}
	return signed + "." + base64.RawURLEncoding.EncodeToString(signature)
}

func encodeSegment(t *testing.T, segment map[string]any) string {
	t.Helper()

	encoded, err := json.Marshal(segment)
	if err != nil {
		t.Fatalf("encode a token segment: %v", err)
	}
	return base64.RawURLEncoding.EncodeToString(encoded)
}

type answer struct {
	status      int
	contentType string
	header      http.Header
	body        string
}

type call struct {
	method      string
	path        string
	contentType string
	body        string
	// accessToken goes into the access_token cookie; empty sends no cookie.
	accessToken string
	header      http.Header
}

func (s *stand) do(t *testing.T, c call) answer {
	t.Helper()

	request, err := http.NewRequestWithContext(t.Context(), c.method, s.url+c.path, strings.NewReader(c.body))
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	for name, values := range c.header {
		request.Header[name] = values
	}
	if c.contentType != "" {
		request.Header.Set("Content-Type", c.contentType)
	}
	if c.accessToken != "" {
		request.AddCookie(&http.Cookie{Name: "access_token", Value: c.accessToken})
	}

	response, err := s.client.Do(request)
	if err != nil {
		t.Fatalf("%s %s: %v", c.method, c.path, err)
	}
	body, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatalf("read the body: %v", err)
	}
	if err := response.Body.Close(); err != nil {
		t.Fatalf("close the body: %v", err)
	}
	return answer{
		status:      response.StatusCode,
		contentType: response.Header.Get("Content-Type"),
		header:      response.Header,
		body:        string(body),
	}
}

func (s *stand) startMeeting(t *testing.T, accessToken, body string) answer {
	t.Helper()
	return s.do(t, call{
		method: http.MethodPost, path: "/api/v1/meetings", contentType: "application/json", body: body, accessToken: accessToken,
	})
}

func (s *stand) readMeeting(t *testing.T, accessToken, id string) answer {
	t.Helper()
	return s.do(t, call{method: http.MethodGet, path: "/api/v1/meetings/" + id, accessToken: accessToken})
}

// idOfMeetingStartedByOwner starts a meeting as the owner, who must hold host_meetings in
// the workspace, and returns its id.
func (s *stand) idOfMeetingStartedByOwner(t *testing.T, workspaceID string) string {
	t.Helper()

	got := s.startMeeting(t, s.tokenOf(t, owner), `{"workspace_id": "`+workspaceID+`"}`)
	if got.status != http.StatusCreated {
		t.Fatalf("start a meeting: got %d %s", got.status, got.body)
	}
	var document struct {
		Data struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(got.body), &document); err != nil {
		t.Fatalf("read the started meeting: %v", err)
	}
	return document.Data.ID
}

func assertAnswer(t *testing.T, got answer, wantStatus int, wantBody string) {
	t.Helper()

	if got.status != wantStatus {
		t.Errorf("got status %d, want %d; body: %s", got.status, wantStatus, got.body)
	}
	if got.contentType != "application/vnd.api+json" {
		t.Errorf("got Content-Type %q, want application/vnd.api+json", got.contentType)
	}
	assertSameJSON(t, got.body, wantBody)
}

func assertSameJSON(t *testing.T, got, want string) {
	t.Helper()

	var gotValue, wantValue any
	if err := json.Unmarshal([]byte(want), &wantValue); err != nil {
		t.Fatalf("the expected body is not JSON: %v", err)
	}
	if err := json.Unmarshal([]byte(got), &gotValue); err != nil {
		t.Errorf("got a body that is not JSON: %q", got)
		return
	}
	if !reflect.DeepEqual(gotValue, wantValue) {
		t.Errorf("got body  %s\nwant body %s", got, want)
	}
}

func errorDocument(status, detail string) string {
	return `{"jsonapi": {"version": "1.1"}, "errors": [{"status": "` + status + `", "detail": "` + detail + `"}]}`
}

// fakeMonolith plays the monolith's internal endpoint. Until told otherwise it answers
// that the user is not a member of the workspace.
type fakeMonolith struct {
	server *httptest.Server

	mu       sync.Mutex
	answers  map[string]http.HandlerFunc
	whatever http.HandlerFunc
	asked    int
}

func newFakeMonolith(t *testing.T) *fakeMonolith {
	t.Helper()

	fake := &fakeMonolith{answers: map[string]http.HandlerFunc{}}
	fake.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fake.mu.Lock()
		fake.asked++
		handler, known := fake.answers[r.URL.Path]
		if fake.whatever != nil {
			handler, known = fake.whatever, true
		}
		fake.mu.Unlock()

		if r.Header.Get("Authorization") != "Bearer "+serviceToken {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if !known {
			handler = answering(`{"permissions": [], "limits": null}`)
		}
		handler(w, r)
	}))
	t.Cleanup(fake.server.Close)
	return fake
}

func answering(body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(body))
	}
}

// memberHas makes the fake answer that the user is a member of the workspace with these
// permissions and limits, written as the monolith writes them.
func (f *fakeMonolith) memberHas(workspaceID string, userID meeting.UserID, permissions, limits string) {
	path := "/internal/v1/workspaces/" + workspaceID + "/members/" + strconv.FormatInt(int64(userID), 10) + "/meeting-access"
	f.mu.Lock()
	defer f.mu.Unlock()
	f.answers[path] = answering(`{"permissions": ` + permissions + `, "limits": ` + limits + `}`)
}

func (f *fakeMonolith) answersEveryCallWith(handler http.HandlerFunc) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.whatever = handler
}

func (f *fakeMonolith) timesAsked() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.asked
}
