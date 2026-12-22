package livekit

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"fmt"
	"strconv"
	"strings"
	"uuid"

	"github.com/livekit/protocol/auth"
	lkproto "github.com/livekit/protocol/livekit"
	"google.golang.org/protobuf/encoding/protojson"

	"github.com/nikitasomik/go-meet-service/internal/meeting"
)

const (
	roomFinished   = "room_finished"
	trackPublished = "track_published"
)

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

// Read takes the webhook's Authorization header as its signature: a token signed with the
// API secret that carries the SHA-256 of the body. The body is read only once the signature
// holds.
func (w *Webhooks) Read(signature string, body []byte) (meeting.RoomReport, error) {
	if err := w.verify(signature, body); err != nil {
		return nil, err
	}

	event := &lkproto.WebhookEvent{}
	// A later LiveKit may send fields this SDK does not know.
	if err := (protojson.UnmarshalOptions{DiscardUnknown: true}).Unmarshal(body, event); err != nil {
		return nil, fmt.Errorf("%w: %s", meeting.ErrWebhookNotRead, err.Error())
	}
	meetingID, isOfAMeeting := meetingOfRoom(event.GetRoom().GetName())
	if !isOfAMeeting {
		return meeting.NothingToActOn{}, nil
	}
	switch event.GetEvent() {
	case roomFinished:
		return meeting.RoomFinished{MeetingID: meetingID}, nil
	case trackPublished:
		return publishedIn(meetingID, event), nil
	default:
		return meeting.NothingToActOn{}, nil
	}
}

// publishedIn reads the track a participant published. Its kind is looked at only when the
// track is there: audio is the kind LiveKit's messages leave out.
func publishedIn(meetingID uuid.UUID, event *lkproto.WebhookEvent) meeting.RoomReport {
	track := event.GetTrack()
	if track.GetSid() == "" || track.GetType() != lkproto.TrackType_AUDIO {
		return meeting.NothingToActOn{}
	}
	// The identity Meet gives a participant is the user's id; whoever has another one did
	// not come in with Meet's token.
	userID, err := strconv.ParseInt(event.GetParticipant().GetIdentity(), 10, 64)
	if err != nil {
		return meeting.NothingToActOn{}
	}
	return meeting.AudioTrackPublished{MeetingID: meetingID, TrackID: meeting.TrackID(track.GetSid()), UserID: meeting.UserID(userID)}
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
