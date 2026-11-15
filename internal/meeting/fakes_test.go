package meeting_test

import (
	"context"
	"errors"
	"fmt"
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
	// roomsKept counts the meetings that were kept as having a room.
	roomsKept int
	// changedMeanwhile, when set, is what another request did to a meeting after this one
	// read it.
	changedMeanwhile func(*meeting.Meeting)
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

// HoldForRoom is the one of a single goroutine: nothing else holds the meeting meanwhile.
// What happened to the meeting between its read and its hold is set in changedMeanwhile.
func (f *fakeMeetings) HoldForRoom(ctx context.Context, id uuid.UUID, open func(ctx context.Context, held meeting.Meeting) error) (meeting.Meeting, error) {
	held, err := f.Find(ctx, id)
	if err != nil {
		return meeting.Meeting{}, err
	}
	if f.changedMeanwhile != nil {
		f.changedMeanwhile(&held)
		f.kept[id] = held
	}
	if err := open(ctx, held); err != nil {
		return meeting.Meeting{}, err
	}
	if !held.HasRoom {
		f.roomsKept++
	}
	held.HasRoom = true
	f.kept[id] = held
	return held, nil
}

// fakeRooms opens rooms as LiveKit would and remembers for which meetings; while down, it
// opens none.
type fakeRooms struct {
	opened []meeting.Meeting
	down   bool
}

func (f *fakeRooms) Open(_ context.Context, of meeting.Meeting) error {
	if f.down {
		return meeting.ErrRoomNotOpened
	}
	f.opened = append(f.opened, of)
	return nil
}

func (f *fakeRooms) EntryFor(joined meeting.Meeting, userID meeting.UserID) (meeting.RoomEntry, error) {
	return meeting.RoomEntry{
		MeetingID: joined.ID,
		URL:       "wss://livekit.example.com",
		Token:     fmt.Sprintf("the LiveKit token of user %d for the room %s", userID, joined.ID),
	}, nil
}
