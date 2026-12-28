package meeting

import (
	"context"
	"errors"
	"uuid"
)

// AnyStatus asks for the meetings of a workspace whatever their status.
const AnyStatus Status = ""

var ErrStatusUnknown = errors.New("a meeting is open or ended")

// ParseStatus takes a status written exactly as it is answered; anything else is
// ErrStatusUnknown.
func ParseStatus(written string) (Status, error) {
	status := Status(written)
	if status != StatusOpen && status != StatusEnded {
		return AnyStatus, ErrStatusUnknown
	}
	return status, nil
}

// Page is which part of a list is asked for: pages of Size meetings, counted from 1.
type Page struct {
	Number int
	Size   int
}

// PageOfMeetings is one page of a list, and Total how many meetings there are on all of them.
type PageOfMeetings struct {
	Meetings []Meeting
	Total    int
}

// List gives the meetings of the workspace, the last started first, to a member of it who
// holds view. Anyone else gets ErrNotFound, as for a workspace that does not exist.
func (r *Reader) List(ctx context.Context, token AccessToken, workspaceID uuid.UUID, status Status, page Page) (PageOfMeetings, error) {
	access, err := r.access.OfMember(ctx, workspaceID, token)
	if err != nil {
		return PageOfMeetings{}, err
	}
	if !access.Allows(PermissionView) {
		return PageOfMeetings{}, ErrNotFound
	}
	return r.meetings.OfWorkspace(ctx, workspaceID, status, page)
}
