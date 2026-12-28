package meeting

import (
	"context"
	"errors"
	"log/slog"
	"time"
	"uuid"
)

// joinedWithin is how long after its start a meeting waits for its first join.
const joinedWithin = 15 * time.Minute

// Why a round ends a meeting, as the logs say it.
const (
	whyOutOfTime    = "out of time"
	whyNobodyJoined = "nobody joined"
)

var errJoinedMeanwhile = errors.New("the meeting was joined while its end waited for it")

// Ender ends meetings for each of those who can: the creator, the time limit, the wait for
// a first join, and LiveKit, when a room finishes.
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
	return e.endEach(ctx, outOfTime, e.closeRoomAndEnd, whyOutOfTime)
}

// EndThoseNobodyJoined ends every open meeting that no one has joined within a quarter of
// an hour of its start. Those it could not end stay open and are answered for as in
// EndThoseOutOfTime.
func (e *Ender) EndThoseNobodyJoined(ctx context.Context) error {
	notJoined, err := e.meetings.NotJoinedStartedBy(ctx, e.now().Add(-joinedWithin))
	if err != nil {
		return err
	}
	return e.endEach(ctx, notJoined, e.endUnlessJoined, whyNobodyJoined)
}

// endEach tries every meeting and returns the errors of those not ended, joined. One that
// someone else has ended or joined meanwhile is none of them: end has logged it.
func (e *Ender) endEach(
	ctx context.Context,
	due []Meeting,
	end func(ctx context.Context, held Meeting) (Meeting, error),
	why string,
) error {
	var notEnded []error
	for _, m := range due {
		_, err := e.meetings.HoldToEnd(ctx, m.ID, end)
		switch {
		case errors.Is(err, ErrEnded), errors.Is(err, errJoinedMeanwhile):
		case err != nil:
			notEnded = append(notEnded, err)
		default:
			e.logger.InfoContext(ctx, "a round ended the meeting", "meeting_id", m.ID.String(), "why", why)
		}
	}
	return errors.Join(notEnded...)
}

// endUnlessJoined runs while the meeting is held, so a first join at once has either opened
// its room before, and the meeting goes on, or finds it ended.
func (e *Ender) endUnlessJoined(ctx context.Context, held Meeting) (Meeting, error) {
	if held.HasRoom {
		e.logger.InfoContext(ctx, "end: the meeting was joined while this end waited for it", "meeting_id", held.ID.String())
		return Meeting{}, errJoinedMeanwhile
	}
	return e.endNow(ctx, held)
}

// endNow ends the meeting held, unless someone else has.
func (e *Ender) endNow(ctx context.Context, held Meeting) (Meeting, error) {
	ended, err := held.End(e.now())
	if errors.Is(err, ErrEnded) {
		e.logger.InfoContext(ctx, "end: the meeting was ended by someone else while this end waited for it", "meeting_id", held.ID.String())
	}
	return ended, err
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
	ended, err := e.endNow(ctx, held)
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
func (e *Ender) logNotEnded(ctx context.Context, why string, notEnded error) {
	const tryAgain = "a round did not end a meeting; the next one tries again"

	each := []error{notEnded}
	if joined, isJoined := notEnded.(interface{ Unwrap() []error }); isJoined {
		each = joined.Unwrap()
	}
	for _, err := range each {
		var notClosed *RoomNotClosedError
		switch {
		case errors.As(err, &notClosed):
			e.logger.WarnContext(ctx, tryAgain+": LiveKit did not close its room",
				"why", why,
				"meeting_id", notClosed.MeetingID.String(),
				"waited", notClosed.Waited.String(),
				"error", notClosed.Cause,
			)
		case errors.Is(err, ErrRoomNotClosed), errors.Is(err, ErrHeldTooLong):
			e.logger.WarnContext(ctx, tryAgain, "why", why, "error", err)
		default:
			e.logger.ErrorContext(ctx, tryAgain, "why", why, "error", err)
		}
	}
}
