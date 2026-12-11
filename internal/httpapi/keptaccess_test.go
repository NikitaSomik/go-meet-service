package httpapi_test

import (
	"net/http"
	"strconv"
	"testing"
	"time"
)

func TestJoinsOfAMemberWithinFiveMinutesAskTheMonolithOnce(t *testing.T) {
	t.Parallel()
	s := newStand(t)
	workspaceID := newWorkspaceID()
	s.monolith.memberWithoutLimitsHas(workspaceID, owner, ownersPermissions())
	s.monolith.memberWithoutLimitsHas(workspaceID, viewer, viewersPermissions())
	id := s.idOfMeetingStartedByOwner(t, workspaceID)
	asked := s.monolith.timesAsked()
	token := s.tokenOf(t, viewer)

	for _, later := range []time.Duration{0, 4 * time.Minute} {
		s.clock.passes(later)
		assertAnswer(t, s.joinMeeting(t, token, id), http.StatusOK, roomDocument(id, viewer))
	}
	if again := s.monolith.timesAsked() - asked; again != 1 {
		t.Errorf("the monolith was asked %d times for two joins within five minutes, want once", again)
	}

	s.clock.passes(time.Minute)
	assertAnswer(t, s.joinMeeting(t, token, id), http.StatusOK, roomDocument(id, viewer))
	if again := s.monolith.timesAsked() - asked; again != 2 {
		t.Errorf("the monolith was asked %d times once five minutes passed, want twice", again)
	}
}

func TestAStartRefusedWith503AsksTheMonolithAgainAtTheNextOne(t *testing.T) {
	t.Parallel()
	s := newStand(t)
	workspaceID := newWorkspaceID()
	s.monolith.memberWithoutLimitsHas(workspaceID, owner, ownersPermissions())
	s.monolith.answersEveryCallWith(monolithsMisbehaviours()["answers 500"])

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
	s.monolith.memberWithoutLimitsHas(workspaceID, owner, ownersPermissions())
	token := s.tokenOf(t, owner)
	id := s.idOfMeetingStartedByOwner(t, workspaceID)
	s.monolith.server.Close()

	s.clock.passes(4 * time.Minute)
	assertAnswer(t, s.joinMeeting(t, token, id), http.StatusOK, roomDocument(id, owner))

	s.clock.passes(time.Minute)
	got := s.joinMeeting(t, token, id)
	assertAnswer(t, got, http.StatusServiceUnavailable, errorDocument("503", "Service Unavailable."))
}

func TestARefusalIsKeptThirtySeconds(t *testing.T) {
	t.Parallel()
	s := newStand(t)
	workspaceID := newWorkspaceID()
	s.monolith.memberWithoutLimitsHas(workspaceID, owner, ownersPermissions())
	id := s.idOfMeetingStartedByOwner(t, workspaceID)
	notFound := errorDocument("404", "Not Found.")
	asked := s.monolith.timesAsked()
	token := s.tokenOf(t, stranger)

	assertAnswer(t, s.readMeeting(t, token, id), http.StatusNotFound, notFound)
	s.clock.passes(29 * time.Second)
	assertAnswer(t, s.readMeeting(t, token, id), http.StatusNotFound, notFound)
	if again := s.monolith.timesAsked() - asked; again != 1 {
		t.Errorf("the monolith was asked %d times within thirty seconds, want once", again)
	}

	s.clock.passes(time.Second)
	assertAnswer(t, s.readMeeting(t, token, id), http.StatusNotFound, notFound)
	if again := s.monolith.timesAsked() - asked; again != 2 {
		t.Errorf("the monolith was asked %d times once thirty seconds passed, want twice", again)
	}
}

func TestATokenTheMonolithRefusesIsAnswered401AndAskedForAgain(t *testing.T) {
	t.Parallel()

	requests := map[string]func(token, workspaceID, id string) call{
		"a start": func(token, workspaceID, _ string) call {
			return call{
				method: http.MethodPost, path: "/api/v1/meetings", contentType: "application/json",
				body: `{"workspace_id": "` + workspaceID + `"}`, accessToken: token,
			}
		},
		"a read": func(token, _, id string) call {
			return call{method: http.MethodGet, path: "/api/v1/meetings/" + id, accessToken: token}
		},
		"a join": func(token, _, id string) call {
			return call{method: http.MethodPost, path: "/api/v1/meetings/" + id + "/join", accessToken: token}
		},
		"an end": func(token, _, id string) call {
			return call{method: http.MethodPost, path: "/api/v1/meetings/" + id + "/end", accessToken: token}
		},
	}
	for name, request := range requests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newStand(t)
			workspaceID := newWorkspaceID()
			s.monolith.memberWithoutLimitsHas(workspaceID, owner, ownersPermissions())
			id := s.idOfMeetingStartedByOwner(t, workspaceID)
			loggedOut := s.tokenOnASecondDeviceOf(t, owner)
			s.monolith.refuses(loggedOut)
			asked := s.monolith.timesAsked()

			for range 2 {
				assertAnswer(t, s.do(t, request(loggedOut, workspaceID, id)), http.StatusUnauthorized, errorDocument("401", "Unauthorized."))
			}
			if again := s.monolith.timesAsked() - asked; again != 2 {
				t.Errorf("the monolith was asked %d times for two requests with a refused token, want twice", again)
			}
			s.assertStillOpen(t, id)
			if opened := s.liveKit.roomsOpened(); len(opened) != 0 {
				t.Errorf("opened %d rooms, want none", len(opened))
			}
		})
	}
}

// A meeting is looked for before the monolith is asked, so a refused token is told 404 for a
// meeting that does not exist and 401 for one that does. Accepted: the holder needs a token
// the monolith signed and that has not expired, and meeting ids are UUIDv7.
func TestATokenTheMonolithRefusesIsAnswered404ForAMeetingThatDoesNotExistWithoutAsking(t *testing.T) {
	t.Parallel()
	s := newStand(t)
	loggedOut := s.tokenOf(t, owner)
	s.monolith.refuses(loggedOut)
	noMeetingsID := "019a7c2e-5b1d-7c3a-9f4e-2a6b8c0d1e2f"

	for name, got := range map[string]answer{
		"a read": s.readMeeting(t, loggedOut, noMeetingsID),
		"a join": s.joinMeeting(t, loggedOut, noMeetingsID),
		"an end": s.endMeeting(t, loggedOut, noMeetingsID),
	} {
		if got.status != http.StatusNotFound {
			t.Errorf("%s: got %d %s, want 404", name, got.status, got.body)
		}
	}
	if asked := s.monolith.timesAsked(); asked != 0 {
		t.Errorf("the monolith was asked %d times, want never", asked)
	}
}

func TestATokenWithoutAnIDIsRefusedByTheMonolithAndAnswered401(t *testing.T) {
	t.Parallel()
	s := newStand(t)
	workspaceID := newWorkspaceID()
	s.monolith.memberWithoutLimitsHas(workspaceID, owner, ownersPermissions())
	now := s.clock.Now()
	withoutAnID := signRS256(t, s.signingKey, map[string]any{
		"sub": strconv.FormatInt(int64(owner), 10),
		"iat": now.Unix(),
		"exp": now.Add(15 * time.Minute).Unix(),
	})

	got := s.startMeeting(t, withoutAnID, `{"workspace_id": "`+workspaceID+`"}`)

	assertAnswer(t, got, http.StatusUnauthorized, errorDocument("401", "Unauthorized."))
	if asked := s.monolith.timesAsked(); asked != 1 {
		t.Errorf("the monolith was asked %d times, want once", asked)
	}
}
