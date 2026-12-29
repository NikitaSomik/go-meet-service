// Package meeting is Meet's domain: a meeting, who may start, list, read, join and end it,
// and what the domain needs from the monolith, from LiveKit and from its storage.
package meeting

import (
	"errors"
	"fmt"
	"time"
	"uuid"
)

var (
	// ErrNotFound is the one answer for a meeting or a workspace that does not exist and
	// for one outside the user's reach, so that neither reveals the other.
	ErrNotFound = errors.New("nothing of that id within the user's reach")
	// ErrMayNotHost refuses a member who lacks host_meetings.
	ErrMayNotHost = errors.New("the member may not host meetings")
	// ErrNotCreator refuses a member who ends a meeting someone else started.
	ErrNotCreator = errors.New("only the creator of the meeting may end it")
	// ErrEnded refuses to join or end a meeting that has ended.
	ErrEnded = errors.New("the meeting has ended")
	// ErrRoomNotOpened says LiveKit did not open the room of a meeting: it was down, slow
	// or refused. Nobody joins a meeting whose room Meet does not know to exist.
	ErrRoomNotOpened = errors.New("LiveKit did not open the room of the meeting")
	// ErrRoomNotClosed says LiveKit did not close the room of a meeting: it was down, slow
	// or refused. The meeting stays open, so that ending it is tried again.
	ErrRoomNotClosed = errors.New("LiveKit did not close the room of the meeting")
	// ErrHeldTooLong says a join or an end has held the meeting, while it waited for
	// LiveKit, for longer than another one waits. The one who asked may ask again.
	ErrHeldTooLong = errors.New("another join or end has held the meeting for too long")
	// ErrWebhookNotSigned refuses a webhook that LiveKit's key did not sign.
	ErrWebhookNotSigned = errors.New("the webhook is not signed with LiveKit's key")
	// ErrWebhookNotRead refuses a webhook that LiveKit signed and Meet cannot read: LiveKit
	// writes its webhooks in a way this Meet does not know.
	ErrWebhookNotRead = errors.New("the webhook is signed by LiveKit and cannot be read")
)

// RoomNotOpenedError is an ErrRoomNotOpened with the meeting and how long LiveKit was
// waited for, for whoever logs the refusal. Cause is LiveKit's error as text: its types
// stay in the adapter.
type RoomNotOpenedError struct {
	MeetingID uuid.UUID
	Waited    time.Duration
	Cause     string
}

func (e *RoomNotOpenedError) Error() string {
	return fmt.Sprintf("open the LiveKit room of meeting %s, for %s: %s: %s", e.MeetingID, e.Waited, ErrRoomNotOpened, e.Cause)
}

func (e *RoomNotOpenedError) Unwrap() error {
	return ErrRoomNotOpened
}

// RoomNotClosedError is an ErrRoomNotClosed with the meeting and how long LiveKit was
// waited for, for whoever logs the refusal. Cause is LiveKit's error as text.
type RoomNotClosedError struct {
	MeetingID uuid.UUID
	Waited    time.Duration
	Cause     string
}

func (e *RoomNotClosedError) Error() string {
	return fmt.Sprintf("close the LiveKit room of meeting %s, for %s: %s: %s", e.MeetingID, e.Waited, ErrRoomNotClosed, e.Cause)
}

func (e *RoomNotClosedError) Unwrap() error {
	return ErrRoomNotClosed
}

type Status string

const (
	StatusOpen  Status = "open"
	StatusEnded Status = "ended"
)

type Meeting struct {
	ID          uuid.UUID
	WorkspaceID uuid.UUID
	CreatorID   UserID
	// Name is NoName when the creator gave none; fixed for the meeting's life.
	Name   Name
	Status Status
	// Limits are those of the plan when the meeting started; nil when it had none.
	Limits    *Limits
	CreatedAt time.Time
	// EndedAt is the zero time while the meeting is open.
	EndedAt time.Time
	// HasRoom turns true on the first join, when the room is opened in LiveKit, and stays
	// true after the room has gone.
	HasRoom   bool
	Recording RecordingChoice
	// HasTracks tells whether an audio track was ever published in a recorded meeting.
	HasTracks bool
	// HandedOverAt is when Transcript took the recording; the zero time until it does.
	HandedOverAt time.Time
}

// End is the one transition a meeting has, whoever ends it: open to ended, for good. A
// meeting that has ended is refused with ErrEnded.
func (m Meeting) End(at time.Time) (Meeting, error) {
	if m.Status == StatusEnded {
		return Meeting{}, ErrEnded
	}
	m.Status, m.EndedAt = StatusEnded, at
	return m, nil
}
