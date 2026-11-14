package postgres

import (
	"context"
	"errors"
	"fmt"
	"uuid"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/nikitasomik/go-meet-service/internal/meeting"
)

type Meetings struct {
	db *pgxpool.Pool
}

func NewMeetings(db *pgxpool.Pool) *Meetings {
	return &Meetings{db: db}
}

func (m *Meetings) Add(ctx context.Context, started meeting.Meeting) error {
	var participantsLimit, minutesLimit *int
	if started.Limits != nil {
		participantsLimit, minutesLimit = &started.Limits.Participants, &started.Limits.Minutes
	}

	_, err := m.db.Exec(ctx,
		`INSERT INTO meetings (id, workspace_id, creator_id, status, participants_limit, minutes_limit, created_at)
		 VALUES ($1, $2, $3, $4, $5, $6, $7)`,
		[16]byte(started.ID), [16]byte(started.WorkspaceID), int64(started.CreatorID), string(started.Status),
		participantsLimit, minutesLimit, started.CreatedAt,
	)
	if err != nil {
		return fmt.Errorf("store meeting %s: %w", started.ID, err)
	}
	return nil
}

// Find returns meeting.ErrNotFound when no meeting has the id.
func (m *Meetings) Find(ctx context.Context, id uuid.UUID) (meeting.Meeting, error) {
	var (
		meetingID, workspaceID          [16]byte
		creatorID                       int64
		status                          string
		participantsLimit, minutesLimit *int
		found                           = meeting.Meeting{}
	)
	err := m.db.QueryRow(ctx,
		`SELECT id, workspace_id, creator_id, status, participants_limit, minutes_limit, created_at
		 FROM meetings WHERE id = $1`,
		[16]byte(id),
	).Scan(&meetingID, &workspaceID, &creatorID, &status, &participantsLimit, &minutesLimit, &found.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return meeting.Meeting{}, fmt.Errorf("load meeting %s: %w", id, meeting.ErrNotFound)
	}
	if err != nil {
		return meeting.Meeting{}, fmt.Errorf("load meeting %s: %w", id, err)
	}

	found.ID, found.WorkspaceID = meetingID, workspaceID
	found.CreatorID = meeting.UserID(creatorID)
	found.Status = meeting.Status(status)
	if participantsLimit != nil && minutesLimit != nil {
		found.Limits = &meeting.Limits{Participants: *participantsLimit, Minutes: *minutesLimit}
	}
	return found, nil
}
