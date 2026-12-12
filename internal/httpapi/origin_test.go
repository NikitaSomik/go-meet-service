package httpapi_test

import (
	"net/http"
	"testing"
)

const foreignOriginRefused = `{
	"jsonapi": {"version": "1.1"},
	"errors": [{"status": "403", "detail": "Forbidden.", "source": {"header": "Origin"}}]
}`

func foreignOrigins() map[string]string {
	return map[string]string{
		"another site":                       "https://evil.example.com",
		"the application's host over http":   "http://app.example.com",
		"the application's host on a port":   "https://app.example.com:8443",
		"a subdomain of the application":     "https://meet.app.example.com",
		"an opaque origin":                   "null",
		"the application's origin with path": "https://app.example.com/",
	}
}

func fromOrigin(origin string) http.Header {
	return http.Header{"Origin": {origin}}
}

func TestABrowsersPostFromAnotherOriginAnswers403AndAsksTheMonolithNothing(t *testing.T) {
	t.Parallel()

	for name, origin := range foreignOrigins() {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newStand(t)
			workspaceID := newWorkspaceID()
			s.monolith.memberWithoutLimitsHas(workspaceID, owner, ownersPermissions())
			id := s.idOfMeetingStartedByOwner(t, workspaceID)
			s.letKeptAnswersExpire()
			token := s.tokenOf(t, owner)
			asked := s.monolith.timesAsked()

			for _, c := range []call{
				{method: http.MethodPost, path: "/api/v1/meetings", contentType: "application/json", body: `{"workspace_id": "` + workspaceID + `"}`},
				{method: http.MethodPost, path: "/api/v1/meetings/" + id + "/join"},
				{method: http.MethodPost, path: "/api/v1/meetings/" + id + "/end"},
			} {
				c.accessToken, c.header = token, fromOrigin(origin)
				assertAnswer(t, s.do(t, c), http.StatusForbidden, foreignOriginRefused)
			}

			if again := s.monolith.timesAsked() - asked; again != 0 {
				t.Errorf("the monolith was asked %d times, want none", again)
			}
			if rooms := s.liveKit.roomsOpened(); len(rooms) != 0 {
				t.Errorf("%d rooms were opened, want none", len(rooms))
			}
			s.assertStillOpen(t, id)
		})
	}
}

func TestABrowsersPostFromTheApplicationsOriginOrWithoutOneGoesOn(t *testing.T) {
	t.Parallel()

	for name, header := range map[string]http.Header{
		"from the application's origin": fromOrigin(applicationOrigin),
		"without an origin":             {},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newStand(t)
			workspaceID := newWorkspaceID()
			s.monolith.memberWithoutLimitsHas(workspaceID, owner, ownersPermissions())
			token := s.tokenOf(t, owner)

			started := s.do(t, call{
				method: http.MethodPost, path: "/api/v1/meetings", contentType: "application/json",
				body: `{"workspace_id": "` + workspaceID + `"}`, accessToken: token, header: header,
			})
			if started.status != http.StatusCreated {
				t.Fatalf("start: got %d %s, want 201", started.status, started.body)
			}
			id := meetingIDIn(t, started.body)

			joined := s.do(t, call{method: http.MethodPost, path: "/api/v1/meetings/" + id + "/join", accessToken: token, header: header})
			assertAnswer(t, joined, http.StatusOK, roomDocument(id, owner))

			ended := s.do(t, call{method: http.MethodPost, path: "/api/v1/meetings/" + id + "/end", accessToken: token, header: header})
			assertNoContent(t, ended)
		})
	}
}

func TestAReadFromAnotherOriginIsNotCheckedForIt(t *testing.T) {
	t.Parallel()
	s := newStand(t)
	workspaceID := newWorkspaceID()
	s.monolith.memberWithoutLimitsHas(workspaceID, owner, ownersPermissions())
	id := s.idOfMeetingStartedByOwner(t, workspaceID)

	got := s.do(t, call{
		method: http.MethodGet, path: "/api/v1/meetings/" + id, accessToken: s.tokenOf(t, owner),
		header: fromOrigin("https://evil.example.com"),
	})

	if got.status != http.StatusOK {
		t.Errorf("got %d %s, want 200", got.status, got.body)
	}
}

func TestLiveKitsWebhookIsNotCheckedForAnOrigin(t *testing.T) {
	t.Parallel()
	s := newStand(t)
	id := s.meetingWithARoom(t)
	body := roomFinishedWebhook(id)

	got := s.do(t, call{
		method: http.MethodPost, path: "/internal/v1/livekit/webhook", contentType: "application/webhook+json", body: string(body),
		header: http.Header{"Authorization": {signedByLiveKit(t, body)}, "Origin": {"https://evil.example.com"}},
	})

	assertWebhookTaken(t, got)
	if status, _ := s.statusAndEndOf(t, id); status != "ended" {
		t.Errorf("the meeting is %s, want it ended by the webhook", status)
	}
}
