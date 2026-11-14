// Package meeting is Meet's domain: a meeting, who may start and read it, and what the
// domain needs from the monolith and from its storage.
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
}
