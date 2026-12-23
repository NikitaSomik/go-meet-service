package httpapi_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
	"uuid"

	"github.com/nikitasomik/go-meet-service/internal/meeting"
)

const (
	recordingsToken         = "recordings-token-for-tests"
	transcriptAnswersWithin = 2 * time.Second
)

// fakeTranscript plays Transcript's POST /internal/v1/recordings as its docs/openapi.json
// describes it: 401 without the shared token, 422 for a recording with neither a track nor a
// lost user, 202 for any other, again and again for the same meeting.
type fakeTranscript struct {
	server *httptest.Server

	mu      sync.Mutex
	taken   []string
	asked   int
	answers int
}

func newFakeTranscript(t *testing.T) *fakeTranscript {
	t.Helper()

	fake := &fakeTranscript{}
	endpoint := http.NewServeMux()
	endpoint.HandleFunc("POST /internal/v1/recordings", fake.take)
	fake.server = httptest.NewServer(endpoint)
	t.Cleanup(fake.server.Close)
	return fake
}

func (f *fakeTranscript) take(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.asked++
	if f.answers != 0 {
		answerAsTranscript(w, f.answers)
		return
	}
	if r.Header.Get("Authorization") != "Bearer "+recordingsToken {
		answerAsTranscript(w, http.StatusUnauthorized)
		return
	}
	body, err := io.ReadAll(r.Body)
	var recording struct {
		Tracks      []json.RawMessage `json:"tracks"`
		LostUserIDs []json.RawMessage `json:"lost_user_ids"`
	}
	if err != nil || json.Unmarshal(body, &recording) != nil {
		answerAsTranscript(w, http.StatusBadRequest)
		return
	}
	if len(recording.Tracks)+len(recording.LostUserIDs) == 0 {
		answerAsTranscript(w, http.StatusUnprocessableEntity)
		return
	}
	f.taken = append(f.taken, string(body))
	w.WriteHeader(http.StatusAccepted)
}

// answerAsTranscript answers with a JSON:API error document unless the status is a success.
func answerAsTranscript(w http.ResponseWriter, status int) {
	if status < http.StatusBadRequest {
		w.WriteHeader(status)
		return
	}
	w.Header().Set("Content-Type", "application/vnd.api+json")
	w.WriteHeader(status)
	_, _ = fmt.Fprintf(w, `{"jsonapi": {"version": "1.1"}, "errors": [{"status": "%d", "detail": %q}]}`, status, http.StatusText(status))
}

// answersEveryCallWith makes it answer the status; 0 makes it answer as it does by default.
func (f *fakeTranscript) answersEveryCallWith(status int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.answers = status
}

func (f *fakeTranscript) recordingsTaken() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.taken)
}

func (f *fakeTranscript) timesAsked() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.asked
}

func (f *fakeTranscript) url(t *testing.T) *url.URL {
	t.Helper()

	parsed, err := url.Parse(f.server.URL)
	if err != nil {
		t.Fatalf("Transcript's URL: %v", err)
	}
	return parsed
}

// handOverRecordings does what Meet does about recordings every ten seconds: it follows their
// tracks and hands over what is ready.
func (s *stand) handOverRecordings(t *testing.T) {
	t.Helper()

	s.followTracks(t)
	if err := s.handOver.HandOverThoseReady(t.Context()); err != nil {
		t.Fatalf("HandOverThoseReady: %v", err)
	}
}

func (s *stand) publishAudio(t *testing.T, meetingID, trackID string) {
	t.Helper()

	body := trackPublishedWebhook(meetingID, trackID, audioKindLeftOut)
	assertWebhookTaken(t, s.tellOfLiveKit(t, signedByLiveKit(t, body), body))
}

func (s *stand) endAsOwner(t *testing.T, meetingID string) {
	t.Helper()

	assertNoContent(t, s.endMeeting(t, s.tokenOf(t, owner), meetingID))
}

func recordingStateIn(t *testing.T, got answer) string {
	t.Helper()

	var document struct {
		Data struct {
			Attributes struct {
				RecordingState json.RawMessage `json:"recording_state"`
			} `json:"attributes"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(got.body), &document); err != nil || got.status != http.StatusOK {
		t.Fatalf("got %d %s, want a document", got.status, got.body)
	}
	return string(document.Data.Attributes.RecordingState)
}

func (s *stand) assertReads(t *testing.T, when, meetingID, wantState string) {
	t.Helper()

	if got := recordingStateIn(t, s.readMeeting(t, s.tokenOf(t, owner), meetingID)); got != wantState {
		t.Errorf("%s the meeting reads recording_state %s, want %s", when, got, wantState)
	}
}

func TestTheRecordingOfAnEndedMeetingIsHandedOverOnceWithItsTracksAndTheUsersItLost(t *testing.T) {
	t.Parallel()
	s := newStandWithTablesOfItsOwn(t)
	id := s.meetingWithARoomAndRecording(t, "true")
	s.publishAudio(t, id, "TR_AMfirst")
	s.publishAudio(t, id, "TR_AMlost")
	s.handOverRecordings(t)
	s.assertReads(t, "while it is open", id, `"recording"`)
	s.liveKit.saysOfTheRoom(uuid.MustParse(id),
		meeting.RoomRecording{TrackID: "TR_AMfirst", Status: meeting.RoomRecordingFinished, File: meeting.RecordedFile{
			Key: "recordings/" + id + "/TR_AMfirst.ogg", BeganAt: tenOClock().Add(3*time.Second + 120*time.Millisecond),
		}},
		meeting.RoomRecording{TrackID: "TR_AMlost", Status: meeting.RoomRecordingFailed, Failure: "upload failed"},
	)
	s.handOverRecordings(t)
	if asked := s.transcript.timesAsked(); asked != 0 {
		t.Fatalf("Transcript was asked %d times about an open meeting, want 0", asked)
	}
	s.endAsOwner(t, id)

	s.handOverRecordings(t)
	s.handOverRecordings(t)

	taken := s.transcript.recordingsTaken()
	if len(taken) != 1 {
		t.Fatalf("Transcript was given %d recordings, want one: %q", len(taken), taken)
	}
	assertSameJSON(t, taken[0], `{
		"meeting_id": "`+id+`",
		"workspace_id": "`+s.workspaceOf(t, id)+`",
		"language": null,
		"tracks": [{"user_id": 7, "key": "recordings/`+id+`/TR_AMfirst.ogg", "started_at": "2126-11-14T10:00:03.12Z"}],
		"lost_user_ids": [7]
	}`)
	s.assertReads(t, "after the hand-over", id, `"handed_over"`)
}

func (s *stand) workspaceOf(t *testing.T, meetingID string) string {
	t.Helper()

	var workspaceID string
	if err := s.database.QueryRow(t.Context(), `SELECT workspace_id::text FROM meetings WHERE id = $1`, meetingID).Scan(&workspaceID); err != nil {
		t.Fatalf("read the workspace of the meeting: %v", err)
	}
	return workspaceID
}

func TestARecordingWhoseEveryTrackFailedIsHandedOver(t *testing.T) {
	t.Parallel()
	s := newStandWithTablesOfItsOwn(t)
	id := s.meetingWithARoomAndRecording(t, "true")
	s.publishAudio(t, id, "TR_AMlost")
	s.endAsOwner(t, id)

	s.handOverRecordings(t)

	taken := s.transcript.recordingsTaken()
	if len(taken) != 1 || !strings.Contains(taken[0], `"tracks":[]`) || !strings.Contains(taken[0], `"lost_user_ids":[7]`) {
		t.Errorf("Transcript was given %q, want one recording with no track and one lost user", taken)
	}
	s.assertReads(t, "after the hand-over", id, `"handed_over"`)
}

func TestARecordingWaitsForItsUnsettledTracks(t *testing.T) {
	t.Parallel()
	s := newStandWithTablesOfItsOwn(t)
	id := s.meetingWithARoomAndRecording(t, "true")
	s.publishAudio(t, id, "TR_AMk7Qz")
	s.handOverRecordings(t)
	s.endAsOwner(t, id)

	s.handOverRecordings(t)

	if asked := s.transcript.timesAsked(); asked != 0 {
		t.Errorf("Transcript was asked %d times while LiveKit still records, want 0", asked)
	}
	s.assertReads(t, "while LiveKit still records", id, `"recording"`)

	s.liveKit.finishesRecording(uuid.MustParse(id), tenOClock())
	s.handOverRecordings(t)

	s.assertReads(t, "once its track has a file", id, `"handed_over"`)
}

func TestARecordingIsHandedOverAgainUntilTranscriptAnswers202(t *testing.T) {
	t.Parallel()

	for name, status := range map[string]int{
		"another success": http.StatusOK, "a refusal": http.StatusUnprocessableEntity,
		"another token": http.StatusUnauthorized, "its PostgreSQL down": http.StatusServiceUnavailable,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newStandWithTablesOfItsOwn(t)
			id := s.meetingWithARoomAndRecording(t, "true")
			s.publishAudio(t, id, "TR_AMk7Qz")
			s.endAsOwner(t, id)
			s.transcript.answersEveryCallWith(status)

			s.handOverRecordings(t)

			if asked := s.transcript.timesAsked(); asked != 1 {
				t.Fatalf("Transcript was asked %d times, want once a round", asked)
			}
			s.assertReads(t, "while Transcript does not take it", id, `"recording"`)

			s.transcript.answersEveryCallWith(0)
			s.handOverRecordings(t)

			s.assertReads(t, "once Transcript takes it", id, `"handed_over"`)
		})
	}
}

func TestAMeetingWithNothingRecordedIsNeverHandedOver(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct {
		recorded, whileOpen, onceEnded string
	}{
		"not recorded":                 {recorded: "false", whileOpen: `null`, onceEnded: `null`},
		"recorded, no audio published": {recorded: "true", whileOpen: `"recording"`, onceEnded: `"empty"`},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newStandWithTablesOfItsOwn(t)
			id := s.meetingWithARoomAndRecording(t, c.recorded)
			s.assertReads(t, "while it is open", id, c.whileOpen)
			if got := recordingStateIn(t, s.joinMeeting(t, s.tokenOf(t, owner), id)); got != c.whileOpen {
				t.Errorf("a join answers recording_state %s, want %s", got, c.whileOpen)
			}
			s.endAsOwner(t, id)

			s.handOverRecordings(t)

			if asked := s.transcript.timesAsked(); asked != 0 {
				t.Errorf("Transcript was asked %d times, want 0", asked)
			}
			s.assertReads(t, "once it ended", id, c.onceEnded)
		})
	}
}
