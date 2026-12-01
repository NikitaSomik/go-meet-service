package httpapi

import (
	"encoding/json"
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
	tokens  *accesstoken.Verifier
	starter *meeting.Starter
	reader  *meeting.Reader
	joiner  *meeting.Joiner
	ender   *meeting.Ender
	logger  *slog.Logger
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
	workspaceID, err := workspaceIDIn(w, r)
	if err != nil {
		refuse(w, r, m.logger, err)
		return
	}
	started, err := m.starter.Start(r.Context(), token, workspaceID)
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

// liveKitWebhook answers 200 to what LiveKit signed and Meet can read, also when it ends
// no meeting: anything else makes LiveKit send it again.
func (m *meetings) liveKitWebhook(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, webhookAtMost))
	if err != nil {
		refuse(w, r, m.logger, err)
		return
	}
	if err := m.ender.EndForWebhook(r.Context(), r.Header.Get("Authorization"), body); err != nil {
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
func (m *meetings) taking(method string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Allow", method)
		refuse(w, r, m.logger, errMethodNotAllowed)
	})
}

// workspaceIDIn reads `workspace_id` from a plain JSON body; fields Meet does not know
// are ignored, as the monolith ignores them.
func workspaceIDIn(w http.ResponseWriter, r *http.Request) (uuid.UUID, error) {
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" {
		return uuid.UUID{}, errBodyNotSentAsJSON
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, bodyAtMost))
	if err != nil {
		return uuid.UUID{}, err
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(body, &fields); err != nil || fields == nil {
		return uuid.UUID{}, errBodyNotAJSONObject
	}

	const pointer = "/workspace_id"
	sent, isSent := fields["workspace_id"]
	if !isSent || string(sent) == "null" {
		return uuid.UUID{}, &invalidFieldError{pointer: pointer, detail: "This value should not be blank."}
	}
	var text string
	if err := json.Unmarshal(sent, &text); err != nil {
		return uuid.UUID{}, &invalidFieldError{pointer: pointer, detail: "This value should be of type string."}
	}
	if text == "" {
		return uuid.UUID{}, &invalidFieldError{pointer: pointer, detail: "This value should not be blank."}
	}
	workspaceID, isOne := canonicalUUID(text)
	if !isOne {
		return uuid.UUID{}, &invalidFieldError{pointer: pointer, detail: "This value is not a valid UUID."}
	}
	return workspaceID, nil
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
	Status    string            `json:"status"`
	Limits    *limitsAttributes `json:"limits"`
	CreatedAt string            `json:"created_at"`
	// EndedAt is null while the meeting is open.
	EndedAt *string `json:"ended_at"`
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
	attributes := meetingAttributes{
		Status:    string(m.Status),
		CreatedAt: m.CreatedAt.UTC().Format(dateTimeLayout),
	}
	if m.Limits != nil {
		attributes.Limits = &limitsAttributes{Participants: m.Limits.Participants, Minutes: m.Limits.Minutes}
	}
	if m.Status == meeting.StatusEnded {
		endedAt := m.EndedAt.UTC().Format(dateTimeLayout)
		attributes.EndedAt = &endedAt
	}

	return resourceDocument{
		JSONAPI: jsonAPIObject{Version: "1.1"},
		Data: meetingResource{
			Type:       "meetings",
			ID:         m.ID.String(),
			Attributes: attributes,
			Relationships: meetingRelationships{
				Workspace: relationship{Data: resourceIdentifier{Type: "workspaces", ID: m.WorkspaceID.String()}},
				Creator:   relationship{Data: resourceIdentifier{Type: "users", ID: strconv.FormatInt(int64(m.CreatorID), 10)}},
			},
			Links: resourceLinks{Self: pathOf(m)},
		},
	}
}

type roomResource struct {
	Type       string         `json:"type"`
	ID         string         `json:"id"`
	Attributes roomAttributes `json:"attributes"`
}

type roomAttributes struct {
	URL   string `json:"url"`
	Token string `json:"token"`
}

// roomDocumentOf names the room as LiveKit does, by its meeting's id.
func roomDocumentOf(entry meeting.RoomEntry) resourceDocument {
	return resourceDocument{
		JSONAPI: jsonAPIObject{Version: "1.1"},
		Data: roomResource{
			Type:       "rooms",
			ID:         entry.MeetingID.String(),
			Attributes: roomAttributes{URL: entry.URL, Token: entry.Token},
		},
	}
}

func pathOf(m meeting.Meeting) string {
	return meetingsPath + "/" + m.ID.String()
}
