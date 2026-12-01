package meeting

import (
	"context"
	"uuid"
)

type Reader struct {
	access   Access
	meetings Meetings
}

func NewReader(access Access, meetings Meetings) *Reader {
	return &Reader{access: access, meetings: meetings}
}

// Read returns the meeting to a member of its workspace who holds view. Anyone else gets
// ErrNotFound, as for a meeting that does not exist.
func (r *Reader) Read(ctx context.Context, token AccessToken, id uuid.UUID) (Meeting, error) {
	found, err := r.meetings.Find(ctx, id)
	if err != nil {
		return Meeting{}, err
	}
	access, err := r.access.OfMember(ctx, found.WorkspaceID, token)
	if err != nil {
		return Meeting{}, err
	}
	if !access.Allows(PermissionView) {
		return Meeting{}, ErrNotFound
	}
	return found, nil
}
