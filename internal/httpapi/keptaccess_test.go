package httpapi_test

import (
	"net/http"
	"testing"
	"time"
)

func TestJoinsOfAMemberWithinFiveMinutesAskTheMonolithOnce(t *testing.T) {
	t.Parallel()
	s := newStand(t)
	workspaceID := newWorkspaceID()
	s.monolith.memberHas(workspaceID, owner, ownersPermissions, noLimits)
	s.monolith.memberHas(workspaceID, viewer, viewersPermissions, noLimits)
	id := s.idOfMeetingStartedByOwner(t, workspaceID)
	asked := s.monolith.timesAsked()

	for _, later := range []time.Duration{0, 4 * time.Minute} {
		s.clock.passes(later)
		assertAnswer(t, s.joinMeeting(t, s.tokenOf(t, viewer), id), http.StatusOK, roomDocument(id, viewer))
	}
	if again := s.monolith.timesAsked() - asked; again != 1 {
		t.Errorf("the monolith was asked %d times for two joins within five minutes, want once", again)
	}

	s.clock.passes(time.Minute)
	assertAnswer(t, s.joinMeeting(t, s.tokenOf(t, viewer), id), http.StatusOK, roomDocument(id, viewer))
	if again := s.monolith.timesAsked() - asked; again != 2 {
		t.Errorf("the monolith was asked %d times once five minutes passed, want twice", again)
	}
}

func TestAStartRefusedWith503AsksTheMonolithAgainAtTheNextOne(t *testing.T) {
	t.Parallel()
	s := newStand(t)
	workspaceID := newWorkspaceID()
	s.monolith.memberHas(workspaceID, owner, ownersPermissions, noLimits)
	s.monolith.answersEveryCallWith(monolithsFailures()["answers 500"])

	got := s.startMeeting(t, s.tokenOf(t, owner), `{"workspace_id": "`+workspaceID+`"}`)
	assertAnswer(t, got, http.StatusServiceUnavailable, errorDocument("503", "Service Unavailable."))

	s.monolith.answersEveryCallWith(nil)
	got = s.startMeeting(t, s.tokenOf(t, owner), `{"workspace_id": "`+workspaceID+`"}`)
	if got.status != http.StatusCreated {
		t.Errorf("got %d %s once the monolith answered, want 201", got.status, got.body)
	}
	if asked := s.monolith.timesAsked(); asked != 2 {
		t.Errorf("the monolith was asked %d times, want twice", asked)
	}
}

func TestAKeptAnswerLetsAMemberJoinWhileTheMonolithIsDownUntilItExpires(t *testing.T) {
	t.Parallel()
	s := newStand(t)
	workspaceID := newWorkspaceID()
	s.monolith.memberHas(workspaceID, owner, ownersPermissions, noLimits)
	id := s.idOfMeetingStartedByOwner(t, workspaceID)
	s.monolith.server.Close()

	s.clock.passes(4 * time.Minute)
	assertAnswer(t, s.joinMeeting(t, s.tokenOf(t, owner), id), http.StatusOK, roomDocument(id, owner))

	s.clock.passes(time.Minute)
	got := s.joinMeeting(t, s.tokenOf(t, owner), id)
	assertAnswer(t, got, http.StatusServiceUnavailable, errorDocument("503", "Service Unavailable."))
}

func TestARefusalIsKeptThirtySeconds(t *testing.T) {
	t.Parallel()
	s := newStand(t)
	workspaceID := newWorkspaceID()
	s.monolith.memberHas(workspaceID, owner, ownersPermissions, noLimits)
	id := s.idOfMeetingStartedByOwner(t, workspaceID)
	notFound := errorDocument("404", "Not Found.")
	asked := s.monolith.timesAsked()

	assertAnswer(t, s.readMeeting(t, s.tokenOf(t, stranger), id), http.StatusNotFound, notFound)
	s.clock.passes(29 * time.Second)
	assertAnswer(t, s.readMeeting(t, s.tokenOf(t, stranger), id), http.StatusNotFound, notFound)
	if again := s.monolith.timesAsked() - asked; again != 1 {
		t.Errorf("the monolith was asked %d times within thirty seconds, want once", again)
	}

	s.clock.passes(time.Second)
	assertAnswer(t, s.readMeeting(t, s.tokenOf(t, stranger), id), http.StatusNotFound, notFound)
	if again := s.monolith.timesAsked() - asked; again != 2 {
		t.Errorf("the monolith was asked %d times once thirty seconds passed, want twice", again)
	}
}
