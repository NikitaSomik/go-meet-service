package meeting

import (
	"context"
	"log/slog"
	"uuid"
)

// Rooms is what the domain asks LiveKit.
type Rooms interface {
	// Open creates the room of the meeting, bounded by its limit of participants; opening
	// a room that is there changes nothing. It fails with ErrRoomNotOpened when LiveKit
	// does not open it, and with another error for a limit no room can have.
	Open(ctx context.Context, of Meeting) error
	// Close closes the room of the meeting, which puts out whoever is in it; closing a room
	// that is not there changes nothing. It fails with ErrRoomNotClosed when LiveKit does
	// not close it.
	Close(ctx context.Context, of Meeting) error
	// EntryFor issues what lets the user into the room of the meeting. It asks LiveKit
	// nothing: the token is signed here.
	EntryFor(joined Meeting, userID UserID) (RoomEntry, error)
}

// RoomEntry is what a browser needs to enter the room of a meeting: where LiveKit is and
// the LiveKit token of one user.
type RoomEntry struct {
	MeetingID uuid.UUID
	// URL is LiveKit's address, as the browser reaches it.
	URL string
	// Token is the LiveKit token of one user for this room.
	Token string
	// Recording is the meeting's, so that the page tells the participant before they enter.
	Recording      RecordingChoice
	RecordingState RecordingState
}

type Joiner struct {
	reader   *Reader
	meetings Meetings
	rooms    Rooms
	logger   *slog.Logger
}

func NewJoiner(reader *Reader, meetings Meetings, rooms Rooms, logger *slog.Logger) *Joiner {
	return &Joiner{reader: reader, meetings: meetings, rooms: rooms, logger: logger}
}

// Join lets whoever may read the meeting into its room, opening the room when this is
// the first join. Anyone else gets ErrNotFound, as for a meeting that does not exist; a
// member gets ErrEnded for a meeting that has ended.
func (j *Joiner) Join(ctx context.Context, token AccessToken, id uuid.UUID) (RoomEntry, error) {
	joined, err := j.reader.Read(ctx, token, id)
	if err != nil {
		return RoomEntry{}, err
	}
	if joined.Status == StatusEnded {
		return RoomEntry{}, ErrEnded
	}
	if !joined.HasRoom {
		joined, err = j.meetings.HoldForRoom(ctx, id, j.openRoomUnlessThereIsOne)
		if err != nil {
			return RoomEntry{}, err
		}
	}
	entry, err := j.rooms.EntryFor(joined, token.UserID)
	if err != nil {
		return RoomEntry{}, err
	}
	entry.Recording, entry.RecordingState = joined.Recording, joined.RecordingState()
	return entry, nil
}

// openRoomUnlessThereIsOne runs while the meeting is held, so of two first joins at once
// the second finds the room of the first. A meeting that ended since it was read gets no
// room.
func (j *Joiner) openRoomUnlessThereIsOne(ctx context.Context, held Meeting) error {
	if held.Status == StatusEnded {
		j.logger.InfoContext(ctx, "join: the meeting ended while the join waited for it", "meeting_id", held.ID.String())
		return ErrEnded
	}
	if held.HasRoom {
		j.logger.InfoContext(ctx, "join: another join opened the room meanwhile", "meeting_id", held.ID.String())
		return nil
	}
	return j.rooms.Open(ctx, held)
}
