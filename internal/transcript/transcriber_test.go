package transcript_test

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"
	"uuid"

	"github.com/nikitasomik/go-meet-service/internal/meeting"
	"github.com/nikitasomik/go-meet-service/internal/transcript"
)

const (
	recordingsToken = "recordings-token-for-tests"
	meetingID       = "0193f4d0-6f6e-7c3a-9a51-3c1f0e2b4a10"
	workspaceID     = "0192f4d0-6f6e-7c3a-9a51-3c1f0e2b4a10"

	// Long enough for a loopback answer under the race detector, short enough that the
	// test of a silent Transcript does not wait.
	answersWithin = 2 * time.Second
	silentWithin  = 50 * time.Millisecond
)

func recording(language meeting.Language, tracks ...meeting.RecordedTrack) meeting.Recording {
	return meeting.Recording{MeetingID: uuid.MustParse(meetingID), WorkspaceID: uuid.MustParse(workspaceID), Language: language, Tracks: tracks}
}

func finished(userID meeting.UserID, key string, beganAt time.Time) meeting.RecordedTrack {
	return meeting.RecordedTrack{UserID: userID, Status: meeting.TrackFinished, File: meeting.RecordedFile{Key: key, BeganAt: beganAt}}
}

func failed(userID meeting.UserID) meeting.RecordedTrack {
	return meeting.RecordedTrack{UserID: userID, Status: meeting.TrackFailed}
}

func transcriberAt(t *testing.T, address string, answersWithin time.Duration) *transcript.Transcriber {
	t.Helper()

	parsed, err := url.Parse(address)
	if err != nil {
		t.Fatalf("Transcript's URL: %v", err)
	}
	return transcript.NewTranscriber(parsed, recordingsToken, answersWithin)
}

func serving(t *testing.T, handler http.HandlerFunc) string {
	t.Helper()

	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	return server.URL
}

func TestTakeSendsTheRecordingAsTranscriptReadsIt(t *testing.T) {
	t.Parallel()
	inBerlin := time.FixedZone("CET", 60*60)
	at := time.Date(2026, time.December, 1, 11, 0, 3, 120000000, inBerlin)

	// The bodies follow Transcript's docs/openapi.json.
	cases := map[string]struct {
		recording meeting.Recording
		want      string
	}{
		"tracks and a lost user": {
			recording(meeting.LanguageUkrainian, finished(7, "recordings/m/TR_AM1.ogg", at), failed(9), finished(8, "recordings/m/TR_AM2.ogg", at.Add(456*time.Microsecond))),
			`{"meeting_id": "` + meetingID + `", "workspace_id": "` + workspaceID + `", "language": "uk",
				"tracks": [
					{"user_id": 7, "key": "recordings/m/TR_AM1.ogg", "started_at": "2026-12-01T10:00:03.12Z"},
					{"user_id": 8, "key": "recordings/m/TR_AM2.ogg", "started_at": "2026-12-01T10:00:03.120456Z"}
				],
				"lost_user_ids": [9]}`,
		},
		"every track lost": {
			recording(meeting.LanguageEnglish, failed(9)),
			`{"meeting_id": "` + meetingID + `", "workspace_id": "` + workspaceID + `", "language": "en", "tracks": [], "lost_user_ids": [9]}`,
		},
		"no language, nobody lost": {
			recording(meeting.NoLanguage, finished(7, "recordings/m/TR_AM1.ogg", at)),
			`{"meeting_id": "` + meetingID + `", "workspace_id": "` + workspaceID + `", "language": null,
				"tracks": [{"user_id": 7, "key": "recordings/m/TR_AM1.ogg", "started_at": "2026-12-01T10:00:03.12Z"}], "lost_user_ids": []}`,
		},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			type call struct{ method, path, authorization, contentType, body string }
			calls := make(chan call, 1)
			address := serving(t, func(w http.ResponseWriter, r *http.Request) {
				body, _ := io.ReadAll(r.Body)
				calls <- call{r.Method, r.URL.Path, r.Header.Get("Authorization"), r.Header.Get("Content-Type"), string(body)}
				w.WriteHeader(http.StatusAccepted)
			})

			if err := transcriberAt(t, address, answersWithin).Take(t.Context(), c.recording); err != nil {
				t.Fatalf("Take: %v", err)
			}

			select {
			case got := <-calls:
				assertSameJSON(t, got.body, c.want)
				got.body = ""
				want := call{method: http.MethodPost, path: "/internal/v1/recordings", authorization: "Bearer " + recordingsToken, contentType: "application/json"}
				if got != want {
					t.Errorf("got %+v, want %+v", got, want)
				}
			default:
				t.Error("Transcript was not asked")
			}
		})
	}
}

func TestTakeFailsUnlessTranscriptAnswers202(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct {
		status int
		want   error
	}{
		"200, which Transcript never answers": {http.StatusOK, meeting.ErrRecordingRefused},
		"401, another token":                  {http.StatusUnauthorized, meeting.ErrRecordingRefused},
		"404, no such path":                   {http.StatusNotFound, meeting.ErrRecordingRefused},
		"422, not a recording":                {http.StatusUnprocessableEntity, meeting.ErrRecordingRefused},
		"500, on this one":                    {http.StatusInternalServerError, meeting.ErrRecordingRefused},
		"502 from what is before it":          {http.StatusBadGateway, meeting.ErrTranscriberUnavailable},
		"503, its PostgreSQL is down":         {http.StatusServiceUnavailable, meeting.ErrTranscriberUnavailable},
		"504 from what is before it":          {http.StatusGatewayTimeout, meeting.ErrTranscriberUnavailable},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			address := serving(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(c.status) })

			err := transcriberAt(t, address, answersWithin).Take(t.Context(), recording(meeting.NoLanguage, failed(7)))

			if !errors.Is(err, c.want) {
				t.Fatalf("got %v, want %v", err, c.want)
			}
			if strings.Contains(err.Error(), recordingsToken) {
				t.Errorf("got %q, which holds the token", err)
			}
		})
	}
}

func TestTakeSaysWhyTranscriptRefused(t *testing.T) {
	t.Parallel()
	// As Transcript's docs/openapi.json gives a refusal.
	const refusal = `{"jsonapi": {"version": "1.1"}, "errors": [{"status": "422", "detail": "This value should not be blank.", "source": {"pointer": "/tracks/0/key"}}]}`
	address := serving(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/vnd.api+json")
		w.WriteHeader(http.StatusUnprocessableEntity)
		_, _ = w.Write([]byte(refusal))
	})

	err := transcriberAt(t, address, answersWithin).Take(t.Context(), recording(meeting.NoLanguage, failed(7)))

	if err == nil || !strings.Contains(err.Error(), "422") || !strings.Contains(err.Error(), "/tracks/0/key") {
		t.Errorf("got %v, want the status and what Transcript said", err)
	}
}

func TestTakeDoesNotFollowARedirectWithTheToken(t *testing.T) {
	t.Parallel()
	followed := make(chan struct{}, 1)
	elsewhere := serving(t, func(w http.ResponseWriter, _ *http.Request) {
		followed <- struct{}{}
		w.WriteHeader(http.StatusAccepted)
	})
	address := serving(t, http.RedirectHandler(elsewhere, http.StatusTemporaryRedirect).ServeHTTP)

	err := transcriberAt(t, address, answersWithin).Take(t.Context(), recording(meeting.NoLanguage, failed(7)))

	if !errors.Is(err, meeting.ErrRecordingRefused) || len(followed) != 0 {
		t.Errorf("got %v and %d requests elsewhere, want a refusal and none", err, len(followed))
	}
}

func TestTakeGivesUpOnATranscriptThatIsNotThere(t *testing.T) {
	t.Parallel()

	t.Run("silent", func(t *testing.T) {
		t.Parallel()
		released := make(chan struct{})
		address := serving(t, func(_ http.ResponseWriter, r *http.Request) {
			select {
			case <-r.Context().Done():
			case <-released:
			}
		})
		t.Cleanup(func() { close(released) })

		err := transcriberAt(t, address, silentWithin).Take(t.Context(), recording(meeting.NoLanguage, failed(7)))

		if !errors.Is(err, meeting.ErrTranscriberUnavailable) {
			t.Errorf("got %v, want meeting.ErrTranscriberUnavailable", err)
		}
	})
	t.Run("down", func(t *testing.T) {
		t.Parallel()
		server := httptest.NewServer(http.NotFoundHandler())
		server.Close()

		err := transcriberAt(t, server.URL, answersWithin).Take(t.Context(), recording(meeting.NoLanguage, failed(7)))

		if !errors.Is(err, meeting.ErrTranscriberUnavailable) {
			t.Errorf("got %v, want meeting.ErrTranscriberUnavailable", err)
		}
	})
}

func assertSameJSON(t *testing.T, got, want string) {
	t.Helper()

	var gotValue, wantValue any
	if err := json.Unmarshal([]byte(want), &wantValue); err != nil {
		t.Fatalf("the expected body is not JSON: %v", err)
	}
	if err := json.Unmarshal([]byte(got), &gotValue); err != nil {
		t.Fatalf("got a body that is not JSON: %q", got)
	}
	if !reflect.DeepEqual(gotValue, wantValue) {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}
