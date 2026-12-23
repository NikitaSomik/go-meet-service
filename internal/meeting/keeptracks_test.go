package meeting_test

import (
	"errors"
	"log/slog"
	"reflect"
	"slices"
	"testing"
	"time"
	"uuid"

	"github.com/nikitasomik/go-meet-service/internal/meeting"
)

func newTrackKeeperAt(now func() time.Time, meetings meeting.Meetings, tracks meeting.RecordedTracks, recorder meeting.RoomRecorder) *meeting.TrackKeeper {
	return meeting.NewTrackKeeper(meetings, tracks, recorder, now, slog.New(slog.DiscardHandler))
}

func recordedMeeting() meeting.Meeting {
	recorded := keptMeeting()
	recorded.HasRoom = true
	recorded.Recording = meeting.RecordingChoice{Recorded: true, Language: meeting.LanguageGerman}
	return recorded
}

func trackOf(meetingID uuid.UUID, id meeting.TrackID, status meeting.TrackStatus) meeting.RecordedTrack {
	return meeting.RecordedTrack{ID: id, MeetingID: meetingID, UserID: 7, Status: status}
}

func file() meeting.RecordedFile {
	return meeting.RecordedFile{Key: "recordings/meeting/TR_AMk7Qz.ogg", BeganAt: tenOClock().Add(3*time.Minute + 120*time.Millisecond)}
}

func TestKeepPublishedTellsOnlyOfATrackThatIsToBeRecorded(t *testing.T) {
	t.Parallel()
	recorded, notRecorded := recordedMeeting(), keptMeeting()

	for name, c := range map[string]struct {
		meetingID uuid.UUID
		want      bool
	}{
		"in a recorded meeting":     {recorded.ID, true},
		"in a meeting not recorded": {notRecorded.ID, false},
		"in a room no meeting has":  {uuid.NewV7(), false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			keeper := newTrackKeeperAt(tenOClock, keeping(recorded, notRecorded), &fakeTracks{}, &fakeRecorder{})

			got, err := keeper.KeepPublished(t.Context(), meeting.AudioTrackPublished{MeetingID: c.meetingID, TrackID: "TR_AMk7Qz", UserID: 7})

			if err != nil || got != c.want {
				t.Errorf("got %t, %v, want %t", got, err, c.want)
			}
		})
	}
}

func TestATrackPublishedAgainStaysAsItIs(t *testing.T) {
	t.Parallel()
	recorded := recordedMeeting()
	finished := trackOf(recorded.ID, "TR_AMk7Qz", meeting.TrackFinished)
	finished.File = file()
	tracks := &fakeTracks{kept: []meeting.RecordedTrack{finished}}
	keeper := newTrackKeeperAt(tenOClock, keeping(recorded), tracks, &fakeRecorder{})

	if _, err := keeper.KeepPublished(t.Context(), meeting.AudioTrackPublished{MeetingID: recorded.ID, TrackID: "TR_AMk7Qz", UserID: 7}); err != nil {
		t.Fatalf("KeepPublished: %v", err)
	}

	if got := tracks.all(); !reflect.DeepEqual(got, []meeting.RecordedTrack{finished}) {
		t.Errorf("kept %+v, want the one track as it was", got)
	}
}

func TestFollowUnsettledTakesEachTrackWhereLiveKitSaysItIs(t *testing.T) {
	t.Parallel()

	const id = meeting.TrackID("TR_AMk7Qz")
	now := tenOClock().Add(time.Hour)
	running := meeting.RoomRecording{TrackID: id, Status: meeting.RoomRecordingRunning}
	finished := meeting.RoomRecording{TrackID: id, Status: meeting.RoomRecordingFinished, File: file()}
	failed := meeting.RoomRecording{TrackID: id, Status: meeting.RoomRecordingFailed, Failure: "upload failed"}
	ofAnother := meeting.RoomRecording{TrackID: "TR_AMother", Status: meeting.RoomRecordingFinished, File: file()}
	stillOpen := time.Time{}

	cases := map[string]struct {
		status    meeting.TrackStatus
		endedAt   time.Time
		listed    []meeting.RoomRecording
		want      meeting.TrackStatus
		wantFile  meeting.RecordedFile
		wantAsked bool
	}{
		"waiting, not recorded yet": {
			status: meeting.TrackWaiting, endedAt: stillOpen, want: meeting.TrackRecording, wantAsked: true,
		},
		"waiting, while another track of the room is recorded": {
			status: meeting.TrackWaiting, endedAt: stillOpen, listed: []meeting.RoomRecording{ofAnother}, want: meeting.TrackRecording, wantAsked: true,
		},
		"waiting, recorded since a request that was not answered": {
			status: meeting.TrackWaiting, endedAt: stillOpen, listed: []meeting.RoomRecording{running}, want: meeting.TrackRecording,
		},
		"waiting, its meeting over, recorded to its end since a request that was not answered": {
			status: meeting.TrackWaiting, endedAt: now.Add(-time.Second), listed: []meeting.RoomRecording{finished}, want: meeting.TrackFinished, wantFile: file(),
		},
		"waiting, after a start that failed": {
			status: meeting.TrackWaiting, endedAt: stillOpen, listed: []meeting.RoomRecording{failed}, want: meeting.TrackRecording, wantAsked: true,
		},
		"waiting, its meeting over, after a start that failed": {
			status: meeting.TrackWaiting, endedAt: now.Add(-time.Second), listed: []meeting.RoomRecording{failed}, want: meeting.TrackFailed,
		},
		"waiting, its meeting over, never recorded": {
			status: meeting.TrackWaiting, endedAt: now.Add(-time.Second), listed: []meeting.RoomRecording{ofAnother}, want: meeting.TrackFailed,
		},
		"recording, still running": {
			status: meeting.TrackRecording, endedAt: stillOpen, listed: []meeting.RoomRecording{running}, want: meeting.TrackRecording,
		},
		"recording, still running a second short of ten minutes after its meeting": {
			status: meeting.TrackRecording, endedAt: now.Add(-10*time.Minute + time.Second), listed: []meeting.RoomRecording{running}, want: meeting.TrackRecording,
		},
		"recording, still running ten minutes after its meeting": {
			status: meeting.TrackRecording, endedAt: now.Add(-10 * time.Minute), listed: []meeting.RoomRecording{running}, want: meeting.TrackFailed,
		},
		"recording, finished with a file": {
			status: meeting.TrackRecording, endedAt: stillOpen, listed: []meeting.RoomRecording{ofAnother, finished}, want: meeting.TrackFinished, wantFile: file(),
		},
		"recording, finished with a file, asked long after its meeting": {
			status: meeting.TrackRecording, endedAt: now.Add(-20 * time.Minute), listed: []meeting.RoomRecording{finished}, want: meeting.TrackFinished, wantFile: file(),
		},
		"recording, failed": {
			status: meeting.TrackRecording, endedAt: stillOpen, listed: []meeting.RoomRecording{failed}, want: meeting.TrackFailed,
		},
		"recording, unknown to LiveKit": {
			status: meeting.TrackRecording, endedAt: stillOpen, listed: []meeting.RoomRecording{ofAnother}, want: meeting.TrackFailed,
		},
		"recording, listed twice, once with a file": {
			status: meeting.TrackRecording, endedAt: stillOpen, listed: []meeting.RoomRecording{failed, running, finished}, want: meeting.TrackFinished, wantFile: file(),
		},
		"recording, listed twice, one still running": {
			status: meeting.TrackRecording, endedAt: stillOpen, listed: []meeting.RoomRecording{failed, running}, want: meeting.TrackRecording,
		},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			recorded := recordedMeeting()
			track := trackOf(recorded.ID, id, c.status)
			tracks := &fakeTracks{kept: []meeting.RecordedTrack{track}, endedAt: map[uuid.UUID]time.Time{recorded.ID: c.endedAt}}
			recorder := &fakeRecorder{listed: map[uuid.UUID][]meeting.RoomRecording{recorded.ID: c.listed}}

			err := newTrackKeeperAt(func() time.Time { return now }, keeping(recorded), tracks, recorder).FollowUnsettled(t.Context())
			if err != nil {
				t.Fatalf("FollowUnsettled: %v", err)
			}

			want := track
			want.Status, want.File = c.want, c.wantFile
			if got := tracks.all(); !reflect.DeepEqual(got, []meeting.RecordedTrack{want}) {
				t.Errorf("the track is kept as %+v, want %+v", got, want)
			}
			if asked := len(recorder.tracksAskedFor()) > 0; asked != c.wantAsked {
				t.Errorf("LiveKit was asked to record it: %t, want %t", asked, c.wantAsked)
			}
		})
	}
}

func TestFollowUnsettledLeavesATrackAsItIsWhileLiveKitDoesNotAnswer(t *testing.T) {
	t.Parallel()
	open, over := recordedMeeting(), recordedMeeting()
	before := []meeting.RecordedTrack{
		trackOf(open.ID, "TR_AMwaiting", meeting.TrackWaiting),
		trackOf(over.ID, "TR_AMlate", meeting.TrackWaiting),
		trackOf(over.ID, "TR_AMrunning", meeting.TrackRecording),
	}
	tracks := &fakeTracks{kept: slices.Clone(before), endedAt: map[uuid.UUID]time.Time{over.ID: tenOClock().Add(-time.Hour)}}
	recorder := &fakeRecorder{down: true}
	keeper := newTrackKeeperAt(tenOClock, keeping(open, over), tracks, recorder)

	if err := keeper.FollowUnsettled(t.Context()); err != nil {
		t.Fatalf("FollowUnsettled: %v", err)
	}

	if got := tracks.all(); !reflect.DeepEqual(got, before) {
		t.Errorf("kept %+v, want them as they were", got)
	}
	if asked := recorder.tracksAskedFor(); len(asked) != 0 {
		t.Errorf("LiveKit was asked to record %v without knowing what it records already", asked)
	}
}

func TestFollowUnsettledTriesAgainARefusedTrackAndRecordsTheOthers(t *testing.T) {
	t.Parallel()
	recorded := recordedMeeting()
	tracks := &fakeTracks{kept: []meeting.RecordedTrack{
		trackOf(recorded.ID, "TR_AMrefused", meeting.TrackWaiting),
		trackOf(recorded.ID, "TR_AMtaken", meeting.TrackWaiting),
	}}
	recorder := &fakeRecorder{refuses: []meeting.TrackID{"TR_AMrefused"}}
	now := &clock{now: tenOClock()}
	keeper := newTrackKeeperAt(now.Now, keeping(recorded), tracks, recorder)

	if err := keeper.FollowUnsettled(t.Context()); err != nil {
		t.Fatalf("FollowUnsettled: %v", err)
	}

	if got := tracks.all(); got[0].Status != meeting.TrackWaiting || got[1].Status != meeting.TrackRecording {
		t.Fatalf("kept %+v, want the refused one waiting and the other recording", got)
	}

	recorder.refuses = nil
	now.Set(tenOClock().Add(10 * time.Second))
	if err := keeper.FollowUnsettled(t.Context()); err != nil {
		t.Fatalf("FollowUnsettled again: %v", err)
	}

	if got := tracks.all(); got[0].Status != meeting.TrackRecording {
		t.Errorf("kept %+v, want the refused one recording once LiveKit takes it", got)
	}
	want := []meeting.TrackID{"TR_AMrefused", "TR_AMrefused", "TR_AMtaken"}
	if asked := recorder.tracksAskedFor(); !slices.Equal(asked, want) {
		t.Errorf("LiveKit was asked to record %v, want %v", asked, want)
	}
}

func TestFollowUnsettledAsksForNoSecondRecordingAfterAnAnswerThatDidNotCome(t *testing.T) {
	t.Parallel()
	recorded := recordedMeeting()
	tracks := &fakeTracks{kept: []meeting.RecordedTrack{trackOf(recorded.ID, "TR_AMk7Qz", meeting.TrackWaiting)}}
	recorder := &fakeRecorder{startsLate: []meeting.TrackID{"TR_AMk7Qz"}}
	now := &clock{now: tenOClock()}
	keeper := newTrackKeeperAt(now.Now, keeping(recorded), tracks, recorder)
	follow := func() {
		if err := keeper.FollowUnsettled(t.Context()); err != nil {
			t.Fatalf("FollowUnsettled: %v", err)
		}
	}

	follow()
	// Another track woke the next round at once, before LiveKit lists what it started.
	follow()
	recorder.listsTheLate()
	now.Set(tenOClock().Add(10 * time.Second))
	follow()

	if got := tracks.all(); got[0].Status != meeting.TrackRecording {
		t.Errorf("kept %+v, want it recording", got)
	}
	if asked := recorder.tracksAskedFor(); len(asked) != 1 {
		t.Errorf("LiveKit was asked to record %v, want the track once", asked)
	}
}

func TestFollowUnsettledAsksForNoSecondRecordingByAListOlderThanItsWaitForATurn(t *testing.T) {
	t.Parallel()
	recorded := recordedMeeting()
	tracks := &fakeTracks{kept: []meeting.RecordedTrack{trackOf(recorded.ID, "TR_AMk7Qz", meeting.TrackWaiting)}}
	recorder := &fakeRecorder{startsLate: []meeting.TrackID{"TR_AMk7Qz"}}
	now := &clock{now: tenOClock()}
	keeper := newTrackKeeperAt(now.Now, keeping(recorded), tracks, recorder)
	follow := func() {
		if err := keeper.FollowUnsettled(t.Context()); err != nil {
			t.Fatalf("FollowUnsettled: %v", err)
		}
	}

	follow()
	now.Set(tenOClock().Add(time.Second))
	// The list is a second younger than the start; the track's turn comes at five.
	recorder.afterListing = func() { now.Set(tenOClock().Add(5 * time.Second)) }
	follow()

	if asked := recorder.tracksAskedFor(); len(asked) != 1 {
		t.Errorf("LiveKit was asked to record %v, want the track once", asked)
	}
}

func TestFollowUnsettledLearnsAgainWhatCouldNotBeStored(t *testing.T) {
	t.Parallel()
	recorded := recordedMeeting()
	tracks := &fakeTracks{kept: []meeting.RecordedTrack{trackOf(recorded.ID, "TR_AMk7Qz", meeting.TrackWaiting)}, keepsNothing: true}
	recorder := &fakeRecorder{}
	keeper := newTrackKeeperAt(tenOClock, keeping(recorded), tracks, recorder)

	for _, keepsNothing := range []bool{true, false} {
		tracks.keepsNothing = keepsNothing
		if err := keeper.FollowUnsettled(t.Context()); err != nil {
			t.Fatalf("FollowUnsettled: %v", err)
		}
	}

	if got := tracks.all(); got[0].Status != meeting.TrackRecording {
		t.Errorf("kept %+v, want it recording once it can be stored", got)
	}
	if asked := recorder.tracksAskedFor(); len(asked) != 1 {
		t.Errorf("LiveKit was asked to record %v, want the track once", asked)
	}
}

func TestFollowUnsettledFailsWhenTheTracksCannotBeLoaded(t *testing.T) {
	t.Parallel()

	err := newTrackKeeperAt(tenOClock, keeping(), &fakeTracks{failed: true}, &fakeRecorder{}).FollowUnsettled(t.Context())

	if !errors.Is(err, errStorageFailed) {
		t.Errorf("got %v, want the storage's failure", err)
	}
}
