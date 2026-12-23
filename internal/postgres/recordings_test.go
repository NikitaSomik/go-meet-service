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

func endIn(t *testing.T, db *pgxpool.Pool, id uuid.UUID, at time.Time) {
	t.Helper()

	if _, err := postgres.NewMeetings(db, holdsWaitAtMost).HoldToEnd(t.Context(), id, endsAt(at)); err != nil {
		t.Fatalf("HoldToEnd: %v", err)
	}
}

func keepIn(t *testing.T, db *pgxpool.Pool, tracks ...meeting.RecordedTrack) {
	t.Helper()

	kept := postgres.NewRecordedTracks(db)
	for _, track := range tracks {
		if err := kept.AddOnce(t.Context(), waitingTrack(track.MeetingID, track.ID)); err != nil {
			t.Fatalf("AddOnce: %v", err)
		}
		if err := kept.Keep(t.Context(), track); err != nil {
			t.Fatalf("Keep: %v", err)
		}
	}
}

func finishedTrack(meetingID uuid.UUID, id meeting.TrackID, beganAt time.Time) meeting.RecordedTrack {
	finished := waitingTrack(meetingID, id)
	finished.Status = meeting.TrackFinished
	finished.File = meeting.RecordedFile{Key: "recordings/" + string(id) + ".ogg", BeganAt: beganAt}
	return finished
}

func failedTrack(meetingID uuid.UUID, id meeting.TrackID) meeting.RecordedTrack {
	failed := waitingTrack(meetingID, id)
	failed.Status = meeting.TrackFailed
	return failed
}

func readyIn(t *testing.T, recordings *postgres.Recordings) []meeting.Recording {
	t.Helper()

	ready, err := recordings.ReadyToHandOver(t.Context())
	if err != nil {
		t.Fatalf("ReadyToHandOver: %v", err)
	}
	for _, recording := range ready {
		for at := range recording.Tracks {
			if began := recording.Tracks[at].File.BeganAt; !began.IsZero() {
				recording.Tracks[at].File.BeganAt = began.UTC()
			}
		}
	}
	return ready
}

func TestReadyToHandOverGivesTheEndedMeetingsWithEveryTrackSettledTheFirstEndedFirst(t *testing.T) {
	t.Parallel()
	db := postgrestest.EmptyTables(t, migratedDatabase(t))
	later, sooner := recordedMeetingIn(t, db), recordedMeetingIn(t, db)
	open, unsettled, empty := recordedMeetingIn(t, db), recordedMeetingIn(t, db), recordedMeetingIn(t, db)
	at := sooner.CreatedAt.UTC()
	second, first := finishedTrack(sooner.ID, "TR_AM1", at.Add(2*time.Minute)), finishedTrack(sooner.ID, "TR_AM2", at.Add(time.Minute))
	lost, lostOfLater := failedTrack(sooner.ID, "TR_AM3"), failedTrack(later.ID, "TR_AM4")
	keepIn(t, db, second, first, lost, lostOfLater,
		finishedTrack(open.ID, "TR_AM5", at),
		finishedTrack(unsettled.ID, "TR_AM6", at), waitingTrack(unsettled.ID, "TR_AM7"))
	endIn(t, db, sooner.ID, at.Add(30*time.Minute))
	endIn(t, db, later.ID, at.Add(40*time.Minute))
	endIn(t, db, unsettled.ID, at.Add(20*time.Minute))
	endIn(t, db, empty.ID, at.Add(20*time.Minute))

	got := readyIn(t, postgres.NewRecordings(db))

	want := []meeting.Recording{
		{MeetingID: sooner.ID, WorkspaceID: sooner.WorkspaceID, Tracks: []meeting.RecordedTrack{first, second, lost}},
		{MeetingID: later.ID, WorkspaceID: later.WorkspaceID, Tracks: []meeting.RecordedTrack{lostOfLater}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}
}

func TestARecordingHandedOverIsNoLongerReadyAndKeepsItsFirstTime(t *testing.T) {
	t.Parallel()
	db := postgrestest.EmptyTables(t, migratedDatabase(t))
	of := recordedMeetingIn(t, db)
	keepIn(t, db, failedTrack(of.ID, "TR_AMk7Qz"))
	endedAt := of.CreatedAt.Add(40 * time.Minute)
	endIn(t, db, of.ID, endedAt)
	recordings := postgres.NewRecordings(db)
	if ready := readyIn(t, recordings); len(ready) != 1 {
		t.Fatalf("got %+v, want the one recording ready", ready)
	}

	for _, at := range []time.Time{endedAt.Add(time.Second), endedAt.Add(time.Minute)} {
		if err := recordings.KeepHandedOver(t.Context(), of.ID, at); err != nil {
			t.Fatalf("KeepHandedOver: %v", err)
		}
	}

	if ready := readyIn(t, recordings); len(ready) != 0 {
		t.Errorf("got %+v, want none ready after the hand-over", ready)
	}
	found, err := postgres.NewMeetings(db, holdsWaitAtMost).Find(t.Context(), of.ID)
	if err != nil {
		t.Fatalf("Find: %v", err)
	}
	if !found.HandedOverAt.Equal(endedAt.Add(time.Second)) || !found.HasTracks {
		t.Errorf("got handed over at %s, with tracks %t, want the first time and tracks", found.HandedOverAt, found.HasTracks)
	}
}

func TestTheTableRefusesAHandOverOfAMeetingWithNothingToHandOver(t *testing.T) {
	t.Parallel()
	db := postgrestest.EmptyTables(t, migratedDatabase(t))
	open := recordedMeetingIn(t, db)
	notRecorded := openMeeting(nil)
	if err := postgres.NewMeetings(db, holdsWaitAtMost).Add(t.Context(), notRecorded); err != nil {
		t.Fatalf("Add: %v", err)
	}
	endIn(t, db, notRecorded.ID, notRecorded.CreatedAt.Add(time.Minute))

	for name, id := range map[string]uuid.UUID{"open": open.ID, "not recorded": notRecorded.ID} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			err := postgres.NewRecordings(db).KeepHandedOver(t.Context(), id, open.CreatedAt)

			var refused *pgconn.PgError
			if !errors.As(err, &refused) || refused.ConstraintName != "meetings_handed_over_is_recorded_and_ended" {
				t.Errorf("got %v, want the constraint to refuse it", err)
			}
		})
	}
}
