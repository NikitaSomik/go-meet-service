package meeting

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"
	"uuid"
)

// roomsAskedAboutAtOnce and tracksStartedAtOnce keep a round from flooding LiveKit; the
// second takes a full meeting of the largest plan in one go.
const (
	roomsAskedAboutAtOnce = 10
	tracksStartedAtOnce   = 50
)

// notAskedAgainWithin is how long after LiveKit did not say that it records a track it is
// not asked again. It may have started and not list the recording yet, and a round may be
// woken right after another; the round of the next tick comes later than this.
const notAskedAgainWithin = 3 * time.Second

// TrackKeeper sees each audio track of a recorded meeting from its publishing to its file.
type TrackKeeper struct {
	meetings Meetings
	tracks   RecordedTracks
	recorder RoomRecorder
	now      func() time.Time
	logger   *slog.Logger

	mu sync.Mutex
	// notStartedAt is when LiveKit last did not say that it records a track.
	notStartedAt map[TrackID]time.Time
}

func NewTrackKeeper(meetings Meetings, tracks RecordedTracks, recorder RoomRecorder, now func() time.Time, logger *slog.Logger) *TrackKeeper {
	return &TrackKeeper{meetings: meetings, tracks: tracks, recorder: recorder, now: now, logger: logger, notStartedAt: map[TrackID]time.Time{}}
}

// KeepPublished keeps the track, waiting to be recorded, when its meeting is recorded, and
// tells whether it is. A track that is kept already stays as it is.
func (k *TrackKeeper) KeepPublished(ctx context.Context, published AudioTrackPublished) (isToBeRecorded bool, err error) {
	of, err := k.meetings.Find(ctx, published.MeetingID)
	if errors.Is(err, ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !of.Recording.Recorded {
		return false, nil
	}
	err = k.tracks.AddOnce(ctx, RecordedTrack{
		ID: published.TrackID, MeetingID: published.MeetingID, UserID: published.UserID, Status: TrackWaiting,
	})
	return err == nil, err
}

// FollowUnsettled has the waiting tracks recorded and learns from LiveKit what became of
// the ones it records. What LiveKit refuses or does not answer is logged and left as it is
// for the next time; what failed only because Meet is stopping is not logged.
func (k *TrackKeeper) FollowUnsettled(ctx context.Context) error {
	unsettled, err := k.tracks.Unsettled(ctx)
	if err != nil {
		return err
	}
	byMeeting := map[uuid.UUID][]UnsettledTrack{}
	for _, track := range unsettled {
		byMeeting[track.MeetingID] = append(byMeeting[track.MeetingID], track)
	}

	rooms := make(chan struct{}, roomsAskedAboutAtOnce)
	starts := make(chan struct{}, tracksStartedAtOnce)
	var following sync.WaitGroup
	for meetingID, tracks := range byMeeting {
		following.Go(func() {
			rooms <- struct{}{}
			listAskedForAt := k.now()
			listed, err := k.recorder.RecordingsOf(ctx, meetingID)
			<-rooms
			if err != nil {
				if ctx.Err() == nil {
					k.logger.WarnContext(ctx, "LiveKit did not tell what it records of a meeting; the next round asks again",
						"meeting_id", meetingID.String(), "error", err)
				}
				return
			}
			for _, track := range tracks {
				following.Go(func() {
					starts <- struct{}{}
					defer func() { <-starts }()
					k.follow(ctx, track, listed, listAskedForAt)
				})
			}
		})
	}
	following.Wait()
	return nil
}

// follow takes one track a step further. LiveKit is asked to record only a track of which it
// lists no recording, or only one that failed to start: a request it did not answer in time
// may have started one, which a list asked for right after it does not show yet.
func (k *TrackKeeper) follow(ctx context.Context, track UnsettledTrack, listed []RoomRecording, listAskedForAt time.Time) {
	recording, isListed := recordingOf(track.ID, listed)
	changed := track.RecordedTrack

	switch {
	case isListed && recording.Status == RoomRecordingFinished:
		changed.Status, changed.File = TrackFinished, recording.File
	case track.Status == TrackWaiting && isListed && recording.Status != RoomRecordingFailed:
		k.logger.InfoContext(ctx, "LiveKit records a track it did not say it would",
			"meeting_id", track.MeetingID.String(), "track_id", string(track.ID))
		changed.Status = TrackRecording
	case track.Status == TrackWaiting && !track.MeetingEndedAt.IsZero():
		k.logFailed(ctx, track, "its meeting ended before LiveKit recorded it")
		changed.Status = TrackFailed
	case track.Status == TrackWaiting && k.wasNotStartedJustBefore(listAskedForAt, track.ID):
		return
	case track.Status == TrackWaiting:
		if err := k.recorder.Record(ctx, track.RecordedTrack); err != nil {
			k.rememberNotStarted(track.ID)
			if ctx.Err() == nil {
				k.logger.WarnContext(ctx, "a track is not recorded yet; the next round tries again",
					"meeting_id", track.MeetingID.String(), "track_id", string(track.ID), "error", err)
			}
			return
		}
		changed.Status = TrackRecording
	case !isListed:
		k.logFailed(ctx, track, "LiveKit does not know its recording")
		changed.Status = TrackFailed
	case recording.Status == RoomRecordingFailed:
		k.logFailed(ctx, track, recording.Failure)
		changed.Status = TrackFailed
	case track.isRecordedTooLongAfterItsMeeting(k.now()):
		k.logFailed(ctx, track, "LiveKit still records it long after its meeting ended")
		changed.Status = TrackFailed
	default:
		return
	}

	k.forgetNotStarted(track.ID)
	if err := k.tracks.Keep(ctx, changed); err != nil && ctx.Err() == nil {
		k.logger.ErrorContext(ctx, "what became of a track was not stored; the next round learns it again",
			"meeting_id", track.MeetingID.String(), "track_id", string(track.ID), "error", err)
	}
}

func (k *TrackKeeper) wasNotStartedJustBefore(listAskedForAt time.Time, id TrackID) bool {
	k.mu.Lock()
	defer k.mu.Unlock()
	at, isRemembered := k.notStartedAt[id]
	return isRemembered && listAskedForAt.Before(at.Add(notAskedAgainWithin))
}

func (k *TrackKeeper) rememberNotStarted(id TrackID) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.notStartedAt[id] = k.now()
}

func (k *TrackKeeper) forgetNotStarted(id TrackID) {
	k.mu.Lock()
	defer k.mu.Unlock()
	delete(k.notStartedAt, id)
}

func (k *TrackKeeper) logFailed(ctx context.Context, track UnsettledTrack, reason string) {
	k.logger.ErrorContext(ctx, "the audio of a participant is lost to the recording",
		"meeting_id", track.MeetingID.String(), "track_id", string(track.ID), "user_id", int64(track.UserID), "reason", reason)
}
