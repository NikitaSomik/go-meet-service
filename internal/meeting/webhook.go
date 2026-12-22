package meeting

import (
	"context"
	"uuid"
)

// RoomReport is what a webhook of LiveKit tells: RoomFinished, AudioTrackPublished, or
// NothingToActOn for everything else.
type RoomReport interface{ isRoomReport() }

// RoomFinished says that the room of the meeting is gone.
type RoomFinished struct{ MeetingID uuid.UUID }

// AudioTrackPublished says that a participant began to send audio.
type AudioTrackPublished struct {
	MeetingID uuid.UUID
	TrackID   TrackID
	UserID    UserID
}

// NothingToActOn is a report of something Meet does nothing about, or of a room no meeting
// can have.
type NothingToActOn struct{}

func (RoomFinished) isRoomReport()        {}
func (AudioTrackPublished) isRoomReport() {}
func (NothingToActOn) isRoomReport()      {}

// RoomWebhooks reads what LiveKit tells Meet about its rooms.
type RoomWebhooks interface {
	// Read verifies that LiveKit signed the webhook and tells what it says. It fails with
	// ErrWebhookNotSigned for a webhook that LiveKit's key did not sign, and with
	// ErrWebhookNotRead for one it signed that cannot be read.
	Read(signature string, body []byte) (RoomReport, error)
}

// WebhookTaker does what a webhook of LiveKit asks for.
type WebhookTaker struct {
	webhooks RoomWebhooks
	ender    *Ender
	tracks   *TrackKeeper
	rounds   *Rounds
}

func NewWebhookTaker(webhooks RoomWebhooks, ender *Ender, tracks *TrackKeeper, rounds *Rounds) *WebhookTaker {
	return &WebhookTaker{webhooks: webhooks, ender: ender, tracks: tracks, rounds: rounds}
}

// Take ends the meeting whose room has finished, and keeps an audio track published in a
// recorded meeting and wakes the round to have it recorded. A webhook about anything else,
// or one that comes again, changes nothing and is no error; one LiveKit did not sign is
// ErrWebhookNotSigned, and one it signed that cannot be read ErrWebhookNotRead.
func (w *WebhookTaker) Take(ctx context.Context, signature string, body []byte) error {
	report, err := w.webhooks.Read(signature, body)
	if err != nil {
		return err
	}
	switch told := report.(type) {
	case RoomFinished:
		return w.ender.EndAfterItsRoomFinished(ctx, told.MeetingID)
	case AudioTrackPublished:
		isToBeRecorded, err := w.tracks.KeepPublished(ctx, told)
		if err != nil {
			return err
		}
		if isToBeRecorded {
			w.rounds.Wake()
		}
	}
	return nil
}
