package livekit_test

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
	"uuid"

	lkproto "github.com/livekit/protocol/livekit"
	"google.golang.org/protobuf/proto"

	"github.com/nikitasomik/go-meet-service/internal/livekit"
	"github.com/nikitasomik/go-meet-service/internal/meeting"
)

// fakeEgress plays the part of LiveKit's API that records, with the messages of LiveKit's
// SDK: it takes every track and lists what the test says it records, onePerPage when told.
type fakeEgress struct {
	server *httptest.Server

	mu       sync.Mutex
	started  []*lkproto.TrackEgressRequest
	listings []*lkproto.ListEgressRequest
	bearers  []string
	known    []*lkproto.EgressInfo
	// onePerPage makes it list one egress in an answer, with a token for the next.
	onePerPage bool
}

func newFakeEgress(t *testing.T, known ...*lkproto.EgressInfo) *fakeEgress {
	t.Helper()

	fake := &fakeEgress{known: known}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /twirp/livekit.Egress/StartTrackEgress", func(w http.ResponseWriter, r *http.Request) {
		asked := &lkproto.TrackEgressRequest{}
		fake.took(w, r, asked, func() proto.Message {
			fake.started = append(fake.started, asked)
			return &lkproto.EgressInfo{EgressId: "EG_h2Vb8", RoomName: asked.GetRoomName(), Status: lkproto.EgressStatus_EGRESS_STARTING}
		})
	})
	mux.HandleFunc("POST /twirp/livekit.Egress/ListEgress", func(w http.ResponseWriter, r *http.Request) {
		asked := &lkproto.ListEgressRequest{}
		fake.took(w, r, asked, func() proto.Message {
			fake.listings = append(fake.listings, asked)
			if !fake.onePerPage {
				return &lkproto.ListEgressResponse{Items: fake.known}
			}
			page := len(fake.listings) - 1
			answer := &lkproto.ListEgressResponse{Items: fake.known[page : page+1]}
			if page+1 < len(fake.known) {
				answer.NextPageToken = &lkproto.TokenPagination{Token: "page-" + strconv.Itoa(page+1)}
			}
			return answer
		})
	})
	fake.server = httptest.NewServer(mux)
	t.Cleanup(fake.server.Close)
	return fake
}

func (f *fakeEgress) took(w http.ResponseWriter, r *http.Request, asked proto.Message, answer func() proto.Message) {
	body, err := io.ReadAll(r.Body)
	if err != nil || proto.Unmarshal(body, asked) != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.bearers = append(f.bearers, strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
	answered, err := proto.Marshal(answer())
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/protobuf")
	_, _ = w.Write(answered)
}

func recorderOf(t *testing.T, server *httptest.Server, answersWithin time.Duration) *livekit.Recorder {
	t.Helper()

	address, err := url.Parse(server.URL)
	if err != nil {
		t.Fatalf("LiveKit's URL: %v", err)
	}
	return livekit.NewRecorder(livekit.Server{URL: address, APIKey: apiKey, APISecret: apiSecret}, answersWithin, answersWithin)
}

func assertAskedToRecord(t *testing.T, bearer string) {
	t.Helper()

	claims := claimsOfMeetsToken(t, bearer)
	if claims["iss"] != apiKey || !reflect.DeepEqual(claims["video"], map[string]any{"roomRecord": true}) {
		t.Errorf("LiveKit was asked with the claims %v, want Meet's key and the one grant to record", claims)
	}
}

func TestRecordAsksForAFileOfTheOneTrackAndNamesNoStorageAndNoKey(t *testing.T) {
	t.Parallel()
	fake := newFakeEgress(t)
	meetingID := uuid.NewV7()

	err := recorderOf(t, fake.server, answersWithin).Record(t.Context(), meeting.RecordedTrack{ID: "TR_AMk7Qz", MeetingID: meetingID, UserID: 7})
	if err != nil {
		t.Fatalf("Record: %v", err)
	}

	if len(fake.started) != 1 {
		t.Fatalf("LiveKit was asked for %d egresses, want 1", len(fake.started))
	}
	want := &lkproto.TrackEgressRequest{
		RoomName: meetingID.String(),
		TrackId:  "TR_AMk7Qz",
		Output: &lkproto.TrackEgressRequest_File{File: &lkproto.DirectFileOutput{
			Filepath: "recordings/" + meetingID.String() + "/TR_AMk7Qz", DisableManifest: true,
		}},
	}
	if !proto.Equal(fake.started[0], want) {
		t.Errorf("LiveKit was asked for %v, want %v", fake.started[0], want)
	}
	assertAskedToRecord(t, fake.bearers[0])
}

func TestRecordingsOfTellsWhereEachEgressOfTheRoomIs(t *testing.T) {
	t.Parallel()
	beganAt := time.Date(2126, time.November, 14, 10, 3, 0, 120456789, time.UTC)
	file := &lkproto.FileInfo{Filename: "recordings/meeting/TR_AMk7Qz.ogg", StartedAt: beganAt.UnixNano(), Size: 48213}
	finished := meeting.RoomRecording{
		TrackID: "TR_AMk7Qz", Status: meeting.RoomRecordingFinished,
		File: meeting.RecordedFile{Key: "recordings/meeting/TR_AMk7Qz.ogg", BeganAt: beganAt},
	}
	running := meeting.RoomRecording{TrackID: "TR_AMk7Qz", Status: meeting.RoomRecordingRunning}

	cases := map[string]struct {
		status lkproto.EgressStatus
		files  []*lkproto.FileInfo
		says   string
		want   meeting.RoomRecording
	}{
		"starting":                     {status: lkproto.EgressStatus_EGRESS_STARTING, want: running},
		"active":                       {status: lkproto.EgressStatus_EGRESS_ACTIVE, files: []*lkproto.FileInfo{file}, want: running},
		"ending, its file not yet up":  {status: lkproto.EgressStatus_EGRESS_ENDING, files: []*lkproto.FileInfo{file}, want: running},
		"complete":                     {status: lkproto.EgressStatus_EGRESS_COMPLETE, files: []*lkproto.FileInfo{file}, want: finished},
		"at its limit, with a file":    {status: lkproto.EgressStatus_EGRESS_LIMIT_REACHED, files: []*lkproto.FileInfo{file}, want: finished},
		"at its limit, without a file": {status: lkproto.EgressStatus_EGRESS_LIMIT_REACHED, want: failedBecause("EGRESS_LIMIT_REACHED without a file")},
		"complete, without a file":     {status: lkproto.EgressStatus_EGRESS_COMPLETE, want: failedBecause("EGRESS_COMPLETE without a file")},
		"complete, its file never begun": {
			status: lkproto.EgressStatus_EGRESS_COMPLETE, files: []*lkproto.FileInfo{{Filename: "recordings/meeting/TR_AMk7Qz.ogg"}},
			want: failedBecause("EGRESS_COMPLETE without a file"),
		},
		"failed": {
			status: lkproto.EgressStatus_EGRESS_FAILED, files: []*lkproto.FileInfo{file}, says: "upload failed", want: failedBecause("EGRESS_FAILED: upload failed"),
		},
		"aborted": {
			status: lkproto.EgressStatus_EGRESS_ABORTED, says: "Start signal not received", want: failedBecause("EGRESS_ABORTED: Start signal not received"),
		},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			fake := newFakeEgress(t, &lkproto.EgressInfo{
				EgressId: "EG_h2Vb8", Status: c.status, FileResults: c.files, Error: c.says,
				Request: &lkproto.EgressInfo_Track{Track: &lkproto.TrackEgressRequest{TrackId: "TR_AMk7Qz"}},
			})
			meetingID := uuid.NewV7()

			got, err := recorderOf(t, fake.server, answersWithin).RecordingsOf(t.Context(), meetingID)
			if err != nil {
				t.Fatalf("RecordingsOf: %v", err)
			}

			if len(got) != 1 || !got[0].File.BeganAt.Equal(c.want.File.BeganAt) {
				t.Fatalf("got %+v, want %+v", got, c.want)
			}
			got[0].File.BeganAt = c.want.File.BeganAt
			if got[0] != c.want {
				t.Errorf("got %+v, want %+v", got[0], c.want)
			}
			if want := (&lkproto.ListEgressRequest{RoomName: meetingID.String()}); len(fake.listings) != 1 || !proto.Equal(fake.listings[0], want) {
				t.Errorf("LiveKit was asked for %v, want %v once, the ended ones included", fake.listings, want)
			}
			assertAskedToRecord(t, fake.bearers[0])
		})
	}

	t.Run("none", func(t *testing.T) {
		t.Parallel()

		got, err := recorderOf(t, newFakeEgress(t).server, answersWithin).RecordingsOf(t.Context(), uuid.NewV7())

		if err != nil || len(got) != 0 {
			t.Errorf("got %+v, %v, want no recording and no error", got, err)
		}
	})
}

func TestRecordingsOfReadsEveryPageOfTheList(t *testing.T) {
	t.Parallel()
	var known []*lkproto.EgressInfo
	for _, track := range []string{"TR_AMfirst", "TR_AMsecond", "TR_AMthird"} {
		known = append(known, &lkproto.EgressInfo{
			Status: lkproto.EgressStatus_EGRESS_ACTIVE, Request: &lkproto.EgressInfo_Track{Track: &lkproto.TrackEgressRequest{TrackId: track}},
		})
	}
	fake := newFakeEgress(t, known...)
	fake.onePerPage = true

	got, err := recorderOf(t, fake.server, answersWithin).RecordingsOf(t.Context(), uuid.NewV7())
	if err != nil {
		t.Fatalf("RecordingsOf: %v", err)
	}

	if len(got) != 3 || got[0].TrackID != "TR_AMfirst" || got[2].TrackID != "TR_AMthird" {
		t.Errorf("got %+v, want the three of the three pages", got)
	}
	if token := fake.listings[2].GetPageToken().GetToken(); token != "page-2" {
		t.Errorf("the third page was asked for with the token %q, want the one of the second answer", token)
	}
}

func failedBecause(failure string) meeting.RoomRecording {
	return meeting.RoomRecording{TrackID: "TR_AMk7Qz", Status: meeting.RoomRecordingFailed, Failure: failure}
}

func TestTheRecorderSaysSoWhenLiveKitRefusesOrDoesNotAnswer(t *testing.T) {
	t.Parallel()

	failures := map[string]struct {
		handler       http.HandlerFunc
		answersWithin time.Duration
	}{
		"has no Egress": {func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"code":"internal","msg":"egress not connected (redis required)"}`))
		}, answersWithin},
		"refuses Meet's key": {func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusUnauthorized) }, answersWithin},
		"is silent past the timeout": {func(_ http.ResponseWriter, r *http.Request) {
			// The server notices that the client has gone only once the body is read.
			_, _ = io.Copy(io.Discard, r.Body)
			<-r.Context().Done()
		}, 50 * time.Millisecond},
	}
	for name, c := range failures {
		t.Run("LiveKit "+name, func(t *testing.T) {
			t.Parallel()
			server := httptest.NewServer(c.handler)
			t.Cleanup(server.Close)
			recorder := recorderOf(t, server, c.answersWithin)

			if err := recorder.Record(t.Context(), meeting.RecordedTrack{ID: "TR_AMk7Qz", MeetingID: uuid.NewV7()}); !errors.Is(err, meeting.ErrTrackNotRecorded) {
				t.Errorf("Record: got %v, want meeting.ErrTrackNotRecorded", err)
			}
			if _, err := recorder.RecordingsOf(t.Context(), uuid.NewV7()); !errors.Is(err, meeting.ErrRecordingsNotListed) {
				t.Errorf("RecordingsOf: got %v, want meeting.ErrRecordingsNotListed", err)
			}
		})
	}
}
