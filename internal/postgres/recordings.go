package postgres

import (
	"context"
	"fmt"
	"time"
	"uuid"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/nikitasomik/go-meet-service/internal/meeting"
)

type Recordings struct {
	db *pgxpool.Pool
}

func NewRecordings(db *pgxpool.Pool) *Recordings {
	return &Recordings{db: db}
}

// ReadyToHandOver gives the tracks of a recording in the order their files began, those
// without a file last.
func (r *Recordings) ReadyToHandOver(ctx context.Context) ([]meeting.Recording, error) {
	rows, err := r.db.Query(ctx,
		`SELECT m.id, m.workspace_id, m.language, t.id, t.user_id, t.status, t.file_key, t.file_began_at
		FROM meetings m JOIN recorded_tracks t ON t.meeting_id = m.id
		WHERE m.recorded AND m.status = 'ended' AND m.handed_over_at IS NULL AND NOT EXISTS (
			SELECT FROM recorded_tracks u WHERE u.meeting_id = m.id AND u.status IN ('waiting', 'recording')
		)
		ORDER BY m.ended_at, m.id, t.file_began_at, t.id`,
	)
	if err != nil {
		return nil, fmt.Errorf("load the recordings to hand over: %w", err)
	}
	ofOneTrackEach, err := pgx.CollectRows(rows, recordingOfOneTrackIn)
	if err != nil {
		return nil, fmt.Errorf("load the recordings to hand over: %w", err)
	}

	var ready []meeting.Recording
	for _, recording := range ofOneTrackEach {
		if last := len(ready) - 1; last >= 0 && ready[last].MeetingID == recording.MeetingID {
			ready[last].Tracks = append(ready[last].Tracks, recording.Tracks...)
			continue
		}
		ready = append(ready, recording)
	}
	return ready, nil
}

func (r *Recordings) KeepHandedOver(ctx context.Context, meetingID uuid.UUID, at time.Time) error {
	_, err := r.db.Exec(ctx,
		`UPDATE meetings SET handed_over_at = $2 WHERE id = $1 AND handed_over_at IS NULL`,
		[16]byte(meetingID), at,
	)
	if err != nil {
		return fmt.Errorf("keep the hand-over of meeting %s: %w", meetingID, err)
	}
	return nil
}

func recordingOfOneTrackIn(row pgx.CollectableRow) (meeting.Recording, error) {
	var (
		meetingID, workspaceID [16]byte
		language, fileKey      *string
		trackID, status        string
		userID                 int64
		fileBeganAt            *time.Time
	)
	if err := row.Scan(&meetingID, &workspaceID, &language, &trackID, &userID, &status, &fileKey, &fileBeganAt); err != nil {
		return meeting.Recording{}, err
	}
	track := meeting.RecordedTrack{
		ID: meeting.TrackID(trackID), MeetingID: meetingID, UserID: meeting.UserID(userID), Status: meeting.TrackStatus(status),
	}
	if fileKey != nil && fileBeganAt != nil {
		track.File = meeting.RecordedFile{Key: *fileKey, BeganAt: *fileBeganAt}
	}
	recording := meeting.Recording{MeetingID: meetingID, WorkspaceID: workspaceID, Tracks: []meeting.RecordedTrack{track}}
	if language != nil {
		recording.Language = meeting.Language(*language)
	}
	return recording, nil
}
