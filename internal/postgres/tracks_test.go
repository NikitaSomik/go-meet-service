package postgres_test

import (
	"errors"
	"reflect"
	"testing"
	"time"
	"uuid"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/nikitasomik/go-meet-service/internal/meeting"
	"github.com/nikitasomik/go-meet-service/internal/postgres"
	"github.com/nikitasomik/go-meet-service/internal/postgrestest"
)

func recordedMeetingIn(t *testing.T, db *pgxpool.Pool) meeting.Meeting {
	t.Helper()

	recorded := openMeeting(nil)
	recorded.Recording = meeting.RecordingChoice{Recorded: true, Language: meeting.NoLanguage}
	if err := postgres.NewMeetings(db, holdsWaitAtMost).Add(t.Context(), recorded); err != nil {
		t.Fatalf("Add: %v", err)
	}
	return recorded
}

func waitingTrack(meetingID uuid.UUID, id meeting.TrackID) meeting.RecordedTrack {
	return meeting.RecordedTrack{ID: id, MeetingID: meetingID, UserID: 7, Status: meeting.TrackWaiting}
}

func unsettledIn(t *testing.T, tracks *postgres.RecordedTracks) []meeting.UnsettledTrack {
	t.Helper()

	unsettled, err := tracks.Unsettled(t.Context())
	if err != nil {
		t.Fatalf("Unsettled: %v", err)
	}
	return unsettled
}

func TestUnsettledGivesTheTracksWaitingAndRecordingWithTheEndOfTheirMeeting(t *testing.T) {
	t.Parallel()
	db := postgrestest.EmptyTables(t, migratedDatabase(t))
	tracks := postgres.NewRecordedTracks(db)
	open, over := recordedMeetingIn(t, db), recordedMeetingIn(t, db)
	endedAt := over.CreatedAt.Add(40 * time.Minute)
	if _, err := postgres.NewMeetings(db, holdsWaitAtMost).HoldToEnd(t.Context(), over.ID, endsAt(endedAt)); err != nil {
		t.Fatalf("HoldToEnd: %v", err)
	}
	waiting, recording := waitingTrack(open.ID, "TR_AMwaiting"), waitingTrack(over.ID, "TR_AMrecording")
	finished, failed := waitingTrack(open.ID, "TR_AMfinished"), waitingTrack(open.ID, "TR_AMfailed")
	for _, track := range []meeting.RecordedTrack{waiting, recording, finished, failed} {
		if err := tracks.AddOnce(t.Context(), track); err != nil {
			t.Fatalf("AddOnce: %v", err)
		}
	}
	recording.Status, failed.Status = meeting.TrackRecording, meeting.TrackFailed
	finished.Status = meeting.TrackFinished
	finished.File = meeting.RecordedFile{Key: "recordings/meeting/TR_AMfinished.ogg", BeganAt: open.CreatedAt}
	for _, track := range []meeting.RecordedTrack{recording, finished, failed} {
		if err := tracks.Keep(t.Context(), track); err != nil {
			t.Fatalf("Keep: %v", err)
		}
	}

	got := unsettledIn(t, tracks)

	if len(got) != 2 {
		t.Fatalf("got %+v, want the waiting and the recording one", got)
	}
	if want := (meeting.UnsettledTrack{RecordedTrack: waiting}); !reflect.DeepEqual(got[0], want) {
		t.Errorf("got %+v, want %+v", got[0], want)
	}
	if !got[1].MeetingEndedAt.Equal(endedAt) || !reflect.DeepEqual(got[1].RecordedTrack, recording) {
		t.Errorf("got %+v, want %+v of a meeting ended at %s", got[1], recording, endedAt)
	}
}

func TestATrackAddedAgainStaysAsItIs(t *testing.T) {
	t.Parallel()
	db := postgrestest.EmptyTables(t, migratedDatabase(t))
	tracks := postgres.NewRecordedTracks(db)
	track := waitingTrack(recordedMeetingIn(t, db).ID, "TR_AMk7Qz")
	recording := track
	recording.Status = meeting.TrackRecording
	if err := tracks.AddOnce(t.Context(), track); err != nil {
		t.Fatalf("AddOnce: %v", err)
	}
	if err := tracks.Keep(t.Context(), recording); err != nil {
		t.Fatalf("Keep: %v", err)
	}

	if err := tracks.AddOnce(t.Context(), track); err != nil {
		t.Fatalf("AddOnce again: %v", err)
	}

	if got := unsettledIn(t, tracks); len(got) != 1 || !reflect.DeepEqual(got[0].RecordedTrack, recording) {
		t.Errorf("got %+v, want the one track, recording", got)
	}
}

func TestAFinishedTrackIsKeptWithItsFileAndWhenItBegan(t *testing.T) {
	t.Parallel()
	db := postgrestest.EmptyTables(t, migratedDatabase(t))
	tracks := postgres.NewRecordedTracks(db)
	track := waitingTrack(recordedMeetingIn(t, db).ID, "TR_AMk7Qz")
	if err := tracks.AddOnce(t.Context(), track); err != nil {
		t.Fatalf("AddOnce: %v", err)
	}
	track.Status = meeting.TrackFinished
	track.File = meeting.RecordedFile{
		Key:     "recordings/meeting/TR_AMk7Qz.ogg",
		BeganAt: time.Date(2126, time.November, 14, 10, 3, 0, 120456000, time.UTC),
	}

	if err := tracks.Keep(t.Context(), track); err != nil {
		t.Fatalf("Keep: %v", err)
	}

	var (
		key     string
		beganAt time.Time
	)
	err := db.QueryRow(t.Context(), `SELECT file_key, file_began_at FROM recorded_tracks WHERE id = 'TR_AMk7Qz'`).Scan(&key, &beganAt)
	if err != nil {
		t.Fatalf("read the track: %v", err)
	}
	if key != track.File.Key || !beganAt.Equal(track.File.BeganAt) {
		t.Errorf("kept the file %s, begun at %s, want %+v", key, beganAt, track.File)
	}
}

func TestATrackThatIsSettledStaysSo(t *testing.T) {
	t.Parallel()
	db := postgrestest.EmptyTables(t, migratedDatabase(t))
	tracks := postgres.NewRecordedTracks(db)
	track := waitingTrack(recordedMeetingIn(t, db).ID, "TR_AMk7Qz")
	if err := tracks.AddOnce(t.Context(), track); err != nil {
		t.Fatalf("AddOnce: %v", err)
	}
	for _, status := range []meeting.TrackStatus{meeting.TrackFailed, meeting.TrackRecording} {
		track.Status = status
		if err := tracks.Keep(t.Context(), track); err != nil {
			t.Fatalf("Keep: %v", err)
		}
	}

	if got := unsettledIn(t, tracks); len(got) != 0 {
		t.Errorf("got %+v, want none: the track had failed", got)
	}
}

func TestTheTableRefusesATrackThatCannotBe(t *testing.T) {
	t.Parallel()
	db := postgrestest.EmptyTables(t, migratedDatabase(t))
	tracks := postgres.NewRecordedTracks(db)
	of := recordedMeetingIn(t, db)

	cases := map[string]struct {
		change     func(*meeting.RecordedTrack)
		constraint string
	}{
		"a status that is not one": {
			func(r *meeting.RecordedTrack) { r.Status = "paused" }, "recorded_tracks_status_is_known",
		},
		"finished without a file": {
			func(r *meeting.RecordedTrack) { r.Status = meeting.TrackFinished }, "recorded_tracks_file_is_of_a_finished_track",
		},
		"failed with a file": {
			func(r *meeting.RecordedTrack) {
				r.Status, r.File = meeting.TrackFailed, meeting.RecordedFile{Key: "a.ogg", BeganAt: of.CreatedAt}
			}, "recorded_tracks_file_is_of_a_finished_track",
		},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			track := waitingTrack(of.ID, meeting.TrackID("TR_"+uuid.NewV7().String()))
			if err := tracks.AddOnce(t.Context(), track); err != nil {
				t.Fatalf("AddOnce: %v", err)
			}
			c.change(&track)

			err := tracks.Keep(t.Context(), track)

			var refused *pgconn.PgError
			if !errors.As(err, &refused) || refused.ConstraintName != c.constraint {
				t.Errorf("got %v, want the constraint %s to refuse it", err, c.constraint)
			}
		})
	}

	t.Run("of a meeting that does not exist", func(t *testing.T) {
		t.Parallel()

		shared := postgres.NewRecordedTracks(migratedDatabase(t))

		err := shared.AddOnce(t.Context(), waitingTrack(uuid.NewV7(), "TR_AMk7Qz"))

		var refused *pgconn.PgError
		if !errors.As(err, &refused) || refused.ConstraintName != "recorded_tracks_meeting_id_fkey" {
			t.Errorf("got %v, want the foreign key to refuse it", err)
		}
	})
}
