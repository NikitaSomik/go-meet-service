package meeting

import (
	"context"
	"errors"
	"log/slog"
	"time"
	"uuid"
)

// Ender ends meetings for each of the three who can: the creator, the time limit and
// LiveKit, when a room finishes.
type Ender struct {
	reader   *Reader
	meetings Meetings
	rooms    Rooms
	now      func() time.Time
	logger   *slog.Logger
}

func NewEnder(reader *Reader, meetings Meetings, rooms Rooms, now func() time.Time, logger *slog.Logger) *Ender {
	return &Ender{reader: reader, meetings: meetings, rooms: rooms, now: now, logger: logger}
}

// EndBy ends the meeting for its creator and closes its room. Whoever may not read the
// meeting gets ErrNotFound, as for a meeting that does not exist; another member gets
// ErrNotCreator; the creator gets ErrEnded for a meeting that has ended.
func (e *Ender) EndBy(ctx context.Context, token AccessToken, id uuid.UUID) error {
	found, err := e.reader.Read(ctx, token, id)
	if err != nil {
		return err
	}
	if found.CreatorID != token.UserID {
		return ErrNotCreator
	}
	if found.Status == StatusEnded {
		return ErrEnded
	}
	_, err = e.meetings.HoldToEnd(ctx, id, e.closeRoomAndEnd)
	return err
}

// EndThoseOutOfTime ends every open meeting whose minutes have run out and closes its
// room. One that cannot be ended does not keep the others open: its error is returned
// once all were tried, and the meeting stays open for the next time.
func (e *Ender) EndThoseOutOfTime(ctx context.Context) error {
	outOfTime, err := e.meetings.OutOfTime(ctx, e.now())
	if err != nil {
		return err
	}

	var notEnded []error
	for _, m := range outOfTime {
		_, err := e.meetings.HoldToEnd(ctx, m.ID, e.closeRoomAndEnd)
		switch {
		case errors.Is(err, ErrEnded):
			// closeRoomAndEnd has logged who was faster.
		case err != nil:
			notEnded = append(notEnded, err)
		default:
			e.logger.InfoContext(ctx, "the meeting ran out of time and was ended", "meeting_id", m.ID.String())
		}
	}
	return errors.Join(notEnded...)
}

// EndAfterItsRoomFinished ends the meeting whose room LiveKit says has finished. An id no
// meeting has and a meeting that has ended change nothing and are no error.
func (e *Ender) EndAfterItsRoomFinished(ctx context.Context, id uuid.UUID) error {
	_, err := e.meetings.HoldToEnd(ctx, id, func(_ context.Context, held Meeting) (Meeting, error) {
		return held.End(e.now())
	})
	if errors.Is(err, ErrNotFound) || errors.Is(err, ErrEnded) {
		return nil
	}
	return err
}

// closeRoomAndEnd runs while the meeting is held, so a join at once has either opened its
// room before, and the room is closed here, or finds the meeting ended.
func (e *Ender) closeRoomAndEnd(ctx context.Context, held Meeting) (Meeting, error) {
	ended, err := held.End(e.now())
	if errors.Is(err, ErrEnded) {
		e.logger.InfoContext(ctx, "end: the meeting was ended by someone else while this end waited for it", "meeting_id", held.ID.String())
	}
	if err != nil {
		return Meeting{}, err
	}
	if held.HasRoom {
		if err := e.rooms.Close(ctx, held); err != nil {
			return Meeting{}, err
		}
	}
	return ended, nil
}

// logNotEnded writes one line for each meeting a round did not end. LiveKit not closing a
// room and a meeting held by a join are warnings: the next round tries again.
func (e *Ender) logNotEnded(ctx context.Context, notEnded error) {
	const tryAgain = "a meeting out of time was not ended; the next round tries again"

	each := []error{notEnded}
	if joined, isJoined := notEnded.(interface{ Unwrap() []error }); isJoined {
		each = joined.Unwrap()
	}
	for _, err := range each {
		var notClosed *RoomNotClosedError
		switch {
		case errors.As(err, &notClosed):
			e.logger.WarnContext(ctx, tryAgain+": LiveKit did not close its room",
				"meeting_id", notClosed.MeetingID.String(),
				"waited", notClosed.Waited.String(),
				"error", notClosed.Cause,
			)
		case errors.Is(err, ErrRoomNotClosed), errors.Is(err, ErrHeldTooLong):
			e.logger.WarnContext(ctx, tryAgain, "error", err)
		default:
			e.logger.ErrorContext(ctx, tryAgain, "error", err)
		}
	}
}
