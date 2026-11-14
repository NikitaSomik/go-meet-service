package meeting_test

import (
	"context"
	"errors"
	"uuid"

	"github.com/nikitasomik/go-meet-service/internal/meeting"
)

// errStorageFailed stands for any failure of the place meetings are kept.
var errStorageFailed = errors.New("the storage failed")

// fakeAccess answers as the monolith would for the members it was given; anyone else is
// not a member. With unknown set, it does not say.
type fakeAccess struct {
	ofMembers map[member]meeting.MemberAccess
	unknown   bool
	asked     int
}

type member struct {
	workspaceID uuid.UUID
	userID      meeting.UserID
}

func (f *fakeAccess) OfMember(_ context.Context, workspaceID uuid.UUID, userID meeting.UserID) (meeting.MemberAccess, error) {
	f.asked++
	if f.unknown {
		return meeting.MemberAccess{}, meeting.ErrAccessUnknown
	}
	return f.ofMembers[member{workspaceID, userID}], nil
}

type fakeMeetings struct {
	kept   map[uuid.UUID]meeting.Meeting
	failed bool
}

func (f *fakeMeetings) Add(_ context.Context, started meeting.Meeting) error {
	if f.failed {
		return errStorageFailed
	}
	if f.kept == nil {
		f.kept = map[uuid.UUID]meeting.Meeting{}
	}
	f.kept[started.ID] = started
	return nil
}

func (f *fakeMeetings) Find(_ context.Context, id uuid.UUID) (meeting.Meeting, error) {
	if f.failed {
		return meeting.Meeting{}, errStorageFailed
	}
	found, isKept := f.kept[id]
	if !isKept {
		return meeting.Meeting{}, meeting.ErrNotFound
	}
	return found, nil
}
