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
			meetings := postgres.NewMeetings(migratedDatabase(t))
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
	meetings := postgres.NewMeetings(migratedDatabase(t))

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
			meetings := postgres.NewMeetings(migratedDatabase(t))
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

var errChangeRefused = errors.New("the change was refused")

func giveRoom(_ context.Context, held *meeting.Meeting) error {
	held.HasRoom = true
	return nil
}

func TestUpdateKeepsThatTheMeetingHasARoom(t *testing.T) {
	t.Parallel()
	meetings := postgres.NewMeetings(migratedDatabase(t))
	added := openMeeting(&meeting.Limits{Participants: 10, Minutes: 120})
	if err := meetings.Add(t.Context(), added); err != nil {
		t.Fatalf("Add: %v", err)
	}

	var held meeting.Meeting
	updated, err := meetings.Update(t.Context(), added.ID, func(ctx context.Context, m *meeting.Meeting) error {
		held = *m
		return giveRoom(ctx, m)
	})
	if err != nil {
		t.Fatalf("Update: %v", err)
	}

	want := added
	want.CreatedAt = held.CreatedAt
	if !reflect.DeepEqual(held, want) || !held.CreatedAt.Equal(added.CreatedAt) {
		t.Errorf("the change was given %+v, want the meeting as it was added, %+v", held, added)
	}
	want.HasRoom = true
	if !reflect.DeepEqual(updated, want) {
		t.Errorf("got %+v, want %+v", updated, want)
	}
	found, err := meetings.Find(t.Context(), added.ID)
	if err != nil {
		t.Fatalf("Find: %v", err)
	}
	if !found.HasRoom {
		t.Error("found the meeting without a room, want it kept with one")
	}
}

func TestUpdateKeepsNothingWhenTheChangeFails(t *testing.T) {
	t.Parallel()
	meetings := postgres.NewMeetings(migratedDatabase(t))
	added := openMeeting(nil)
	if err := meetings.Add(t.Context(), added); err != nil {
		t.Fatalf("Add: %v", err)
	}

	_, err := meetings.Update(t.Context(), added.ID, func(_ context.Context, held *meeting.Meeting) error {
		held.HasRoom = true
		return errChangeRefused
	})

	if !errors.Is(err, errChangeRefused) {
		t.Errorf("got %v, want the change's own error", err)
	}
	found, findErr := meetings.Find(t.Context(), added.ID)
	if findErr != nil {
		t.Fatalf("Find: %v", findErr)
	}
	if found.HasRoom {
		t.Error("found the meeting with a room, want nothing kept of a change that failed")
	}
}

func TestUpdateSaysNotFoundForAnIDNoMeetingHasAndChangesNothing(t *testing.T) {
	t.Parallel()
	meetings := postgres.NewMeetings(migratedDatabase(t))

	changed := false
	_, err := meetings.Update(t.Context(), uuid.NewV7(), func(context.Context, *meeting.Meeting) error {
		changed = true
		return nil
	})

	if !errors.Is(err, meeting.ErrNotFound) {
		t.Errorf("got %v, want meeting.ErrNotFound", err)
	}
	if changed {
		t.Error("the change ran for a meeting that does not exist")
	}
}

func TestASecondUpdateOfAMeetingWaitsForTheFirstAndSeesWhatItKept(t *testing.T) {
	t.Parallel()
	db := migratedDatabase(t)
	meetings := postgres.NewMeetings(db)
	added := openMeeting(nil)
	if err := meetings.Add(t.Context(), added); err != nil {
		t.Fatalf("Add: %v", err)
	}

	var (
		secondIsIn      = make(chan struct{})
		secondFoundRoom bool
		second          sync.WaitGroup
	)
	_, err := meetings.Update(t.Context(), added.ID, func(ctx context.Context, held *meeting.Meeting) error {
		second.Go(func() {
			_, err := meetings.Update(ctx, added.ID, func(_ context.Context, held *meeting.Meeting) error {
				secondFoundRoom = held.HasRoom
				close(secondIsIn)
				return nil
			})
			if err != nil {
				t.Errorf("the second Update: %v", err)
			}
		})
		// The first change ends once the second update is either in its own change, which
		// the row lock forbids, or waiting for a lock in the database.
		for {
			select {
			case <-secondIsIn:
				return giveRoom(ctx, held)
			default:
			}
			if someoneWaitsToHoldAMeeting(ctx, t, db) {
				return giveRoom(ctx, held)
			}
		}
	})
	if err != nil {
		t.Fatalf("the first Update: %v", err)
	}
	second.Wait()

	if !secondFoundRoom {
		t.Error("the second update found the meeting without a room, want it to wait for the first and see its room")
	}
}

// someoneWaitsToHoldAMeeting says whether an Update waits for a meeting's row. It cannot
// tell whose: a statement's parameters are not shown.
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
