package monolithtest_test

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/nikitasomik/go-meet-service/internal/monolithtest"
)

func TestReadGivesTheStatusAndTheBodyTheMonolithAnswers(t *testing.T) {
	t.Parallel()

	cases := map[monolithtest.Answer]struct {
		status int
		body   string
	}{
		monolithtest.Member: {http.StatusOK, `{"permissions": ["view", "manage_workspace", "work_on_tasks", "delete_tasks", "manage_billing", "host_meetings"],` +
			` "limits": {"participants": 3, "minutes": 40}}`},
		monolithtest.MemberWithoutLimits: {http.StatusOK, `{"permissions": ["view", "manage_workspace", "work_on_tasks", "delete_tasks", "manage_billing", "host_meetings"],` +
			` "limits": null}`},
		monolithtest.NotAMember: {http.StatusOK, `{"permissions": [], "limits": null}`},
		monolithtest.MembersTokenRefused: {http.StatusUnauthorized, `{"jsonapi": {"version": "1.1"}, "errors": [{"status": "401", "detail": "Member access token refused.",` +
			` "code": "member_access_token_refused", "title": "Member access token refused"}]}`},
		monolithtest.ServiceTokenRefused: {http.StatusUnauthorized, `{"jsonapi": {"version": "1.1"}, "errors": [{"status": "401", "detail": "Unauthorized."}]}`},
	}
	for answer, want := range cases {
		t.Run(string(answer), func(t *testing.T) {
			t.Parallel()

			got, err := monolithtest.Read(answer)
			if err != nil {
				t.Fatalf("Read: %v", err)
			}
			if got.Status != want.status {
				t.Errorf("got status %d, want %d", got.Status, want.status)
			}
			assertSameJSON(t, got.Body, want.body)
		})
	}
}

func TestReadRefusesAnAnswerWithoutASample(t *testing.T) {
	t.Parallel()

	if _, err := monolithtest.Read("member_on_trial"); err == nil {
		t.Error("got no error, want one for an answer without a sample")
	}
}

func TestReplacingReplacesAValueTheSampleHoldsByOneOfItsType(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		answer monolithtest.Answer
		values map[string]any
		want   string
	}{
		"a list of the same type": {
			monolithtest.Member,
			map[string]any{"permissions": []string{"view"}},
			`{"permissions": ["view"], "limits": {"participants": 3, "minutes": 40}}`,
		},
		"a nested field, its neighbours kept": {
			monolithtest.Member,
			map[string]any{"limits": map[string]any{"minutes": 120}},
			`{"permissions": ["view", "manage_workspace", "work_on_tasks", "delete_tasks", "manage_billing", "host_meetings"],` +
				` "limits": {"participants": 3, "minutes": 120}}`,
		},
		"an empty list by an empty list": {
			monolithtest.NotAMember,
			map[string]any{"permissions": []string{}},
			`{"permissions": [], "limits": null}`,
		},
		"an object of a list, as the sample's first": {
			monolithtest.ServiceTokenRefused,
			map[string]any{"errors": []any{map[string]any{"detail": "Unauthorized!"}}},
			`{"jsonapi": {"version": "1.1"}, "errors": [{"status": "401", "detail": "Unauthorized!"}]}`,
		},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			sample, err := monolithtest.Read(c.answer)
			if err != nil {
				t.Fatalf("Read: %v", err)
			}
			got, err := sample.Replacing(c.values)
			if err != nil {
				t.Fatalf("Replacing: %v", err)
			}
			if got.Status != sample.Status {
				t.Errorf("got status %d, want the sample's %d", got.Status, sample.Status)
			}
			assertSameJSON(t, got.Body, c.want)
			if again := monolithtest.SampleOf(t, c.answer); !reflect.DeepEqual(again, sample) {
				t.Errorf("the sample changed from %s to %s", sample.Body, again.Body)
			}
		})
	}
}

func TestReplacingRefusesAFieldTheSampleDoesNotHoldOrAValueOfAnotherType(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		answer monolithtest.Answer
		values map[string]any
		want   string
	}{
		"an unknown field": {
			monolithtest.Member, map[string]any{"role": "owner"},
			"the sample holds no field role",
		},
		"an unknown nested field": {
			monolithtest.Member, map[string]any{"limits": map[string]any{"seats": 5}},
			"limits: the sample holds no field seats",
		},
		"an unknown field of an object of a list": {
			monolithtest.ServiceTokenRefused, map[string]any{"errors": []any{map[string]any{"code": "service_token_refused"}}},
			"errors.0: the sample holds no field code",
		},
		"another type": {
			monolithtest.Member, map[string]any{"permissions": "view"},
			"permissions: the sample holds an array, not a string",
		},
		"another type nested": {
			monolithtest.Member, map[string]any{"limits": map[string]any{"minutes": "40"}},
			"limits.minutes: the sample holds an integer, not a string",
		},
		"a number for an object": {
			monolithtest.Member, map[string]any{"limits": 40},
			"limits: the sample holds an object, not an integer",
		},
		"a boolean for an integer": {
			monolithtest.Member, map[string]any{"limits": map[string]any{"minutes": true}},
			"limits.minutes: the sample holds an integer, not a boolean",
		},
		"a fraction for an integer": {
			monolithtest.Member, map[string]any{"limits": map[string]any{"minutes": 40.5}},
			"limits.minutes: the sample holds an integer, not a number",
		},
		"an element of another type": {
			monolithtest.Member, map[string]any{"permissions": []any{"view", 1}},
			"permissions.1: the sample holds a string, not an integer",
		},
		"null for an object": {
			monolithtest.Member, map[string]any{"limits": nil},
			"limits: the sample holds an object, not null",
		},
		"an object for null": {
			monolithtest.NotAMember, map[string]any{"limits": map[string]any{"participants": 3, "minutes": 40}},
			"limits: the sample holds null, not an object",
		},
		"elements into an empty list": {
			monolithtest.NotAMember, map[string]any{"permissions": []string{"view"}},
			"permissions: the sample's list is empty, so the type of its elements is unknown",
		},
		"an empty list for one with elements": {
			monolithtest.Member, map[string]any{"permissions": []string{}},
			"permissions: the sample's list holds elements; an empty one is another sample's",
		},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			sample, err := monolithtest.Read(c.answer)
			if err != nil {
				t.Fatalf("Read: %v", err)
			}
			_, err = sample.Replacing(c.values)

			if !errors.Is(err, monolithtest.ErrNotAnAnswerOfTheMonolith) {
				t.Fatalf("got %v, want monolithtest.ErrNotAnAnswerOfTheMonolith", err)
			}
			if want := c.want + ": not an answer of the monolith"; err.Error() != want {
				t.Errorf("got %q, want %q", err, want)
			}
		})
	}
}

func TestASampleIsServedWithItsStatusAndBodyUnderTheMonolithsContentType(t *testing.T) {
	t.Parallel()

	cases := map[monolithtest.Answer]string{
		monolithtest.Member:              "application/json",
		monolithtest.ServiceTokenRefused: "application/vnd.api+json",
	}
	for answer, contentType := range cases {
		t.Run(string(answer), func(t *testing.T) {
			t.Parallel()
			sample := monolithtest.SampleOf(t, answer)
			recorder := httptest.NewRecorder()

			sample.ServeHTTP(recorder, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/internal/v1/workspaces/any/meeting-access", nil))

			response := recorder.Result()
			// A recorder's body is held in memory: closing it cannot fail.
			defer func() { _ = response.Body.Close() }()
			body, err := io.ReadAll(response.Body)
			if err != nil {
				t.Fatalf("read the body: %v", err)
			}

			if response.StatusCode != sample.Status || response.Header.Get("Content-Type") != contentType || string(body) != string(sample.Body) {
				t.Errorf("got %d %q %s, want %d %q %s", response.StatusCode, response.Header.Get("Content-Type"), body, sample.Status, contentType, sample.Body)
			}
		})
	}
}

func assertSameJSON(t *testing.T, got []byte, want string) {
	t.Helper()

	var gotValue, wantValue any
	if err := json.Unmarshal(got, &gotValue); err != nil {
		t.Fatalf("the body %s: %v", got, err)
	}
	if err := json.Unmarshal([]byte(want), &wantValue); err != nil {
		t.Fatalf("the wanted body: %v", err)
	}
	if !reflect.DeepEqual(gotValue, wantValue) {
		t.Errorf("got %s, want %s", got, want)
	}
}

func TestReadSignalGivesTheBodyTheMonolithSends(t *testing.T) {
	t.Parallel()

	cases := map[monolithtest.Signal]string{
		monolithtest.MembershipEnded:          `{"workspace_id": "0193f2d4-5b7a-7c3e-9a1b-2c4d6e8f0a1b", "user_id": 42}`,
		monolithtest.MemberPermissionsChanged: `{"workspace_id": "0193f2d4-5b7a-7c3e-9a1b-2c4d6e8f0a1b", "user_id": 42}`,
		monolithtest.LoggedOut:                `{"jti": "8f3a6c1e9b2d4f70a5c8e1b3d6f9a2c4"}`,
	}
	for signal, want := range cases {
		t.Run(string(signal), func(t *testing.T) {
			t.Parallel()

			got, err := monolithtest.ReadSignal(signal)
			if err != nil {
				t.Fatalf("ReadSignal: %v", err)
			}
			assertSameJSON(t, got, want)
		})
	}
}

func TestReadSignalRefusesASignalWithoutASample(t *testing.T) {
	t.Parallel()

	if _, err := monolithtest.ReadSignal("workspace.plan_changed"); err == nil {
		t.Error("got no error, want one for a signal without a sample")
	}
}

func TestReplacingInASignalReplacesOnlyValuesOfFieldsItHolds(t *testing.T) {
	t.Parallel()

	got, err := monolithtest.ReplacingInSignal(monolithtest.MembershipEnded, map[string]any{"user_id": 7})
	if err != nil {
		t.Fatalf("ReplacingInSignal: %v", err)
	}
	assertSameJSON(t, got, `{"workspace_id": "0193f2d4-5b7a-7c3e-9a1b-2c4d6e8f0a1b", "user_id": 7}`)

	if _, err := monolithtest.ReplacingInSignal(monolithtest.LoggedOut, map[string]any{"user_id": 7}); !errors.Is(err, monolithtest.ErrNotAnAnswerOfTheMonolith) {
		t.Errorf("got %v for a field the sample does not hold, want monolithtest.ErrNotAnAnswerOfTheMonolith", err)
	}
	if _, err := monolithtest.ReplacingInSignal(monolithtest.LoggedOut, map[string]any{"jti": 7}); !errors.Is(err, monolithtest.ErrNotAnAnswerOfTheMonolith) {
		t.Errorf("got %v for a value of another type, want monolithtest.ErrNotAnAnswerOfTheMonolith", err)
	}
}
