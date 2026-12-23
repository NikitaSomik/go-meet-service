package meeting

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"
	"uuid"
)

var (
	// ErrTranscriberUnavailable says Transcript did not take a recording because it was down
	// or slow: it takes no other one either for now.
	ErrTranscriberUnavailable = errors.New("the recording found no Transcript to take it")
	// ErrRecordingRefused says Transcript answered and did not take the recording.
	ErrRecordingRefused = errors.New("the recording was refused by Transcript")

	errTakenButNotStored = errors.New("the hand-over was not stored")
)

// Recording is what Meet hands over of a meeting that has ended: its tracks, all of them
// settled, and at least one.
type Recording struct {
	MeetingID   uuid.UUID
	WorkspaceID uuid.UUID
	Language    Language
	Tracks      []RecordedTrack
}

// FinishedTracks are the tracks that have a file.
func (r Recording) FinishedTracks() []RecordedTrack {
	var finished []RecordedTrack
	for _, track := range r.Tracks {
		if track.Status == TrackFinished {
			finished = append(finished, track)
		}
	}
	return finished
}

// LostUserIDs are the users with a track that failed, each once. One of them may have
// another track that finished.
func (r Recording) LostUserIDs() []UserID {
	var lost []UserID
	for _, track := range r.Tracks {
		if track.Status == TrackFailed && !slices.Contains(lost, track.UserID) {
			lost = append(lost, track.UserID)
		}
	}
	return lost
}

// Recordings is where the recordings owed to Transcript are kept.
type Recordings interface {
	// ReadyToHandOver returns the recordings of the ended meetings with a track and none
	// unsettled that were not handed over, the meeting that ended first before the others.
	ReadyToHandOver(ctx context.Context) ([]Recording, error)
	// KeepHandedOver keeps when the meeting's recording was handed over; one handed over
	// before keeps its first time.
	KeepHandedOver(ctx context.Context, meetingID uuid.UUID, at time.Time) error
}

// Transcriber is Transcript, as Meet needs it.
type Transcriber interface {
	// Take hands the recording over; the same meeting's again changes nothing there. It
	// fails with ErrTranscriberUnavailable or ErrRecordingRefused.
	Take(ctx context.Context, recording Recording) error
}

// HandOver gives Transcript the recordings of the meetings that have ended.
type HandOver struct {
	recordings  Recordings
	transcriber Transcriber
	now         func() time.Time
	logger      *slog.Logger
	// unansweredFor is the meeting whose recording last found no Transcript.
	unansweredFor uuid.UUID
}

func NewHandOver(recordings Recordings, transcriber Transcriber, now func() time.Time, logger *slog.Logger) *HandOver {
	return &HandOver{recordings: recordings, transcriber: transcriber, now: now, logger: logger}
}

// Run hands over what is ready at once and then at every tick, until ctx is done.
func (h *HandOver) Run(ctx context.Context, ticks <-chan time.Time) {
	for {
		if err := h.HandOverThoseReady(ctx); err != nil && ctx.Err() == nil {
			h.logger.ErrorContext(ctx, "the recordings to hand over were not loaded; the next pass tries again", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticks:
		}
	}
}

// HandOverThoseReady hands over every recording that is ready. One that Transcript refuses
// does not keep the others back; when Transcript is not there, the rest is not tried. What
// was not handed over is logged and stays ready for the next time; what failed only because
// Meet is stopping is not logged. One call at a time.
func (h *HandOver) HandOverThoseReady(ctx context.Context) error {
	ready, err := h.recordings.ReadyToHandOver(ctx)
	if err != nil {
		return fmt.Errorf("hand over the recordings: %w", err)
	}
	for _, recording := range h.beginningAfterTheUnanswered(ready) {
		if err := h.handOver(ctx, recording); err != nil {
			h.logNotHandedOver(ctx, recording.MeetingID, err)
			if errors.Is(err, ErrTranscriberUnavailable) {
				h.unansweredFor = recording.MeetingID
				break
			}
		}
	}
	return nil
}

func (h *HandOver) handOver(ctx context.Context, recording Recording) error {
	if err := h.transcriber.Take(ctx, recording); err != nil {
		return err
	}
	if err := h.recordings.KeepHandedOver(ctx, recording.MeetingID, h.now()); err != nil {
		return fmt.Errorf("%w: %w", errTakenButNotStored, err)
	}
	h.logger.InfoContext(ctx, "a recording was handed over to Transcript", "meeting_id", recording.MeetingID,
		"tracks", len(recording.FinishedTracks()), "lost_users", len(recording.LostUserIDs()))
	return nil
}

// beginningAfterTheUnanswered puts the recording that last found no Transcript, and those
// before it, behind the rest: if it is the only one Transcript never answers about, the
// others still get their turn.
func (h *HandOver) beginningAfterTheUnanswered(ready []Recording) []Recording {
	unanswered := slices.IndexFunc(ready, func(r Recording) bool { return r.MeetingID == h.unansweredFor })
	return slices.Concat(ready[unanswered+1:], ready[:unanswered+1])
}

func (h *HandOver) logNotHandedOver(ctx context.Context, meetingID uuid.UUID, err error) {
	if ctx.Err() != nil {
		return
	}
	switch {
	case errors.Is(err, ErrTranscriberUnavailable):
		h.logger.WarnContext(ctx, "Transcript is not there; the next pass hands the recordings over", "meeting_id", meetingID, "error", err)
	case errors.Is(err, errTakenButNotStored):
		h.logger.ErrorContext(ctx, "Transcript took a recording, but that was not stored; the next pass hands it over again",
			"meeting_id", meetingID, "error", err)
	default:
		h.logger.ErrorContext(ctx, "a recording was not handed over; the next pass tries again", "meeting_id", meetingID, "error", err)
	}
}
