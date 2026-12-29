package httpapi_test

import (
	"context"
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
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
	"uuid"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/nikitasomik/go-meet-service/internal/accesscache"
	"github.com/nikitasomik/go-meet-service/internal/accesstoken"
	"github.com/nikitasomik/go-meet-service/internal/httpapi"
	"github.com/nikitasomik/go-meet-service/internal/livekit"
	"github.com/nikitasomik/go-meet-service/internal/meeting"
	"github.com/nikitasomik/go-meet-service/internal/monolith"
	"github.com/nikitasomik/go-meet-service/internal/monolithtest"
	"github.com/nikitasomik/go-meet-service/internal/postgres"
	"github.com/nikitasomik/go-meet-service/internal/postgrestest"
	"github.com/nikitasomik/go-meet-service/internal/transcript"
)

const (
	serviceToken = "meet-service-token-for-tests"

	// Long enough for a loopback answer under the race detector; the stand of a silent
	// monolith takes a shorter one.
	monolithAnswersWithin = 2 * time.Second

	// Long enough for a join or an end that is expected to get its meeting, under the race
	// detector; the stand of a room that opens slowly takes a shorter one.
	meetingIsWaitedForAtMost = 5 * time.Second

	applicationOrigin = "https://app.example.com"

	liveKitsAPIKey    = "meet-api-key-for-tests"
	liveKitsAPISecret = "meet-api-secret-for-tests-of-32-bytes"
)

// tenOClock is when a stand starts, a century from now: a Meet that runs on the database
// of the tests ends by its own clock whatever has run out of time.
func tenOClock() time.Time {
	return time.Date(2126, time.November, 14, 10, 0, 0, 0, time.UTC)
}

// clock is the stand's time, which a test moves.
type clock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *clock) passes(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

// stand is Meet as it runs: the real router, PostgreSQL, client of the monolith behind its
// cache and reader of LiveKit's webhooks, with the monolith and Transcript played by fake
// HTTP servers, LiveKit's rooms by a fake behind Meet's port, and access tokens signed by the
// test's key.
type stand struct {
	url        string
	client     *http.Client
	monolith   *fakeMonolith
	liveKit    *fakeLiveKit
	transcript *fakeTranscript
	database   *pgxpool.Pool
	signingKey *rsa.PrivateKey
	startedAt  time.Time
	// clock is the stand's time since it started.
	clock *clock
	// ender is the one the router uses, for a test to run a round of ending the meetings
	// out of time.
	ender *meeting.Ender
	// tracks and rounds are the router's too, handOver is what runs beside it; a test runs
	// them only on tables of its own.
	tracks   *meeting.TrackKeeper
	handOver *meeting.HandOver
	rounds   *meeting.Rounds
}

func newStand(t *testing.T) *stand {
	t.Helper()
	return newStandWithMonolithAnsweringWithin(t, monolithAnswersWithin)
}

func newStandWithMonolithAnsweringWithin(t *testing.T, answersWithin time.Duration) *stand {
	t.Helper()
	return newStandWaiting(t, answersWithin, meetingIsWaitedForAtMost)
}

func newStandWaitingForAMeetingAtMost(t *testing.T, waitAtMost time.Duration) *stand {
	t.Helper()
	return newStandWaiting(t, monolithAnswersWithin, waitAtMost)
}

func newStandWaiting(t *testing.T, answersWithin, meetingIsWaitedForAtMost time.Duration) *stand {
	t.Helper()
	return newStandStartingAt(t, tenOClock(), answersWithin, meetingIsWaitedForAtMost)
}

func newStandStartingAt(t *testing.T, now time.Time, answersWithin, meetingIsWaitedForAtMost time.Duration) *stand {
	t.Helper()
	return newStandOn(t, sharedDatabase(t), now, answersWithin, meetingIsWaitedForAtMost)
}

// newStandWithTablesOfItsOwn is for a test that stores tracks to record or runs a whole
// round.
func newStandWithTablesOfItsOwn(t *testing.T) *stand {
	t.Helper()
	return newStandOn(t, postgrestest.EmptyTables(t, sharedDatabase(t)), tenOClock(), monolithAnswersWithin, meetingIsWaitedForAtMost)
}

func sharedDatabase(t *testing.T) *pgxpool.Pool {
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
	return pool
}

func newStandOn(t *testing.T, pool *pgxpool.Pool, now time.Time, answersWithin, meetingIsWaitedForAtMost time.Duration) *stand {
	t.Helper()

	signingKey := newSigningKey(t)
	clock := &clock{now: now}

	fake := newFakeMonolith(t)
	monolithURL, err := url.Parse(fake.server.URL)
	if err != nil {
		t.Fatalf("the monolith's URL: %v", err)
	}
	access := accesscache.New(monolith.NewAccess(monolithURL, serviceToken, answersWithin), clock.Now)
	meetings := postgres.NewMeetings(pool, meetingIsWaitedForAtMost)
	liveKit := &fakeLiveKit{}
	reader := meeting.NewReader(access, meetings)
	webhooks := livekit.NewWebhooks(livekit.Server{APIKey: liveKitsAPIKey, APISecret: liveKitsAPISecret})
	ender := meeting.NewEnder(reader, meetings, liveKit, clock.Now, slog.New(slog.DiscardHandler))
	tracks := meeting.NewTrackKeeper(meetings, postgres.NewRecordedTracks(pool), liveKit, clock.Now, slog.New(slog.DiscardHandler))
	transcriptsFake := newFakeTranscript(t)
	handOver := meeting.NewHandOver(
		postgres.NewRecordings(pool),
		transcript.NewTranscriber(transcriptsFake.url(t), recordingsToken, transcriptAnswersWithin),
		clock.Now,
		slog.New(slog.DiscardHandler),
	)
	rounds := meeting.NewRounds(ender, tracks, slog.New(slog.DiscardHandler))

	server := httptest.NewServer(httpapi.NewRouter(
		pool,
		accesstoken.NewVerifier(&signingKey.PublicKey, clock.Now),
		meeting.NewStarter(access, meetings, clock.Now),
		reader,
		meeting.NewJoiner(reader, meetings, liveKit, slog.New(slog.DiscardHandler)),
		ender,
		meeting.NewWebhookTaker(webhooks, ender, tracks, rounds),
		applicationOrigin,
		slog.New(slog.DiscardHandler),
	))
	t.Cleanup(server.Close)

	return &stand{
		url: server.URL, client: server.Client(), monolith: fake, liveKit: liveKit, transcript: transcriptsFake, database: pool,
		signingKey: signingKey, startedAt: now, clock: clock, ender: ender, tracks: tracks, handOver: handOver, rounds: rounds,
	}
}

func newSigningKey(t *testing.T) *rsa.PrivateKey {
	t.Helper()

	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate a signing key: %v", err)
	}
	return key
}

// tokenOf is an access token as the monolith issues one for the user, good for fifteen
// minutes of the stand's time: longer than Meet keeps an answer. Two issued at the same
// moment are the same token; a test that moves time and expects a kept answer keeps one.
func (s *stand) tokenOf(t *testing.T, userID meeting.UserID) string {
	t.Helper()

	now := s.clock.Now()
	return signRS256(t, s.signingKey, map[string]any{
		"sub": strconv.FormatInt(int64(userID), 10),
		"jti": "the-first-device",
		"iat": now.Unix(),
		"exp": now.Add(15 * time.Minute).Unix(),
	})
}

// tokenOnASecondDeviceOf is another access token of the user, issued at the same moment,
// as a login on another device gets one.
func (s *stand) tokenOnASecondDeviceOf(t *testing.T, userID meeting.UserID) string {
	t.Helper()

	now := s.clock.Now()
	return signRS256(t, s.signingKey, map[string]any{
		"sub": strconv.FormatInt(int64(userID), 10),
		"jti": "the-second-device",
		"iat": now.Unix(),
		"exp": now.Add(15 * time.Minute).Unix(),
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

// letKeptAnswersExpire moves the stand's time past the longest Meet keeps an answer of the
// monolith, so that the next request asks the monolith again.
func (s *stand) letKeptAnswersExpire() {
	s.clock.passes(5 * time.Minute)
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

func (s *stand) joinMeeting(t *testing.T, accessToken, id string) answer {
	t.Helper()
	return s.do(t, call{method: http.MethodPost, path: "/api/v1/meetings/" + id + "/join", accessToken: accessToken})
}

func (s *stand) endMeeting(t *testing.T, accessToken, id string) answer {
	t.Helper()
	return s.do(t, call{method: http.MethodPost, path: "/api/v1/meetings/" + id + "/end", accessToken: accessToken})
}

// tellOfLiveKit sends a webhook as LiveKit does: the body, and its signature in the
// Authorization header; an empty signature sends no header.
func (s *stand) tellOfLiveKit(t *testing.T, signature string, body []byte) answer {
	t.Helper()

	request := call{method: http.MethodPost, path: "/internal/v1/livekit/webhook", contentType: "application/webhook+json", body: string(body)}
	if signature != "" {
		request.header = http.Header{"Authorization": {signature}}
	}
	return s.do(t, request)
}

// markEndedInTheDatabase ends the meeting behind Meet's back.
func (s *stand) markEndedInTheDatabase(t *testing.T, id string) {
	t.Helper()

	ended, err := s.database.Exec(t.Context(), `UPDATE meetings SET status = 'ended', ended_at = now() WHERE id = $1`, id)
	if err != nil || ended.RowsAffected() != 1 {
		t.Fatalf("end the meeting %s: %d rows, %v", id, ended.RowsAffected(), err)
	}
}

// idOfMeetingStartedByOwner starts a meeting as the owner, who must hold host_meetings in
// the workspace, and returns its id.
func (s *stand) idOfMeetingStartedByOwner(t *testing.T, workspaceID string) string {
	t.Helper()

	got := s.startMeeting(t, s.tokenOf(t, owner), `{"workspace_id": "`+workspaceID+`"}`)
	if got.status != http.StatusCreated {
		t.Fatalf("start a meeting: got %d %s", got.status, got.body)
	}
	return meetingIDIn(t, got.body)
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

// fakeMonolith plays the monolith's internal endpoint with the monolith's samples: it takes
// the user from the member's access token, as the monolith does, refuses a token without
// `jti`, which a logout could not block, and until told otherwise answers that the user is
// not a member of the workspace. It reads the token without verifying it: Meet has.
type fakeMonolith struct {
	server *httptest.Server
	// t is the test that built the fake, failed when a sample cannot answer what it is told.
	t *testing.T
	// The monolith's answers the fake gives on its own.
	notAMember, membersTokenRefused, serviceTokenRefused monolithtest.Sample

	mu       sync.Mutex
	answers  map[memberIn]http.Handler
	refused  map[string]bool
	whatever http.HandlerFunc
	asked    int
}

type memberIn struct {
	workspaceID string
	userID      meeting.UserID
}

func newFakeMonolith(t *testing.T) *fakeMonolith {
	t.Helper()

	fake := &fakeMonolith{
		t:                   t,
		notAMember:          monolithtest.SampleOf(t, monolithtest.NotAMember),
		membersTokenRefused: monolithtest.SampleOf(t, monolithtest.MembersTokenRefused),
		serviceTokenRefused: monolithtest.SampleOf(t, monolithtest.ServiceTokenRefused),
		answers:             map[memberIn]http.Handler{},
		refused:             map[string]bool{},
	}
	endpoint := http.NewServeMux()
	endpoint.HandleFunc("GET /internal/v1/workspaces/{id}/meeting-access", fake.answerMeetingAccess)
	fake.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fake.mu.Lock()
		fake.asked++
		whatever := fake.whatever
		fake.mu.Unlock()

		if r.Header.Get("Authorization") != "Bearer "+serviceToken {
			fake.serviceTokenRefused.ServeHTTP(w, r)
			return
		}
		if whatever != nil {
			whatever(w, r)
			return
		}
		endpoint.ServeHTTP(w, r)
	}))
	t.Cleanup(fake.server.Close)
	return fake
}

func (f *fakeMonolith) answerMeetingAccess(w http.ResponseWriter, r *http.Request) {
	token := r.Header.Get("Member-Access-Token")
	userID, isAUser := userOfALoggableToken(token)

	f.mu.Lock()
	handler, known := f.answers[memberIn{workspaceID: r.PathValue("id"), userID: userID}]
	refused := f.refused[token]
	f.mu.Unlock()

	if !isAUser || refused {
		f.membersTokenRefused.ServeHTTP(w, r)
		return
	}
	if !known {
		handler = f.notAMember
	}
	handler.ServeHTTP(w, r)
}

// userOfALoggableToken reads the user from the claims of a token that has a `jti`.
func userOfALoggableToken(token string) (meeting.UserID, bool) {
	segments := strings.Split(token, ".")
	if len(segments) != 3 {
		return 0, false
	}
	payload, err := base64.RawURLEncoding.DecodeString(segments[1])
	if err != nil {
		return 0, false
	}
	var claims struct {
		Sub string `json:"sub"`
		JTI string `json:"jti"`
	}
	if err := json.Unmarshal(payload, &claims); err != nil || claims.JTI == "" {
		return 0, false
	}
	userID, err := strconv.ParseInt(claims.Sub, 10, 64)
	return meeting.UserID(userID), err == nil
}

func answering(body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(body))
	}
}

// memberHas makes the fake answer that the user is a member of the workspace with these
// permissions, on a plan with these limits.
func (f *fakeMonolith) memberHas(workspaceID string, userID meeting.UserID, permissions []meeting.Permission, limits meeting.Limits) {
	f.answer(workspaceID, userID, monolithtest.Replaced(f.t, monolithtest.Member, map[string]any{
		"permissions": permissions,
		"limits":      map[string]any{"participants": limits.Participants, "minutes": limits.Minutes},
	}))
}

// memberWithoutLimitsHas makes the fake answer that the user is a member of the workspace with
// these permissions, while the monolith's limits are switched off.
func (f *fakeMonolith) memberWithoutLimitsHas(workspaceID string, userID meeting.UserID, permissions []meeting.Permission) {
	f.answer(workspaceID, userID, monolithtest.Replaced(f.t, monolithtest.MemberWithoutLimits, map[string]any{"permissions": permissions}))
}

// isNotAMember makes the fake answer, as it does by default, that the user is not a member
// of the workspace: a member who has left, for one.
func (f *fakeMonolith) isNotAMember(workspaceID string, userID meeting.UserID) {
	f.answer(workspaceID, userID, f.notAMember)
}

func (f *fakeMonolith) answer(workspaceID string, userID meeting.UserID, sample monolithtest.Sample) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.answers[memberIn{workspaceID: workspaceID, userID: userID}] = sample
}

// refuses makes the fake refuse the token, as the monolith does once it is logged out.
func (f *fakeMonolith) refuses(token string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.refused[token] = true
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

const liveKitsAddress = "wss://livekit.example.com"

// fakeLiveKit stands behind Meet's ports for LiveKit: it opens and closes rooms, records
// tracks, and remembers them, as LiveKit 1.14.0 with Egress 1.15.0 did when they were tried
// for ADR 0005; while down it does none of it.
type fakeLiveKit struct {
	mu     sync.Mutex
	opened []meeting.Meeting
	closed []meeting.Meeting
	down   bool
	// whileOpening, when set, runs in the middle of opening a room.
	whileOpening func()
	// whileStarting, when set, runs in the middle of starting a recording.
	whileStarting func()
	// recordings are what it records, by the room's meeting.
	recordings map[uuid.UUID][]meeting.RoomRecording
	// answersNoStart makes it start recordings without saying so in time.
	answersNoStart bool
	// timesAskedToRecord counts the tracks it was asked for, refused ones included.
	timesAskedToRecord int
}

func (f *fakeLiveKit) Record(_ context.Context, track meeting.RecordedTrack) error {
	f.mu.Lock()
	whileStarting := f.whileStarting
	f.mu.Unlock()
	if whileStarting != nil {
		whileStarting()
	}

	f.mu.Lock()
	defer f.mu.Unlock()
	f.timesAskedToRecord++
	if f.down {
		return meeting.ErrTrackNotRecorded
	}
	if f.recordings == nil {
		f.recordings = map[uuid.UUID][]meeting.RoomRecording{}
	}
	f.recordings[track.MeetingID] = append(f.recordings[track.MeetingID], meeting.RoomRecording{TrackID: track.ID, Status: meeting.RoomRecordingRunning})
	if f.answersNoStart {
		return meeting.ErrTrackNotRecorded
	}
	return nil
}

func (f *fakeLiveKit) RecordingsOf(_ context.Context, meetingID uuid.UUID) ([]meeting.RoomRecording, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.down {
		return nil, meeting.ErrRecordingsNotListed
	}
	return slices.Clone(f.recordings[meetingID]), nil
}

// saysOfTheRoom replaces what it says it records in the meeting's room.
func (f *fakeLiveKit) saysOfTheRoom(meetingID uuid.UUID, recordings ...meeting.RoomRecording) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.recordings[meetingID] = recordings
}

// finishesRecording ends every recording of the meeting's room with a file each.
func (f *fakeLiveKit) finishesRecording(meetingID uuid.UUID, beganAt time.Time) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for at, recording := range f.recordings[meetingID] {
		f.recordings[meetingID][at].Status = meeting.RoomRecordingFinished
		f.recordings[meetingID][at].File = meeting.RecordedFile{
			Key: "recordings/" + meetingID.String() + "/" + string(recording.TrackID) + ".ogg", BeganAt: beganAt,
		}
	}
}

func (f *fakeLiveKit) Open(_ context.Context, of meeting.Meeting) error {
	f.mu.Lock()
	down, whileOpening := f.down, f.whileOpening
	f.mu.Unlock()
	if down {
		return meeting.ErrRoomNotOpened
	}
	if whileOpening != nil {
		whileOpening()
	}

	f.mu.Lock()
	defer f.mu.Unlock()
	f.opened = append(f.opened, of)
	return nil
}

func (f *fakeLiveKit) Close(_ context.Context, of meeting.Meeting) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.down {
		return meeting.ErrRoomNotClosed
	}
	f.closed = append(f.closed, of)
	return nil
}

func (f *fakeLiveKit) EntryFor(joined meeting.Meeting, userID meeting.UserID) (meeting.RoomEntry, error) {
	return meeting.RoomEntry{MeetingID: joined.ID, URL: liveKitsAddress, Token: liveKitTokenOf(userID, joined.ID.String())}, nil
}

func liveKitTokenOf(userID meeting.UserID, meetingID string) string {
	return "the-livekit-token-of-user-" + strconv.FormatInt(int64(userID), 10) + "-for-" + meetingID
}

func (f *fakeLiveKit) isDown(down bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.down = down
}

func (f *fakeLiveKit) roomsOpened() []meeting.Meeting {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.opened)
}

// idsOfRoomsClosed are the meetings whose rooms were closed, in that order.
func (f *fakeLiveKit) idsOfRoomsClosed() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	ids := make([]string, 0, len(f.closed))
	for _, of := range f.closed {
		ids = append(ids, of.ID.String())
	}
	return ids
}
