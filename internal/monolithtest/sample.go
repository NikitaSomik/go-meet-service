// Package monolithtest gives tests the answers of the monolith's meeting-access endpoint,
// and the bodies of its signals, from the monolith's own samples, copied byte for byte into
// docs/messages/ (monolith ADR 0046, 0050), so that a fake of the monolith answers and
// sends only what the monolith does.
package monolithtest

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// Answer names an answer of the meeting-access endpoint the monolith keeps a sample of.
type Answer string

const (
	Member              Answer = "member"
	MemberWithoutLimits Answer = "member_without_limits"
	NotAMember          Answer = "not_a_member"
	MembersTokenRefused Answer = "members_token_refused"
	ServiceTokenRefused Answer = "service_token_refused"
)

// ErrNotAnAnswerOfTheMonolith is a test asking a sample for a field it does not hold, or for
// a value of another JSON type.
var ErrNotAnAnswerOfTheMonolith = errors.New("not an answer of the monolith")

// Sample is an answer as the monolith gives it: its status and its JSON body.
type Sample struct {
	Status int
	Body   []byte
}

// ServeHTTP answers with the sample, under the content type the monolith gives its answer:
// JSON for a success, JSON:API for an error.
func (s Sample) ServeHTTP(w http.ResponseWriter, _ *http.Request) {
	contentType := "application/vnd.api+json"
	if s.Status == http.StatusOK {
		contentType = "application/json"
	}
	w.Header().Set("Content-Type", contentType)
	w.WriteHeader(s.Status)
	// A client gone before the body was written has no one to be told.
	_, _ = w.Write(s.Body)
}

// Read reads the sample of the answer.
func Read(answer Answer) (Sample, error) {
	name := "workspace.meeting_access." + string(answer) + ".sample.json"
	content, err := fs.ReadFile(os.DirFS(messagesDir()), name)
	if err != nil {
		return Sample{}, fmt.Errorf("read the sample %s: %w", name, err)
	}
	var file struct {
		Status int             `json:"status"`
		Body   json.RawMessage `json:"body"`
	}
	if err := json.Unmarshal(content, &file); err != nil {
		return Sample{}, fmt.Errorf("decode the sample %s: %w", name, err)
	}
	return Sample{Status: file.Status, Body: file.Body}, nil
}

// messagesDir is docs/messages/ of this repository, found from this source file, so that a
// test of any package reads the same copy.
func messagesDir() string {
	_, thisFile, _, ok := runtime.Caller(0)
	if !ok {
		panic("monolithtest: the path of its own source file is unknown")
	}
	return filepath.Join(filepath.Dir(thisFile), "..", "..", "docs", "messages")
}

// Replacing gives the sample with the values of fields it holds replaced, each by a value of
// its JSON type; an object among the values replaces only the fields it names, and each
// element of a list is checked against the sample's first.
func (s Sample) Replacing(values map[string]any) (Sample, error) {
	body, err := decoded(s.Body)
	if err != nil {
		return Sample{}, fmt.Errorf("decode the sample's body: %w", err)
	}
	encodedValues, err := json.Marshal(values)
	if err != nil {
		return Sample{}, fmt.Errorf("encode the values: %w", err)
	}
	replacing, err := decoded(encodedValues)
	if err != nil {
		return Sample{}, fmt.Errorf("decode the values: %w", err)
	}
	var atTheRoot []string
	replaced, err := replacedIn(body, replacing, atTheRoot)
	if err != nil {
		return Sample{}, err
	}
	encoded, err := json.Marshal(replaced)
	if err != nil {
		return Sample{}, fmt.Errorf("encode the replaced body: %w", err)
	}
	return Sample{Status: s.Status, Body: encoded}, nil
}

// decoded keeps numbers as they are written, so that an integer stands apart from a fraction.
func decoded(content []byte) (any, error) {
	decoder := json.NewDecoder(bytes.NewReader(content))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, err
	}
	return value, nil
}

// where prefixes a refusal with the path of the field it is about, none at the root.
func where(at []string) string {
	if len(at) == 0 {
		return ""
	}
	return strings.Join(at, ".") + ": "
}

func replacedIn(held, value any, at []string) (any, error) {
	if typeOf(held) != typeOf(value) {
		return nil, fmt.Errorf("%sthe sample holds %s, not %s: %w", where(at), typeOf(held), typeOf(value), ErrNotAnAnswerOfTheMonolith)
	}
	switch held := held.(type) {
	case map[string]any:
		return replacedFields(held, value.(map[string]any), at)
	case []any:
		return replacedElements(held, value.([]any), at)
	default:
		return value, nil
	}
}

func replacedFields(held, values map[string]any, at []string) (map[string]any, error) {
	var unknown []string
	for name := range values {
		if _, holds := held[name]; !holds {
			unknown = append(unknown, name)
		}
	}
	if len(unknown) > 0 {
		slices.Sort(unknown)
		return nil, fmt.Errorf("%sthe sample holds no field %s: %w", where(at), strings.Join(unknown, ", "), ErrNotAnAnswerOfTheMonolith)
	}
	replaced := make(map[string]any, len(held))
	for name, value := range held {
		replaced[name] = value
		if newValue, given := values[name]; given {
			field, err := replacedIn(value, newValue, append(slices.Clone(at), name))
			if err != nil {
				return nil, err
			}
			replaced[name] = field
		}
	}
	return replaced, nil
}

func replacedElements(held, values []any, at []string) ([]any, error) {
	if len(held) == 0 && len(values) > 0 {
		return nil, fmt.Errorf("%sthe sample's list is empty, so the type of its elements is unknown: %w", where(at), ErrNotAnAnswerOfTheMonolith)
	}
	if len(held) > 0 && len(values) == 0 {
		return nil, fmt.Errorf("%sthe sample's list holds elements; an empty one is another sample's: %w", where(at), ErrNotAnAnswerOfTheMonolith)
	}
	replaced := make([]any, 0, len(values))
	for index, value := range values {
		element, err := replacedIn(held[0], value, append(slices.Clone(at), strconv.Itoa(index)))
		if err != nil {
			return nil, err
		}
		replaced = append(replaced, element)
	}
	return replaced, nil
}

// typeOf names the JSON type of a decoded value, with an integer apart from a fraction, as
// JSON Schema tells them.
func typeOf(value any) string {
	switch value := value.(type) {
	case nil:
		return "null"
	case bool:
		return "a boolean"
	case json.Number:
		if _, err := value.Int64(); err == nil {
			return "an integer"
		}
		return "a number"
	case string:
		return "a string"
	case []any:
		return "an array"
	case map[string]any:
		return "an object"
	default:
		panic(fmt.Sprintf("monolithtest: %T is no decoded JSON", value))
	}
}

// SampleOf reads the sample of the answer, failing the test when it cannot.
func SampleOf(t *testing.T, answer Answer) Sample {
	t.Helper()

	sample, err := Read(answer)
	if err != nil {
		t.Fatalf("the monolith's sample: %v", err)
	}
	return sample
}

// Replaced reads the sample of the answer with the values replaced, failing the test when
// it cannot.
func Replaced(t *testing.T, answer Answer, values map[string]any) Sample {
	t.Helper()

	sample, err := SampleOf(t, answer).Replacing(values)
	if err != nil {
		t.Fatalf("the monolith's sample: %v", err)
	}
	return sample
}

// Signal names a signal the monolith keeps a sample of, by its type name.
type Signal string

const (
	MembershipEnded          Signal = "workspace.membership_ended"
	MemberPermissionsChanged Signal = "workspace.member_permissions_changed"
	LoggedOut                Signal = "auth.logged_out"
)

// ReadSignal reads the body of the signal as the monolith sends it.
func ReadSignal(signal Signal) ([]byte, error) {
	name := string(signal) + ".sample.json"
	body, err := fs.ReadFile(os.DirFS(messagesDir()), name)
	if err != nil {
		return nil, fmt.Errorf("read the sample %s: %w", name, err)
	}
	return body, nil
}

// ReplacingInSignal reads the body of the signal with the values of fields it holds
// replaced, as Replacing does for an answer.
func ReplacingInSignal(signal Signal, values map[string]any) ([]byte, error) {
	body, err := ReadSignal(signal)
	if err != nil {
		return nil, err
	}
	replaced, err := Sample{Body: body}.Replacing(values)
	if err != nil {
		return nil, err
	}
	return replaced.Body, nil
}

// SignalOf reads the body of the signal, failing the test when it cannot.
func SignalOf(t *testing.T, signal Signal) []byte {
	t.Helper()

	body, err := ReadSignal(signal)
	if err != nil {
		t.Fatalf("the monolith's sample: %v", err)
	}
	return body
}

// ReplacedInSignal reads the body of the signal with the values replaced, failing the test
// when it cannot.
func ReplacedInSignal(t *testing.T, signal Signal, values map[string]any) []byte {
	t.Helper()

	body, err := ReplacingInSignal(signal, values)
	if err != nil {
		t.Fatalf("the monolith's sample: %v", err)
	}
	return body
}
