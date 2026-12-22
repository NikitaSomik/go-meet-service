package postgres

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/nikitasomik/go-meet-service/internal/meeting"
)

type RecordedTracks struct {
	db *pgxpool.Pool
}

func NewRecordedTracks(db *pgxpool.Pool) *RecordedTracks {
	return &RecordedTracks{db: db}
}

func (r *RecordedTracks) AddOnce(ctx context.Context, published meeting.RecordedTrack) error {
	_, err := r.db.Exec(ctx,
		`INSERT INTO recorded_tracks (id, meeting_id, user_id, status) VALUES ($1, $2, $3, $4) ON CONFLICT (id) DO NOTHING`,
		string(published.ID), [16]byte(published.MeetingID), int64(published.UserID), string(published.Status),
	)
	if err != nil {
		return fmt.Errorf("store track %s of meeting %s: %w", published.ID, published.MeetingID, err)
	}
	return nil
}

// Unsettled gives the tracks of a meeting in the order of their ids.
func (r *RecordedTracks) Unsettled(ctx context.Context) ([]meeting.UnsettledTrack, error) {
	rows, err := r.db.Query(ctx,
		`SELECT t.id, t.meeting_id, t.user_id, t.status, m.ended_at
		FROM recorded_tracks t JOIN meetings m ON m.id = t.meeting_id
		WHERE t.status IN ('waiting', 'recording')
		ORDER BY t.meeting_id, t.id`,
	)
	if err != nil {
		return nil, fmt.Errorf("load the unsettled tracks: %w", err)
	}
	unsettled, err := pgx.CollectRows(rows, unsettledTrackIn)
	if err != nil {
		return nil, fmt.Errorf("load the unsettled tracks: %w", err)
	}
	return unsettled, nil
}

func (r *RecordedTracks) Keep(ctx context.Context, changed meeting.RecordedTrack) error {
	var fileKey *string
	if changed.File.Key != "" {
		fileKey = &changed.File.Key
	}
	_, err := r.db.Exec(ctx,
		`UPDATE recorded_tracks SET status = $2, file_key = $3, file_began_at = $4
		WHERE id = $1 AND status IN ('waiting', 'recording')`,
		string(changed.ID), string(changed.Status), fileKey, momentOrNull(changed.File.BeganAt),
	)
	if err != nil {
		return fmt.Errorf("keep track %s of meeting %s as %s: %w", changed.ID, changed.MeetingID, changed.Status, err)
	}
	return nil
}

func unsettledTrackIn(row pgx.CollectableRow) (meeting.UnsettledTrack, error) {
	var (
		id, status string
		meetingID  [16]byte
		userID     int64
		endedAt    *time.Time
	)
	if err := row.Scan(&id, &meetingID, &userID, &status, &endedAt); err != nil {
		return meeting.UnsettledTrack{}, err
	}
	unsettled := meeting.UnsettledTrack{RecordedTrack: meeting.RecordedTrack{
		ID: meeting.TrackID(id), MeetingID: meetingID, UserID: meeting.UserID(userID), Status: meeting.TrackStatus(status),
	}}
	if endedAt != nil {
		unsettled.MeetingEndedAt = *endedAt
	}
	return unsettled, nil
}
