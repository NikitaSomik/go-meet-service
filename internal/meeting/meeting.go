// Package meeting is Meet's domain: a meeting, who may start, read and join it, and what
// the domain needs from the monolith, from LiveKit and from its storage.
package meeting

import (
	"errors"
	"time"
	"uuid"
)

var (
	// ErrNotFound is the one answer for a meeting or a workspace that does not exist and
	// for one outside the user's reach, so that neither reveals the other.
	ErrNotFound = errors.New("nothing of that id within the user's reach")
	// ErrMayNotHost refuses a member who lacks host_meetings.
	ErrMayNotHost = errors.New("the member may not host meetings")
	// ErrEnded refuses to join a meeting that has ended.
	ErrEnded = errors.New("the meeting has ended")
	// ErrRoomNotOpened says LiveKit did not open the room of a meeting: it was down, slow
	// or refused. Nobody joins a meeting whose room Meet does not know to exist.
	ErrRoomNotOpened = errors.New("LiveKit did not open the room of the meeting")
)

type Status string

const (
	StatusOpen  Status = "open"
	StatusEnded Status = "ended"
)

type Meeting struct {
	ID          uuid.UUID
	WorkspaceID uuid.UUID
	CreatorID   UserID
	Status      Status
	// Limits are those of the plan when the meeting started; nil when it had none.
	Limits    *Limits
	CreatedAt time.Time
	// HasRoom turns true on the first join, when the room is opened in LiveKit.
	HasRoom bool
}
