package httpapi

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"uuid"

	"github.com/nikitasomik/go-meet-service/internal/accesstoken"
	"github.com/nikitasomik/go-meet-service/internal/meeting"
)

const (
	accessTokenCookie = "access_token"
	meetingsPath      = "/api/v1/meetings"
	// Under /internal, which nginx does not route from outside, as in the monolith.
	liveKitWebhookPath = "/internal/v1/livekit/webhook"

	// A request body here is one id; this leaves room for fields Meet ignores.
	bodyAtMost = 64 << 10
	// A webhook about a room is a few hundred bytes; one about a recording lists its files.
	webhookAtMost = 256 << 10

	// RFC 3339 with a numeric offset also for UTC, as the monolith writes its dates.
	dateTimeLayout = "2006-01-02T15:04:05-07:00"
)

type meetings struct {
	tokens   *accesstoken.Verifier
	starter  *meeting.Starter
	reader   *meeting.Reader
	joiner   *meeting.Joiner
	ender    *meeting.Ender
	webhooks *meeting.WebhookTaker
	logger   *slog.Logger
}

// asUser runs the handler with the access_token cookie, verified; without a valid one the
// request is refused before anything else about it is looked at.
func (m *meetings) asUser(handle func(w http.ResponseWriter, r *http.Request, token meeting.AccessToken)) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cookie, err := r.Cookie(accessTokenCookie)
		if err != nil {
			refuse(w, r, m.logger, errNoAccessToken)
			return
		}
		token, err := m.tokens.Verify(cookie.Value)
		if err != nil {
			refuse(w, r, m.logger, err)
			return
		}
		handle(w, r, token)
	})
}

func (m *meetings) start(w http.ResponseWriter, r *http.Request, token meeting.AccessToken) {
	asked, err := startAskedIn(w, r)
	if err != nil {
		refuse(w, r, m.logger, err)
		return
	}
	started, err := m.starter.Start(r.Context(), token, asked.workspaceID, asked.name, asked.choice)
	if err != nil {
		refuse(w, r, m.logger, err)
		return
	}

	w.Header().Set("Location", pathOf(started))
	writeDocument(w, r, m.logger, http.StatusCreated, documentOf(started))
}

func (m *meetings) read(w http.ResponseWriter, r *http.Request, token meeting.AccessToken) {
	id, err := meetingIDIn(r)
	if err != nil {
		refuse(w, r, m.logger, err)
		return
	}
	found, err := m.reader.Read(r.Context(), token, id)
	if err != nil {
		refuse(w, r, m.logger, err)
		return
	}
	writeDocument(w, r, m.logger, http.StatusOK, documentOf(found))
}

func (m *meetings) join(w http.ResponseWriter, r *http.Request, token meeting.AccessToken) {
	id, err := meetingIDIn(r)
	if err != nil {
		refuse(w, r, m.logger, err)
		return
	}
	entry, err := m.joiner.Join(r.Context(), token, id)
	if err != nil {
		refuse(w, r, m.logger, err)
		return
	}

	// The answer carries a token: nothing between Meet and the browser keeps it.
	w.Header().Set("Cache-Control", "no-store")
	writeDocument(w, r, m.logger, http.StatusOK, roomDocumentOf(entry))
}

func (m *meetings) end(w http.ResponseWriter, r *http.Request, token meeting.AccessToken) {
	id, err := meetingIDIn(r)
	if err != nil {
		refuse(w, r, m.logger, err)
		return
	}
	if err := m.ender.EndBy(r.Context(), token, id); err != nil {
		refuse(w, r, m.logger, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// liveKitWebhook answers 200 to what LiveKit signed and Meet can read, also when Meet
// does nothing about it: anything else makes LiveKit send it again and hold back the
// webhooks behind it.
func (m *meetings) liveKitWebhook(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, webhookAtMost))
	if err != nil {
		refuse(w, r, m.logger, err)
		return
	}
	if err := m.webhooks.Take(r.Context(), r.Header.Get("Authorization"), body); err != nil {
		refuse(w, r, m.logger, err)
		return
	}
	w.WriteHeader(http.StatusOK)
}

// meetingIDIn reads the id in the path. One that is not a UUID is no meeting's, and
// neither is one in capitals, as in the monolith's routes.
func meetingIDIn(r *http.Request) (uuid.UUID, error) {
	sent := r.PathValue("id")
	id, isOne := canonicalUUID(sent)
	if !isOne || sent != strings.ToLower(sent) {
		return uuid.UUID{}, meeting.ErrNotFound
	}
	return id, nil
}

func (m *meetings) notFound(w http.ResponseWriter, r *http.Request) {
	refuse(w, r, m.logger, meeting.ErrNotFound)
}

// taking answers a path that exists to a method it does not take.
func (m *meetings) taking(methods ...string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Allow", strings.Join(methods, ", "))
		refuse(w, r, m.logger, errMethodNotAllowed)
	})
}

// startAsked is what a request to start a meeting asks for.
type startAsked struct {
	workspaceID uuid.UUID
	name        meeting.Name
	choice      meeting.RecordingChoice
}

const (
	blank                     = "This value should not be blank."
	notAString                = "This value should be of type string."
	notABool                  = "This value should be of type bool."
	notAUUID                  = "This value is not a valid UUID."
	nameTooLong               = "This value is too long. It should have 200 characters or less."
	controlCharacters         = "This value should not contain line breaks or other control characters."
	unknownLanguage           = `The value you selected is not a valid choice. Use "en", "de" or "uk".`
	languageWithoutARecording = "This value should be null. Give a language only to a meeting that is recorded."
)

// startAskedIn reads `workspace_id`, `name`, `recorded` and `language` from a plain JSON body;
// fields Meet does not know are ignored, as the monolith ignores them. It reads as the
// monolith's payload resolver does: the fields of a wrong type are refused alone, all of
// them, and only when every type is right are the values checked, every wrong one refused.
func startAskedIn(w http.ResponseWriter, r *http.Request) (startAsked, error) {
	fields, err := jsonObjectIn(w, r)
	if err != nil {
		return startAsked{}, err
	}

	var (
		workspaceID, name, language *string
		recorded                    *bool
		refused                     []valueRefused
	)
	if json.Unmarshal(sentOrNull(fields, "workspace_id"), &workspaceID) != nil {
		refused = append(refused, valueRefused{source: errorSource{Pointer: "/workspace_id"}, detail: notAString})
	}
	if json.Unmarshal(sentOrNull(fields, "name"), &name) != nil {
		refused = append(refused, valueRefused{source: errorSource{Pointer: "/name"}, detail: notAString})
	}
	if sent, isSent := fields["recorded"]; isSent {
		if json.Unmarshal(sent, &recorded) != nil || recorded == nil {
			refused = append(refused, valueRefused{source: errorSource{Pointer: "/recorded"}, detail: notABool})
		}
	}
	if json.Unmarshal(sentOrNull(fields, "language"), &language) != nil {
		refused = append(refused, valueRefused{source: errorSource{Pointer: "/language"}, detail: notAString})
	}
	if len(refused) > 0 {
		return startAsked{}, &invalidValuesError{refused: refused}
	}

	asked := startAsked{name: meeting.NoName, choice: meeting.RecordingChoice{Recorded: recorded != nil && *recorded, Language: meeting.NoLanguage}}
	if workspaceID == nil || *workspaceID == "" {
		refused = append(refused, valueRefused{source: errorSource{Pointer: "/workspace_id"}, detail: blank})
	} else if parsed, isOne := canonicalUUID(*workspaceID); isOne {
		asked.workspaceID = parsed
	} else {
		refused = append(refused, valueRefused{source: errorSource{Pointer: "/workspace_id"}, detail: notAUUID})
	}
	if name != nil {
		parsed, err := meeting.ParseName(*name)
		if err != nil {
			refused = append(refused, valueRefused{source: errorSource{Pointer: "/name"}, detail: whyNoName(err)})
		}
		asked.name = parsed
	}
	if language != nil {
		if refusal, isRefused := languageRefusedIn(*language, &asked.choice); isRefused {
			refused = append(refused, refusal)
		}
	}
	if len(refused) > 0 {
		return startAsked{}, &invalidValuesError{refused: refused}
	}
	return asked, nil
}

func whyNoName(err error) string {
	switch {
	case errors.Is(err, meeting.ErrNameTooLong):
		return nameTooLong
	case errors.Is(err, meeting.ErrNameWithControlCharacters):
		return controlCharacters
	default:
		return blank
	}
}

// languageRefusedIn puts the language sent into the choice, or says why it is refused.
func languageRefusedIn(sent string, choice *meeting.RecordingChoice) (valueRefused, bool) {
	const pointer = "/language"
	if sent == "" {
		return valueRefused{source: errorSource{Pointer: pointer}, detail: blank}, true
	}
	language, err := meeting.ParseLanguage(sent)
	if err != nil {
		return valueRefused{source: errorSource{Pointer: pointer}, detail: unknownLanguage}, true
	}
	choice.Language = language
	if choice.Check() != nil {
		return valueRefused{source: errorSource{Pointer: pointer}, detail: languageWithoutARecording}, true
	}
	return valueRefused{}, false
}

// jsonObjectIn reads a plain JSON body that is one object, by its fields.
func jsonObjectIn(w http.ResponseWriter, r *http.Request) (map[string]json.RawMessage, error) {
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" {
		return nil, errBodyNotSentAsJSON
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, bodyAtMost))
	if err != nil {
		return nil, err
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(body, &fields); err != nil || fields == nil {
		return nil, errBodyNotAJSONObject
	}
	return fields, nil
}

// sentOrNull is the field as sent, and JSON's null for one not sent: both mean "none".
func sentOrNull(fields map[string]json.RawMessage, name string) json.RawMessage {
	if sent, isSent := fields[name]; isSent {
		return sent
	}
	return json.RawMessage("null")
}

// canonicalUUID takes only the 8-4-4-4-12 form: uuid.Parse also reads braces, a URN and
// bare hex, which the monolith does not take for an id.
func canonicalUUID(text string) (parsed uuid.UUID, isOne bool) {
	const canonicalLength = 36
	if len(text) != canonicalLength {
		return uuid.UUID{}, false
	}
	parsed, err := uuid.Parse(text)
	return parsed, err == nil
}

type meetingResource struct {
	Type          string               `json:"type"`
	ID            string               `json:"id"`
	Attributes    meetingAttributes    `json:"attributes"`
	Relationships meetingRelationships `json:"relationships"`
	Links         resourceLinks        `json:"links"`
}

type meetingAttributes struct {
	// Name is null when the creator gave none.
	Name      *string           `json:"name"`
	Status    string            `json:"status"`
	Limits    *limitsAttributes `json:"limits"`
	CreatedAt string            `json:"created_at"`
	// EndedAt is null while the meeting is open.
	EndedAt  *string `json:"ended_at"`
	Recorded bool    `json:"recorded"`
	// Language is null when the creator did not give one, and for a meeting not recorded.
	Language *string `json:"language"`
	// RecordingState is null for a meeting not recorded.
	RecordingState *string `json:"recording_state"`
}

type limitsAttributes struct {
	Participants int `json:"participants"`
	Minutes      int `json:"minutes"`
}

type meetingRelationships struct {
	Workspace relationship `json:"workspace"`
	Creator   relationship `json:"creator"`
}

type relationship struct {
	Data resourceIdentifier `json:"data"`
}

type resourceIdentifier struct {
	Type string `json:"type"`
	ID   string `json:"id"`
}

type resourceLinks struct {
	Self string `json:"self"`
}

func documentOf(m meeting.Meeting) resourceDocument {
	return resourceDocument{JSONAPI: jsonAPIObject{Version: "1.1"}, Data: resourceOf(m)}
}

func resourceOf(m meeting.Meeting) meetingResource {
	attributes := meetingAttributes{
		Name:           nameOrNull(m.Name),
		Status:         string(m.Status),
		CreatedAt:      m.CreatedAt.UTC().Format(dateTimeLayout),
		Recorded:       m.Recording.Recorded,
		Language:       languageOrNull(m.Recording.Language),
		RecordingState: recordingStateOrNull(m.RecordingState()),
	}
	if m.Limits != nil {
		attributes.Limits = &limitsAttributes{Participants: m.Limits.Participants, Minutes: m.Limits.Minutes}
	}
	if m.Status == meeting.StatusEnded {
		endedAt := m.EndedAt.UTC().Format(dateTimeLayout)
		attributes.EndedAt = &endedAt
	}

	return meetingResource{
		Type:       "meetings",
		ID:         m.ID.String(),
		Attributes: attributes,
		Relationships: meetingRelationships{
			Workspace: relationship{Data: resourceIdentifier{Type: "workspaces", ID: m.WorkspaceID.String()}},
			Creator:   relationship{Data: resourceIdentifier{Type: "users", ID: strconv.FormatInt(int64(m.CreatorID), 10)}},
		},
		Links: resourceLinks{Self: pathOf(m)},
	}
}

type roomResource struct {
	Type       string         `json:"type"`
	ID         string         `json:"id"`
	Attributes roomAttributes `json:"attributes"`
}

type roomAttributes struct {
	URL      string  `json:"url"`
	Token    string  `json:"token"`
	Recorded bool    `json:"recorded"`
	Language *string `json:"language"`
	// RecordingState is null for a meeting not recorded.
	RecordingState *string `json:"recording_state"`
}

// roomDocumentOf names the room as LiveKit does, by its meeting's id.
func roomDocumentOf(entry meeting.RoomEntry) resourceDocument {
	return resourceDocument{
		JSONAPI: jsonAPIObject{Version: "1.1"},
		Data: roomResource{
			Type: "rooms",
			ID:   entry.MeetingID.String(),
			Attributes: roomAttributes{
				URL:            entry.URL,
				Token:          entry.Token,
				Recorded:       entry.Recording.Recorded,
				Language:       languageOrNull(entry.Recording.Language),
				RecordingState: recordingStateOrNull(entry.RecordingState),
			},
		},
	}
}

func nameOrNull(name meeting.Name) *string {
	if name == meeting.NoName {
		return nil
	}
	given := string(name)
	return &given
}

func languageOrNull(language meeting.Language) *string {
	if language == meeting.NoLanguage {
		return nil
	}
	code := string(language)
	return &code
}

func pathOf(m meeting.Meeting) string {
	return meetingsPath + "/" + m.ID.String()
}

func recordingStateOrNull(state meeting.RecordingState) *string {
	if state == meeting.NoRecording {
		return nil
	}
	name := string(state)
	return &name
}
