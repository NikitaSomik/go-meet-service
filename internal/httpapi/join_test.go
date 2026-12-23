package httpapi_test

import (
	"net/http"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
	"uuid"

	"github.com/nikitasomik/go-meet-service/internal/meeting"
)

func roomDocument(meetingID string, userID meeting.UserID) string {
	return `{
		"jsonapi": {"version": "1.1"},
		"data": {
			"type": "rooms",
			"id": "` + meetingID + `",
			"attributes": {"url": "wss://livekit.example.com", "token": "` + liveKitTokenOf(userID, meetingID) + `", "recorded": false, "language": null, "recording_state": null}
		}
	}`
}

func TestJoiningAMeetingAnswers200WithLiveKitsAddressAndATokenOfTheMember(t *testing.T) {
	t.Parallel()

	for name, joiner := range map[string]meeting.UserID{"its creator": owner, "a viewer": viewer} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newStand(t)
			workspaceID := newWorkspaceID()
			s.monolith.memberHas(workspaceID, owner, ownersPermissions(), limitsOfTeam())
			s.monolith.memberHas(workspaceID, viewer, viewersPermissions(), limitsOfTeam())
			id := s.idOfMeetingStartedByOwner(t, workspaceID)

			got := s.joinMeeting(t, s.tokenOf(t, joiner), id)

			assertAnswer(t, got, http.StatusOK, roomDocument(id, joiner))
			if cacheControl := got.header.Get("Cache-Control"); cacheControl != "no-store" {
				t.Errorf("got Cache-Control %q, want no-store: the answer carries a token", cacheControl)
			}
		})
	}
}

func TestTheFirstJoinOpensTheRoomWithTheLimitFixedAtTheStartAndLaterJoinsOpenNone(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		limits        meeting.Limits
		withoutLimits bool
		wantLimits    *meeting.Limits
	}{
		"a meeting with limits":    {limits: limitsOfTeam(), wantLimits: &meeting.Limits{Participants: 10, Minutes: 120}},
		"a meeting without limits": {withoutLimits: true, wantLimits: nil},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newStand(t)
			workspaceID := newWorkspaceID()
			if c.withoutLimits {
				s.monolith.memberWithoutLimitsHas(workspaceID, owner, ownersPermissions())
			} else {
				s.monolith.memberHas(workspaceID, owner, ownersPermissions(), c.limits)
			}
			id := s.idOfMeetingStartedByOwner(t, workspaceID)
			// The plan changes after the start; the room keeps the limit of the start.
			s.monolith.memberHas(workspaceID, owner, ownersPermissions(), meeting.Limits{Participants: 50, Minutes: 240})
			s.monolith.memberHas(workspaceID, viewer, viewersPermissions(), meeting.Limits{Participants: 50, Minutes: 240})

			if rooms := s.liveKit.roomsOpened(); len(rooms) != 0 {
				t.Fatalf("%d rooms were opened before anyone joined, want none", len(rooms))
			}
			for _, joiner := range []meeting.UserID{viewer, owner, viewer} {
				if got := s.joinMeeting(t, s.tokenOf(t, joiner), id); got.status != http.StatusOK {
					t.Fatalf("join as user %d: got %d %s", joiner, got.status, got.body)
				}
			}

			rooms := s.liveKit.roomsOpened()
			if len(rooms) != 1 {
				t.Fatalf("%d rooms were opened, want one", len(rooms))
			}
			if rooms[0].ID.String() != id || !reflect.DeepEqual(rooms[0].Limits, c.wantLimits) {
				t.Errorf("opened the room of %s with limits %+v, want of %s with %+v", rooms[0].ID, rooms[0].Limits, id, c.wantLimits)
			}
		})
	}
}

func TestJoinsAtOnceOnAMeetingWithoutARoomOpenOneRoom(t *testing.T) {
	t.Parallel()
	s := newStand(t)
	workspaceID := newWorkspaceID()
	s.monolith.memberHas(workspaceID, owner, ownersPermissions(), limitsOfTeam())
	id := s.idOfMeetingStartedByOwner(t, workspaceID)

	// Members of their own, so that each join asks the monolith instead of finding the
	// answer Meet keeps.
	joiners := []meeting.UserID{101, 102, 103, 104, 105, 106}
	for _, joiner := range joiners {
		s.monolith.memberWithoutLimitsHas(workspaceID, joiner, viewersPermissions())
	}
	askedBeforeTheJoins := s.monolith.timesAsked()
	// The room stays half opened until every join has been let through by the monolith
	// and is on its way to open a room of its own.
	s.liveKit.whileOpening = func() {
		for s.monolith.timesAsked() < askedBeforeTheJoins+len(joiners) {
			runtime.Gosched()
		}
	}

	var (
		joins   sync.WaitGroup
		answers = make([]answer, len(joiners))
	)
	for i, joiner := range joiners {
		token := s.tokenOf(t, joiner)
		joins.Go(func() { answers[i] = s.joinMeeting(t, token, id) })
	}
	joins.Wait()

	for i, got := range answers {
		assertAnswer(t, got, http.StatusOK, roomDocument(id, joiners[i]))
	}
	if rooms := s.liveKit.roomsOpened(); len(rooms) != 1 {
		t.Errorf("%d rooms were opened, want one", len(rooms))
	}
}

func TestJoiningAMeetingThatHasEndedAnswers409(t *testing.T) {
	t.Parallel()

	for name, joinedBefore := range map[string]bool{"which nobody had joined": false, "which had a room": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newStand(t)
			workspaceID := newWorkspaceID()
			s.monolith.memberWithoutLimitsHas(workspaceID, owner, ownersPermissions())
			id := s.idOfMeetingStartedByOwner(t, workspaceID)
			if joinedBefore {
				if got := s.joinMeeting(t, s.tokenOf(t, owner), id); got.status != http.StatusOK {
					t.Fatalf("join before the end: got %d %s", got.status, got.body)
				}
			}
			roomsBefore := len(s.liveKit.roomsOpened())
			s.markEndedInTheDatabase(t, id)

			got := s.joinMeeting(t, s.tokenOf(t, owner), id)

			assertAnswer(t, got, http.StatusConflict, errorDocument("409", "The meeting has ended."))
			if rooms := len(s.liveKit.roomsOpened()); rooms != roomsBefore {
				t.Errorf("%d rooms were opened for an ended meeting, want none", rooms-roomsBefore)
			}
		})
	}
}

func TestJoiningAMeetingAnswers404OutsideTheUsersReach(t *testing.T) {
	t.Parallel()

	notFound := errorDocument("404", "Not Found.")

	strangers := map[string]struct {
		joiner      meeting.UserID
		isAMember   bool
		permissions []meeting.Permission
		ended       bool
	}{
		"someone who is not a member of its workspace":    {joiner: stranger},
		"someone who is not a member, after it has ended": {joiner: stranger, ended: true},
		"a member who holds no view":                      {joiner: viewer, isAMember: true, permissions: []meeting.Permission{meeting.PermissionHostMeetings}},
		"its creator after leaving the workspace":         {joiner: owner},
		"its creator after leaving it, when it has ended": {joiner: owner, ended: true},
	}
	for name, c := range strangers {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newStand(t)
			workspaceID := newWorkspaceID()
			s.monolith.memberWithoutLimitsHas(workspaceID, owner, ownersPermissions())
			id := s.idOfMeetingStartedByOwner(t, workspaceID)
			if c.isAMember {
				s.monolith.memberWithoutLimitsHas(workspaceID, c.joiner, c.permissions)
			} else {
				s.monolith.isNotAMember(workspaceID, c.joiner)
			}
			s.letKeptAnswersExpire()
			if c.ended {
				s.markEndedInTheDatabase(t, id)
			}

			got := s.joinMeeting(t, s.tokenOf(t, c.joiner), id)

			assertAnswer(t, got, http.StatusNotFound, notFound)
			if rooms := s.liveKit.roomsOpened(); len(rooms) != 0 {
				t.Errorf("%d rooms were opened, want none", len(rooms))
			}
		})
	}

	t.Run("a member who lost view since joining, once the answer Meet keeps expires", func(t *testing.T) {
		t.Parallel()
		s := newStand(t)
		workspaceID := newWorkspaceID()
		s.monolith.memberWithoutLimitsHas(workspaceID, owner, ownersPermissions())
		s.monolith.memberWithoutLimitsHas(workspaceID, viewer, viewersPermissions())
		id := s.idOfMeetingStartedByOwner(t, workspaceID)
		if got := s.joinMeeting(t, s.tokenOf(t, viewer), id); got.status != http.StatusOK {
			t.Fatalf("join while a member: got %d %s", got.status, got.body)
		}
		asked := s.monolith.timesAsked()
		s.monolith.isNotAMember(workspaceID, viewer)
		s.letKeptAnswersExpire()

		got := s.joinMeeting(t, s.tokenOf(t, viewer), id)

		assertAnswer(t, got, http.StatusNotFound, notFound)
		if again := s.monolith.timesAsked() - asked; again != 1 {
			t.Errorf("the monolith was asked %d times at the second join, want once", again)
		}
	})

	t.Run("its id in capitals, which no meeting has", func(t *testing.T) {
		t.Parallel()
		s := newStand(t)
		workspaceID := newWorkspaceID()
		s.monolith.memberWithoutLimitsHas(workspaceID, owner, ownersPermissions())
		id := s.idOfMeetingStartedByOwner(t, workspaceID)

		got := s.joinMeeting(t, s.tokenOf(t, owner), strings.ToUpper(id))

		assertAnswer(t, got, http.StatusNotFound, notFound)
	})

	for name, missing := range map[string]string{
		"a meeting that does not exist": uuid.NewV7().String(),
		"an id that is not a UUID":      "the-meeting",
		"an id without its hyphens":     strings.ReplaceAll(uuid.NewV7().String(), "-", ""),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newStand(t)

			got := s.joinMeeting(t, s.tokenOf(t, owner), missing)

			assertAnswer(t, got, http.StatusNotFound, notFound)
			if asked := s.monolith.timesAsked(); asked != 0 {
				t.Errorf("the monolith was asked %d times about a meeting that does not exist, want 0", asked)
			}
		})
	}
}

func TestJoiningAMeetingAnswers503WhenTheMonolithDoesNotSay(t *testing.T) {
	t.Parallel()

	for name, failure := range monolithsAnswersThatLeaveTheAccessUnknown(t) {
		t.Run("the monolith "+name, func(t *testing.T) {
			t.Parallel()
			s := newStand(t)
			workspaceID := newWorkspaceID()
			s.monolith.memberWithoutLimitsHas(workspaceID, owner, ownersPermissions())
			id := s.idOfMeetingStartedByOwner(t, workspaceID)
			s.monolith.answersEveryCallWith(failure)
			s.letKeptAnswersExpire()

			got := s.joinMeeting(t, s.tokenOf(t, owner), id)

			assertAnswer(t, got, http.StatusServiceUnavailable, errorDocument("503", "Service Unavailable."))
			if rooms := s.liveKit.roomsOpened(); len(rooms) != 0 {
				t.Errorf("%d rooms were opened, want none", len(rooms))
			}
		})
	}
}

func TestJoiningAMeetingAnswers503WhileLiveKitDoesNotOpenItsRoom(t *testing.T) {
	t.Parallel()
	s := newStand(t)
	workspaceID := newWorkspaceID()
	s.monolith.memberHas(workspaceID, owner, ownersPermissions(), limitsOfTeam())
	id := s.idOfMeetingStartedByOwner(t, workspaceID)
	s.liveKit.isDown(true)

	got := s.joinMeeting(t, s.tokenOf(t, owner), id)

	assertAnswer(t, got, http.StatusServiceUnavailable, errorDocument("503", "Service Unavailable."))

	s.liveKit.isDown(false)
	got = s.joinMeeting(t, s.tokenOf(t, owner), id)

	assertAnswer(t, got, http.StatusOK, roomDocument(id, owner))
	if rooms := s.liveKit.roomsOpened(); len(rooms) != 1 {
		t.Errorf("%d rooms were opened once LiveKit was back, want one", len(rooms))
	}
}

func TestJoiningAMeetingAnswers503WhenAnotherJoinIsStillOpeningItsRoom(t *testing.T) {
	t.Parallel()
	s := newStandWaitingForAMeetingAtMost(t, 50*time.Millisecond)
	workspaceID := newWorkspaceID()
	s.monolith.memberHas(workspaceID, owner, ownersPermissions(), limitsOfTeam())
	s.monolith.memberHas(workspaceID, viewer, viewersPermissions(), limitsOfTeam())
	id := s.idOfMeetingStartedByOwner(t, workspaceID)

	// The second join arrives while LiveKit is opening the room for the first.
	var second answer
	s.liveKit.whileOpening = func() { second = s.joinMeeting(t, s.tokenOf(t, viewer), id) }
	first := s.joinMeeting(t, s.tokenOf(t, owner), id)

	assertAnswer(t, first, http.StatusOK, roomDocument(id, owner))
	assertAnswer(t, second, http.StatusServiceUnavailable, errorDocument("503", "Service Unavailable."))
	if rooms := s.liveKit.roomsOpened(); len(rooms) != 1 {
		t.Errorf("%d rooms were opened, want the first join's only", len(rooms))
	}

	s.liveKit.whileOpening = nil
	again := s.joinMeeting(t, s.tokenOf(t, viewer), id)

	assertAnswer(t, again, http.StatusOK, roomDocument(id, viewer))
}

func TestJoiningAMeetingThatHasARoomDoesNotNeedLiveKit(t *testing.T) {
	t.Parallel()
	s := newStand(t)
	workspaceID := newWorkspaceID()
	s.monolith.memberWithoutLimitsHas(workspaceID, owner, ownersPermissions())
	id := s.idOfMeetingStartedByOwner(t, workspaceID)
	if got := s.joinMeeting(t, s.tokenOf(t, owner), id); got.status != http.StatusOK {
		t.Fatalf("the first join: got %d %s", got.status, got.body)
	}
	s.liveKit.isDown(true)

	got := s.joinMeeting(t, s.tokenOf(t, owner), id)

	assertAnswer(t, got, http.StatusOK, roomDocument(id, owner))
}
