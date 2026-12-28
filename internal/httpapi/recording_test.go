package httpapi_test

import (
	"encoding/json"
	"net/http"
	"testing"
	"uuid"
)

const (
	unknownLanguage           = `The value you selected is not a valid choice. Use \"en\", \"de\" or \"uk\".`
	languageWithoutARecording = `This value should be null. Give a language only to a meeting that is recorded.`
)

// recordingIn reads `recorded` and `language` from the attributes of a document.
func recordingIn(t *testing.T, body string) (recorded, language string) {
	t.Helper()

	var document struct {
		Data struct {
			Attributes struct {
				Recorded json.RawMessage `json:"recorded"`
				Language json.RawMessage `json:"language"`
			} `json:"attributes"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(body), &document); err != nil {
		t.Fatalf("got a body that is not a document: %q", body)
	}
	return string(document.Data.Attributes.Recorded), string(document.Data.Attributes.Language)
}

func TestStartingAMeetingKeepsWhetherItIsRecordedAndItsLanguage(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		fields       string
		wantRecorded string
		wantLanguage string
	}{
		"recorded, no language":            {fields: `"recorded": true`, wantRecorded: `true`, wantLanguage: `null`},
		"recorded, language null":          {fields: `"recorded": true, "language": null`, wantRecorded: `true`, wantLanguage: `null`},
		"recorded in English":              {fields: `"recorded": true, "language": "en"`, wantRecorded: `true`, wantLanguage: `"en"`},
		"recorded in German":               {fields: `"recorded": true, "language": "de"`, wantRecorded: `true`, wantLanguage: `"de"`},
		"recorded in Ukrainian":            {fields: `"recorded": true, "language": "uk"`, wantRecorded: `true`, wantLanguage: `"uk"`},
		"recorded not said":                {fields: `"title": "Weekly"`, wantRecorded: `false`, wantLanguage: `null`},
		"not recorded":                     {fields: `"recorded": false`, wantRecorded: `false`, wantLanguage: `null`},
		"not recorded, language null":      {fields: `"recorded": false, "language": null`, wantRecorded: `false`, wantLanguage: `null`},
		"recorded not said, language null": {fields: `"language": null`, wantRecorded: `false`, wantLanguage: `null`},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newStand(t)
			workspaceID := newWorkspaceID()
			s.monolith.memberHas(workspaceID, owner, ownersPermissions(), limitsOfTeam())

			started := s.startMeeting(t, s.tokenOf(t, owner), `{"workspace_id": "`+workspaceID+`", `+c.fields+`}`)
			if started.status != http.StatusCreated {
				t.Fatalf("got %d %s, want 201", started.status, started.body)
			}
			read := s.readMeeting(t, s.tokenOf(t, owner), meetingIDIn(t, started.body))

			for answered, body := range map[string]string{"the start": started.body, "a read": read.body} {
				recorded, language := recordingIn(t, body)
				if recorded != c.wantRecorded || language != c.wantLanguage {
					t.Errorf("%s answered recorded %s and language %s, want %s and %s", answered, recorded, language, c.wantRecorded, c.wantLanguage)
				}
			}
		})
	}
}

func TestJoiningARecordedMeetingTellsTheParticipantBeforeTheyEnter(t *testing.T) {
	t.Parallel()
	s := newStand(t)
	workspaceID := newWorkspaceID()
	s.monolith.memberHas(workspaceID, owner, ownersPermissions(), limitsOfTeam())
	s.monolith.memberHas(workspaceID, viewer, viewersPermissions(), limitsOfTeam())
	started := s.startMeeting(t, s.tokenOf(t, owner), `{"workspace_id": "`+workspaceID+`", "recorded": true, "language": "uk"}`)
	id := meetingIDIn(t, started.body)

	got := s.joinMeeting(t, s.tokenOf(t, viewer), id)

	assertAnswer(t, got, http.StatusOK, `{
		"jsonapi": {"version": "1.1"},
		"data": {
			"type": "rooms",
			"id": "`+id+`",
			"attributes": {"url": "wss://livekit.example.com", "token": "`+liveKitTokenOf(viewer, id)+`", "recorded": true, "language": "uk", "recording_state": "recording"}
		}
	}`)
}

func TestAMeetingStartedBeforeRecordingsReadsAsNotRecorded(t *testing.T) {
	t.Parallel()
	s := newStand(t)
	workspaceID := newWorkspaceID()
	s.monolith.memberHas(workspaceID, owner, ownersPermissions(), limitsOfTeam())
	id := uuid.NewV7().String()
	_, err := s.database.Exec(t.Context(),
		`INSERT INTO meetings (id, workspace_id, creator_id, status, created_at) VALUES ($1, $2, 7, 'open', now())`, id, workspaceID)
	if err != nil {
		t.Fatalf("insert a meeting as Meet did before recordings: %v", err)
	}

	got := s.readMeeting(t, s.tokenOf(t, owner), id)

	if recorded, language := recordingIn(t, got.body); got.status != http.StatusOK || recorded != `false` || language != `null` {
		t.Errorf("got %d %s, want 200, not recorded and no language", got.status, got.body)
	}
}

type fieldRefused struct {
	pointer, detail string
}

func unprocessable(refused ...fieldRefused) string {
	errors := ""
	for i, field := range refused {
		if i > 0 {
			errors += ", "
		}
		errors += `{"status": "422", "detail": "` + field.detail + `", "source": {"pointer": "` + field.pointer + `"}}`
	}
	return `{"jsonapi": {"version": "1.1"}, "errors": [` + errors + `]}`
}

func TestStartingAMeetingAnswers422ToARecordingChoiceThatIsNotOne(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		fields string
		want   fieldRefused
	}{
		"a language Transcript does not take": {`"recorded": true, "language": "fr"`, fieldRefused{"/language", unknownLanguage}},
		"a language in capitals":              {`"recorded": true, "language": "EN"`, fieldRefused{"/language", unknownLanguage}},
		"a language with a region":            {`"recorded": true, "language": "en-US"`, fieldRefused{"/language", unknownLanguage}},
		"a language with spaces around":       {`"recorded": true, "language": " uk "`, fieldRefused{"/language", unknownLanguage}},
		"an empty language":                   {`"recorded": true, "language": ""`, fieldRefused{"/language", "This value should not be blank."}},
		"a language that is a number":         {`"recorded": true, "language": 1`, fieldRefused{"/language", "This value should be of type string."}},
		"a language that is a list":           {`"recorded": true, "language": ["en"]`, fieldRefused{"/language", "This value should be of type string."}},
		"a language, recorded not said":       {`"language": "en"`, fieldRefused{"/language", languageWithoutARecording}},
		"a language, not recorded":            {`"recorded": false, "language": "de"`, fieldRefused{"/language", languageWithoutARecording}},
		"recorded null":                       {`"recorded": null`, fieldRefused{"/recorded", "This value should be of type bool."}},
		"recorded as a string":                {`"recorded": "true"`, fieldRefused{"/recorded", "This value should be of type bool."}},
		"recorded as a number":                {`"recorded": 1`, fieldRefused{"/recorded", "This value should be of type bool."}},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newStand(t)
			workspaceID := newWorkspaceID()
			s.monolith.memberHas(workspaceID, owner, ownersPermissions(), limitsOfTeam())

			got := s.startMeeting(t, s.tokenOf(t, owner), `{"workspace_id": "`+workspaceID+`", `+c.fields+`}`)

			assertAnswer(t, got, http.StatusUnprocessableEntity, unprocessable(c.want))
			if asked := s.monolith.timesAsked(); asked != 0 {
				t.Errorf("the monolith was asked %d times, want 0", asked)
			}
		})
	}
}

func TestStartingAMeetingAnswersEveryFieldOfAWrongTypeAloneAndEveryWrongValueOnlyWhenTheTypesAreRight(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		body string
		want []fieldRefused
	}{
		"every field of a wrong type": {
			body: `{"workspace_id": 7, "name": 1, "recorded": "yes", "language": 1}`,
			want: []fieldRefused{
				{"/workspace_id", "This value should be of type string."},
				{"/name", "This value should be of type string."},
				{"/recorded", "This value should be of type bool."},
				{"/language", "This value should be of type string."},
			},
		},
		"a wrong type beside wrong values": {
			body: `{"workspace_id": "", "name": "", "recorded": 1, "language": "fr"}`,
			want: []fieldRefused{{"/recorded", "This value should be of type bool."}},
		},
		"every wrong value": {
			body: `{"workspace_id": "the-workspace", "name": " ", "recorded": true, "language": "fr"}`,
			want: []fieldRefused{
				{"/workspace_id", "This value is not a valid UUID."},
				{"/name", "This value should not be blank."},
				{"/language", unknownLanguage},
			},
		},
		"no workspace and a language without a recording": {
			body: `{"language": "uk"}`,
			want: []fieldRefused{
				{"/workspace_id", "This value should not be blank."},
				{"/language", languageWithoutARecording},
			},
		},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newStand(t)

			got := s.startMeeting(t, s.tokenOf(t, owner), c.body)

			assertAnswer(t, got, http.StatusUnprocessableEntity, unprocessable(c.want...))
			if asked := s.monolith.timesAsked(); asked != 0 {
				t.Errorf("the monolith was asked %d times, want 0", asked)
			}
		})
	}
}

func TestStartingARecordedMeetingIsRefusedAsAnyStartIs(t *testing.T) {
	t.Parallel()

	t.Run("without an access token", func(t *testing.T) {
		t.Parallel()
		s := newStand(t)

		got := s.startMeeting(t, "", `{"workspace_id": "`+newWorkspaceID()+`", "recorded": true}`)

		assertAnswer(t, got, http.StatusUnauthorized, errorDocument("401", "Unauthorized."))
	})
	t.Run("a member without host_meetings", func(t *testing.T) {
		t.Parallel()
		s := newStand(t)
		workspaceID := newWorkspaceID()
		s.monolith.memberHas(workspaceID, viewer, viewersPermissions(), limitsOfTeam())

		got := s.startMeeting(t, s.tokenOf(t, viewer), `{"workspace_id": "`+workspaceID+`", "recorded": true, "language": "en"}`)

		assertAnswer(t, got, http.StatusForbidden, errorDocument("403", "Forbidden."))
	})
	t.Run("someone who is not a member", func(t *testing.T) {
		t.Parallel()
		s := newStand(t)

		got := s.startMeeting(t, s.tokenOf(t, stranger), `{"workspace_id": "`+newWorkspaceID()+`", "recorded": true}`)

		assertAnswer(t, got, http.StatusNotFound, errorDocument("404", "Not Found."))
	})
	t.Run("while the monolith does not say", func(t *testing.T) {
		t.Parallel()
		s := newStand(t)
		s.monolith.answersEveryCallWith(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusBadGateway) })

		got := s.startMeeting(t, s.tokenOf(t, owner), `{"workspace_id": "`+newWorkspaceID()+`", "recorded": true}`)

		assertAnswer(t, got, http.StatusServiceUnavailable, errorDocument("503", "Service Unavailable."))
	})
}
