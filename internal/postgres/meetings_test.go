package postgres_test

import (
	"context"
	"errors"
	"os"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
	"uuid"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/nikitasomik/go-meet-service/internal/meeting"
	"github.com/nikitasomik/go-meet-service/internal/postgres"
	"github.com/nikitasomik/go-meet-service/internal/postgrestest"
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

// openMeeting was started a century from now: a Meet that runs on the database of the
// tests ends by its own clock whatever has run out of time.
func openMeeting(limits *meeting.Limits) meeting.Meeting {
	return meeting.Meeting{
		ID:          uuid.NewV7(),
		WorkspaceID: uuid.NewV7(),
		CreatorID:   7,
		Status:      meeting.StatusOpen,
		Limits:      limits,
		CreatedAt:   time.Date(2126, time.November, 14, 10, 0, 0, 123456000, time.UTC),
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

func TestFindGivesBackTheNameTheMeetingWasAddedWith(t *testing.T) {
	t.Parallel()

	for name, given := range map[string]meeting.Name{
		"a name":         "Gespräch mit Zoë",
		"no name":        meeting.NoName,
		"200 characters": meeting.Name(strings.Repeat("ü", meeting.NameAtMost)),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			meetings := postgres.NewMeetings(migratedDatabase(t), holdsWaitAtMost)
			added := openMeeting(nil)
			added.Name = given

			if err := meetings.Add(t.Context(), added); err != nil {
				t.Fatalf("Add: %v", err)
			}
			found, err := meetings.Find(t.Context(), added.ID)
			if err != nil {
				t.Fatalf("Find: %v", err)
			}

			if found.Name != given {
				t.Errorf("got %q, want %q", found.Name, given)
			}
		})
	}
}

func TestFindGivesBackTheRecordingChoiceTheMeetingWasAddedWith(t *testing.T) {
	t.Parallel()

	for name, choice := range map[string]meeting.RecordingChoice{
		"not recorded":                 {Recorded: false, Language: meeting.NoLanguage},
		"recorded, language not given": {Recorded: true, Language: meeting.NoLanguage},
		"recorded in German":           {Recorded: true, Language: meeting.LanguageGerman},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			meetings := postgres.NewMeetings(migratedDatabase(t), holdsWaitAtMost)
			added := openMeeting(nil)
			added.Recording = choice

			if err := meetings.Add(t.Context(), added); err != nil {
				t.Fatalf("Add: %v", err)
			}
			found, err := meetings.Find(t.Context(), added.ID)
			if err != nil {
				t.Fatalf("Find: %v", err)
			}

			if found.Recording != choice {
				t.Errorf("got %+v, want %+v", found.Recording, choice)
			}
		})
	}
}

func TestAMeetingStartedBeforeRecordingsReadsAsNotRecorded(t *testing.T) {
	t.Parallel()
	db := migratedDatabase(t)
	id := uuid.NewV7()
	_, err := db.Exec(t.Context(),
		`INSERT INTO meetings (id, workspace_id, creator_id, status, created_at) VALUES ($1, uuidv7(), 7, 'open', now())`,
		[16]byte(id))
	if err != nil {
		t.Fatalf("insert a meeting as Meet did before recordings: %v", err)
	}

	found, err := postgres.NewMeetings(db, holdsWaitAtMost).Find(t.Context(), id)
	if err != nil {
		t.Fatalf("Find: %v", err)
	}

	if want := (meeting.RecordingChoice{Recorded: false, Language: meeting.NoLanguage}); found.Recording != want {
		t.Errorf("got %+v, want %+v", found.Recording, want)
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
		"a name of 201 characters": {
			change:     func(m *meeting.Meeting) { m.Name = meeting.Name(strings.Repeat("ü", 201)) },
			constraint: "meetings_name_is_not_empty_or_too_long",
		},
		"a language a recording may not be in": {
			change:     func(m *meeting.Meeting) { m.Recording = meeting.RecordingChoice{Recorded: true, Language: "fr"} },
			constraint: "meetings_language_is_known",
		},
		"a language of a meeting not recorded": {
			change: func(m *meeting.Meeting) {
				m.Recording = meeting.RecordingChoice{Recorded: false, Language: meeting.LanguageEnglish}
			},
			constraint: "meetings_language_is_of_a_recorded_meeting",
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

	if !errors.Is(errOfSecond, meeting.ErrHeldTooLong) {
		t.Errorf("the second hold got %v, want meeting.ErrHeldTooLong", errOfSecond)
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

func endsAt(at time.Time) func(context.Context, meeting.Meeting) (meeting.Meeting, error) {
	return func(_ context.Context, held meeting.Meeting) (meeting.Meeting, error) {
		return held.End(at)
	}
}

func TestHoldToEndKeepsTheMeetingAsEndedAtThatMoment(t *testing.T) {
	t.Parallel()
	meetings := postgres.NewMeetings(migratedDatabase(t), holdsWaitAtMost)
	added := openMeeting(&meeting.Limits{Participants: 10, Minutes: 120})
	if err := meetings.Add(t.Context(), added); err != nil {
		t.Fatalf("Add: %v", err)
	}
	endedAt := added.CreatedAt.Add(47*time.Minute + 123456*time.Microsecond)

	var held meeting.Meeting
	kept, err := meetings.HoldToEnd(t.Context(), added.ID, func(ctx context.Context, m meeting.Meeting) (meeting.Meeting, error) {
		held = m
		return endsAt(endedAt)(ctx, m)
	})
	if err != nil {
		t.Fatalf("HoldToEnd: %v", err)
	}

	want := added
	want.CreatedAt = held.CreatedAt
	if !reflect.DeepEqual(held, want) || !held.CreatedAt.Equal(added.CreatedAt) {
		t.Errorf("the end was given %+v, want the meeting as it was added, %+v", held, added)
	}
	want.Status, want.EndedAt = meeting.StatusEnded, endedAt
	if !reflect.DeepEqual(kept, want) {
		t.Errorf("got %+v, want %+v", kept, want)
	}
	found, err := meetings.Find(t.Context(), added.ID)
	if err != nil {
		t.Fatalf("Find: %v", err)
	}
	if found.Status != meeting.StatusEnded || !found.EndedAt.Equal(endedAt) {
		t.Errorf("found the meeting %s at %s, want it ended at %s", found.Status, found.EndedAt, endedAt)
	}
}

func TestHoldToEndKeepsNoEndThatWasRefused(t *testing.T) {
	t.Parallel()
	meetings := postgres.NewMeetings(migratedDatabase(t), holdsWaitAtMost)
	added := openMeeting(nil)
	if err := meetings.Add(t.Context(), added); err != nil {
		t.Fatalf("Add: %v", err)
	}

	_, err := meetings.HoldToEnd(t.Context(), added.ID, func(context.Context, meeting.Meeting) (meeting.Meeting, error) {
		return meeting.Meeting{}, errRoomRefused
	})

	if !errors.Is(err, errRoomRefused) {
		t.Errorf("got %v, want the error of the end that was refused", err)
	}
	found, findErr := meetings.Find(t.Context(), added.ID)
	if findErr != nil {
		t.Fatalf("Find: %v", findErr)
	}
	if found.Status != meeting.StatusOpen || !found.EndedAt.IsZero() {
		t.Errorf("found the meeting %s, ended at %s, want it open", found.Status, found.EndedAt)
	}
}

func TestHoldToEndSaysNotFoundForAnIDNoMeetingHasAndEndsNothing(t *testing.T) {
	t.Parallel()
	meetings := postgres.NewMeetings(migratedDatabase(t), holdsWaitAtMost)

	asked := false
	_, err := meetings.HoldToEnd(t.Context(), uuid.NewV7(), func(_ context.Context, held meeting.Meeting) (meeting.Meeting, error) {
		asked = true
		return held, nil
	})

	if !errors.Is(err, meeting.ErrNotFound) {
		t.Errorf("got %v, want meeting.ErrNotFound", err)
	}
	if asked {
		t.Error("an end was asked for a meeting that does not exist")
	}
}

func TestAnEndGivesUpWhenAJoinHoldsTheMeetingForItsRoomTooLong(t *testing.T) {
	t.Parallel()
	meetings := postgres.NewMeetings(migratedDatabase(t), 50*time.Millisecond)
	added := openMeeting(nil)
	if err := meetings.Add(t.Context(), added); err != nil {
		t.Fatalf("Add: %v", err)
	}

	var (
		errOfEnd error
		ended    bool
	)
	_, err := meetings.HoldForRoom(t.Context(), added.ID, func(ctx context.Context, _ meeting.Meeting) error {
		_, errOfEnd = meetings.HoldToEnd(ctx, added.ID, func(ctx context.Context, held meeting.Meeting) (meeting.Meeting, error) {
			ended = true
			return endsAt(added.CreatedAt.Add(time.Minute))(ctx, held)
		})
		return nil
	})
	if err != nil {
		t.Fatalf("HoldForRoom: %v", err)
	}

	if !errors.Is(errOfEnd, meeting.ErrHeldTooLong) {
		t.Errorf("the end got %v, want meeting.ErrHeldTooLong", errOfEnd)
	}
	if ended {
		t.Error("the meeting was ended while a join held it")
	}
	found, err := meetings.Find(t.Context(), added.ID)
	if err != nil {
		t.Fatalf("Find: %v", err)
	}
	if found.Status != meeting.StatusOpen || !found.HasRoom {
		t.Errorf("found the meeting %s, with a room: %t, want it open with the join's room", found.Status, found.HasRoom)
	}
}

func TestOutOfTimeGivesTheOpenMeetingsWhoseMinutesHaveRunOut(t *testing.T) {
	t.Parallel()
	meetings := postgres.NewMeetings(migratedDatabase(t), holdsWaitAtMost)
	// Later than any meeting of another test starts, so that what is asked here is not
	// what another test's round is asked.
	started := time.Date(2226, time.November, 14, 10, 0, 0, 0, time.UTC)
	limitOf120 := &meeting.Limits{Participants: 10, Minutes: 120}
	at := started.Add(120 * time.Minute)

	cases := map[string]struct {
		limits    *meeting.Limits
		startedAt time.Time
		ended     bool
		want      bool
	}{
		"exactly at its limit":            {limits: limitOf120, startedAt: started, want: true},
		"long past its limit":             {limits: limitOf120, startedAt: started.Add(-72 * time.Hour), want: true},
		"a millisecond before its limit":  {limits: limitOf120, startedAt: started.Add(time.Millisecond), want: false},
		"with a longer limit, not yet up": {limits: &meeting.Limits{Participants: 50, Minutes: 240}, startedAt: started, want: false},
		"without limits":                  {limits: nil, startedAt: started.Add(-72 * time.Hour), want: false},
		"past its limit, ended already":   {limits: limitOf120, startedAt: started, ended: true, want: false},
	}
	added := map[string]meeting.Meeting{}
	for name, c := range cases {
		m := openMeeting(c.limits)
		m.CreatedAt = c.startedAt
		if err := meetings.Add(t.Context(), m); err != nil {
			t.Fatalf("Add: %v", err)
		}
		if c.ended {
			if _, err := meetings.HoldToEnd(t.Context(), m.ID, endsAt(c.startedAt.Add(time.Minute))); err != nil {
				t.Fatalf("HoldToEnd: %v", err)
			}
		}
		added[name] = m
	}

	outOfTime, err := meetings.OutOfTime(t.Context(), at)
	if err != nil {
		t.Fatalf("OutOfTime: %v", err)
	}

	given := map[uuid.UUID]meeting.Meeting{}
	for _, m := range outOfTime {
		given[m.ID] = m
	}
	for name, c := range cases {
		got, isGiven := given[added[name].ID]
		if isGiven != c.want {
			t.Errorf("a meeting %s: given as out of time: %t, want %t", name, isGiven, c.want)
		}
		if isGiven && (got.Status != meeting.StatusOpen || !reflect.DeepEqual(got.Limits, c.limits) || !got.CreatedAt.Equal(c.startedAt)) {
			t.Errorf("a meeting %s: given as %+v, want it as it was added", name, got)
		}
	}
}

func TestNotJoinedStartedByGivesTheOpenMeetingsNobodyJoined(t *testing.T) {
	t.Parallel()
	meetings := postgres.NewMeetings(postgrestest.EmptyTables(t, migratedDatabase(t)), holdsWaitAtMost)
	at := time.Date(2126, time.November, 14, 10, 0, 0, 0, time.UTC)

	cases := map[string]struct {
		startedAt     time.Time
		joined, ended bool
		want          bool
	}{
		"started at the moment":           {startedAt: at, want: true},
		"started long before":             {startedAt: at.Add(-72 * time.Hour), want: true},
		"started a millisecond after":     {startedAt: at.Add(time.Millisecond), want: false},
		"started long before and joined":  {startedAt: at.Add(-72 * time.Hour), joined: true, want: false},
		"started long before, then ended": {startedAt: at.Add(-72 * time.Hour), ended: true, want: false},
	}
	added := map[string]meeting.Meeting{}
	for name, c := range cases {
		m := openMeeting(nil)
		m.CreatedAt = c.startedAt
		if err := meetings.Add(t.Context(), m); err != nil {
			t.Fatalf("Add: %v", err)
		}
		if c.joined {
			if _, err := meetings.HoldForRoom(t.Context(), m.ID, func(context.Context, meeting.Meeting) error { return nil }); err != nil {
				t.Fatalf("HoldForRoom: %v", err)
			}
		}
		if c.ended {
			if _, err := meetings.HoldToEnd(t.Context(), m.ID, endsAt(c.startedAt.Add(time.Minute))); err != nil {
				t.Fatalf("HoldToEnd: %v", err)
			}
		}
		added[name] = m
	}

	notJoined, err := meetings.NotJoinedStartedBy(t.Context(), at)
	if err != nil {
		t.Fatalf("NotJoinedStartedBy: %v", err)
	}

	for name, c := range cases {
		isGiven := slices.ContainsFunc(notJoined, func(given meeting.Meeting) bool { return given.ID == added[name].ID })
		if isGiven != c.want {
			t.Errorf("a meeting %s: given: %t, want %t", name, isGiven, c.want)
		}
	}
}

func TestAnEndWaitsForTheJoinThatHoldsTheMeetingAndIsGivenItWithItsRoom(t *testing.T) {
	t.Parallel()
	db := migratedDatabase(t)
	meetings := postgres.NewMeetings(db, holdsWaitAtMost)
	added := openMeeting(nil)
	if err := meetings.Add(t.Context(), added); err != nil {
		t.Fatalf("Add: %v", err)
	}

	var (
		endIsIn      = make(chan struct{})
		endFoundRoom bool
		end          sync.WaitGroup
	)
	_, err := meetings.HoldForRoom(t.Context(), added.ID, func(ctx context.Context, _ meeting.Meeting) error {
		end.Go(func() {
			_, err := meetings.HoldToEnd(ctx, added.ID, func(ctx context.Context, held meeting.Meeting) (meeting.Meeting, error) {
				endFoundRoom = held.HasRoom
				close(endIsIn)
				return endsAt(added.CreatedAt.Add(time.Minute))(ctx, held)
			})
			if err != nil {
				t.Errorf("HoldToEnd: %v", err)
			}
		})
		// The room is opened once the end is either in its own turn, which the row lock
		// forbids, or waiting for a lock in the database.
		for {
			select {
			case <-endIsIn:
				return roomOpens(ctx, added)
			default:
			}
			if someoneWaitsToHoldAMeeting(ctx, t, db) {
				return roomOpens(ctx, added)
			}
		}
	})
	if err != nil {
		t.Fatalf("HoldForRoom: %v", err)
	}
	end.Wait()

	if !endFoundRoom {
		t.Error("the end was given the meeting without a room, want it to wait for the join and see its room")
	}
	found, err := meetings.Find(t.Context(), added.ID)
	if err != nil {
		t.Fatalf("Find: %v", err)
	}
	if found.Status != meeting.StatusEnded || !found.HasRoom {
		t.Errorf("found the meeting %s, with a room: %t, want it ended with the join's room", found.Status, found.HasRoom)
	}
}
