package livekit

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"fmt"
	"strings"
	"uuid"

	"github.com/livekit/protocol/auth"
	lkproto "github.com/livekit/protocol/livekit"
	"google.golang.org/protobuf/encoding/protojson"

	"github.com/nikitasomik/go-meet-service/internal/meeting"
)

const roomFinished = "room_finished"

// Webhooks reads LiveKit's webhooks, which it signs with the key Meet holds for it. It
// does what the SDK's webhook.ReceiveWebhookEvent does, without the *http.Request that one
// takes, and takes no key but Meet's.
type Webhooks struct {
	apiKey    string
	apiSecret string
}

func NewWebhooks(server Server) *Webhooks {
	return &Webhooks{apiKey: server.APIKey, apiSecret: server.APISecret}
}

// FinishedRoomIn takes the webhook's Authorization header as its signature: a token
// signed with the API secret that carries the SHA-256 of the body. The body is read only
// once the signature holds.
func (w *Webhooks) FinishedRoomIn(signature string, body []byte) (meetingID uuid.UUID, isOfAMeeting bool, err error) {
	if err := w.verify(signature, body); err != nil {
		return uuid.UUID{}, false, err
	}

	event := &lkproto.WebhookEvent{}
	// A later LiveKit may send fields this SDK does not know.
	if err := (protojson.UnmarshalOptions{DiscardUnknown: true}).Unmarshal(body, event); err != nil {
		return uuid.UUID{}, false, fmt.Errorf("%w: %s", meeting.ErrWebhookNotRead, err.Error())
	}
	if event.GetEvent() != roomFinished {
		return uuid.UUID{}, false, nil
	}
	meetingID, isOfAMeeting = meetingOfRoom(event.GetRoom().GetName())
	return meetingID, isOfAMeeting, nil
}

func (w *Webhooks) verify(signature string, body []byte) error {
	token, err := auth.ParseAPIToken(signature)
	if err != nil {
		return fmt.Errorf("%w: its Authorization header is not a token", meeting.ErrWebhookNotSigned)
	}
	if subtle.ConstantTimeCompare([]byte(token.APIKey()), []byte(w.apiKey)) != 1 {
		return fmt.Errorf("%w: its token is not issued by Meet's API key", meeting.ErrWebhookNotSigned)
	}
	_, claims, err := token.Verify(w.apiSecret)
	if err != nil {
		return fmt.Errorf("%w: %s", meeting.ErrWebhookNotSigned, err.Error())
	}
	digest := sha256.Sum256(body)
	if subtle.ConstantTimeCompare([]byte(claims.Sha256), []byte(base64.StdEncoding.EncodeToString(digest[:]))) != 1 {
		return fmt.Errorf("%w: its token is signed for another body", meeting.ErrWebhookNotSigned)
	}
	return nil
}

// meetingOfRoom reads a room's name as Meet writes it, the meeting's id in lower case. A
// room named otherwise is not one Meet opened.
func meetingOfRoom(name string) (meetingID uuid.UUID, isOfAMeeting bool) {
	const canonicalLength = 36
	if len(name) != canonicalLength || name != strings.ToLower(name) {
		return uuid.UUID{}, false
	}
	meetingID, err := uuid.Parse(name)
	return meetingID, err == nil
}
