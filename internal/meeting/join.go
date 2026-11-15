package meeting

import (
	"context"
	"uuid"
)

// Rooms is what the domain asks LiveKit.
type Rooms interface {
	// Open creates the room of the meeting, bounded by its limit of participants; opening
	// a room that is there changes nothing. It fails with ErrRoomNotOpened.
	Open(ctx context.Context, of Meeting) error
	// EntryFor issues what lets the user into the room of the meeting. It asks LiveKit
	// nothing: the token is signed here.
	EntryFor(joined Meeting, userID UserID) (RoomEntry, error)
}

// RoomEntry is what a browser needs to enter the room of a meeting.
type RoomEntry struct {
	MeetingID uuid.UUID
	// URL is LiveKit's address, as the browser reaches it.
	URL string
	// Token is the LiveKit token of one user for this room.
	Token string
}

type Joiner struct {
	access   Access
	meetings Meetings
	rooms    Rooms
}

func NewJoiner(access Access, meetings Meetings, rooms Rooms) *Joiner {
	return &Joiner{access: access, meetings: meetings, rooms: rooms}
}

// Join lets a member of the meeting's workspace who holds view into its room, opening the
// room when this is the first join. Anyone else gets ErrNotFound, as for a meeting that
// does not exist; a member gets ErrEnded for a meeting that has ended.
func (j *Joiner) Join(ctx context.Context, userID UserID, id uuid.UUID) (RoomEntry, error) {
	found, err := j.meetings.Find(ctx, id)
	if err != nil {
		return RoomEntry{}, err
	}
	access, err := j.access.OfMember(ctx, found.WorkspaceID, userID)
	if err != nil {
		return RoomEntry{}, err
	}
	if !access.Allows(PermissionView) {
		return RoomEntry{}, ErrNotFound
	}
	if found.Status == StatusEnded {
		return RoomEntry{}, ErrEnded
	}

	joined := found
	if !found.HasRoom {
		joined, err = j.meetings.Update(ctx, id, j.openRoomUnlessThereIsOne)
		if err != nil {
			return RoomEntry{}, err
		}
	}
	return j.rooms.EntryFor(joined, userID)
}

// openRoomUnlessThereIsOne runs while the meeting is held, so of two first joins at once
// the second finds the room of the first. A meeting that ended since it was found gets no
// room.
func (j *Joiner) openRoomUnlessThereIsOne(ctx context.Context, held *Meeting) error {
	if held.Status == StatusEnded {
		return ErrEnded
	}
	if held.HasRoom {
		return nil
	}
	if err := j.rooms.Open(ctx, *held); err != nil {
		return err
	}
	held.HasRoom = true
	return nil
}
