package httpapi_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"uuid"
)

// nameIn reads `name` from the attributes of a document, as it is written there.
func nameIn(t *testing.T, body string) string {
	t.Helper()

	var document struct {
		Data struct {
			Attributes struct {
				Name json.RawMessage `json:"name"`
			} `json:"attributes"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(body), &document); err != nil {
		t.Fatalf("got a body that is not a document: %q", body)
	}
	return string(document.Data.Attributes.Name)
}

func TestStartingAMeetingKeepsItsName(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		fields string
		want   string
	}{
		"a name":               {fields: `, "name": "Gespräch mit Zoë"`, want: `"Gespräch mit Zoë"`},
		"a name, spaces about": {fields: `, "name": "  Weekly sync "`, want: `"Weekly sync"`},
		"no name":              {fields: ``, want: `null`},
		"name null":            {fields: `, "name": null`, want: `null`},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newStand(t)
			workspaceID := newWorkspaceID()
			s.monolith.memberHas(workspaceID, owner, ownersPermissions(), limitsOfTeam())

			started := s.startMeeting(t, s.tokenOf(t, owner), `{"workspace_id": "`+workspaceID+`"`+c.fields+`}`)
			if started.status != http.StatusCreated {
				t.Fatalf("got %d %s, want 201", started.status, started.body)
			}
			read := s.readMeeting(t, s.tokenOf(t, owner), meetingIDIn(t, started.body))

			for answered, body := range map[string]string{"the start": started.body, "a read": read.body} {
				if got := nameIn(t, body); got != c.want {
					t.Errorf("%s answered the name %s, want %s", answered, got, c.want)
				}
			}
		})
	}
}

func TestAMeetingStartedBeforeNamesReadsWithoutOne(t *testing.T) {
	t.Parallel()
	s := newStand(t)
	workspaceID := newWorkspaceID()
	s.monolith.memberHas(workspaceID, owner, ownersPermissions(), limitsOfTeam())
	id := uuid.NewV7().String()
	_, err := s.database.Exec(t.Context(),
		`INSERT INTO meetings (id, workspace_id, creator_id, status, created_at) VALUES ($1, $2, 7, 'open', now())`, id, workspaceID)
	if err != nil {
		t.Fatalf("insert a meeting as Meet did before names: %v", err)
	}

	got := s.readMeeting(t, s.tokenOf(t, owner), id)

	if name := nameIn(t, got.body); got.status != http.StatusOK || name != `null` {
		t.Errorf("got %d %s, want 200 and no name", got.status, got.body)
	}
}

func TestStartingAMeetingAnswers422ToANameThatIsNotOne(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		name       string
		wantDetail string
	}{
		"empty":          {`""`, "This value should not be blank."},
		"only spaces":    {`"  "`, "This value should not be blank."},
		"201 characters": {`"` + strings.Repeat("ü", 201) + `"`, "This value is too long. It should have 200 characters or less."},
		"a line break":   {`"Weekly\nsync"`, "This value should not contain line breaks or other control characters."},
		"a NUL":          {`"Weekly\u0000sync"`, "This value should not contain line breaks or other control characters."},
		"a number":       {`7`, "This value should be of type string."},
		"a list":         {`["Weekly sync"]`, "This value should be of type string."},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newStand(t)
			workspaceID := newWorkspaceID()
			s.monolith.memberHas(workspaceID, owner, ownersPermissions(), limitsOfTeam())

			got := s.startMeeting(t, s.tokenOf(t, owner), `{"workspace_id": "`+workspaceID+`", "name": `+c.name+`}`)

			assertAnswer(t, got, http.StatusUnprocessableEntity, unprocessable(fieldRefused{"/name", c.wantDetail}))
			if asked := s.monolith.timesAsked(); asked != 0 {
				t.Errorf("the monolith was asked %d times, want 0", asked)
			}
		})
	}
}
