package postgres_test

import (
	"context"
	"errors"
	"os"
	"reflect"
	"sync"
	"testing"
	"time"
	"uuid"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/nikitasomik/go-meet-service/internal/meeting"
	"github.com/nikitasomik/go-meet-service/internal/postgres"
)

// Long enough for a hold that is expected to get the meeting, under the race detector.
const holdsWaitAtMost = 5 * time.Second

func migratedDatabase(t *testing.T) *pgxpool.Pool {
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

func openMeeting(limits *meeting.Limits) meeting.Meeting {
	return meeting.Meeting{
		ID:          uuid.NewV7(),
		WorkspaceID: uuid.NewV7(),
		CreatorID:   7,
		Status:      meeting.StatusOpen,
		Limits:      limits,
		CreatedAt:   time.Date(2026, time.November, 14, 10, 0, 0, 123456000, time.UTC),
	}
}

func TestFindGivesBackTheMeetingThatWasAdded(t *testing.T) {
	t.Parallel()

	for name, limits := range map[string]*meeting.Limits{
		"with limits":    {Participants: 10, Minutes: 120},
		"without limits": nil,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			meetings := postgres.NewMeetings(migratedDatabase(t), holdsWaitAtMost)
			added := openMeeting(limits)

			if err := meetings.Add(t.Context(), added); err != nil {
				t.Fatalf("Add: %v", err)
			}
			found, err := meetings.Find(t.Context(), added.ID)
			if err != nil {
				t.Fatalf("Find: %v", err)
			}

			if !found.CreatedAt.Equal(added.CreatedAt) {
				t.Errorf("got created at %s, want %s", found.CreatedAt, added.CreatedAt)
			}
			found.CreatedAt = added.CreatedAt
			if !reflect.DeepEqual(found, added) {
				t.Errorf("got %+v, want %+v", found, added)
			}
		})
	}
}

func TestFindSaysNotFoundForAnIDNoMeetingHas(t *testing.T) {
	t.Parallel()
	meetings := postgres.NewMeetings(migratedDatabase(t), holdsWaitAtMost)

	_, err := meetings.Find(t.Context(), uuid.NewV7())

	if !errors.Is(err, meeting.ErrNotFound) {
		t.Errorf("got %v, want meeting.ErrNotFound", err)
	}
}

func TestTheTableRefusesAMeetingThatCannotBe(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		change     func(*meeting.Meeting)
		constraint string
	}{
		"a status that is not one": {
			change:     func(m *meeting.Meeting) { m.Status = "live" },
			constraint: "meetings_status_is_known",
		},
		"ended without the time it ended": {
			change:     func(m *meeting.Meeting) { m.Status = meeting.StatusEnded },
			constraint: "meetings_ended_at_is_of_an_ended_meeting",
		},
		"a limit of no minutes": {
			change:     func(m *meeting.Meeting) { m.Limits = &meeting.Limits{Participants: 3, Minutes: 0} },
			constraint: "meetings_limits_are_positive",
		},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			meetings := postgres.NewMeetings(migratedDatabase(t), holdsWaitAtMost)
			impossible := openMeeting(&meeting.Limits{Participants: 10, Minutes: 120})
			c.change(&impossible)

			err := meetings.Add(t.Context(), impossible)

			var refused *pgconn.PgError
			if !errors.As(err, &refused) || refused.ConstraintName != c.constraint {
				t.Errorf("got %v, want the constraint %s to refuse it", err, c.constraint)
			}
		})
	}
}

func TestTheTableRefusesOneLimitWithoutTheOther(t *testing.T) {
	t.Parallel()
	db := migratedDatabase(t)

	_, err := db.Exec(t.Context(),
		`INSERT INTO meetings (id, workspace_id, creator_id, status, participants_limit, minutes_limit, created_at)
		 VALUES (uuidv7(), uuidv7(), 7, 'open', 10, NULL, now())`)

	var refused *pgconn.PgError
	if !errors.As(err, &refused) || refused.ConstraintName != "meetings_limits_come_together" {
		t.Errorf("got %v, want the constraint meetings_limits_come_together to refuse it", err)
	}
}

var errRoomRefused = errors.New("the room was refused")

func roomOpens(context.Context, meeting.Meeting) error { return nil }

func TestHoldForRoomKeepsThatTheMeetingHasARoom(t *testing.T) {
	t.Parallel()
	meetings := postgres.NewMeetings(migratedDatabase(t), holdsWaitAtMost)
	added := openMeeting(&meeting.Limits{Participants: 10, Minutes: 120})
	if err := meetings.Add(t.Context(), added); err != nil {
		t.Fatalf("Add: %v", err)
	}

	var held meeting.Meeting
	kept, err := meetings.HoldForRoom(t.Context(), added.ID, func(_ context.Context, m meeting.Meeting) error {
		held = m
		return nil
	})
	if err != nil {
		t.Fatalf("HoldForRoom: %v", err)
	}

	want := added
	want.CreatedAt = held.CreatedAt
	if !reflect.DeepEqual(held, want) || !held.CreatedAt.Equal(added.CreatedAt) {
		t.Errorf("the room was opened for %+v, want the meeting as it was added, %+v", held, added)
	}
	want.HasRoom = true
	if !reflect.DeepEqual(kept, want) {
		t.Errorf("got %+v, want %+v", kept, want)
	}
	found, err := meetings.Find(t.Context(), added.ID)
	if err != nil {
		t.Fatalf("Find: %v", err)
	}
	if !found.HasRoom {
		t.Error("found the meeting without a room, want it kept with one")
	}
}

func TestHoldForRoomKeepsNoRoomThatWasNotOpened(t *testing.T) {
	t.Parallel()
	meetings := postgres.NewMeetings(migratedDatabase(t), holdsWaitAtMost)
	added := openMeeting(nil)
	if err := meetings.Add(t.Context(), added); err != nil {
		t.Fatalf("Add: %v", err)
	}

	_, err := meetings.HoldForRoom(t.Context(), added.ID, func(context.Context, meeting.Meeting) error {
		return errRoomRefused
	})

	if !errors.Is(err, errRoomRefused) {
		t.Errorf("got %v, want the error of the room that was not opened", err)
	}
	found, findErr := meetings.Find(t.Context(), added.ID)
	if findErr != nil {
		t.Fatalf("Find: %v", findErr)
	}
	if found.HasRoom {
		t.Error("found the meeting with a room, want none kept")
	}
}

func TestHoldForRoomSaysNotFoundForAnIDNoMeetingHasAndOpensNothing(t *testing.T) {
	t.Parallel()
	meetings := postgres.NewMeetings(migratedDatabase(t), holdsWaitAtMost)

	opened := false
	_, err := meetings.HoldForRoom(t.Context(), uuid.NewV7(), func(context.Context, meeting.Meeting) error {
		opened = true
		return nil
	})

	if !errors.Is(err, meeting.ErrNotFound) {
		t.Errorf("got %v, want meeting.ErrNotFound", err)
	}
	if opened {
		t.Error("a room was opened for a meeting that does not exist")
	}
}

func TestASecondHoldGivesUpWhenTheFirstHoldsTheMeetingTooLong(t *testing.T) {
	t.Parallel()
	meetings := postgres.NewMeetings(migratedDatabase(t), 50*time.Millisecond)
	added := openMeeting(nil)
	if err := meetings.Add(t.Context(), added); err != nil {
		t.Fatalf("Add: %v", err)
	}

	var (
		errOfSecond  error
		secondOpened bool
	)
	_, err := meetings.HoldForRoom(t.Context(), added.ID, func(ctx context.Context, _ meeting.Meeting) error {
		_, errOfSecond = meetings.HoldForRoom(ctx, added.ID, func(context.Context, meeting.Meeting) error {
			secondOpened = true
			return nil
		})
		return nil
	})
	if err != nil {
		t.Fatalf("the first HoldForRoom: %v", err)
	}

	if !errors.Is(errOfSecond, meeting.ErrRoomBeingOpened) {
		t.Errorf("the second hold got %v, want meeting.ErrRoomBeingOpened", errOfSecond)
	}
	if secondOpened {
		t.Error("the second hold opened a room while the first held the meeting")
	}
	found, err := meetings.Find(t.Context(), added.ID)
	if err != nil {
		t.Fatalf("Find: %v", err)
	}
	if !found.HasRoom {
		t.Error("found the meeting without a room, want the first hold's room kept")
	}
}

func TestASecondHoldOfAMeetingWaitsForTheFirstAndSeesItsRoom(t *testing.T) {
	t.Parallel()
	db := migratedDatabase(t)
	meetings := postgres.NewMeetings(db, holdsWaitAtMost)
	added := openMeeting(nil)
	if err := meetings.Add(t.Context(), added); err != nil {
		t.Fatalf("Add: %v", err)
	}

	var (
		secondIsIn      = make(chan struct{})
		secondFoundRoom bool
		second          sync.WaitGroup
	)
	_, err := meetings.HoldForRoom(t.Context(), added.ID, func(ctx context.Context, _ meeting.Meeting) error {
		second.Go(func() {
			_, err := meetings.HoldForRoom(ctx, added.ID, func(_ context.Context, held meeting.Meeting) error {
				secondFoundRoom = held.HasRoom
				close(secondIsIn)
				return nil
			})
			if err != nil {
				t.Errorf("the second HoldForRoom: %v", err)
			}
		})
		// The first room is opened once the second hold is either in its own open, which
		// the row lock forbids, or waiting for a lock in the database.
		for {
			select {
			case <-secondIsIn:
				return roomOpens(ctx, added)
			default:
			}
			if someoneWaitsToHoldAMeeting(ctx, t, db) {
				return roomOpens(ctx, added)
			}
		}
	})
	if err != nil {
		t.Fatalf("the first HoldForRoom: %v", err)
	}
	second.Wait()

	if !secondFoundRoom {
		t.Error("the second hold found the meeting without a room, want it to wait for the first and see its room")
	}
}

// someoneWaitsToHoldAMeeting says whether a HoldForRoom waits for a meeting's row. It
// cannot tell whose: a statement's parameters are not shown.
func someoneWaitsToHoldAMeeting(ctx context.Context, t *testing.T, db *pgxpool.Pool) bool {
	t.Helper()

	var waits bool
	err := db.QueryRow(ctx,
		`SELECT EXISTS (
			SELECT 1 FROM pg_stat_activity
			WHERE wait_event_type = 'Lock' AND query LIKE '%FROM meetings WHERE id = $1 FOR UPDATE' AND pid <> pg_backend_pid()
		)`).Scan(&waits)
	if err != nil {
		t.Fatalf("ask the database who waits: %v", err)
	}
	return waits
}
