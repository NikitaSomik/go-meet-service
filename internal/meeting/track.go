package meeting

import (
	"context"
	"errors"
	"slices"
	"time"
	"uuid"
)

var (
	// ErrTrackNotRecorded says LiveKit did not start recording a track: it was down, slow or
	// refused. It may have started all the same, when it only did not answer in time.
	ErrTrackNotRecorded = errors.New("LiveKit did not start recording the track")
	// ErrRecordingsNotListed says LiveKit did not tell what it records of a room.
	ErrRecordingsNotListed = errors.New("LiveKit did not list the recordings of the room")
)

// stillRecordedAtMost is how long after its meeting's end a track may still be recorded:
// past it, its file is not waited for.
const stillRecordedAtMost = 10 * time.Minute

// TrackID is LiveKit's id of a participant's track.
type TrackID string

type TrackStatus string

const (
	// TrackWaiting is a track LiveKit was not yet seen to record.
	TrackWaiting   TrackStatus = "waiting"
	TrackRecording TrackStatus = "recording"
	TrackFinished  TrackStatus = "finished"
	TrackFailed    TrackStatus = "failed"
)

// RecordedTrack is one participant's audio track of a recorded meeting, on its way from
// being published to its file in the storage.
type RecordedTrack struct {
	ID        TrackID
	MeetingID uuid.UUID
	UserID    UserID
	Status    TrackStatus
	// File is the zero value until the track is finished.
	File RecordedFile
}

// RecordedFile is a track's audio in the storage.
type RecordedFile struct {
	Key string
	// BeganAt is when the audio in the file begins, which is later than the track's
	// publishing.
	BeganAt time.Time
}

// UnsettledTrack is a track waiting or recording, with the end of its meeting.
type UnsettledTrack struct {
	RecordedTrack
	// MeetingEndedAt is the zero time while the meeting is open.
	MeetingEndedAt time.Time
}

func (t UnsettledTrack) isRecordedTooLongAfterItsMeeting(now time.Time) bool {
	return !t.MeetingEndedAt.IsZero() && !now.Before(t.MeetingEndedAt.Add(stillRecordedAtMost))
}

// RecordedTracks is where the domain keeps the tracks of recorded meetings.
type RecordedTracks interface {
	// AddOnce keeps the track unless one of its id is kept already, which it leaves as it is.
	AddOnce(ctx context.Context, published RecordedTrack) error
	// Unsettled returns every track waiting or recording.
	Unsettled(ctx context.Context) ([]UnsettledTrack, error)
	// Keep stores what became of a track that was added. One that is finished or failed
	// already stays as it is.
	Keep(ctx context.Context, changed RecordedTrack) error
}

type RoomRecordingStatus int

const (
	RoomRecordingRunning RoomRecordingStatus = iota
	RoomRecordingFinished
	// RoomRecordingFailed is one that ended without a file.
	RoomRecordingFailed
)

// RoomRecording is what LiveKit says of one recording of a track in a room.
type RoomRecording struct {
	TrackID TrackID
	Status  RoomRecordingStatus
	// File is the zero value unless the recording has finished.
	File RecordedFile
	// Failure is what LiveKit says went wrong, as text, for the log.
	Failure string
}

// RoomRecorder is what the domain asks LiveKit about recording.
type RoomRecorder interface {
	// Record starts recording the track into the storage. It fails with
	// ErrTrackNotRecorded when LiveKit does not say that it started.
	Record(ctx context.Context, track RecordedTrack) error
	// RecordingsOf returns the recordings LiveKit knows of in the meeting's room, those
	// that have ended included. It fails with ErrRecordingsNotListed when LiveKit does not
	// say.
	RecordingsOf(ctx context.Context, meetingID uuid.UUID) ([]RoomRecording, error)
}

// recordingOf picks the recording of the track among those LiveKit lists of its room. A
// track has one; should there be more, the one with a file wins, then one still running.
func recordingOf(track TrackID, listed []RoomRecording) (found RoomRecording, isListed bool) {
	for _, status := range []RoomRecordingStatus{RoomRecordingFinished, RoomRecordingRunning, RoomRecordingFailed} {
		at := slices.IndexFunc(listed, func(r RoomRecording) bool { return r.TrackID == track && r.Status == status })
		if at >= 0 {
			return listed[at], true
		}
	}
	return RoomRecording{}, false
}
