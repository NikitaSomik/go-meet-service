package monolith_test

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"
	"uuid"

	"github.com/nikitasomik/go-meet-service/internal/meeting"
	"github.com/nikitasomik/go-meet-service/internal/monolith"
)

const (
	serviceToken = "meet-service-token-for-tests"
	workspaceID  = "019a7c2e-5b1d-7c3a-9f4e-2a6b8c0d1e2f"

	// Long enough for a loopback answer under the race detector, short enough that the
	// test of a silent monolith does not wait.
	answersWithin = 2 * time.Second
	silentWithin  = 50 * time.Millisecond
)

// membersToken is the member's access token as Meet has verified it; the adapter passes it
// on as it is.
func membersToken() meeting.AccessToken {
	return meeting.AccessToken{
		Raw:       "eyJhbGciOiJSUzI1NiJ9.eyJzdWIiOiI3IiwianRpIjoiYTFiMiJ9.c2lnbmVkLWJ5LXRoZS1tb25vbGl0aA",
		UserID:    7,
		ExpiresAt: time.Date(2126, time.November, 14, 10, 15, 0, 0, time.UTC),
	}
}

func TestOfMemberGivesWhatTheMonolithAnswers(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		body string
		want meeting.MemberAccess
	}{
		"a member on a plan with limits": {
			body: `{"permissions": ["view", "work_on_tasks", "host_meetings"], "limits": {"participants": 10, "minutes": 120}}`,
			want: meeting.MemberAccess{
				Permissions: []meeting.Permission{"view", "work_on_tasks", "host_meetings"},
				Limits:      &meeting.Limits{Participants: 10, Minutes: 120},
			},
		},
		"a member while limits are off": {
			body: `{"permissions": ["view"], "limits": null}`,
			want: meeting.MemberAccess{Permissions: []meeting.Permission{"view"}},
		},
		"someone who is not a member": {
			body: `{"permissions": [], "limits": null}`,
			want: meeting.MemberAccess{Permissions: []meeting.Permission{}},
		},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(c.body))
			}))
			t.Cleanup(server.Close)

			got, err := accessAt(t, server.URL, answersWithin).OfMember(t.Context(), uuid.MustParse(workspaceID), membersToken())
			if err != nil {
				t.Fatalf("OfMember: %v", err)
			}
			if !reflect.DeepEqual(got, c.want) {
				t.Errorf("got %+v, want %+v", got, c.want)
			}
		})
	}
}

func TestOfMemberAsksTheInternalEndpointWithTheServiceTokenAndTheMembersToken(t *testing.T) {
	t.Parallel()

	type call struct{ method, path, authorization, memberAccessToken, cookie string }
	calls := make(chan call, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls <- call{r.Method, r.URL.Path, r.Header.Get("Authorization"), r.Header.Get("Member-Access-Token"), r.Header.Get("Cookie")}
		_, _ = w.Write([]byte(`{"permissions": [], "limits": null}`))
	}))
	t.Cleanup(server.Close)

	if _, err := accessAt(t, server.URL, answersWithin).OfMember(t.Context(), uuid.MustParse(workspaceID), membersToken()); err != nil {
		t.Fatalf("OfMember: %v", err)
	}

	want := call{
		method:            http.MethodGet,
		path:              "/internal/v1/workspaces/" + workspaceID + "/meeting-access",
		authorization:     "Bearer " + serviceToken,
		memberAccessToken: membersToken().Raw,
	}
	select {
	case got := <-calls:
		if got != want {
			t.Errorf("got %+v, want %+v", got, want)
		}
	default:
		t.Error("the monolith was not asked")
	}
}

func TestOfMemberGivesNoAccessToAWorkspaceIDTheMonolithDoesNotIssueWithoutAsking(t *testing.T) {
	t.Parallel()

	for name, id := range map[string]string{
		"a UUID of another version":        "019a7c2e-5b1d-4c3a-9f4e-2a6b8c0d1e2f",
		"version 7 of another variant":     "019a7c2e-5b1d-7c3a-0f4e-2a6b8c0d1e2f",
		"version 7 of Microsoft's variant": "019a7c2e-5b1d-7c3a-cf4e-2a6b8c0d1e2f",
		"the nil UUID":                     "00000000-0000-0000-0000-000000000000",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			asked := make(chan struct{}, 1)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				asked <- struct{}{}
				w.WriteHeader(http.StatusNotFound)
			}))
			t.Cleanup(server.Close)

			got, err := accessAt(t, server.URL, answersWithin).OfMember(t.Context(), uuid.MustParse(id), membersToken())
			if err != nil {
				t.Fatalf("OfMember: %v", err)
			}
			if got.IsOfAMember() || got.Limits != nil {
				t.Errorf("got %+v, want no access", got)
			}
			if len(asked) != 0 {
				t.Error("the monolith was asked")
			}
		})
	}
}

func TestOfMemberSaysWhatItAskedAndForHowLongWhenTheAccessIsUnknown(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	t.Cleanup(server.Close)

	_, err := accessAt(t, server.URL, answersWithin).OfMember(t.Context(), uuid.MustParse(workspaceID), membersToken())

	var unknown *meeting.AccessUnknownError
	if !errors.As(err, &unknown) {
		t.Fatalf("got %v, want a *meeting.AccessUnknownError", err)
	}
	if unknown.WorkspaceID != uuid.MustParse(workspaceID) || unknown.UserID != membersToken().UserID {
		t.Errorf("got workspace %s and user %d, want %s and %d", unknown.WorkspaceID, unknown.UserID, workspaceID, membersToken().UserID)
	}
	if strings.Contains(err.Error(), membersToken().Raw) {
		t.Errorf("got %q, which holds the member's token", err)
	}
	if unknown.Cause == nil || unknown.Waited < 0 || unknown.Waited > answersWithin {
		t.Errorf("got cause %v after %s, want a cause within the timeout", unknown.Cause, unknown.Waited)
	}
}

func TestOfMemberDoesNotKnowTheAccessWhenTheMonolithMisbehaves(t *testing.T) {
	t.Parallel()

	misbehaviours := map[string]struct {
		status int
		body   string
	}{
		"a server error":                             {http.StatusInternalServerError, `{"errors": [{"status": "500", "detail": "Server Error."}]}`},
		"the service token refused":                  {http.StatusUnauthorized, `{"jsonapi": {"version": "1.1"}, "errors": [{"status": "401", "detail": "Unauthorized."}]}`},
		"a 401 with another code":                    {http.StatusUnauthorized, `{"errors": [{"status": "401", "detail": "Unauthorized.", "code": "token_expired"}]}`},
		"a 401 whose body is not JSON":               {http.StatusUnauthorized, `member_access_token_refused`},
		"a 403 with the member token's code":         {http.StatusForbidden, `{"errors": [{"status": "403", "detail": "Forbidden.", "code": "member_access_token_refused"}]}`},
		"a 401 refusal followed by another document": {http.StatusUnauthorized, `{"errors": [{"code": "member_access_token_refused"}]}{}`},
		"a 401 refusal followed by something else":   {http.StatusUnauthorized, `{"errors": [{"code": "member_access_token_refused"}]} maintenance`},
		"no such route":                              {http.StatusNotFound, `{"errors": [{"status": "404", "detail": "Not Found."}]}`},
		"another success status":                     {http.StatusAccepted, `{"permissions": ["view", "host_meetings"], "limits": null}`},
		"a body that is not JSON":                    {http.StatusOK, `<html>maintenance</html>`},
		"a body cut short":                           {http.StatusOK, `{"permissions": ["view", "host_`},
		"no permissions in the answer":               {http.StatusOK, `{"limits": null}`},
		"permissions that are no list":               {http.StatusOK, `{"permissions": "host_meetings", "limits": null}`},
		"permissions that are null":                  {http.StatusOK, `{"permissions": null, "limits": null}`},
		"no limits in the answer":                    {http.StatusOK, `{"permissions": ["view"]}`},
		"limits without minutes":                     {http.StatusOK, `{"permissions": ["view"], "limits": {"participants": 10}}`},
		"limits without participants":                {http.StatusOK, `{"permissions": ["view"], "limits": {"minutes": 40}}`},
		"a limit of no participants":                 {http.StatusOK, `{"permissions": ["view"], "limits": {"participants": 0, "minutes": 40}}`},
		"a limit of negative minutes":                {http.StatusOK, `{"permissions": ["view"], "limits": {"participants": 3, "minutes": -1}}`},
		"limits that are not an object":              {http.StatusOK, `{"permissions": ["view"], "limits": 40}`},
		"an empty body":                              {http.StatusOK, ``},
		"a second document after the first":          {http.StatusOK, `{"permissions": [], "limits": null}{"permissions": ["host_meetings"]}`},
	}
	for name, c := range misbehaviours {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(c.status)
				_, _ = w.Write([]byte(c.body))
			}))
			t.Cleanup(server.Close)

			got, err := accessAt(t, server.URL, answersWithin).OfMember(t.Context(), uuid.MustParse(workspaceID), membersToken())
			assertAccessUnknown(t, got, err)
		})
	}
}

func TestOfMemberSaysTheMonolithRefusedTheMembersToken(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/vnd.api+json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"jsonapi": {"version": "1.1"}, "errors": [{"status": "401", "detail": "Member access token refused.",` +
			` "code": "member_access_token_refused", "title": "Member access token refused"}]}` + "\n"))
	}))
	t.Cleanup(server.Close)

	got, err := accessAt(t, server.URL, answersWithin).OfMember(t.Context(), uuid.MustParse(workspaceID), membersToken())

	if !errors.Is(err, meeting.ErrAccessTokenRefused) {
		t.Errorf("got error %v, want meeting.ErrAccessTokenRefused", err)
	}
	if errors.Is(err, meeting.ErrAccessUnknown) {
		t.Errorf("got error %v, which is also meeting.ErrAccessUnknown and would answer 503", err)
	}
	if len(got.Permissions) > 0 || got.Limits != nil {
		t.Errorf("got %+v beside the error, want no access", got)
	}
}

func TestOfMemberDoesNotFollowARedirect(t *testing.T) {
	t.Parallel()

	elsewhere := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"permissions": ["view", "host_meetings"], "limits": null}`))
	}))
	t.Cleanup(elsewhere.Close)
	server := httptest.NewServer(http.RedirectHandler(elsewhere.URL, http.StatusFound))
	t.Cleanup(server.Close)

	got, err := accessAt(t, server.URL, answersWithin).OfMember(t.Context(), uuid.MustParse(workspaceID), membersToken())
	assertAccessUnknown(t, got, err)
}

func TestOfMemberDoesNotKnowTheAccessWhenTheMonolithIsSilent(t *testing.T) {
	t.Parallel()

	released := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-released:
		}
	}))
	t.Cleanup(server.Close)
	t.Cleanup(func() { close(released) })

	got, err := accessAt(t, server.URL, silentWithin).OfMember(t.Context(), uuid.MustParse(workspaceID), membersToken())
	assertAccessUnknown(t, got, err)
}

func TestOfMemberDoesNotKnowTheAccessWhenTheMonolithIsDown(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.NotFoundHandler())
	server.Close()

	got, err := accessAt(t, server.URL, answersWithin).OfMember(t.Context(), uuid.MustParse(workspaceID), membersToken())
	assertAccessUnknown(t, got, err)
}

func accessAt(t *testing.T, monolithURL string, answersWithin time.Duration) *monolith.Access {
	t.Helper()

	parsed, err := url.Parse(monolithURL)
	if err != nil {
		t.Fatalf("the monolith's URL: %v", err)
	}
	return monolith.NewAccess(parsed, serviceToken, answersWithin)
}

func assertAccessUnknown(t *testing.T, got meeting.MemberAccess, err error) {
	t.Helper()

	if !errors.Is(err, meeting.ErrAccessUnknown) {
		t.Errorf("got error %v, want meeting.ErrAccessUnknown", err)
	}
	if len(got.Permissions) > 0 || got.Limits != nil {
		t.Errorf("got %+v beside the error, want no access", got)
	}
}
