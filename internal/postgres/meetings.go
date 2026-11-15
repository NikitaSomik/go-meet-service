package postgres

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"
	"uuid"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/nikitasomik/go-meet-service/internal/meeting"
)

const rollsBackWithin = 5 * time.Second

type Meetings struct {
	db              *pgxpool.Pool
	holdsWaitAtMost time.Duration
}

// NewMeetings takes how long a HoldForRoom waits for a meeting that another one holds.
func NewMeetings(db *pgxpool.Pool, holdsWaitAtMost time.Duration) *Meetings {
	return &Meetings{db: db, holdsWaitAtMost: holdsWaitAtMost}
}

func (m *Meetings) Add(ctx context.Context, started meeting.Meeting) error {
	var participantsLimit, minutesLimit *int
	if started.Limits != nil {
		participantsLimit, minutesLimit = &started.Limits.Participants, &started.Limits.Minutes
	}

	_, err := m.db.Exec(ctx,
		`INSERT INTO meetings (`+meetingColumns+`) VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`,
		[16]byte(started.ID), [16]byte(started.WorkspaceID), int64(started.CreatorID), string(started.Status),
		participantsLimit, minutesLimit, started.CreatedAt, started.HasRoom,
	)
	if err != nil {
		return fmt.Errorf("store meeting %s: %w", started.ID, err)
	}
	return nil
}

const meetingColumns = `id, workspace_id, creator_id, status, participants_limit, minutes_limit, created_at, has_room`

// Find returns meeting.ErrNotFound when no meeting has the id.
func (m *Meetings) Find(ctx context.Context, id uuid.UUID) (meeting.Meeting, error) {
	row := m.db.QueryRow(ctx, `SELECT `+meetingColumns+` FROM meetings WHERE id = $1`, [16]byte(id))
	found, err := meetingIn(row)
	if err != nil {
		return meeting.Meeting{}, fmt.Errorf("load meeting %s: %w", id, err)
	}
	return found, nil
}

// lockNotAvailable is PostgreSQL's code for a lock not had within lock_timeout.
const lockNotAvailable = "55P03"

// HoldForRoom locks the meeting's row until the room is stored, so a second call for the
// same meeting waits here and then reads what the first one kept. One that waits longer
// than Meetings was told gives up with meeting.ErrRoomBeingOpened.
func (m *Meetings) HoldForRoom(
	ctx context.Context,
	id uuid.UUID,
	open func(ctx context.Context, held meeting.Meeting) error,
) (meeting.Meeting, error) {
	tx, err := m.db.Begin(ctx)
	if err != nil {
		return meeting.Meeting{}, fmt.Errorf("hold meeting %s: %w", id, err)
	}
	// After a commit this does nothing; before one it lets the row go, also when the
	// request has gone.
	defer func() {
		letGo, cancel := context.WithTimeout(context.WithoutCancel(ctx), rollsBackWithin)
		defer cancel()
		_ = tx.Rollback(letGo)
	}()

	waitAtMost := strconv.FormatInt(m.holdsWaitAtMost.Milliseconds(), 10) + "ms"
	if _, err := tx.Exec(ctx, `SELECT set_config('lock_timeout', $1, true)`, waitAtMost); err != nil {
		return meeting.Meeting{}, fmt.Errorf("hold meeting %s: %w", id, err)
	}
	row := tx.QueryRow(ctx, `SELECT `+meetingColumns+` FROM meetings WHERE id = $1 FOR UPDATE`, [16]byte(id))
	held, err := meetingIn(row)
	var refused *pgconn.PgError
	if errors.As(err, &refused) && refused.Code == lockNotAvailable {
		return meeting.Meeting{}, fmt.Errorf("hold meeting %s, for %s: %w", id, m.holdsWaitAtMost, meeting.ErrRoomBeingOpened)
	}
	if err != nil {
		return meeting.Meeting{}, fmt.Errorf("hold meeting %s: %w", id, err)
	}
	if err := open(ctx, held); err != nil {
		return meeting.Meeting{}, err
	}
	if _, err := tx.Exec(ctx, `UPDATE meetings SET has_room = true WHERE id = $1`, [16]byte(id)); err != nil {
		return meeting.Meeting{}, fmt.Errorf("keep the room of meeting %s: %w", id, err)
	}
	if err := tx.Commit(ctx); err != nil {
		return meeting.Meeting{}, fmt.Errorf("keep the room of meeting %s: %w", id, err)
	}
	held.HasRoom = true
	return held, nil
}

// meetingIn reads a row of meetingColumns; a row that is not there is meeting.ErrNotFound.
func meetingIn(row pgx.Row) (meeting.Meeting, error) {
	var (
		meetingID, workspaceID          [16]byte
		creatorID                       int64
		status                          string
		participantsLimit, minutesLimit *int
		found                           = meeting.Meeting{}
	)
	err := row.Scan(&meetingID, &workspaceID, &creatorID, &status, &participantsLimit, &minutesLimit, &found.CreatedAt, &found.HasRoom)
	if errors.Is(err, pgx.ErrNoRows) {
		return meeting.Meeting{}, meeting.ErrNotFound
	}
	if err != nil {
		return meeting.Meeting{}, err
	}

	found.ID, found.WorkspaceID = meetingID, workspaceID
	found.CreatorID = meeting.UserID(creatorID)
	found.Status = meeting.Status(status)
	if participantsLimit != nil && minutesLimit != nil {
		found.Limits = &meeting.Limits{Participants: *participantsLimit, Minutes: *minutesLimit}
	}
	return found, nil
}
