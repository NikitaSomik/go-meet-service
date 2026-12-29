package httpapi

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"github.com/nikitasomik/go-meet-service/internal/accesstoken"
	"github.com/nikitasomik/go-meet-service/internal/meeting"
)

const jsonAPIMediaType = "application/vnd.api+json"

// jsonAPIObject is the top-level "jsonapi" member every document carries, as the
// monolith's documents do.
type jsonAPIObject struct {
	Version string `json:"version"`
}

type resourceDocument struct {
	JSONAPI jsonAPIObject `json:"jsonapi"`
	Data    any           `json:"data"`
}

type errorDocument struct {
	JSONAPI jsonAPIObject `json:"jsonapi"`
	Errors  []errorObject `json:"errors"`
}

type errorObject struct {
	Status string       `json:"status"`
	Detail string       `json:"detail"`
	Source *errorSource `json:"source,omitempty"`
}

// errorSource names what in the request the error is about: a value in the body, by its
// JSON Pointer, a query parameter or a header.
type errorSource struct {
	Pointer   string `json:"pointer,omitempty"`
	Parameter string `json:"parameter,omitempty"`
	Header    string `json:"header,omitempty"`
}

var (
	errNoAccessToken      = errors.New("the request carries no access_token cookie")
	errForeignOrigin      = errors.New("the request was sent by a page of another origin")
	errMethodNotAllowed   = errors.New("the path does not take the request's method")
	errBodyNotSentAsJSON  = errors.New("the request body is not sent as application/json")
	errBodyNotAJSONObject = errors.New("the request body is not a JSON object")
)

// valueRefused is a value the client sent, by where in the request it is, and why it is
// refused.
type valueRefused struct {
	source errorSource
	detail string
}

// invalidValuesError refuses values of a request, each with its reason.
type invalidValuesError struct {
	refused []valueRefused
}

func (e *invalidValuesError) Error() string {
	reasons := make([]string, 0, len(e.refused))
	for _, value := range e.refused {
		reasons = append(reasons, value.source.Pointer+value.source.Parameter+": "+value.detail)
	}
	return strings.Join(reasons, "; ")
}

// refusalsOf is the one place where an error becomes a status and what the client reads:
// one error object, or one for each value refused. An error it does not know is a 500.
func refusalsOf(err error) (status int, refusals []errorObject) {
	var invalidValues *invalidValuesError
	if errors.As(err, &invalidValues) {
		for _, value := range invalidValues.refused {
			refusals = append(refusals, errorObject{Detail: value.detail, Source: &value.source})
		}
		return http.StatusUnprocessableEntity, refusals
	}
	status, refusal := refusalOf(err)
	return status, []errorObject{refusal}
}

func refusalOf(err error) (status int, refusal errorObject) {
	var bodyTooLarge *http.MaxBytesError
	switch {
	case errors.Is(err, errNoAccessToken), errors.Is(err, accesstoken.ErrInvalid), errors.Is(err, meeting.ErrAccessTokenRefused),
		errors.Is(err, meeting.ErrWebhookNotSigned):
		return http.StatusUnauthorized, errorObject{Detail: "Unauthorized."}
	case errors.Is(err, meeting.ErrMayNotHost), errors.Is(err, meeting.ErrNotCreator):
		return http.StatusForbidden, errorObject{Detail: "Forbidden."}
	case errors.Is(err, errForeignOrigin):
		return http.StatusForbidden, errorObject{Detail: "Forbidden.", Source: &errorSource{Header: "Origin"}}
	case errors.Is(err, meeting.ErrNotFound):
		return http.StatusNotFound, errorObject{Detail: "Not Found."}
	case errors.Is(err, errMethodNotAllowed):
		return http.StatusMethodNotAllowed, errorObject{Detail: "Method Not Allowed."}
	case errors.Is(err, meeting.ErrEnded):
		return http.StatusConflict, errorObject{Detail: "The meeting has ended."}
	case errors.Is(err, meeting.ErrAccessUnknown), errors.Is(err, meeting.ErrRoomNotOpened),
		errors.Is(err, meeting.ErrRoomNotClosed), errors.Is(err, meeting.ErrHeldTooLong):
		return http.StatusServiceUnavailable, errorObject{Detail: "Service Unavailable."}
	case errors.Is(err, errBodyNotSentAsJSON):
		return http.StatusUnsupportedMediaType, errorObject{
			Detail: "The request body must be sent as application/json.",
			Source: &errorSource{Header: "Content-Type"},
		}
	case errors.As(err, &bodyTooLarge):
		return http.StatusRequestEntityTooLarge, errorObject{Detail: "Content Too Large."}
	case errors.Is(err, errBodyNotAJSONObject), errors.Is(err, errQueryNotDecoded), errors.Is(err, meeting.ErrWebhookNotRead):
		return http.StatusBadRequest, errorObject{Detail: "Bad Request."}
	default:
		return http.StatusInternalServerError, errorObject{Detail: "Server Error."}
	}
}

func refuse(w http.ResponseWriter, r *http.Request, logger *slog.Logger, err error) {
	status, refusals := refusalsOf(err)
	for i := range refusals {
		refusals[i].Status = strconv.Itoa(status)
	}

	switch {
	case errors.Is(err, meeting.ErrAccessUnknown):
		logMonolithNotSaying(r, logger, err)
	case errors.Is(err, meeting.ErrRoomNotOpened), errors.Is(err, meeting.ErrRoomNotClosed):
		logLiveKitFailing(r, logger, err)
	case errors.Is(err, meeting.ErrHeldTooLong):
		logger.WarnContext(r.Context(), "refused: another join or end held the meeting for too long", "error", err)
	case errors.Is(err, meeting.ErrWebhookNotSigned):
		logger.WarnContext(r.Context(), "refused: a webhook that LiveKit's key did not sign", "error", err)
	case errors.Is(err, errForeignOrigin):
		logger.WarnContext(r.Context(), "refused: a request sent by a page of another origin", "origin", r.Header.Get("Origin"))
	case errors.Is(err, meeting.ErrWebhookNotRead):
		logger.ErrorContext(r.Context(), "refused: a webhook that LiveKit signed and Meet cannot read", "error", err)
	case status == http.StatusInternalServerError:
		logger.ErrorContext(r.Context(), "refused: an error Meet has no answer for", "error", err)
	}
	writeDocument(w, r, logger, status, errorDocument{JSONAPI: jsonAPIObject{Version: "1.1"}, Errors: refusals})
}

func logMonolithNotSaying(r *http.Request, logger *slog.Logger, err error) {
	const message = "refused: the monolith did not say what the member may do"

	var unknown *meeting.AccessUnknownError
	if !errors.As(err, &unknown) {
		logger.WarnContext(r.Context(), message, "error", err)
		return
	}
	logger.WarnContext(r.Context(), message,
		"workspace_id", unknown.WorkspaceID.String(),
		"user_id", int64(unknown.UserID),
		"waited", unknown.Waited.String(),
		"error", unknown.Cause,
	)
}

// logLiveKitFailing writes what LiveKit was asked, for which meeting and how long it was
// waited for.
func logLiveKitFailing(r *http.Request, logger *slog.Logger, err error) {
	var (
		notOpened *meeting.RoomNotOpenedError
		notClosed *meeting.RoomNotClosedError
	)
	switch {
	case errors.As(err, &notOpened):
		logger.WarnContext(r.Context(), "refused: LiveKit did not open the room of a meeting",
			"meeting_id", notOpened.MeetingID.String(), "waited", notOpened.Waited.String(), "error", notOpened.Cause,
		)
	case errors.As(err, &notClosed):
		logger.WarnContext(r.Context(), "refused: LiveKit did not close the room of a meeting",
			"meeting_id", notClosed.MeetingID.String(), "waited", notClosed.Waited.String(), "error", notClosed.Cause,
		)
	default:
		logger.WarnContext(r.Context(), "refused: LiveKit did not open or close the room of a meeting", "error", err)
	}
}

func writeDocument(w http.ResponseWriter, r *http.Request, logger *slog.Logger, status int, document any) {
	body, err := json.Marshal(document)
	if err != nil {
		logger.ErrorContext(r.Context(), "a document could not be encoded", "error", err)
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", jsonAPIMediaType)
	if w.Header().Get("Cache-Control") == "" {
		w.Header().Set("Cache-Control", "no-cache, private")
	}
	w.WriteHeader(status)
	// A failed write means the client has gone; there is nobody left to tell.
	_, _ = w.Write(body)
}
