package httpapi_test

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"regexp"
	"strings"
	"testing"
	"time"
	"uuid"

	"github.com/nikitasomik/go-meet-service/internal/meeting"
	"github.com/nikitasomik/go-meet-service/internal/monolithtest"
)

const (
	owner    = meeting.UserID(7)
	viewer   = meeting.UserID(8)
	stranger = meeting.UserID(9)
)

func ownersPermissions() []meeting.Permission {
	return []meeting.Permission{meeting.PermissionView, "manage_workspace", "work_on_tasks", "delete_tasks", "manage_billing", meeting.PermissionHostMeetings}
}

func viewersPermissions() []meeting.Permission {
	return []meeting.Permission{meeting.PermissionView}
}

func limitsOfTeam() meeting.Limits {
	return meeting.Limits{Participants: 10, Minutes: 120}
}

// newWorkspaceID is a workspace of the test's own, as the monolith names one (UUIDv7), so
// that tests running side by side on one database do not meet.
func newWorkspaceID() string {
	return uuid.NewV7().String()
}

func TestStartingAMeetingAnswers201WithTheMeetingOpenAndItsLimitsFixed(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		limits        meeting.Limits
		withoutLimits bool
		wantLimits    string
	}{
		"on a plan with limits": {limits: limitsOfTeam(), wantLimits: `{"participants": 10, "minutes": 120}`},
		"while limits are off":  {withoutLimits: true, wantLimits: `null`},
		"on the limits of Free": {limits: meeting.Limits{Participants: 3, Minutes: 40}, wantLimits: `{"participants": 3, "minutes": 40}`},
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

			got := s.startMeeting(t, s.tokenOf(t, owner), `{"workspace_id": "`+workspaceID+`"}`)

			id := meetingIDIn(t, got.body)
			assertAnswer(t, got, http.StatusCreated, `{
				"jsonapi": {"version": "1.1"},
				"data": {
					"type": "meetings",
					"id": "`+id+`",
					"attributes": {"name": null, "status": "open", "limits": `+c.wantLimits+`, "created_at": "2126-11-14T10:00:00+00:00", "ended_at": null, "recorded": false, "language": null, "recording_state": null},
					"relationships": {
						"workspace": {"data": {"type": "workspaces", "id": "`+workspaceID+`"}},
						"creator": {"data": {"type": "users", "id": "7"}}
					},
					"links": {"self": "/api/v1/meetings/`+id+`"}
				}
			}`)
			if location := got.header.Get("Location"); location != "/api/v1/meetings/"+id {
				t.Errorf("got Location %q, want /api/v1/meetings/%s", location, id)
			}
			if !regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`).MatchString(id) {
				t.Errorf("got id %q, want a UUIDv7", id)
			}
			if asked := s.monolith.timesAsked(); asked != 1 {
				t.Errorf("the monolith was asked %d times, want once", asked)
			}
		})
	}
}

func TestStartingAMeetingIgnoresFieldsItDoesNotKnow(t *testing.T) {
	t.Parallel()
	s := newStand(t)
	workspaceID := newWorkspaceID()
	s.monolith.memberWithoutLimitsHas(workspaceID, owner, ownersPermissions())

	got := s.startMeeting(t, s.tokenOf(t, owner), `{"workspace_id": "`+workspaceID+`", "creator_id": 1, "status": "ended"}`)

	if got.status != http.StatusCreated {
		t.Fatalf("got %d %s, want 201", got.status, got.body)
	}
	if !strings.Contains(got.body, `"status":"open"`) || !strings.Contains(got.body, `"id":"7"`) {
		t.Errorf("got %s, want an open meeting created by user 7", got.body)
	}
}

func TestStartingAMeetingAnswers403ToAMemberWithoutHostMeetings(t *testing.T) {
	t.Parallel()
	s := newStand(t)
	workspaceID := newWorkspaceID()
	s.monolith.memberHas(workspaceID, viewer, viewersPermissions(), limitsOfTeam())

	got := s.startMeeting(t, s.tokenOf(t, viewer), `{"workspace_id": "`+workspaceID+`"}`)

	assertAnswer(t, got, http.StatusForbidden, errorDocument("403", "Forbidden."))
}

func TestStartingAMeetingAnswers404OutsideTheUsersReach(t *testing.T) {
	t.Parallel()

	t.Run("someone who is not a member, or no such workspace", func(t *testing.T) {
		t.Parallel()
		s := newStand(t)
		workspaceID := newWorkspaceID()
		s.monolith.memberWithoutLimitsHas(workspaceID, owner, ownersPermissions())

		got := s.startMeeting(t, s.tokenOf(t, stranger), `{"workspace_id": "`+workspaceID+`"}`)

		assertAnswer(t, got, http.StatusNotFound, errorDocument("404", "Not Found."))
	})

	for name, id := range map[string]string{
		"a UUID of another version":    uuid.NewV4().String(),
		"version 7 of another variant": "019a7c2e-5b1d-7c3a-0f4e-2a6b8c0d1e2f",
	} {
		t.Run(name+", which no workspace of the monolith has, without asking it", func(t *testing.T) {
			t.Parallel()
			s := newStand(t)

			got := s.startMeeting(t, s.tokenOf(t, owner), `{"workspace_id": "`+id+`"}`)

			assertAnswer(t, got, http.StatusNotFound, errorDocument("404", "Not Found."))
			if asked := s.monolith.timesAsked(); asked != 0 {
				t.Errorf("the monolith was asked %d times, want 0", asked)
			}
		})
	}
}

func TestTheMeetingEndpointsAnswer401WithoutAGoodAccessToken(t *testing.T) {
	t.Parallel()

	workspaceID := newWorkspaceID()
	endpoints := map[string]call{
		"starting": {method: http.MethodPost, path: "/api/v1/meetings", contentType: "application/json", body: `{"workspace_id": "` + workspaceID + `"}`},
		"listing":  {method: http.MethodGet, path: "/api/v1/meetings?filter[workspace_id]=" + workspaceID},
		"reading":  {method: http.MethodGet, path: "/api/v1/meetings/" + uuid.NewV7().String()},
		"joining":  {method: http.MethodPost, path: "/api/v1/meetings/" + uuid.NewV7().String() + "/join"},
		"ending":   {method: http.MethodPost, path: "/api/v1/meetings/" + uuid.NewV7().String() + "/end"},
		// Who the caller is comes before what they sent.
		"listing with an empty filter":          {method: http.MethodGet, path: "/api/v1/meetings?filter[workspace_id]="},
		"starting with a body that is not JSON": {method: http.MethodPost, path: "/api/v1/meetings", contentType: "text/plain", body: `workspace`},
	}
	tokens := map[string]func(t *testing.T, s *stand) call{
		"no cookie": func(t *testing.T, _ *stand) call {
			t.Helper()
			return call{}
		},
		"an expired token": func(t *testing.T, s *stand) call {
			t.Helper()
			return call{accessToken: signRS256(t, s.signingKey, map[string]any{"sub": "7", "exp": s.startedAt.Add(-time.Second).Unix()})}
		},
		"a token signed with another key": func(t *testing.T, s *stand) call {
			t.Helper()
			return call{accessToken: signRS256(t, newSigningKey(t), map[string]any{"sub": "7", "exp": s.startedAt.Add(5 * time.Minute).Unix()})}
		},
		"a token that never expires": func(t *testing.T, s *stand) call {
			t.Helper()
			return call{accessToken: signRS256(t, s.signingKey, map[string]any{"sub": "7"})}
		},
		"a token signed with HS256, the public key as its secret": func(t *testing.T, s *stand) call {
			t.Helper()
			return call{accessToken: signHS256WithThePublicKey(t, s, map[string]any{"sub": "7", "exp": s.startedAt.Add(5 * time.Minute).Unix()})}
		},
		"an unsigned token": func(t *testing.T, s *stand) call {
			t.Helper()
			claims := encodeSegment(t, map[string]any{"sub": "7", "exp": s.startedAt.Add(5 * time.Minute).Unix()})
			return call{accessToken: encodeSegment(t, map[string]any{"typ": "JWT", "alg": "none"}) + "." + claims + "."}
		},
		"a token that names no user": func(t *testing.T, s *stand) call {
			t.Helper()
			return call{accessToken: signRS256(t, s.signingKey, map[string]any{"exp": s.startedAt.Add(5 * time.Minute).Unix()})}
		},
		"a token whose user is not a number": func(t *testing.T, s *stand) call {
			t.Helper()
			return call{accessToken: signRS256(t, s.signingKey, map[string]any{"sub": "müller@example.com", "exp": s.startedAt.Add(5 * time.Minute).Unix()})}
		},
		"a token of user zero": func(t *testing.T, s *stand) call {
			t.Helper()
			return call{accessToken: signRS256(t, s.signingKey, map[string]any{"sub": "0", "exp": s.startedAt.Add(5 * time.Minute).Unix()})}
		},
		"a token of a negative user": func(t *testing.T, s *stand) call {
			t.Helper()
			return call{accessToken: signRS256(t, s.signingKey, map[string]any{"sub": "-7", "exp": s.startedAt.Add(5 * time.Minute).Unix()})}
		},
		"something that is not a token": func(t *testing.T, _ *stand) call {
			t.Helper()
			return call{accessToken: "not-a-token"}
		},
		"a good token in the Authorization header instead of the cookie": func(t *testing.T, s *stand) call {
			t.Helper()
			return call{header: http.Header{"Authorization": {"Bearer " + s.tokenOf(t, owner)}}}
		},
	}
	for endpointName, endpoint := range endpoints {
		for tokenName, tokenFor := range tokens {
			t.Run(endpointName+" with "+tokenName, func(t *testing.T) {
				t.Parallel()
				s := newStand(t)
				s.monolith.memberWithoutLimitsHas(workspaceID, owner, ownersPermissions())

				request := endpoint
				credentials := tokenFor(t, s)
				request.accessToken, request.header = credentials.accessToken, credentials.header
				got := s.do(t, request)

				assertAnswer(t, got, http.StatusUnauthorized, errorDocument("401", "Unauthorized."))
				if asked := s.monolith.timesAsked(); asked != 0 {
					t.Errorf("the monolith was asked %d times, want 0", asked)
				}
			})
		}
	}
}

func TestStartingAMeetingAnswers422ToAWorkspaceIDThatIsNotOne(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		body       string
		wantDetail string
	}{
		"missing":                    {`{}`, "This value should not be blank."},
		"null":                       {`{"workspace_id": null}`, "This value should not be blank."},
		"empty":                      {`{"workspace_id": ""}`, "This value should not be blank."},
		"not a UUID":                 {`{"workspace_id": "the-workspace"}`, "This value is not a valid UUID."},
		"a UUID cut short":           {`{"workspace_id": "019a7c2e-5b1d-7c3a-9f4e-2a6b8c0d1e"}`, "This value is not a valid UUID."},
		"a UUID without its hyphens": {`{"workspace_id": "019a7c2e5b1d7c3a9f4e2a6b8c0d1e2f"}`, "This value is not a valid UUID."},
		"a UUID in braces":           {`{"workspace_id": "{019a7c2e-5b1d-7c3a-9f4e-2a6b8c0d1e2f}"}`, "This value is not a valid UUID."},
		"a UUID with spaces around":  {`{"workspace_id": " 019a7c2e-5b1d-7c3a-9f4e-2a6b8c0d1e2f "}`, "This value is not a valid UUID."},
		"a number":                   {`{"workspace_id": 7}`, "This value should be of type string."},
		"a list":                     {`{"workspace_id": ["019a7c2e-5b1d-7c3a-9f4e-2a6b8c0d1e2f"]}`, "This value should be of type string."},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newStand(t)

			got := s.startMeeting(t, s.tokenOf(t, owner), c.body)

			assertAnswer(t, got, http.StatusUnprocessableEntity, `{
				"jsonapi": {"version": "1.1"},
				"errors": [{"status": "422", "detail": "`+c.wantDetail+`", "source": {"pointer": "/workspace_id"}}]
			}`)
			if asked := s.monolith.timesAsked(); asked != 0 {
				t.Errorf("the monolith was asked %d times, want 0", asked)
			}
		})
	}
}

func TestStartingAMeetingAnswers400ToABodyThatIsNotAJSONObject(t *testing.T) {
	t.Parallel()

	bodies := map[string]string{
		"nothing":     ``,
		"cut short":   `{"workspace_id": "019a7c2e-5b1d-`,
		"a list":      `["019a7c2e-5b1d-7c3a-9f4e-2a6b8c0d1e2f"]`,
		"a string":    `"019a7c2e-5b1d-7c3a-9f4e-2a6b8c0d1e2f"`,
		"null":        `null`,
		"two objects": `{"workspace_id": "019a7c2e-5b1d-7c3a-9f4e-2a6b8c0d1e2f"}{}`,
	}
	for name, body := range bodies {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newStand(t)

			got := s.startMeeting(t, s.tokenOf(t, owner), body)

			assertAnswer(t, got, http.StatusBadRequest, errorDocument("400", "Bad Request."))
		})
	}
}

func TestStartingAMeetingAnswers415ToABodyNotSentAsJSON(t *testing.T) {
	t.Parallel()

	workspaceID := newWorkspaceID()
	for name, contentType := range map[string]string{
		"a form":          "application/x-www-form-urlencoded",
		"a JSON:API body": "application/vnd.api+json",
		"no content type": "",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newStand(t)
			s.monolith.memberWithoutLimitsHas(workspaceID, owner, ownersPermissions())

			got := s.do(t, call{
				method: http.MethodPost, path: "/api/v1/meetings", contentType: contentType,
				body: `{"workspace_id": "` + workspaceID + `"}`, accessToken: s.tokenOf(t, owner),
			})

			assertAnswer(t, got, http.StatusUnsupportedMediaType, `{
				"jsonapi": {"version": "1.1"},
				"errors": [{"status": "415", "detail": "The request body must be sent as application/json.", "source": {"header": "Content-Type"}}]
			}`)
		})
	}
}

func TestStartingAMeetingTakesJSONWithACharset(t *testing.T) {
	t.Parallel()
	s := newStand(t)
	workspaceID := newWorkspaceID()
	s.monolith.memberWithoutLimitsHas(workspaceID, owner, ownersPermissions())

	got := s.do(t, call{
		method: http.MethodPost, path: "/api/v1/meetings", contentType: "application/json; charset=utf-8",
		body: `{"workspace_id": "` + workspaceID + `"}`, accessToken: s.tokenOf(t, owner),
	})

	if got.status != http.StatusCreated {
		t.Errorf("got %d %s, want 201", got.status, got.body)
	}
}

func TestStartingAMeetingAnswers413ToABodyTooLargeToBeOne(t *testing.T) {
	t.Parallel()
	s := newStand(t)

	got := s.startMeeting(t, s.tokenOf(t, owner), `{"workspace_id": "`+strings.Repeat("7", 1<<20)+`"}`)

	assertAnswer(t, got, http.StatusRequestEntityTooLarge, errorDocument("413", "Content Too Large."))
}

// monolithsAnswersThatLeaveTheAccessUnknown are the monolith's refusal of Meet's own service
// token, as the monolith answers it, and the ways a misbehaving monolith fails to say what a
// member may do.
func monolithsAnswersThatLeaveTheAccessUnknown(t *testing.T) map[string]http.HandlerFunc {
	t.Helper()

	answers := map[string]http.HandlerFunc{"refuses Meet's service token": monolithtest.SampleOf(t, monolithtest.ServiceTokenRefused).ServeHTTP}
	for name, misbehaviour := range monolithsMisbehaviours() {
		answers[name] = misbehaviour
	}
	return answers
}

// monolithsMisbehaviours are the ways a misbehaving monolith fails to say what a member may do.
func monolithsMisbehaviours() map[string]http.HandlerFunc {
	return map[string]http.HandlerFunc{
		"answers 500":                        func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusInternalServerError) },
		"answers something that is not JSON": answering(`<html>maintenance</html>`),
		"answers without permissions":        answering(`{"limits": null}`),
		"answers limits of nothing":          answering(`{"permissions": ["view", "host_meetings"], "limits": {"participants": 0, "minutes": 0}}`),
	}
}

func TestStartingAMeetingAnswers503WhenTheMonolithDoesNotSay(t *testing.T) {
	t.Parallel()

	for name, failure := range monolithsAnswersThatLeaveTheAccessUnknown(t) {
		t.Run("the monolith "+name, func(t *testing.T) {
			t.Parallel()
			s := newStand(t)
			s.monolith.answersEveryCallWith(failure)

			got := s.startMeeting(t, s.tokenOf(t, owner), `{"workspace_id": "`+newWorkspaceID()+`"}`)

			assertAnswer(t, got, http.StatusServiceUnavailable, errorDocument("503", "Service Unavailable."))
		})
	}

	t.Run("the monolith is silent past the timeout", func(t *testing.T) {
		t.Parallel()
		s := newStandWithMonolithAnsweringWithin(t, 50*time.Millisecond)
		s.monolith.answersEveryCallWith(func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() })

		got := s.startMeeting(t, s.tokenOf(t, owner), `{"workspace_id": "`+newWorkspaceID()+`"}`)

		assertAnswer(t, got, http.StatusServiceUnavailable, errorDocument("503", "Service Unavailable."))
	})

	t.Run("the monolith is down", func(t *testing.T) {
		t.Parallel()
		s := newStand(t)
		s.monolith.server.Close()

		got := s.startMeeting(t, s.tokenOf(t, owner), `{"workspace_id": "`+newWorkspaceID()+`"}`)

		assertAnswer(t, got, http.StatusServiceUnavailable, errorDocument("503", "Service Unavailable."))
	})
}

func TestReadingAMeetingAnswers200ToAMemberOfItsWorkspace(t *testing.T) {
	t.Parallel()
	s := newStand(t)
	workspaceID := newWorkspaceID()
	s.monolith.memberHas(workspaceID, owner, ownersPermissions(), limitsOfTeam())
	s.monolith.memberHas(workspaceID, viewer, viewersPermissions(), limitsOfTeam())
	id := s.idOfMeetingStartedByOwner(t, workspaceID)

	want := `{
		"jsonapi": {"version": "1.1"},
		"data": {
			"type": "meetings",
			"id": "` + id + `",
			"attributes": {"name": null, "status": "open", "limits": {"participants": 10, "minutes": 120}, "created_at": "2126-11-14T10:00:00+00:00", "ended_at": null, "recorded": false, "language": null, "recording_state": null},
			"relationships": {
				"workspace": {"data": {"type": "workspaces", "id": "` + workspaceID + `"}},
				"creator": {"data": {"type": "users", "id": "7"}}
			},
			"links": {"self": "/api/v1/meetings/` + id + `"}
		}
	}`
	for name, reader := range map[string]meeting.UserID{"its creator": owner, "a viewer": viewer} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got := s.readMeeting(t, s.tokenOf(t, reader), id)

			assertAnswer(t, got, http.StatusOK, want)
		})
	}

}

func TestReadingAMeetingKeepsTheLimitsItStartedWith(t *testing.T) {
	t.Parallel()
	s := newStand(t)
	workspaceID := newWorkspaceID()
	s.monolith.memberWithoutLimitsHas(workspaceID, owner, ownersPermissions())
	id := s.idOfMeetingStartedByOwner(t, workspaceID)
	s.monolith.memberHas(workspaceID, owner, ownersPermissions(), limitsOfTeam())

	got := s.readMeeting(t, s.tokenOf(t, owner), id)

	if got.status != http.StatusOK || !strings.Contains(got.body, `"limits":null`) {
		t.Errorf("got %d %s, want 200 with no limits", got.status, got.body)
	}
}

func TestReadingAMeetingAnswers404OutsideTheUsersReach(t *testing.T) {
	t.Parallel()

	notFound := errorDocument("404", "Not Found.")

	t.Run("someone who is not a member of its workspace", func(t *testing.T) {
		t.Parallel()
		s := newStand(t)
		workspaceID := newWorkspaceID()
		s.monolith.memberWithoutLimitsHas(workspaceID, owner, ownersPermissions())
		id := s.idOfMeetingStartedByOwner(t, workspaceID)

		got := s.readMeeting(t, s.tokenOf(t, stranger), id)

		assertAnswer(t, got, http.StatusNotFound, notFound)
	})

	t.Run("its creator after leaving the workspace", func(t *testing.T) {
		t.Parallel()
		s := newStand(t)
		workspaceID := newWorkspaceID()
		s.monolith.memberWithoutLimitsHas(workspaceID, owner, ownersPermissions())
		id := s.idOfMeetingStartedByOwner(t, workspaceID)
		s.monolith.isNotAMember(workspaceID, owner)
		s.letKeptAnswersExpire()

		got := s.readMeeting(t, s.tokenOf(t, owner), id)

		assertAnswer(t, got, http.StatusNotFound, notFound)
	})

	t.Run("its id in capitals, which no meeting has", func(t *testing.T) {
		t.Parallel()
		s := newStand(t)
		workspaceID := newWorkspaceID()
		s.monolith.memberWithoutLimitsHas(workspaceID, owner, ownersPermissions())
		id := s.idOfMeetingStartedByOwner(t, workspaceID)

		got := s.readMeeting(t, s.tokenOf(t, owner), strings.ToUpper(id))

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

			got := s.readMeeting(t, s.tokenOf(t, owner), missing)

			assertAnswer(t, got, http.StatusNotFound, notFound)
			if asked := s.monolith.timesAsked(); asked != 0 {
				t.Errorf("the monolith was asked %d times about a meeting that does not exist, want 0", asked)
			}
		})
	}
}

func TestReadingAMeetingAnswers503WhenTheMonolithDoesNotSay(t *testing.T) {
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

			got := s.readMeeting(t, s.tokenOf(t, owner), id)

			assertAnswer(t, got, http.StatusServiceUnavailable, errorDocument("503", "Service Unavailable."))
		})
	}
}

func TestAPathTheAPIDoesNotHaveAnswers404AsJSONAPI(t *testing.T) {
	t.Parallel()

	for name, path := range map[string]string{
		"an unknown path":        "/api/v1/conferences",
		"a path below a meeting": "/api/v1/meetings/" + uuid.NewV7().String() + "/recording",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newStand(t)

			got := s.do(t, call{method: http.MethodGet, path: path, accessToken: s.tokenOf(t, owner)})

			assertAnswer(t, got, http.StatusNotFound, errorDocument("404", "Not Found."))
		})
	}
}

func TestAMethodAPathDoesNotTakeAnswers405AndNamesTheOneItTakes(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		request   call
		wantAllow string
	}{
		"deleting the list":  {call{method: http.MethodDelete, path: "/api/v1/meetings"}, "GET, POST"},
		"deleting a meeting": {call{method: http.MethodDelete, path: "/api/v1/meetings/" + uuid.NewV7().String()}, "GET"},
		"reading a join":     {call{method: http.MethodGet, path: "/api/v1/meetings/" + uuid.NewV7().String() + "/join"}, "POST"},
		"reading an end":     {call{method: http.MethodGet, path: "/api/v1/meetings/" + uuid.NewV7().String() + "/end"}, "POST"},
		"deleting an end":    {call{method: http.MethodDelete, path: "/api/v1/meetings/" + uuid.NewV7().String() + "/end"}, "POST"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newStand(t)

			got := s.do(t, c.request)

			assertAnswer(t, got, http.StatusMethodNotAllowed, errorDocument("405", "Method Not Allowed."))
			if allow := got.header.Get("Allow"); allow != c.wantAllow {
				t.Errorf("got Allow %q, want %q", allow, c.wantAllow)
			}
		})
	}
}

func meetingIDIn(t *testing.T, body string) string {
	t.Helper()

	var document struct {
		Data struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(body), &document); err != nil {
		t.Fatalf("got a body that is not a document: %q", body)
	}
	return document.Data.ID
}

// signHS256WithThePublicKey forges a token the way the algorithm confusion attack does:
// signed with HMAC, with the public key's PEM as the secret.
func signHS256WithThePublicKey(t *testing.T, s *stand, claims map[string]any) string {
	t.Helper()

	der, err := x509.MarshalPKIXPublicKey(&s.signingKey.PublicKey)
	if err != nil {
		t.Fatalf("encode the public key: %v", err)
	}
	secret := pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der})

	signed := encodeSegment(t, map[string]any{"typ": "JWT", "alg": "HS256"}) + "." + encodeSegment(t, claims)
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte(signed))
	return signed + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}
