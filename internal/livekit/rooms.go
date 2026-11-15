// Package livekit is Meet's adapter of LiveKit: the one place that speaks LiveKit's words
// and imports its SDK.
package livekit

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/url"
	"strconv"
	"time"

	"github.com/livekit/protocol/auth"
	lkproto "github.com/livekit/protocol/livekit"
	lksdk "github.com/livekit/server-sdk-go/v2"
	"github.com/twitchtv/twirp"

	"github.com/nikitasomik/go-meet-service/internal/meeting"
)

// Server is a LiveKit server and the key Meet holds for it.
type Server struct {
	// URL is where Meet reaches LiveKit's API.
	URL *url.URL
	// PublicURL is where a browser reaches LiveKit; inside Docker the two differ.
	PublicURL *url.URL
	APIKey    string
	APISecret string
}

// A LiveKit token is used once, to connect; LiveKit renews it for whoever is in the room.
// A short life keeps a token from letting in a user who has lost the workspace since.
const tokenIsGoodFor = 10 * time.Minute

type Rooms struct {
	client        *lksdk.RoomServiceClient
	publicURL     string
	apiKey        string
	apiSecret     string
	answersWithin time.Duration
}

func NewRooms(server Server, answersWithin time.Duration) *Rooms {
	return &Rooms{
		client:        lksdk.NewRoomServiceClient(server.URL.String(), server.APIKey, server.APISecret),
		publicURL:     server.PublicURL.String(),
		apiKey:        server.APIKey,
		apiSecret:     server.APISecret,
		answersWithin: answersWithin,
	}
}

// Open creates the room named by the meeting's id. LiveKit answers with the room that is
// there when one of that name exists, so opening twice is safe.
func (r *Rooms) Open(ctx context.Context, of meeting.Meeting) error {
	room := &lkproto.CreateRoomRequest{Name: of.ID.String()}
	if of.Limits != nil {
		if of.Limits.Participants < 1 || of.Limits.Participants > math.MaxUint32 {
			return fmt.Errorf("create the LiveKit room of meeting %s: a limit of %d participants is not one", of.ID, of.Limits.Participants)
		}
		room.MaxParticipants = uint32(of.Limits.Participants)
	}

	ctx, cancel := context.WithTimeout(ctx, r.answersWithin)
	defer cancel()
	asked := time.Now()
	if _, err := r.client.CreateRoom(ctx, room); err != nil {
		return &meeting.RoomNotOpenedError{
			MeetingID: of.ID,
			Waited:    time.Since(asked).Round(time.Millisecond),
			Cause:     err.Error(),
		}
	}
	return nil
}

// Close deletes the room named by the meeting's id, which disconnects whoever is in it.
// LiveKit closes an empty room by itself, so a room it says it does not have is closed.
func (r *Rooms) Close(ctx context.Context, of meeting.Meeting) error {
	ctx, cancel := context.WithTimeout(ctx, r.answersWithin)
	defer cancel()
	asked := time.Now()
	_, err := r.client.DeleteRoom(ctx, &lkproto.DeleteRoomRequest{Room: of.ID.String()})
	var refusal twirp.Error
	if errors.As(err, &refusal) && refusal.Code() == twirp.NotFound {
		return nil
	}
	if err != nil {
		return &meeting.RoomNotClosedError{
			MeetingID: of.ID,
			Waited:    time.Since(asked).Round(time.Millisecond),
			Cause:     err.Error(),
		}
	}
	return nil
}

// EntryFor signs a token that lets the user, and nobody else, join the meeting's room,
// and nothing more: the identity is the user's id, so a second device takes the place of
// the first.
func (r *Rooms) EntryFor(joined meeting.Meeting, userID meeting.UserID) (meeting.RoomEntry, error) {
	token, err := auth.NewAccessToken(r.apiKey, r.apiSecret).
		SetIdentity(strconv.FormatInt(int64(userID), 10)).
		SetVideoGrant(&auth.VideoGrant{RoomJoin: true, Room: joined.ID.String()}).
		SetValidFor(tokenIsGoodFor).
		ToJWT()
	if err != nil {
		return meeting.RoomEntry{}, fmt.Errorf("issue a LiveKit token of user %d for meeting %s: %w", userID, joined.ID, err)
	}
	return meeting.RoomEntry{MeetingID: joined.ID, URL: r.publicURL, Token: token}, nil
}
