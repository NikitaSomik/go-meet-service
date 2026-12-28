package meeting_test

import (
	"errors"
	"log/slog"
	"reflect"
	"sync"
	"testing"
	"time"
	"uuid"

	"github.com/nikitasomik/go-meet-service/internal/meeting"
)

// clock is a time the test moves.
type clock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *clock) Set(now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = now
}

func halfPastTen() time.Time {
	return tenOClock().Add(30 * time.Minute)
}

func newEnderAt(now func() time.Time, access meeting.Access, meetings meeting.Meetings, rooms meeting.Rooms) *meeting.Ender {
	return meeting.NewEnder(meeting.NewReader(access, meetings), meetings, rooms, now, slog.New(slog.DiscardHandler))
}

func newEnder(access meeting.Access, meetings meeting.Meetings, rooms meeting.Rooms) *meeting.Ender {
	return newEnderAt(halfPastTen, access, meetings, rooms)
}

// membersOf answers for the creator, who may view and host, and for a viewer.
func membersOf(kept ...meeting.Meeting) *fakeAccess {
	access := &fakeAccess{ofMembers: map[member]meeting.MemberAccess{}}
	for _, m := range kept {
		access.ofMembers[member{m.WorkspaceID, host}] = meeting.MemberAccess{
			Permissions: []meeting.Permission{meeting.PermissionView, meeting.PermissionHostMeetings},
		}
		access.ofMembers[member{m.WorkspaceID, viewer}] = meeting.MemberAccess{Permissions: []meeting.Permission{meeting.PermissionView}}
	}
	return access
}

func keeping(kept ...meeting.Meeting) *fakeMeetings {
	meetings := &fakeMeetings{kept: map[uuid.UUID]meeting.Meeting{}}
	for _, m := range kept {
		meetings.kept[m.ID] = m
	}
	return meetings
}

func endedAtHalfPastTen(open meeting.Meeting) meeting.Meeting {
	open.Status, open.EndedAt = meeting.StatusEnded, halfPastTen()
	return open
}

func TestEndingAMeetingMakesItEndedAtThatMomentAndKeepsTheRest(t *testing.T) {
	t.Parallel()
	open := keptMeeting()
	open.Limits, open.HasRoom = &meeting.Limits{Participants: 10, Minutes: 120}, true

	ended, err := open.End(halfPastTen())
	if err != nil {
		t.Fatalf("End: %v", err)
	}

	if want := endedAtHalfPastTen(open); !reflect.DeepEqual(ended, want) {
		t.Errorf("got %+v, want %+v", ended, want)
	}
}

func TestEndingAMeetingThatHasEndedIsRefused(t *testing.T) {
	t.Parallel()
	ended := endedAtHalfPastTen(keptMeeting())

	again, err := ended.End(halfPastTen().Add(time.Hour))

	if !errors.Is(err, meeting.ErrEnded) || !reflect.DeepEqual(again, meeting.Meeting{}) {
		t.Errorf("got %+v, %v, want no meeting and meeting.ErrEnded", again, err)
	}
}

func TestEndByEndsTheMeetingOfItsCreatorAndClosesItsRoom(t *testing.T) {
	t.Parallel()

	for name, hasRoom := range map[string]bool{"a meeting with a room": true, "a meeting nobody joined": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			kept := keptMeeting()
			kept.HasRoom = hasRoom
			meetings := keeping(kept)
			rooms := &fakeRooms{}

			if err := newEnder(membersOf(kept), meetings, rooms).EndBy(t.Context(), tokenOf(host), kept.ID); err != nil {
				t.Fatalf("EndBy: %v", err)
			}

			if got, want := meetings.kept[kept.ID], endedAtHalfPastTen(kept); !reflect.DeepEqual(got, want) {
				t.Errorf("the meeting is kept as %+v, want %+v", got, want)
			}
			wantClosed := []meeting.Meeting(nil)
			if hasRoom {
				wantClosed = []meeting.Meeting{kept}
			}
			if !reflect.DeepEqual(rooms.closed, wantClosed) {
				t.Errorf("closed the rooms of %+v, want of %+v", rooms.closed, wantClosed)
			}
		})
	}
}

func TestEndByRefusesAndChangesNothing(t *testing.T) {
	t.Parallel()
	open := keptMeeting()
	open.HasRoom = true
	ended := endedAtHalfPastTen(keptMeeting())
	ended.HasRoom = true

	cases := map[string]struct {
		userID  meeting.UserID
		id      uuid.UUID
		unknown bool
		want    error
	}{
		"another member":                                 {userID: viewer, id: open.ID, want: meeting.ErrNotCreator},
		"another member, when it has ended":              {userID: viewer, id: ended.ID, want: meeting.ErrNotCreator},
		"its creator, when it has ended":                 {userID: host, id: ended.ID, want: meeting.ErrEnded},
		"someone who is not a member":                    {userID: stranger, id: open.ID, want: meeting.ErrNotFound},
		"someone who is not a member, when it has ended": {userID: stranger, id: ended.ID, want: meeting.ErrNotFound},
		"anyone, when no meeting has the id":             {userID: host, id: uuid.NewV7(), want: meeting.ErrNotFound},
		"its creator, while the monolith does not say":   {userID: host, id: open.ID, unknown: true, want: meeting.ErrAccessUnknown},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			access := membersOf(open, ended)
			access.unknown = c.unknown
			meetings := keeping(open, ended)
			rooms := &fakeRooms{}

			err := newEnderAt(func() time.Time { return halfPastTen().Add(time.Hour) }, access, meetings, rooms).
				EndBy(t.Context(), tokenOf(c.userID), c.id)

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

func TestEndByRefusesTheCreatorWhoLeftTheWorkspace(t *testing.T) {
	t.Parallel()
	kept := keptMeeting()
	meetings := keeping(kept)

	err := newEnder(&fakeAccess{}, meetings, &fakeRooms{}).EndBy(t.Context(), tokenOf(host), kept.ID)

	if !errors.Is(err, meeting.ErrNotFound) {
		t.Errorf("got %v, want meeting.ErrNotFound", err)
	}
	if meetings.kept[kept.ID].Status != meeting.StatusOpen {
		t.Error("the meeting was ended by someone outside its workspace")
	}
}

func TestEndByDecidesAgainOnTheMeetingAsItIsOnceHeld(t *testing.T) {
	t.Parallel()

	t.Run("ended since it was read: refused, its room not closed again, its end not moved", func(t *testing.T) {
		t.Parallel()
		kept := keptMeeting()
		kept.HasRoom = true
		meetings := keeping(kept)
		meetings.changedMeanwhile = func(m *meeting.Meeting) { m.Status, m.EndedAt = meeting.StatusEnded, tenOClock().Add(time.Minute) }
		rooms := &fakeRooms{}

		err := newEnder(membersOf(kept), meetings, rooms).EndBy(t.Context(), tokenOf(host), kept.ID)

		if !errors.Is(err, meeting.ErrEnded) {
			t.Errorf("got %v, want meeting.ErrEnded", err)
		}
		if len(rooms.closed) != 0 {
			t.Errorf("closed %d rooms, want none", len(rooms.closed))
		}
		if endedAt := meetings.kept[kept.ID].EndedAt; !endedAt.Equal(tenOClock().Add(time.Minute)) {
			t.Errorf("the meeting is kept as ended at %s, want the moment it first ended", endedAt)
		}
	})

	t.Run("given a room by a join since it was read: the room is closed", func(t *testing.T) {
		t.Parallel()
		kept := keptMeeting()
		meetings := keeping(kept)
		meetings.changedMeanwhile = func(m *meeting.Meeting) { m.HasRoom = true }
		rooms := &fakeRooms{}

		if err := newEnder(membersOf(kept), meetings, rooms).EndBy(t.Context(), tokenOf(host), kept.ID); err != nil {
			t.Fatalf("EndBy: %v", err)
		}

		if len(rooms.closed) != 1 || rooms.closed[0].ID != kept.ID {
			t.Errorf("closed the rooms of %+v, want the room the join opened", rooms.closed)
		}
	})
}

func TestEndByLeavesTheMeetingOpenWhileLiveKitDoesNotCloseItsRoom(t *testing.T) {
	t.Parallel()
	kept := keptMeeting()
	kept.HasRoom = true
	meetings := keeping(kept)
	rooms := &fakeRooms{down: true}
	ender := newEnder(membersOf(kept), meetings, rooms)

	err := ender.EndBy(t.Context(), tokenOf(host), kept.ID)

	if !errors.Is(err, meeting.ErrRoomNotClosed) {
		t.Errorf("got %v, want meeting.ErrRoomNotClosed", err)
	}
	if !reflect.DeepEqual(meetings.kept[kept.ID], kept) {
		t.Errorf("the meeting is kept as %+v, want it open as it was", meetings.kept[kept.ID])
	}

	rooms.down = false
	if err := ender.EndBy(t.Context(), tokenOf(host), kept.ID); err != nil {
		t.Fatalf("EndBy once LiveKit is back: %v", err)
	}
	if meetings.kept[kept.ID].Status != meeting.StatusEnded {
		t.Error("the meeting is kept open once LiveKit closed its room")
	}
}

func TestEndByFailsWhenTheMeetingCannotBeLoaded(t *testing.T) {
	t.Parallel()

	err := newEnder(&fakeAccess{}, &fakeMeetings{failed: true}, &fakeRooms{}).EndBy(t.Context(), tokenOf(host), uuid.NewV7())

	if !errors.Is(err, errStorageFailed) {
		t.Errorf("got %v, want the storage's failure", err)
	}
}

// meetingOf120Minutes was started at ten, so its time is up at twelve.
func meetingOf120Minutes() meeting.Meeting {
	bounded := keptMeeting()
	bounded.Limits, bounded.HasRoom = &meeting.Limits{Participants: 10, Minutes: 120}, true
	return bounded
}

func twelveOClock() time.Time {
	return tenOClock().Add(120 * time.Minute)
}

func TestEndThoseOutOfTimeEndsAMeetingAtItsLimitOfMinutesAndNotBefore(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		now       time.Time
		wantEnded bool
	}{
		"a second before the limit": {twelveOClock().Add(-time.Second), false},
		"at the limit":              {twelveOClock(), true},
		"long after the limit":      {twelveOClock().Add(26 * time.Hour), true},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			bounded := meetingOf120Minutes()
			meetings := keeping(bounded)
			rooms := &fakeRooms{}

			err := newEnderAt(func() time.Time { return c.now }, &fakeAccess{}, meetings, rooms).EndThoseOutOfTime(t.Context())
			if err != nil {
				t.Fatalf("EndThoseOutOfTime: %v", err)
			}

			want, wantClosed := bounded, []meeting.Meeting(nil)
			if c.wantEnded {
				want.Status, want.EndedAt = meeting.StatusEnded, c.now
				wantClosed = []meeting.Meeting{bounded}
			}
			if got := meetings.kept[bounded.ID]; !reflect.DeepEqual(got, want) {
				t.Errorf("the meeting is kept as %+v, want %+v", got, want)
			}
			if !reflect.DeepEqual(rooms.closed, wantClosed) {
				t.Errorf("closed the rooms of %+v, want of %+v", rooms.closed, wantClosed)
			}
		})
	}
}

func TestEndThoseOutOfTimeLeavesAMeetingWithoutLimitsOpen(t *testing.T) {
	t.Parallel()
	unbounded := keptMeeting()
	unbounded.HasRoom = true
	meetings := keeping(unbounded)
	rooms := &fakeRooms{}
	inAYear := func() time.Time { return tenOClock().AddDate(1, 0, 0) }

	if err := newEnderAt(inAYear, &fakeAccess{}, meetings, rooms).EndThoseOutOfTime(t.Context()); err != nil {
		t.Fatalf("EndThoseOutOfTime: %v", err)
	}

	if !reflect.DeepEqual(meetings.kept[unbounded.ID], unbounded) || len(rooms.closed) != 0 {
		t.Errorf("the meeting is kept as %+v with %d rooms closed, want it open as it was", meetings.kept[unbounded.ID], len(rooms.closed))
	}
}

func TestEndThoseOutOfTimeEndsAMeetingNobodyJoinedWithoutAskingLiveKit(t *testing.T) {
	t.Parallel()
	bounded := meetingOf120Minutes()
	bounded.HasRoom = false
	meetings := keeping(bounded)
	// LiveKit is not asked, so its being down does not matter.
	rooms := &fakeRooms{down: true}

	if err := newEnderAt(twelveOClock, &fakeAccess{}, meetings, rooms).EndThoseOutOfTime(t.Context()); err != nil {
		t.Fatalf("EndThoseOutOfTime: %v", err)
	}

	if meetings.kept[bounded.ID].Status != meeting.StatusEnded {
		t.Error("the meeting is kept open past its limit")
	}
}

func TestEndThoseOutOfTimeEndsTheOthersWhenLiveKitDoesNotCloseOneRoom(t *testing.T) {
	t.Parallel()
	stuck, other := meetingOf120Minutes(), meetingOf120Minutes()
	other.CreatedAt = stuck.CreatedAt.Add(time.Minute)
	meetings := keeping(stuck, other)
	rooms := &fakeRooms{closesNoRoomOf: stuck.ID}
	now := &clock{now: twelveOClock().Add(time.Hour)}
	ender := newEnderAt(now.Now, &fakeAccess{}, meetings, rooms)

	err := ender.EndThoseOutOfTime(t.Context())

	if !errors.Is(err, meeting.ErrRoomNotClosed) {
		t.Errorf("got %v, want meeting.ErrRoomNotClosed", err)
	}
	if meetings.kept[stuck.ID].Status != meeting.StatusOpen {
		t.Error("the meeting whose room was not closed is kept as ended")
	}
	if meetings.kept[other.ID].Status != meeting.StatusEnded {
		t.Error("the other meeting is kept open past its limit")
	}

	rooms.closesNoRoomOf = uuid.UUID{}
	if err := ender.EndThoseOutOfTime(t.Context()); err != nil {
		t.Fatalf("EndThoseOutOfTime once LiveKit closes the room: %v", err)
	}
	if meetings.kept[stuck.ID].Status != meeting.StatusEnded {
		t.Error("the meeting is kept open after LiveKit closed its room on the next try")
	}
}

func TestEndThoseOutOfTimePassesOverAMeetingThatEndedMeanwhile(t *testing.T) {
	t.Parallel()
	bounded := meetingOf120Minutes()
	meetings := keeping(bounded)
	meetings.changedMeanwhile = func(m *meeting.Meeting) { m.Status, m.EndedAt = meeting.StatusEnded, tenOClock().Add(time.Hour) }
	rooms := &fakeRooms{}

	if err := newEnderAt(twelveOClock, &fakeAccess{}, meetings, rooms).EndThoseOutOfTime(t.Context()); err != nil {
		t.Errorf("got %v, want no error for a meeting someone else ended", err)
	}

	if len(rooms.closed) != 0 || !meetings.kept[bounded.ID].EndedAt.Equal(tenOClock().Add(time.Hour)) {
		t.Errorf("closed %d rooms and kept the end at %s, want the first end untouched", len(rooms.closed), meetings.kept[bounded.ID].EndedAt)
	}
}

func TestEndThoseOutOfTimeFailsWhenTheMeetingsCannotBeLoaded(t *testing.T) {
	t.Parallel()

	err := newEnderAt(twelveOClock, &fakeAccess{}, &fakeMeetings{failed: true}, &fakeRooms{}).EndThoseOutOfTime(t.Context())

	if !errors.Is(err, errStorageFailed) {
		t.Errorf("got %v, want the storage's failure", err)
	}
}

// runRoundsOf runs the rounds of the ender, with no track to record, and returns what stops
// them and waits for them.
func runRoundsOf(t *testing.T, ender *meeting.Ender, ticks <-chan time.Time) (stop func()) {
	t.Helper()

	tracks := newTrackKeeperAt(tenOClock, keeping(), &fakeTracks{}, &fakeRecorder{})
	return runRounds(t, meeting.NewRounds(ender, tracks, slog.New(slog.DiscardHandler)), ticks)
}

func TestRoundsEndAtStartTheMeetingsThatRanOutWhileMeetWasDown(t *testing.T) {
	t.Parallel()
	ranOut, stillGood := meetingOf120Minutes(), meetingOf120Minutes()
	stillGood.CreatedAt = twelveOClock()
	meetings := keeping(ranOut, stillGood)
	rooms := &fakeRooms{}
	afterTheRestart := func() time.Time { return twelveOClock().Add(17 * time.Minute) }
	ticks := make(chan time.Time)

	stop := runRoundsOf(t, newEnderAt(afterTheRestart, &fakeAccess{}, meetings, rooms), ticks)
	// The first tick is taken only once the start's round is over.
	ticks <- afterTheRestart()
	stop()

	if got := meetings.kept[ranOut.ID]; got.Status != meeting.StatusEnded || !got.EndedAt.Equal(afterTheRestart()) {
		t.Errorf("the meeting that ran out is kept as %+v, want it ended at the start", got)
	}
	if meetings.kept[stillGood.ID].Status != meeting.StatusOpen {
		t.Error("the meeting with time left was ended")
	}
	if len(rooms.closed) != 1 || rooms.closed[0].ID != ranOut.ID {
		t.Errorf("closed the rooms of %+v, want only the one that ran out", rooms.closed)
	}
}

func TestRoundsEndAMeetingAtTheTickAfterItsLimit(t *testing.T) {
	t.Parallel()
	bounded := meetingOf120Minutes()
	meetings := keeping(bounded)
	rooms := &fakeRooms{}
	now := &clock{now: twelveOClock().Add(-5 * time.Second)}
	ticks := make(chan time.Time)

	stop := runRoundsOf(t, newEnderAt(now.Now, &fakeAccess{}, meetings, rooms), ticks)
	ticks <- now.Now()
	now.Set(twelveOClock().Add(5 * time.Second))
	ticks <- now.Now()
	// A third tick is taken only once the round of the second is over.
	ticks <- now.Now()
	stop()

	if got := meetings.kept[bounded.ID]; got.Status != meeting.StatusEnded || !got.EndedAt.Equal(twelveOClock().Add(5*time.Second)) {
		t.Errorf("the meeting is kept as %+v, want it ended at the first tick after its limit", got)
	}
	if len(rooms.closed) != 1 {
		t.Errorf("closed %d rooms, want one", len(rooms.closed))
	}
}

func TestRoundsEndNothingBeforeTheLimitAndStopsWhenToldTo(t *testing.T) {
	t.Parallel()
	bounded := meetingOf120Minutes()
	meetings := keeping(bounded)
	rooms := &fakeRooms{}
	beforeTheLimit := func() time.Time { return twelveOClock().Add(-time.Second) }
	ticks := make(chan time.Time)

	stop := runRoundsOf(t, newEnderAt(beforeTheLimit, &fakeAccess{}, meetings, rooms), ticks)
	ticks <- beforeTheLimit()
	ticks <- beforeTheLimit()
	stop()

	if !reflect.DeepEqual(meetings.kept[bounded.ID], bounded) || len(rooms.closed) != 0 {
		t.Errorf("the meeting is kept as %+v with %d rooms closed, want it open as it was", meetings.kept[bounded.ID], len(rooms.closed))
	}
}

func quarterPastTen() time.Time {
	return tenOClock().Add(15 * time.Minute)
}

func TestEndThoseNobodyJoinedEndsAMeetingAQuarterOfAnHourAfterItsStartAndNotBefore(t *testing.T) {
	t.Parallel()

	limits := &meeting.Limits{Participants: 10, Minutes: 120}
	cases := map[string]struct {
		limits    *meeting.Limits
		hasRoom   bool
		now       time.Time
		wantEnded bool
	}{
		"a second before":        {now: quarterPastTen().Add(-time.Second), wantEnded: false},
		"at the quarter":         {now: quarterPastTen(), wantEnded: true},
		"a day later":            {now: quarterPastTen().Add(24 * time.Hour), wantEnded: true},
		"with limits":            {limits: limits, now: quarterPastTen(), wantEnded: true},
		"joined, a day later":    {hasRoom: true, now: quarterPastTen().Add(24 * time.Hour), wantEnded: false},
		"joined, at the quarter": {hasRoom: true, now: quarterPastTen(), wantEnded: false},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			kept := keptMeeting()
			kept.Limits, kept.HasRoom = c.limits, c.hasRoom
			meetings := keeping(kept)
			// LiveKit is not asked, so its being down does not matter.
			rooms := &fakeRooms{down: true}

			err := newEnderAt(func() time.Time { return c.now }, &fakeAccess{}, meetings, rooms).EndThoseNobodyJoined(t.Context())
			if err != nil {
				t.Fatalf("EndThoseNobodyJoined: %v", err)
			}

			want := kept
			if c.wantEnded {
				want.Status, want.EndedAt = meeting.StatusEnded, c.now
			}
			if got := meetings.kept[kept.ID]; !reflect.DeepEqual(got, want) {
				t.Errorf("the meeting is kept as %+v, want %+v", got, want)
			}
		})
	}
}

func TestEndThoseNobodyJoinedPassesOverAMeetingThatChangedBeforeItWasHeld(t *testing.T) {
	t.Parallel()

	for name, change := range map[string]func(m *meeting.Meeting){
		"joined":                func(m *meeting.Meeting) { m.HasRoom = true },
		"ended by someone else": func(m *meeting.Meeting) { m.Status, m.EndedAt = meeting.StatusEnded, tenOClock().Add(time.Minute) },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			kept := keptMeeting()
			meetings := keeping(kept)
			meetings.changedMeanwhile = change
			rooms := &fakeRooms{}

			if err := newEnderAt(quarterPastTen, &fakeAccess{}, meetings, rooms).EndThoseNobodyJoined(t.Context()); err != nil {
				t.Errorf("got %v, want no error", err)
			}

			want := kept
			change(&want)
			if got := meetings.kept[kept.ID]; !reflect.DeepEqual(got, want) {
				t.Errorf("the meeting is kept as %+v, want %+v", got, want)
			}
			if len(rooms.closed) != 0 {
				t.Errorf("closed %d rooms, want none", len(rooms.closed))
			}
		})
	}
}

func TestEndThoseNobodyJoinedEndsTheOthersWhenOneIsHeldTooLong(t *testing.T) {
	t.Parallel()
	held, other := keptMeeting(), keptMeeting()
	other.CreatedAt = held.CreatedAt.Add(time.Minute)
	meetings := keeping(held, other)
	meetings.heldTooLong = held.ID
	ender := newEnderAt(halfPastTen, &fakeAccess{}, meetings, &fakeRooms{})

	err := ender.EndThoseNobodyJoined(t.Context())

	if !errors.Is(err, meeting.ErrHeldTooLong) {
		t.Errorf("got %v, want meeting.ErrHeldTooLong", err)
	}
	if meetings.kept[held.ID].Status != meeting.StatusOpen || meetings.kept[other.ID].Status != meeting.StatusEnded {
		t.Errorf("kept %+v, want the held one open and the other ended", meetings.kept)
	}

	meetings.heldTooLong = uuid.UUID{}
	if err := ender.EndThoseNobodyJoined(t.Context()); err != nil {
		t.Fatalf("EndThoseNobodyJoined once the meeting is let go: %v", err)
	}
	if meetings.kept[held.ID].Status != meeting.StatusEnded {
		t.Error("the meeting is kept open at the next try")
	}
}

func TestEndThoseNobodyJoinedFailsWhenTheMeetingsCannotBeLoaded(t *testing.T) {
	t.Parallel()

	err := newEnderAt(quarterPastTen, &fakeAccess{}, &fakeMeetings{failed: true}, &fakeRooms{}).EndThoseNobodyJoined(t.Context())

	if !errors.Is(err, errStorageFailed) {
		t.Errorf("got %v, want the storage's failure", err)
	}
}
