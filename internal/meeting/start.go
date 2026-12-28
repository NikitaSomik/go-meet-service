package meeting

import (
	"context"
	"time"
	"uuid"
)

// Access is what the domain asks the monolith.
type Access interface {
	// OfMember asks for the member the token names. It fails with ErrAccessTokenRefused
	// when the monolith refuses the token, and with ErrAccessUnknown when it does not say.
	OfMember(ctx context.Context, workspaceID uuid.UUID, token AccessToken) (MemberAccess, error)
}

// Meetings is where meetings are kept.
type Meetings interface {
	Add(ctx context.Context, started Meeting) error
	// Find fails with ErrNotFound when no meeting has the id.
	Find(ctx context.Context, id uuid.UUID) (Meeting, error)
	// OfWorkspace returns a page of the workspace's meetings in the status, the last
	// started first, and how many there are; AnyStatus takes them all. A page past the last
	// one has none.
	OfWorkspace(ctx context.Context, workspaceID uuid.UUID, status Status, page Page) (PageOfMeetings, error)
	// HoldForRoom holds the meeting of the id, so that a second call for it waits for
	// this one, and runs open with the meeting as it is then. When open succeeds the
	// meeting is kept as having a room and returned so; when it fails nothing is kept and
	// its error is returned. It fails with ErrNotFound when no meeting has the id, and
	// with ErrHeldTooLong when another call holds the meeting for too long.
	HoldForRoom(ctx context.Context, id uuid.UUID, open func(ctx context.Context, held Meeting) error) (Meeting, error)
	// HoldToEnd holds the meeting of the id as HoldForRoom does and runs end with the
	// meeting as it is then. The meeting that end returns is kept, with its status and
	// when it ended, and returned; when end fails nothing is kept and its error is
	// returned. It fails with ErrNotFound and ErrHeldTooLong as HoldForRoom does.
	HoldToEnd(ctx context.Context, id uuid.UUID, end func(ctx context.Context, held Meeting) (Meeting, error)) (Meeting, error)
	// OutOfTime returns the open meetings whose minutes had run out at the moment. A
	// meeting without limits never runs out.
	OutOfTime(ctx context.Context, at time.Time) ([]Meeting, error)
	// NotJoinedStartedBy returns the open meetings started at the moment or before it whose
	// room no join has opened.
	NotJoinedStartedBy(ctx context.Context, startedAt time.Time) ([]Meeting, error)
}

type Starter struct {
	access   Access
	meetings Meetings
	now      func() time.Time
}

func NewStarter(access Access, meetings Meetings, now func() time.Time) *Starter {
	return &Starter{access: access, meetings: meetings, now: now}
}

// Start opens a meeting in the workspace for a member who holds host_meetings, with the
// plan's limits as they are now, the creator's name for it and their recording choice.
// Someone who is not a member gets ErrNotFound, a member without the permission
// ErrMayNotHost. A choice that Check refuses is refused before the monolith is asked; an
// edge that reads the choice from a request checks it itself first, so that it answers with
// every field refused.
func (s *Starter) Start(ctx context.Context, token AccessToken, workspaceID uuid.UUID, name Name, choice RecordingChoice) (Meeting, error) {
	if err := choice.Check(); err != nil {
		return Meeting{}, err
	}
	access, err := s.access.OfMember(ctx, workspaceID, token)
	if err != nil {
		return Meeting{}, err
	}
	if !access.IsOfAMember() {
		return Meeting{}, ErrNotFound
	}
	if !access.Allows(PermissionHostMeetings) {
		return Meeting{}, ErrMayNotHost
	}

	started := Meeting{
		ID:          uuid.NewV7(),
		WorkspaceID: workspaceID,
		CreatorID:   token.UserID,
		Name:        name,
		Status:      StatusOpen,
		Limits:      access.Limits,
		CreatedAt:   s.now(),
		Recording:   choice,
	}
	if err := s.meetings.Add(ctx, started); err != nil {
		return Meeting{}, err
	}
	return started, nil
}
