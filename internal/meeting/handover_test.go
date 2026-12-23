package meeting_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
	"uuid"

	"github.com/nikitasomik/go-meet-service/internal/meeting"
)

// recordingOf is the recording of an ended meeting with one finished track.
func recordingOf(meetingID uuid.UUID) meeting.Recording {
	finished := trackOf(meetingID, "TR_AMk7Qz", meeting.TrackFinished)
	finished.File = file()
	return meeting.Recording{MeetingID: meetingID, WorkspaceID: uuid.NewV7(), Language: meeting.LanguageGerman, Tracks: []meeting.RecordedTrack{finished}}
}

func newHandOver(recordings meeting.Recordings, transcriber meeting.Transcriber) *meeting.HandOver {
	return meeting.NewHandOver(recordings, transcriber, halfPastTen, slog.New(slog.DiscardHandler))
}

func handOverThoseReady(t *testing.T, handOver *meeting.HandOver) {
	t.Helper()

	if err := handOver.HandOverThoseReady(t.Context()); err != nil {
		t.Fatalf("HandOverThoseReady: %v", err)
	}
}

func TestARecordingTellsItsFinishedTracksFromTheUsersItLost(t *testing.T) {
	t.Parallel()
	meetingID := uuid.NewV7()
	track := func(id meeting.TrackID, userID meeting.UserID, status meeting.TrackStatus) meeting.RecordedTrack {
		return meeting.RecordedTrack{ID: id, MeetingID: meetingID, UserID: userID, Status: status}
	}
	first, second := track("TR_AM1", 7, meeting.TrackFinished), track("TR_AM2", 8, meeting.TrackFinished)
	recording := meeting.Recording{MeetingID: meetingID, Tracks: []meeting.RecordedTrack{
		first, track("TR_AM3", 9, meeting.TrackFailed), second, track("TR_AM4", 9, meeting.TrackFailed), track("TR_AM5", 7, meeting.TrackFailed),
	}}

	if got := recording.FinishedTracks(); !reflect.DeepEqual(got, []meeting.RecordedTrack{first, second}) {
		t.Errorf("got the finished tracks %+v, want the two with a file", got)
	}
	if got, want := recording.LostUserIDs(), []meeting.UserID{9, 7}; !slices.Equal(got, want) {
		t.Errorf("got the lost users %v, want %v, each once", got, want)
	}
}

func TestEachReadyRecordingIsHandedOverAndKeptAsSuchOnce(t *testing.T) {
	t.Parallel()
	first, second := recordingOf(uuid.NewV7()), recordingOf(uuid.NewV7())
	recordings, transcriber := &fakeRecordings{ready: []meeting.Recording{first, second}}, &fakeTranscriber{}
	handOver := newHandOver(recordings, transcriber)

	handOverThoseReady(t, handOver)
	handOverThoseReady(t, handOver)

	if !reflect.DeepEqual(transcriber.taken, []meeting.Recording{first, second}) {
		t.Errorf("Transcript was given %+v, want each recording once", transcriber.taken)
	}
	want := map[uuid.UUID]time.Time{first.MeetingID: halfPastTen(), second.MeetingID: halfPastTen()}
	if !reflect.DeepEqual(recordings.handedOver, want) {
		t.Errorf("kept as handed over %v, want %v", recordings.handedOver, want)
	}
}

func TestARefusedRecordingKeepsNoOtherBackAndIsTriedAgain(t *testing.T) {
	t.Parallel()
	refused, taken := recordingOf(uuid.NewV7()), recordingOf(uuid.NewV7())
	recordings := &fakeRecordings{ready: []meeting.Recording{refused, taken}}
	transcriber := &fakeTranscriber{refuses: refused.MeetingID}
	handOver := newHandOver(recordings, transcriber)

	handOverThoseReady(t, handOver)

	if _, isKept := recordings.handedOver[refused.MeetingID]; isKept || len(recordings.handedOver) != 1 {
		t.Fatalf("kept as handed over %v, want only the one Transcript took", recordings.handedOver)
	}

	transcriber.refuses = uuid.UUID{}
	handOverThoseReady(t, handOver)

	if len(recordings.handedOver) != 2 {
		t.Errorf("kept as handed over %v, want both once Transcript takes them", recordings.handedOver)
	}
}

func TestWhileTranscriptIsNotThereOneRecordingIsTriedAndAllStayReady(t *testing.T) {
	t.Parallel()
	ready := []meeting.Recording{recordingOf(uuid.NewV7()), recordingOf(uuid.NewV7()), recordingOf(uuid.NewV7())}
	recordings, transcriber := &fakeRecordings{ready: ready}, &fakeTranscriber{down: true}
	handOver := newHandOver(recordings, transcriber)

	handOverThoseReady(t, handOver)

	if transcriber.asked != 1 || len(recordings.handedOver) != 0 {
		t.Errorf("asked Transcript %d times and kept %v as handed over, want one try and none", transcriber.asked, recordings.handedOver)
	}

	transcriber.down = false
	handOverThoseReady(t, handOver)

	if len(transcriber.taken) != 3 || len(recordings.handedOver) != 3 {
		t.Errorf("Transcript was given %+v once it was back, want all three", transcriber.taken)
	}
}

func TestARecordingTranscriptNeverAnswersAboutKeepsNoOtherBackForGood(t *testing.T) {
	t.Parallel()
	first, silent, last := recordingOf(uuid.NewV7()), recordingOf(uuid.NewV7()), recordingOf(uuid.NewV7())
	recordings := &fakeRecordings{ready: []meeting.Recording{first, silent, last}}
	transcriber := &fakeTranscriber{silentOn: silent.MeetingID}
	handOver := newHandOver(recordings, transcriber)

	handOverThoseReady(t, handOver)
	handOverThoseReady(t, handOver)

	want := map[uuid.UUID]time.Time{first.MeetingID: halfPastTen(), last.MeetingID: halfPastTen()}
	if !reflect.DeepEqual(recordings.handedOver, want) {
		t.Errorf("kept as handed over %v, want the two Transcript answers about", recordings.handedOver)
	}
	if transcriber.asked != 4 {
		t.Errorf("asked Transcript %d times, want the silent one tried again after the last", transcriber.asked)
	}
}

func TestAHandOverThatCouldNotBeStoredIsMadeAgain(t *testing.T) {
	t.Parallel()
	recording := recordingOf(uuid.NewV7())
	recordings, transcriber := &fakeRecordings{ready: []meeting.Recording{recording}, keepsNothing: true}, &fakeTranscriber{}
	handOver := newHandOver(recordings, transcriber)

	handOverThoseReady(t, handOver)
	recordings.keepsNothing = false
	handOverThoseReady(t, handOver)

	if len(transcriber.taken) != 2 || len(recordings.handedOver) != 1 {
		t.Errorf("Transcript was given %d recordings and %d kept as handed over, want it given again and kept", len(transcriber.taken), len(recordings.handedOver))
	}
}

func TestHandOverThoseReadyFailsWhenTheRecordingsCannotBeLoaded(t *testing.T) {
	t.Parallel()

	err := newHandOver(&fakeRecordings{failed: true}, &fakeTranscriber{}).HandOverThoseReady(t.Context())

	if !errors.Is(err, errStorageFailed) {
		t.Errorf("got %v, want the storage's failure", err)
	}
}

func TestAHandOverIsLoggedUnlessItFailedOnlyBecauseMeetStops(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct {
		transcriber  fakeTranscriber
		keepsNothing bool
		isStopping   bool
		want         string
	}{
		"Transcript is not there":             {transcriber: fakeTranscriber{down: true}, want: `"level":"WARN"`},
		"Transcript refuses":                  {transcriber: fakeTranscriber{refusesAll: true}, want: `"level":"ERROR"`},
		"Transcript is not there, Meet stops": {transcriber: fakeTranscriber{down: true}, isStopping: true},
		"Transcript takes it, not stored":     {keepsNothing: true, want: "Transcript took a recording, but"},
		"Transcript takes it":                 {want: `"level":"INFO"`},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var logs bytes.Buffer
			recordings := &fakeRecordings{ready: []meeting.Recording{recordingOf(uuid.NewV7())}, keepsNothing: c.keepsNothing}
			ctx, stop := context.WithCancel(t.Context())
			defer stop()
			if c.isStopping {
				stop()
			}

			err := meeting.NewHandOver(recordings, &c.transcriber, halfPastTen, slog.New(slog.NewJSONHandler(&logs, nil))).HandOverThoseReady(ctx)
			if err != nil {
				t.Fatalf("HandOverThoseReady: %v", err)
			}

			if c.want == "" && logs.Len() != 0 {
				t.Errorf("logged %s, want nothing", logs.String())
			}
			if !strings.Contains(logs.String(), c.want) {
				t.Errorf("logged %s, want %s in it", logs.String(), c.want)
			}
		})
	}
}

// runHandOver runs it until two ticks were taken: a tick is taken only once a pass is over,
// so by then the start's pass and the first tick's are done.
func runHandOver(t *testing.T, handOver *meeting.HandOver) {
	t.Helper()

	ctx, stop := context.WithCancel(t.Context())
	ticks, stopped := make(chan time.Time), make(chan struct{})
	go func() {
		defer close(stopped)
		handOver.Run(ctx, ticks)
	}()
	ticks <- tenOClock()
	ticks <- tenOClock()
	stop()
	<-stopped
}

func TestRecordingsAreHandedOverAtTheStart(t *testing.T) {
	t.Parallel()
	recordings, transcriber := &fakeRecordings{ready: []meeting.Recording{recordingOf(uuid.NewV7())}}, &fakeTranscriber{}

	runHandOver(t, newHandOver(recordings, transcriber))

	if len(transcriber.taken) != 1 {
		t.Errorf("Transcript was given %d recordings, want one", len(transcriber.taken))
	}
}

func TestRecordingsNotLoadedAtTheStartAreHandedOverAtATick(t *testing.T) {
	t.Parallel()
	recordings := &fakeRecordings{ready: []meeting.Recording{recordingOf(uuid.NewV7())}, failsOnce: true}
	transcriber := &fakeTranscriber{}

	runHandOver(t, newHandOver(recordings, transcriber))

	if len(transcriber.taken) != 1 {
		t.Errorf("Transcript was given %d recordings, want one", len(transcriber.taken))
	}
}

func TestRecordingStateTellsAPageWhetherToWaitForATranscript(t *testing.T) {
	t.Parallel()
	recorded := meeting.RecordingChoice{Recorded: true}

	for name, c := range map[string]struct {
		of   meeting.Meeting
		want meeting.RecordingState
	}{
		"open, not recorded":                  {meeting.Meeting{Status: meeting.StatusOpen}, meeting.NoRecording},
		"ended, not recorded":                 {meeting.Meeting{Status: meeting.StatusEnded}, meeting.NoRecording},
		"open, no track yet":                  {meeting.Meeting{Status: meeting.StatusOpen, Recording: recorded}, "recording"},
		"open, with a track":                  {meeting.Meeting{Status: meeting.StatusOpen, Recording: recorded, HasTracks: true}, "recording"},
		"ended, with a track not handed over": {meeting.Meeting{Status: meeting.StatusEnded, Recording: recorded, HasTracks: true}, "recording"},
		"ended, with no track":                {meeting.Meeting{Status: meeting.StatusEnded, Recording: recorded}, "empty"},
		"ended, handed over": {
			meeting.Meeting{Status: meeting.StatusEnded, Recording: recorded, HasTracks: true, HandedOverAt: halfPastTen()}, "handed_over",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if got := c.of.RecordingState(); got != c.want {
				t.Errorf("got %q, want %q", got, c.want)
			}
		})
	}
}
