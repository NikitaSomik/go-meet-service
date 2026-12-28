package httpapi_test

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"
	"uuid"

	"github.com/nikitasomik/go-meet-service/internal/meeting"
)

// statusAndEndOf reads the meeting as its creator and returns its status and when it
// ended, as the API writes them; ended_at is "null" for a meeting still open.
func (s *stand) statusAndEndOf(t *testing.T, id string) (status, endedAt string) {
	t.Helper()

	got := s.readMeeting(t, s.tokenOf(t, owner), id)
	if got.status != http.StatusOK {
		t.Fatalf("read the meeting %s: got %d %s", id, got.status, got.body)
	}
	var document struct {
		Data struct {
			Attributes struct {
				Status  string          `json:"status"`
				EndedAt json.RawMessage `json:"ended_at"`
			} `json:"attributes"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(got.body), &document); err != nil {
		t.Fatalf("got a body that is not a document: %q", got.body)
	}
	return document.Data.Attributes.Status, string(document.Data.Attributes.EndedAt)
}

func (s *stand) assertStillOpen(t *testing.T, id string) {
	t.Helper()

	if status, endedAt := s.statusAndEndOf(t, id); status != "open" || endedAt != "null" {
		t.Errorf("the meeting is %s, ended at %s, want it open", status, endedAt)
	}
}

func assertNoContent(t *testing.T, got answer) {
	t.Helper()

	if got.status != http.StatusNoContent || got.body != "" {
		t.Errorf("got %d %q, want 204 and no body", got.status, got.body)
	}
}

func TestEndingAMeetingAnswers204ToItsCreatorClosesItsRoomAndLeavesItEnded(t *testing.T) {
	t.Parallel()

	for name, joined := range map[string]bool{"a meeting with a room": true, "a meeting nobody joined": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newStand(t)
			workspaceID := newWorkspaceID()
			s.monolith.memberHas(workspaceID, owner, ownersPermissions(), limitsOfTeam())
			s.monolith.memberHas(workspaceID, viewer, viewersPermissions(), limitsOfTeam())
			id := s.idOfMeetingStartedByOwner(t, workspaceID)
			if joined {
				if got := s.joinMeeting(t, s.tokenOf(t, viewer), id); got.status != http.StatusOK {
					t.Fatalf("join before the end: got %d %s", got.status, got.body)
				}
			}
			s.clock.passes(47*time.Minute + 30*time.Second)

			got := s.endMeeting(t, s.tokenOf(t, owner), id)

			assertNoContent(t, got)
			wantClosed := []string{}
			if joined {
				wantClosed = []string{id}
			}
			if closed := s.liveKit.idsOfRoomsClosed(); !slices.Equal(closed, wantClosed) {
				t.Errorf("closed the rooms of %v, want of %v", closed, wantClosed)
			}
			assertAnswer(t, s.readMeeting(t, s.tokenOf(t, viewer), id), http.StatusOK, `{
				"jsonapi": {"version": "1.1"},
				"data": {
					"type": "meetings",
					"id": "`+id+`",
					"attributes": {
						"name": null,
						"status": "ended",
						"limits": {"participants": 10, "minutes": 120},
						"created_at": "2126-11-14T10:00:00+00:00",
						"ended_at": "2126-11-14T10:47:30+00:00",
						"recorded": false,
						"language": null,
						"recording_state": null
					},
					"relationships": {
						"workspace": {"data": {"type": "workspaces", "id": "`+workspaceID+`"}},
						"creator": {"data": {"type": "users", "id": "7"}}
					},
					"links": {"self": "/api/v1/meetings/`+id+`"}
				}
			}`)
			assertAnswer(t, s.joinMeeting(t, s.tokenOf(t, viewer), id), http.StatusConflict, errorDocument("409", "The meeting has ended."))
		})
	}
}

func TestEndingAMeetingAnswers403ToAMemberWhoDidNotStartIt(t *testing.T) {
	t.Parallel()

	for name, ended := range map[string]bool{"while it is open": false, "when it has ended": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newStand(t)
			workspaceID := newWorkspaceID()
			s.monolith.memberWithoutLimitsHas(workspaceID, owner, ownersPermissions())
			// Another member who may host meetings, and so could have started one.
			s.monolith.memberWithoutLimitsHas(workspaceID, viewer, ownersPermissions())
			id := s.idOfMeetingStartedByOwner(t, workspaceID)
			if got := s.joinMeeting(t, s.tokenOf(t, viewer), id); got.status != http.StatusOK {
				t.Fatalf("join: got %d %s", got.status, got.body)
			}
			if ended {
				s.markEndedInTheDatabase(t, id)
			}

			got := s.endMeeting(t, s.tokenOf(t, viewer), id)

			assertAnswer(t, got, http.StatusForbidden, errorDocument("403", "Forbidden."))
			if closed := s.liveKit.idsOfRoomsClosed(); len(closed) != 0 {
				t.Errorf("closed %d rooms, want none", len(closed))
			}
			if !ended {
				s.assertStillOpen(t, id)
			}
		})
	}
}

func TestEndingAMeetingThatHasEndedAnswers409ToItsCreator(t *testing.T) {
	t.Parallel()
	s := newStand(t)
	workspaceID := newWorkspaceID()
	s.monolith.memberWithoutLimitsHas(workspaceID, owner, ownersPermissions())
	id := s.idOfMeetingStartedByOwner(t, workspaceID)
	if got := s.joinMeeting(t, s.tokenOf(t, owner), id); got.status != http.StatusOK {
		t.Fatalf("join: got %d %s", got.status, got.body)
	}
	s.clock.passes(time.Minute)
	assertNoContent(t, s.endMeeting(t, s.tokenOf(t, owner), id))
	s.clock.passes(time.Minute)

	got := s.endMeeting(t, s.tokenOf(t, owner), id)

	assertAnswer(t, got, http.StatusConflict, errorDocument("409", "The meeting has ended."))
	if closed := s.liveKit.idsOfRoomsClosed(); !slices.Equal(closed, []string{id}) {
		t.Errorf("closed the rooms of %v, want the meeting's room closed once", closed)
	}
	if _, endedAt := s.statusAndEndOf(t, id); endedAt != `"2126-11-14T10:01:00+00:00"` {
		t.Errorf("the meeting ended at %s, want the moment of its first end", endedAt)
	}
}

func TestEndingAMeetingAnswers404OutsideTheUsersReach(t *testing.T) {
	t.Parallel()

	notFound := errorDocument("404", "Not Found.")

	strangers := map[string]struct {
		ender       meeting.UserID
		isAMember   bool
		permissions []meeting.Permission
		ended       bool
	}{
		"someone who is not a member of its workspace":    {ender: stranger},
		"someone who is not a member, after it has ended": {ender: stranger, ended: true},
		"a member who holds no view":                      {ender: viewer, isAMember: true, permissions: []meeting.Permission{meeting.PermissionHostMeetings}},
		"its creator after leaving the workspace":         {ender: owner},
		"its creator after leaving it, when it has ended": {ender: owner, ended: true},
	}
	for name, c := range strangers {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newStand(t)
			workspaceID := newWorkspaceID()
			s.monolith.memberWithoutLimitsHas(workspaceID, owner, ownersPermissions())
			id := s.idOfMeetingStartedByOwner(t, workspaceID)
			if got := s.joinMeeting(t, s.tokenOf(t, owner), id); got.status != http.StatusOK {
				t.Fatalf("join: got %d %s", got.status, got.body)
			}
			if c.isAMember {
				s.monolith.memberWithoutLimitsHas(workspaceID, c.ender, c.permissions)
			} else {
				s.monolith.isNotAMember(workspaceID, c.ender)
			}
			s.letKeptAnswersExpire()
			if c.ended {
				s.markEndedInTheDatabase(t, id)
			}

			got := s.endMeeting(t, s.tokenOf(t, c.ender), id)

			assertAnswer(t, got, http.StatusNotFound, notFound)
			if closed := s.liveKit.idsOfRoomsClosed(); len(closed) != 0 {
				t.Errorf("closed %d rooms, want none", len(closed))
			}
			if !c.ended {
				s.monolith.memberWithoutLimitsHas(workspaceID, owner, ownersPermissions())
				s.letKeptAnswersExpire()
				s.assertStillOpen(t, id)
			}
		})
	}

	t.Run("its id in capitals, which no meeting has", func(t *testing.T) {
		t.Parallel()
		s := newStand(t)
		workspaceID := newWorkspaceID()
		s.monolith.memberWithoutLimitsHas(workspaceID, owner, ownersPermissions())
		id := s.idOfMeetingStartedByOwner(t, workspaceID)

		got := s.endMeeting(t, s.tokenOf(t, owner), strings.ToUpper(id))

		assertAnswer(t, got, http.StatusNotFound, notFound)
		s.assertStillOpen(t, id)
	})

	for name, missing := range map[string]string{
		"a meeting that does not exist": uuid.NewV7().String(),
		"an id that is not a UUID":      "the-meeting",
		"an id without its hyphens":     strings.ReplaceAll(uuid.NewV7().String(), "-", ""),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newStand(t)

			got := s.endMeeting(t, s.tokenOf(t, owner), missing)

			assertAnswer(t, got, http.StatusNotFound, notFound)
			if asked := s.monolith.timesAsked(); asked != 0 {
				t.Errorf("the monolith was asked %d times about a meeting that does not exist, want 0", asked)
			}
		})
	}
}

func TestEndingAMeetingAnswers503WhenTheMonolithDoesNotSay(t *testing.T) {
	t.Parallel()

	for name, failure := range monolithsAnswersThatLeaveTheAccessUnknown(t) {
		t.Run("the monolith "+name, func(t *testing.T) {
			t.Parallel()
			s := newStand(t)
			workspaceID := newWorkspaceID()
			s.monolith.memberWithoutLimitsHas(workspaceID, owner, ownersPermissions())
			id := s.idOfMeetingStartedByOwner(t, workspaceID)
			if got := s.joinMeeting(t, s.tokenOf(t, owner), id); got.status != http.StatusOK {
				t.Fatalf("join: got %d %s", got.status, got.body)
			}
			s.monolith.answersEveryCallWith(failure)
			s.letKeptAnswersExpire()

			got := s.endMeeting(t, s.tokenOf(t, owner), id)

			assertAnswer(t, got, http.StatusServiceUnavailable, errorDocument("503", "Service Unavailable."))
			if closed := s.liveKit.idsOfRoomsClosed(); len(closed) != 0 {
				t.Errorf("closed %d rooms, want none", len(closed))
			}
			s.monolith.answersEveryCallWith(nil)
			s.assertStillOpen(t, id)
		})
	}
}

func TestEndingAMeetingAnswers503AndLeavesItOpenWhileLiveKitDoesNotCloseItsRoom(t *testing.T) {
	t.Parallel()
	s := newStand(t)
	workspaceID := newWorkspaceID()
	s.monolith.memberHas(workspaceID, owner, ownersPermissions(), limitsOfTeam())
	id := s.idOfMeetingStartedByOwner(t, workspaceID)
	if got := s.joinMeeting(t, s.tokenOf(t, owner), id); got.status != http.StatusOK {
		t.Fatalf("join: got %d %s", got.status, got.body)
	}
	s.liveKit.isDown(true)

	got := s.endMeeting(t, s.tokenOf(t, owner), id)

	assertAnswer(t, got, http.StatusServiceUnavailable, errorDocument("503", "Service Unavailable."))
	s.assertStillOpen(t, id)

	s.liveKit.isDown(false)
	assertNoContent(t, s.endMeeting(t, s.tokenOf(t, owner), id))
	if status, _ := s.statusAndEndOf(t, id); status != "ended" {
		t.Errorf("the meeting is %s once LiveKit closed its room, want ended", status)
	}
}

func TestEndingAMeetingNobodyJoinedDoesNotNeedLiveKit(t *testing.T) {
	t.Parallel()
	s := newStand(t)
	workspaceID := newWorkspaceID()
	s.monolith.memberHas(workspaceID, owner, ownersPermissions(), limitsOfTeam())
	id := s.idOfMeetingStartedByOwner(t, workspaceID)
	s.liveKit.isDown(true)

	got := s.endMeeting(t, s.tokenOf(t, owner), id)

	assertNoContent(t, got)
}

func TestEndingAMeetingAnswers503WhileAJoinIsStillOpeningItsRoom(t *testing.T) {
	t.Parallel()
	s := newStandWaitingForAMeetingAtMost(t, 50*time.Millisecond)
	workspaceID := newWorkspaceID()
	s.monolith.memberHas(workspaceID, owner, ownersPermissions(), limitsOfTeam())
	s.monolith.memberHas(workspaceID, viewer, viewersPermissions(), limitsOfTeam())
	id := s.idOfMeetingStartedByOwner(t, workspaceID)

	// The end arrives while LiveKit is opening the room for the join.
	var end answer
	s.liveKit.whileOpening = func() { end = s.endMeeting(t, s.tokenOf(t, owner), id) }
	join := s.joinMeeting(t, s.tokenOf(t, viewer), id)

	assertAnswer(t, join, http.StatusOK, roomDocument(id, viewer))
	assertAnswer(t, end, http.StatusServiceUnavailable, errorDocument("503", "Service Unavailable."))
	s.assertStillOpen(t, id)

	s.liveKit.whileOpening = nil
	assertNoContent(t, s.endMeeting(t, s.tokenOf(t, owner), id))
	if closed := s.liveKit.idsOfRoomsClosed(); !slices.Equal(closed, []string{id}) {
		t.Errorf("closed the rooms of %v, want the room the join opened", closed)
	}
}

// The one test that runs a round on the database the tests share: a second one would end
// this one's meetings. It runs years before the other stands, so that its round finds none
// of their meetings out of time, and after today, so that a running Meet finds none of its
// own.
func TestARoundEndsTheMeetingsAtTheirLimitOfMinutesAndLeavesTheOthersOpen(t *testing.T) {
	t.Parallel()
	started := time.Date(2101, time.March, 3, 9, 0, 0, 0, time.UTC)
	s := newStandStartingAt(t, started, monolithAnswersWithin, meetingIsWaitedForAtMost)
	onTeam, onBusiness, unbounded := newWorkspaceID(), newWorkspaceID(), newWorkspaceID()
	s.monolith.memberHas(onTeam, owner, ownersPermissions(), limitsOfTeam())
	s.monolith.memberHas(onBusiness, owner, ownersPermissions(), meeting.Limits{Participants: 50, Minutes: 240})
	s.monolith.memberWithoutLimitsHas(unbounded, owner, ownersPermissions())
	ofTeam := s.idOfMeetingStartedByOwner(t, onTeam)
	ofBusiness := s.idOfMeetingStartedByOwner(t, onBusiness)
	ofNoLimits := s.idOfMeetingStartedByOwner(t, unbounded)
	neverJoined := s.idOfMeetingStartedByOwner(t, onTeam)
	for _, id := range []string{ofTeam, ofBusiness, ofNoLimits} {
		if got := s.joinMeeting(t, s.tokenOf(t, owner), id); got.status != http.StatusOK {
			t.Fatalf("join %s: got %d %s", id, got.status, got.body)
		}
	}

	s.clock.passes(120*time.Minute - time.Second)
	if err := s.ender.EndThoseOutOfTime(t.Context()); err != nil {
		t.Fatalf("the round a second before the limit: %v", err)
	}

	s.assertStillOpen(t, ofTeam)
	s.assertStillOpen(t, neverJoined)
	if closed := s.liveKit.idsOfRoomsClosed(); slices.Contains(closed, ofTeam) {
		t.Error("the room was closed a second before the limit")
	}

	s.clock.passes(time.Second)
	if err := s.ender.EndThoseOutOfTime(t.Context()); err != nil {
		t.Fatalf("the round at the limit: %v", err)
	}

	for name, id := range map[string]string{"the meeting of 120 minutes": ofTeam, "the meeting of 120 minutes nobody joined": neverJoined} {
		if status, endedAt := s.statusAndEndOf(t, id); status != "ended" || endedAt != `"2101-03-03T11:00:00+00:00"` {
			t.Errorf("%s is %s, ended at %s, want it ended at its limit", name, status, endedAt)
		}
	}
	s.assertStillOpen(t, ofBusiness)
	s.assertStillOpen(t, ofNoLimits)
	// A round also closes what earlier runs of this test left open at that hour.
	closed := s.liveKit.idsOfRoomsClosed()
	if !slices.Contains(closed, ofTeam) || slices.Contains(closed, ofBusiness) || slices.Contains(closed, ofNoLimits) || slices.Contains(closed, neverJoined) {
		t.Errorf("closed the rooms of %v, want of %s and of none of the test's others", closed, ofTeam)
	}
	assertAnswer(t, s.joinMeeting(t, s.tokenOf(t, owner), ofTeam), http.StatusConflict, errorDocument("409", "The meeting has ended."))
}

func TestARoundEndsAMeetingNobodyJoinedInAQuarterOfAnHour(t *testing.T) {
	t.Parallel()
	s := newStandWithTablesOfItsOwn(t)
	workspaceID := newWorkspaceID()
	s.monolith.memberWithoutLimitsHas(workspaceID, owner, ownersPermissions())
	recorded := meetingIDIn(t, s.startMeeting(t, s.tokenOf(t, owner), `{"workspace_id": "`+workspaceID+`", "recorded": true}`).body)
	joined := s.idOfMeetingStartedByOwner(t, workspaceID)
	if got := s.joinMeeting(t, s.tokenOf(t, owner), joined); got.status != http.StatusOK {
		t.Fatalf("join: got %d %s", got.status, got.body)
	}
	s.clock.passes(time.Minute)
	later := s.idOfMeetingStartedByOwner(t, workspaceID)
	s.clock.passes(14 * time.Minute)

	s.runOneRound(t)

	read := s.readMeeting(t, s.tokenOf(t, owner), recorded)
	if want := `"status":"ended"`; !strings.Contains(read.body, want) {
		t.Errorf("got %s, want it to have %s", read.body, want)
	}
	if want := `"recording_state":"empty"`; !strings.Contains(read.body, want) {
		t.Errorf("got %s, want it to have %s", read.body, want)
	}
	assertAnswer(t, s.joinMeeting(t, s.tokenOf(t, owner), recorded), http.StatusConflict, errorDocument("409", "The meeting has ended."))
	s.assertStillOpen(t, joined)
	s.assertStillOpen(t, later)
}

// runOneRound returns once a whole round is over: a tick is taken only after the round
// before it.
func (s *stand) runOneRound(t *testing.T) {
	t.Helper()

	ctx, stop := context.WithCancel(t.Context())
	ticks, stopped := make(chan time.Time), make(chan struct{})
	go func() {
		defer close(stopped)
		s.rounds.Run(ctx, ticks)
	}()
	ticks <- s.clock.Now()
	stop()
	<-stopped
}

// roomFinishedWebhook is LiveKit's webhook about a room that finished, as it writes one.
func roomFinishedWebhook(room string) []byte {
	return liveKitsWebhook("room_finished", room)
}

func liveKitsWebhook(event, room string) []byte {
	return []byte(`{"event":"` + event + `","room":{"sid":"RM_x7Kq2LmP9aBc","name":"` + room + `","emptyTimeout":300,` +
		`"creationTime":"4161060000","numParticipants":0},"id":"EV_p3Nf8QzT1uVw","createdAt":"4161067200"}`)
}

// signedByLiveKit signs a webhook's body as LiveKit does, by hand: a token signed with
// HS256 and the API secret, issued by the API key, good for five minutes of the real
// clock, carrying the body's SHA-256 in base64.
func signedByLiveKit(t *testing.T, body []byte) string {
	t.Helper()
	return webhookSignature(t, body, liveKitsAPISecret)
}

func webhookSignature(t *testing.T, body []byte, secret string) string {
	t.Helper()

	digest := sha256.Sum256(body)
	signed := encodeSegment(t, map[string]any{"alg": "HS256", "typ": "JWT"}) + "." + encodeSegment(t, map[string]any{
		"iss":    liveKitsAPIKey,
		"nbf":    time.Now().Add(-time.Minute).Unix(),
		"exp":    time.Now().Add(5 * time.Minute).Unix(),
		"sha256": base64.StdEncoding.EncodeToString(digest[:]),
	})
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(signed))
	return signed + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func assertWebhookTaken(t *testing.T, got answer) {
	t.Helper()

	if got.status != http.StatusOK || got.body != "" {
		t.Errorf("got %d %q, want 200 and no body", got.status, got.body)
	}
}

// meetingWithARoom is a meeting its owner started and joined.
func (s *stand) meetingWithARoom(t *testing.T) string {
	t.Helper()

	workspaceID := newWorkspaceID()
	s.monolith.memberHas(workspaceID, owner, ownersPermissions(), limitsOfTeam())
	id := s.idOfMeetingStartedByOwner(t, workspaceID)
	if got := s.joinMeeting(t, s.tokenOf(t, owner), id); got.status != http.StatusOK {
		t.Fatalf("join: got %d %s", got.status, got.body)
	}
	return id
}

func TestASignedWebhookOfAFinishedRoomEndsItsMeetingAndTheSameOneAgainChangesNothing(t *testing.T) {
	t.Parallel()
	s := newStand(t)
	id := s.meetingWithARoom(t)
	body := roomFinishedWebhook(id)
	s.clock.passes(33 * time.Minute)
	asked := s.monolith.timesAsked()

	got := s.tellOfLiveKit(t, signedByLiveKit(t, body), body)

	assertWebhookTaken(t, got)
	if again := s.monolith.timesAsked() - asked; again != 0 {
		t.Errorf("the monolith was asked %d times about a webhook, want 0", again)
	}
	if status, endedAt := s.statusAndEndOf(t, id); status != "ended" || endedAt != `"2126-11-14T10:33:00+00:00"` {
		t.Errorf("the meeting is %s, ended at %s, want it ended when the webhook came", status, endedAt)
	}
	assertAnswer(t, s.joinMeeting(t, s.tokenOf(t, owner), id), http.StatusConflict, errorDocument("409", "The meeting has ended."))

	s.clock.passes(time.Minute)
	got = s.tellOfLiveKit(t, signedByLiveKit(t, body), body)

	assertWebhookTaken(t, got)
	if _, endedAt := s.statusAndEndOf(t, id); endedAt != `"2126-11-14T10:33:00+00:00"` {
		t.Errorf("the meeting ended at %s after the second webhook, want the moment of the first", endedAt)
	}
	if closed := s.liveKit.idsOfRoomsClosed(); len(closed) != 0 {
		t.Errorf("closed %d rooms for a room that had finished, want none", len(closed))
	}
}

func TestASignedWebhookAfterTheCreatorsEndChangesNothing(t *testing.T) {
	t.Parallel()
	s := newStand(t)
	id := s.meetingWithARoom(t)
	s.clock.passes(time.Minute)
	assertNoContent(t, s.endMeeting(t, s.tokenOf(t, owner), id))
	s.clock.passes(time.Minute)
	body := roomFinishedWebhook(id)

	got := s.tellOfLiveKit(t, signedByLiveKit(t, body), body)

	assertWebhookTaken(t, got)
	if _, endedAt := s.statusAndEndOf(t, id); endedAt != `"2126-11-14T10:01:00+00:00"` {
		t.Errorf("the meeting ended at %s, want the moment its creator ended it", endedAt)
	}
}

func TestASignedWebhookThatIsNotAboutAMeetingsFinishedRoomIsIgnoredWith200(t *testing.T) {
	t.Parallel()

	const theMeetingsRoom = ""
	webhooks := map[string]struct{ event, room string }{
		"for a room no meeting has":         {"room_finished", uuid.NewV7().String()},
		"for a room named as no meeting is": {"room_finished", "a-room-someone-else-made"},
		"about a participant who left":      {"participant_left", theMeetingsRoom},
		"about the room having started":     {"room_started", theMeetingsRoom},
	}
	for name, c := range webhooks {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newStand(t)
			id := s.meetingWithARoom(t)
			room := c.room
			if room == theMeetingsRoom {
				room = id
			}
			body := liveKitsWebhook(c.event, room)

			got := s.tellOfLiveKit(t, signedByLiveKit(t, body), body)

			assertWebhookTaken(t, got)
			s.assertStillOpen(t, id)
		})
	}
}

func TestAWebhookLiveKitDidNotSignAnswers401AndEndsNothing(t *testing.T) {
	t.Parallel()

	signatures := map[string]func(t *testing.T, s *stand, body []byte) string{
		"without a signature": func(*testing.T, *stand, []byte) string { return "" },
		"signed with another secret": func(t *testing.T, _ *stand, body []byte) string {
			t.Helper()
			return webhookSignature(t, body, "another-secret-of-32-bytes-for-tests")
		},
		"signed for another body": func(t *testing.T, _ *stand, _ []byte) string {
			t.Helper()
			return signedByLiveKit(t, roomFinishedWebhook(uuid.NewV7().String()))
		},
		"carrying a member's access token instead": func(t *testing.T, s *stand, _ []byte) string {
			t.Helper()
			return s.tokenOf(t, owner)
		},
	}
	for name, signatureFor := range signatures {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newStand(t)
			id := s.meetingWithARoom(t)
			body := roomFinishedWebhook(id)

			got := s.tellOfLiveKit(t, signatureFor(t, s, body), body)

			assertAnswer(t, got, http.StatusUnauthorized, errorDocument("401", "Unauthorized."))
			s.assertStillOpen(t, id)
		})
	}

	t.Run("signed by LiveKit, and sent with a member's cookie too", func(t *testing.T) {
		t.Parallel()
		s := newStand(t)
		id := s.meetingWithARoom(t)
		body := roomFinishedWebhook(id)

		got := s.do(t, call{
			method: http.MethodPost, path: "/internal/v1/livekit/webhook", body: string(body),
			accessToken: "not-a-token", header: http.Header{"Authorization": {signedByLiveKit(t, body)}},
		})

		assertWebhookTaken(t, got)
		if status, _ := s.statusAndEndOf(t, id); status != "ended" {
			t.Errorf("the meeting is %s, want ended: the webhook is checked by its signature, not by a cookie", status)
		}
	})
}

func TestAWebhookLiveKitSignedThatCannotBeReadAnswers400(t *testing.T) {
	t.Parallel()

	for name, body := range map[string][]byte{"that is not JSON": []byte(`room_finished`), "without a body": {}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newStand(t)

			got := s.tellOfLiveKit(t, signedByLiveKit(t, body), body)

			assertAnswer(t, got, http.StatusBadRequest, errorDocument("400", "Bad Request."))
		})
	}
}

func TestAWebhookTooLargeToBeOneAnswers413(t *testing.T) {
	t.Parallel()
	s := newStand(t)
	body := []byte(`{"event":"room_finished","padding":"` + strings.Repeat("x", 1<<20) + `"}`)

	got := s.tellOfLiveKit(t, signedByLiveKit(t, body), body)

	assertAnswer(t, got, http.StatusRequestEntityTooLarge, errorDocument("413", "Content Too Large."))
}
