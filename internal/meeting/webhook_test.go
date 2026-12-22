package meeting_test

import (
	"errors"
	"log/slog"
	"reflect"
	"testing"
	"time"
	"uuid"

	"github.com/nikitasomik/go-meet-service/internal/meeting"
)

// newTaker takes the webhooks of meetings none of which is recorded.
func newTaker(ender *meeting.Ender) *meeting.WebhookTaker {
	return newTakerKeeping(ender, newTrackKeeperAt(tenOClock, keeping(), &fakeTracks{}, &fakeRecorder{}))
}

func newTakerKeeping(ender *meeting.Ender, tracks *meeting.TrackKeeper) *meeting.WebhookTaker {
	return meeting.NewWebhookTaker(fakeWebhooks{}, ender, tracks, meeting.NewRounds(ender, tracks, slog.New(slog.DiscardHandler)))
}

func roomFinished(room string) []byte {
	return []byte("room_finished " + room)
}

func TestTakeEndsTheMeetingWhoseRoomFinishedWithoutAskingLiveKit(t *testing.T) {
	t.Parallel()
	kept := keptMeeting()
	kept.HasRoom = true
	meetings := keeping(kept)
	// The room is gone already: LiveKit is not asked to close it.
	rooms := &fakeRooms{down: true}

	err := newTaker(newEnder(&fakeAccess{}, meetings, rooms)).Take(t.Context(), fakeSignature, roomFinished(kept.ID.String()))
	if err != nil {
		t.Fatalf("Take: %v", err)
	}

	if got, want := meetings.kept[kept.ID], endedAtHalfPastTen(kept); !reflect.DeepEqual(got, want) {
		t.Errorf("the meeting is kept as %+v, want %+v", got, want)
	}
}

func TestTakeChangesNothing(t *testing.T) {
	t.Parallel()
	open := keptMeeting()
	open.HasRoom = true
	ended := endedAtHalfPastTen(keptMeeting())

	cases := map[string]struct {
		signature string
		body      []byte
		want      error
	}{
		"the same webhook a second time":      {fakeSignature, roomFinished(ended.ID.String()), nil},
		"for a room no meeting has":           {fakeSignature, roomFinished(uuid.NewV7().String()), nil},
		"for a room named as no meeting is":   {fakeSignature, roomFinished("a-room-someone-else-made"), nil},
		"about something else than a room":    {fakeSignature, []byte("participant_joined " + open.ID.String()), nil},
		"that LiveKit's key did not sign":     {"signed by someone else", roomFinished(open.ID.String()), meeting.ErrWebhookNotSigned},
		"that carries no signature whatever":  {"", roomFinished(open.ID.String()), meeting.ErrWebhookNotSigned},
		"unsigned, for a room no meeting has": {"", roomFinished(uuid.NewV7().String()), meeting.ErrWebhookNotSigned},
		"signed, which cannot be read":        {fakeSignature, []byte{}, meeting.ErrWebhookNotRead},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			meetings := keeping(open, ended)
			rooms := &fakeRooms{}
			anHourLater := func() time.Time { return halfPastTen().Add(time.Hour) }

			err := newTaker(newEnderAt(anHourLater, &fakeAccess{}, meetings, rooms)).Take(t.Context(), c.signature, c.body)

			if !errors.Is(err, c.want) {
				t.Errorf("got %v, want %v", err, c.want)
			}
			if !reflect.DeepEqual(meetings.kept, keeping(open, ended).kept) {
				t.Errorf("the meetings are kept as %+v, want them as they were", meetings.kept)
			}
			if len(rooms.closed) != 0 {
				t.Errorf("closed %d rooms, want none", len(rooms.closed))
			}
		})
	}
}

func TestTakeFailsWhenTheMeetingCannotBeLoaded(t *testing.T) {
	t.Parallel()

	err := newTaker(newEnder(&fakeAccess{}, &fakeMeetings{failed: true}, &fakeRooms{})).
		Take(t.Context(), fakeSignature, roomFinished(uuid.NewV7().String()))

	if !errors.Is(err, errStorageFailed) {
		t.Errorf("got %v, want the storage's failure", err)
	}
}

func TestTakeKeepsAPublishedAudioTrackOfARecordedMeetingOnlyAsWaiting(t *testing.T) {
	t.Parallel()
	recorded, notRecorded := recordedMeeting(), keptMeeting()

	cases := map[string]struct {
		body []byte
		want []meeting.RecordedTrack
	}{
		"of a recorded meeting": {
			audioPublished(recorded.ID),
			[]meeting.RecordedTrack{{ID: "TR_AMk7Qz", MeetingID: recorded.ID, UserID: 7, Status: meeting.TrackWaiting}},
		},
		"of a meeting not recorded": {audioPublished(notRecorded.ID), nil},
		"in a room no meeting has":  {audioPublished(uuid.NewV7()), nil},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			meetings, tracks := keeping(recorded, notRecorded), &fakeTracks{}
			keeper := newTrackKeeperAt(tenOClock, meetings, tracks, &fakeRecorder{})

			err := newTakerKeeping(newEnder(&fakeAccess{}, meetings, &fakeRooms{}), keeper).Take(t.Context(), fakeSignature, c.body)
			if err != nil {
				t.Fatalf("Take: %v", err)
			}

			if got := tracks.all(); !reflect.DeepEqual(got, c.want) {
				t.Errorf("kept %+v, want %+v", got, c.want)
			}
		})
	}
}

func TestTakeFailsWhenAPublishedTrackCannotBeKeptSoThatLiveKitSendsItAgain(t *testing.T) {
	t.Parallel()
	recorded := recordedMeeting()

	for name, c := range map[string]struct {
		meetings *fakeMeetings
		tracks   *fakeTracks
	}{
		"its meeting cannot be loaded": {&fakeMeetings{failed: true}, &fakeTracks{}},
		"the track cannot be stored":   {keeping(recorded), &fakeTracks{failed: true}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			keeper := newTrackKeeperAt(tenOClock, c.meetings, c.tracks, &fakeRecorder{})

			err := newTakerKeeping(newEnder(&fakeAccess{}, c.meetings, &fakeRooms{}), keeper).
				Take(t.Context(), fakeSignature, audioPublished(recorded.ID))

			if !errors.Is(err, errStorageFailed) {
				t.Errorf("got %v, want the storage's failure", err)
			}
		})
	}
}
