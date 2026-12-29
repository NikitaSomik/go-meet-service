package httpapi_test

import (
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nikitasomik/go-meet-service/internal/meeting"
)

func (s *stand) listMeetings(t *testing.T, accessToken, query string) answer {
	t.Helper()
	return s.do(t, call{method: http.MethodGet, path: "/api/v1/meetings?" + query, accessToken: accessToken})
}

// listed reads the names of the meetings in a list, and its total.
func listed(t *testing.T, got answer) (names []string, total int) {
	t.Helper()

	var document struct {
		Data []struct {
			Attributes struct {
				Name string `json:"name"`
			} `json:"attributes"`
		} `json:"data"`
		Meta struct {
			Page struct {
				Total int `json:"total"`
			} `json:"page"`
		} `json:"meta"`
	}
	if err := json.Unmarshal([]byte(got.body), &document); err != nil || got.status != http.StatusOK {
		t.Fatalf("got %d %s, want 200 and a list", got.status, got.body)
	}
	for _, item := range document.Data {
		names = append(names, item.Attributes.Name)
	}
	return names, document.Meta.Page.Total
}

func TestListingMeetingsAnswers200WithThePageItsLinksAndTheTotal(t *testing.T) {
	t.Parallel()
	s := newStand(t)
	workspaceID := newWorkspaceID()
	s.monolith.memberHas(workspaceID, owner, ownersPermissions(), limitsOfTeam())
	s.monolith.memberHas(workspaceID, viewer, viewersPermissions(), limitsOfTeam())
	token := s.tokenOf(t, owner)
	s.startMeeting(t, token, `{"workspace_id": "`+workspaceID+`", "name": "Planning"}`)
	s.clock.passes(time.Minute)
	id := meetingIDIn(t, s.startMeeting(t, token, `{"workspace_id": "`+workspaceID+`", "name": "Weekly sync", "recorded": true, "language": "uk"}`).body)
	s.clock.passes(time.Minute)
	s.startMeeting(t, token, `{"workspace_id": "`+workspaceID+`"}`)

	page := func(number string) string {
		return `/api/v1/meetings?filter[workspace_id]=` + workspaceID + `&filter[status]=open&page[number]=` + number + `&page[size]=1`
	}
	want := `{
		"jsonapi": {"version": "1.1"},
		"links": {"first": "` + page("1") + `", "last": "` + page("3") + `", "prev": "` + page("1") + `", "next": "` + page("3") + `"},
		"data": [{
			"type": "meetings",
			"id": "` + id + `",
			"attributes": {"name": "Weekly sync", "status": "open", "limits": {"participants": 10, "minutes": 120}, "created_at": "2126-11-14T10:01:00+00:00", "ended_at": null, "recorded": true, "language": "uk", "recording_state": "recording"},
			"relationships": {
				"workspace": {"data": {"type": "workspaces", "id": "` + workspaceID + `"}},
				"creator": {"data": {"type": "users", "id": "7"}}
			},
			"links": {"self": "/api/v1/meetings/` + id + `"}
		}],
		"meta": {"page": {"current": 2, "size": 1, "total": 3, "last": 3}}
	}`
	for name, reader := range map[string]meeting.UserID{"an owner": owner, "a viewer": viewer} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got := s.listMeetings(t, s.tokenOf(t, reader), "filter[workspace_id]="+workspaceID+"&filter[status]=open&page[number]=2&page[size]=1")

			assertAnswer(t, got, http.StatusOK, want)
			if cacheControl := got.header.Get("Cache-Control"); cacheControl != "no-cache, private" {
				t.Errorf("got Cache-Control %q, want the monolith's: the answer is the user's own", cacheControl)
			}
		})
	}
}

func TestListingMeetingsOfAWorkspaceWithNoneAnswers200WithAnEmptyList(t *testing.T) {
	t.Parallel()
	s := newStand(t)
	workspaceID := newWorkspaceID()
	s.monolith.memberHas(workspaceID, viewer, viewersPermissions(), limitsOfTeam())

	got := s.listMeetings(t, s.tokenOf(t, viewer), "filter[workspace_id]="+workspaceID)

	only := `/api/v1/meetings?filter[workspace_id]=` + workspaceID + `&page[number]=1&page[size]=20`
	assertAnswer(t, got, http.StatusOK, `{
		"jsonapi": {"version": "1.1"},
		"links": {"first": "`+only+`", "last": "`+only+`", "prev": null, "next": null},
		"data": [],
		"meta": {"page": {"current": 1, "size": 20, "total": 0, "last": 1}}
	}`)
}

func TestListingMeetingsTakesOnlyThoseOfTheWorkspaceAndTheStatusAskedFor(t *testing.T) {
	t.Parallel()
	s := newStand(t)
	workspaceID, another := newWorkspaceID(), newWorkspaceID()
	s.monolith.memberHas(workspaceID, owner, ownersPermissions(), limitsOfTeam())
	s.monolith.memberHas(another, owner, ownersPermissions(), limitsOfTeam())
	token := s.tokenOf(t, owner)
	ended := s.startMeeting(t, token, `{"workspace_id": "`+workspaceID+`", "name": "Ended"}`)
	assertNoContent(t, s.endMeeting(t, token, meetingIDIn(t, ended.body)))
	s.clock.passes(time.Minute)
	s.startMeeting(t, token, `{"workspace_id": "`+workspaceID+`", "name": "Open"}`)
	s.startMeeting(t, token, `{"workspace_id": "`+another+`", "name": "Elsewhere"}`)

	for name, c := range map[string]struct {
		query string
		want  []string
	}{
		"any status":                     {"", []string{"Open", "Ended"}},
		"open":                           {"&filter[status]=open", []string{"Open"}},
		"ended":                          {"&filter[status]=ended", []string{"Ended"}},
		"a parameter Meet does not know": {"&sort=name", []string{"Open", "Ended"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			names, total := listed(t, s.listMeetings(t, token, "filter[workspace_id]="+workspaceID+c.query))

			if !slices.Equal(names, c.want) || total != len(c.want) {
				t.Errorf("got %v of %d, want %v", names, total, c.want)
			}
		})
	}
}

func TestListingMeetingsPastTheLastPageAnswers200WithNoneAndLeadsBackToTheLast(t *testing.T) {
	t.Parallel()
	s := newStand(t)
	workspaceID := newWorkspaceID()
	s.monolith.memberHas(workspaceID, owner, ownersPermissions(), limitsOfTeam())
	s.idOfMeetingStartedByOwner(t, workspaceID)

	got := s.listMeetings(t, s.tokenOf(t, owner), "filter[workspace_id]="+workspaceID+"&page[number]=9")

	names, total := listed(t, got)
	if len(names) != 0 || total != 1 {
		t.Errorf("got %v of %d, want none of 1", names, total)
	}
	if want := `"prev":"/api/v1/meetings?filter[workspace_id]=` + workspaceID + `\u0026page[number]=1\u0026page[size]=20","next":null`; !strings.Contains(got.body, want) {
		t.Errorf("got %s, want it to have %s", got.body, want)
	}
}

func TestListingMeetingsAnswers404OutsideTheUsersReach(t *testing.T) {
	t.Parallel()
	s := newStand(t)
	workspaceID := newWorkspaceID()
	s.monolith.memberHas(workspaceID, owner, ownersPermissions(), limitsOfTeam())
	s.monolith.isNotAMember(workspaceID, stranger)
	s.idOfMeetingStartedByOwner(t, workspaceID)

	got := s.listMeetings(t, s.tokenOf(t, stranger), "filter[workspace_id]="+workspaceID)

	assertAnswer(t, got, http.StatusNotFound, errorDocument("404", "Not Found."))
}

func TestListingMeetingsAnswers422ToParametersThatAreNotRight(t *testing.T) {
	t.Parallel()

	const (
		blank         = "This value should not be blank."
		notAUUID      = "This value is not a valid UUID."
		unknownStatus = `The value you selected is not a valid choice. Use \"open\" or \"ended\".`
		notAnInteger  = "This value should be of type int."
		numberRange   = "This value should be between 1 and 10000."
		sizeRange     = "This value should be between 1 and 100."
	)
	workspace := "filter[workspace_id]=" + newWorkspaceID()
	cases := map[string]struct {
		query string
		want  [][2]string
	}{
		"no workspace":             {"", [][2]string{{"filter[workspace_id]", blank}}},
		"an empty workspace":       {"filter[workspace_id]=", [][2]string{{"filter[workspace_id]", blank}}},
		"a workspace not a UUID":   {"filter[workspace_id]=mobile", [][2]string{{"filter[workspace_id]", notAUUID}}},
		"an empty status":          {workspace + "&filter[status]=", [][2]string{{"filter[status]", unknownStatus}}},
		"an unknown status":        {workspace + "&filter[status]=live", [][2]string{{"filter[status]", unknownStatus}}},
		"an empty page number":     {workspace + "&page[number]=", [][2]string{{"page[number]", notAnInteger}}},
		"a page number of letters": {workspace + "&page[number]=two", [][2]string{{"page[number]", notAnInteger}}},
		"page zero":                {workspace + "&page[number]=0", [][2]string{{"page[number]", numberRange}}},
		"a page too far":           {workspace + "&page[number]=10001", [][2]string{{"page[number]", numberRange}}},
		"a page beyond any number": {workspace + "&page[number]=99999999999999999999", [][2]string{{"page[number]", numberRange}}},
		"an empty size":            {workspace + "&page[size]=", [][2]string{{"page[size]", notAnInteger}}},
		"a size of none":           {workspace + "&page[size]=0", [][2]string{{"page[size]", sizeRange}}},
		"a size too large":         {workspace + "&page[size]=101", [][2]string{{"page[size]", sizeRange}}},
		"every one wrong": {
			"filter[status]=live&page[number]=-1&page[size]=x",
			[][2]string{{"filter[workspace_id]", blank}, {"filter[status]", unknownStatus}, {"page[number]", numberRange}, {"page[size]", notAnInteger}},
		},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newStand(t)

			got := s.listMeetings(t, s.tokenOf(t, owner), c.query)

			refusals := make([]string, 0, len(c.want))
			for _, refused := range c.want {
				refusals = append(refusals, `{"status": "422", "detail": "`+refused[1]+`", "source": {"parameter": "`+refused[0]+`"}}`)
			}
			assertAnswer(t, got, http.StatusUnprocessableEntity, `{"jsonapi": {"version": "1.1"}, "errors": [`+strings.Join(refusals, ", ")+`]}`)
			if asked := s.monolith.timesAsked(); asked != 0 {
				t.Errorf("the monolith was asked %d times, want 0", asked)
			}
		})
	}
}

func TestListingMeetingsAnswers400ToAQueryThatCannotBeDecoded(t *testing.T) {
	t.Parallel()

	for name, broken := range map[string]string{
		"a status":                       "&filter[status]=%zz",
		"a size":                         "&page[size]=%zz",
		"a parameter Meet does not know": "&sort=%zz",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newStand(t)

			got := s.listMeetings(t, s.tokenOf(t, owner), "filter[workspace_id]="+newWorkspaceID()+broken)

			assertAnswer(t, got, http.StatusBadRequest, errorDocument("400", "Bad Request."))
			if asked := s.monolith.timesAsked(); asked != 0 {
				t.Errorf("the monolith was asked %d times, want 0", asked)
			}
		})
	}
}

func TestListingMeetingsTakesParametersEncodedAsABrowserSendsThem(t *testing.T) {
	t.Parallel()
	s := newStand(t)
	workspaceID := newWorkspaceID()
	s.monolith.memberHas(workspaceID, owner, ownersPermissions(), limitsOfTeam())
	s.idOfMeetingStartedByOwner(t, workspaceID)

	_, total := listed(t, s.listMeetings(t, s.tokenOf(t, owner), url.Values{"filter[workspace_id]": {workspaceID}, "page[size]": {"100"}}.Encode()))

	if total != 1 {
		t.Errorf("got a total of %d, want 1", total)
	}
}

func TestListingMeetingsAnswers503WhenTheMonolithDoesNotSay(t *testing.T) {
	t.Parallel()

	for name, misbehaviour := range monolithsAnswersThatLeaveTheAccessUnknown(t) {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newStand(t)
			s.monolith.answersEveryCallWith(misbehaviour)

			got := s.listMeetings(t, s.tokenOf(t, owner), "filter[workspace_id]="+newWorkspaceID())

			assertAnswer(t, got, http.StatusServiceUnavailable, errorDocument("503", "Service Unavailable."))
		})
	}
}
