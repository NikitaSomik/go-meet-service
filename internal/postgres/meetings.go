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

// NewMeetings takes how long a hold waits for a meeting that another one holds.
func NewMeetings(db *pgxpool.Pool, holdsWaitAtMost time.Duration) *Meetings {
	return &Meetings{db: db, holdsWaitAtMost: holdsWaitAtMost}
}

func (m *Meetings) Add(ctx context.Context, started meeting.Meeting) error {
	var participantsLimit, minutesLimit *int
	if started.Limits != nil {
		participantsLimit, minutesLimit = &started.Limits.Participants, &started.Limits.Minutes
	}

	_, err := m.db.Exec(ctx,
		`INSERT INTO meetings (`+meetingColumns+`) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)`,
		[16]byte(started.ID), [16]byte(started.WorkspaceID), int64(started.CreatorID), string(started.Status),
		participantsLimit, minutesLimit, started.CreatedAt, started.HasRoom, momentOrNull(started.EndedAt),
		started.Recording.Recorded, languageOrNull(started.Recording.Language), nameOrNull(started.Name),
	)
	if err != nil {
		return fmt.Errorf("store meeting %s: %w", started.ID, err)
	}
	return nil
}

const meetingColumns = `id, workspace_id, creator_id, status, participants_limit, minutes_limit, created_at, has_room, ended_at,
	recorded, language, name`

// readColumns are those of meetings and what Meet reads beside them.
const readColumns = meetingColumns + `, handed_over_at, EXISTS (SELECT FROM recorded_tracks t WHERE t.meeting_id = meetings.id)`

// nameOrNull stores a meeting without a name as NULL.
func nameOrNull(name meeting.Name) *string {
	if name == meeting.NoName {
		return nil
	}
	given := string(name)
	return &given
}

// languageOrNull stores a meeting without a language as NULL.
func languageOrNull(language meeting.Language) *string {
	if language == meeting.NoLanguage {
		return nil
	}
	code := string(language)
	return &code
}

// momentOrNull stores the zero time, which stands for what has not happened yet, as NULL.
func momentOrNull(moment time.Time) *time.Time {
	if moment.IsZero() {
		return nil
	}
	return &moment
}

// Find returns meeting.ErrNotFound when no meeting has the id.
func (m *Meetings) Find(ctx context.Context, id uuid.UUID) (meeting.Meeting, error) {
	row := m.db.QueryRow(ctx, `SELECT `+readColumns+` FROM meetings WHERE id = $1`, [16]byte(id))
	found, err := meetingIn(row)
	if err != nil {
		return meeting.Meeting{}, fmt.Errorf("load meeting %s: %w", id, err)
	}
	return found, nil
}

// OfWorkspace reads the page and the total one after the other, so a meeting started in
// between may be in one and not in the other.
func (m *Meetings) OfWorkspace(ctx context.Context, workspaceID uuid.UUID, status meeting.Status, page meeting.Page) (meeting.PageOfMeetings, error) {
	from := ` FROM meetings WHERE workspace_id = @workspace_id`
	if status != meeting.AnyStatus {
		from += ` AND status = @status`
	}
	asked := pgx.NamedArgs{
		"workspace_id": [16]byte(workspaceID), "status": string(status),
		"size": page.Size, "before": (page.Number - 1) * page.Size,
	}

	rows, err := m.db.Query(ctx, `SELECT `+readColumns+from+` ORDER BY created_at DESC, id DESC LIMIT @size OFFSET @before`, asked)
	if err != nil {
		return meeting.PageOfMeetings{}, fmt.Errorf("list the meetings of workspace %s: %w", workspaceID, err)
	}
	onPage, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (meeting.Meeting, error) { return meetingIn(row) })
	if err != nil {
		return meeting.PageOfMeetings{}, fmt.Errorf("list the meetings of workspace %s: %w", workspaceID, err)
	}

	var total int
	if err := m.db.QueryRow(ctx, `SELECT count(*)`+from, asked).Scan(&total); err != nil {
		return meeting.PageOfMeetings{}, fmt.Errorf("count the meetings of workspace %s: %w", workspaceID, err)
	}
	return meeting.PageOfMeetings{Meetings: onPage, Total: total}, nil
}

// lockNotAvailable is PostgreSQL's code for a lock not had within lock_timeout.
const lockNotAvailable = "55P03"

// HoldForRoom locks the meeting's row until the room is stored, so a second call for the
// same meeting waits here and then reads what the first one kept. One that waits longer
// than Meetings was told gives up with meeting.ErrHeldTooLong.
func (m *Meetings) HoldForRoom(
	ctx context.Context,
	id uuid.UUID,
	open func(ctx context.Context, held meeting.Meeting) error,
) (meeting.Meeting, error) {
	return m.hold(ctx, id, func(ctx context.Context, tx pgx.Tx, held meeting.Meeting) (meeting.Meeting, error) {
		if err := open(ctx, held); err != nil {
			return meeting.Meeting{}, err
		}
		if _, err := tx.Exec(ctx, `UPDATE meetings SET has_room = true WHERE id = $1`, [16]byte(id)); err != nil {
			return meeting.Meeting{}, fmt.Errorf("keep the room of meeting %s: %w", id, err)
		}
		held.HasRoom = true
		return held, nil
	})
}

// HoldToEnd locks the meeting's row as HoldForRoom does, so that an end and a first join
// at once see each other's outcome.
func (m *Meetings) HoldToEnd(
	ctx context.Context,
	id uuid.UUID,
	end func(ctx context.Context, held meeting.Meeting) (meeting.Meeting, error),
) (meeting.Meeting, error) {
	return m.hold(ctx, id, func(ctx context.Context, tx pgx.Tx, held meeting.Meeting) (meeting.Meeting, error) {
		ended, err := end(ctx, held)
		if err != nil {
			return meeting.Meeting{}, err
		}
		_, err = tx.Exec(ctx,
			`UPDATE meetings SET status = $2, ended_at = $3 WHERE id = $1`,
			[16]byte(id), string(ended.Status), momentOrNull(ended.EndedAt),
		)
		if err != nil {
			return meeting.Meeting{}, fmt.Errorf("keep the end of meeting %s: %w", id, err)
		}
		return ended, nil
	})
}

// OutOfTime returns the open meetings whose minutes limit had passed, counted from when
// they were started.
func (m *Meetings) OutOfTime(ctx context.Context, at time.Time) ([]meeting.Meeting, error) {
	rows, err := m.db.Query(ctx,
		`SELECT `+readColumns+` FROM meetings
		WHERE status = 'open' AND minutes_limit IS NOT NULL AND created_at + make_interval(mins => minutes_limit) <= $1
		ORDER BY created_at`,
		at,
	)
	if err != nil {
		return nil, fmt.Errorf("load the meetings out of time at %s: %w", at.Format(time.RFC3339), err)
	}
	outOfTime, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (meeting.Meeting, error) { return meetingIn(row) })
	if err != nil {
		return nil, fmt.Errorf("load the meetings out of time at %s: %w", at.Format(time.RFC3339), err)
	}
	return outOfTime, nil
}

// NotJoinedStartedBy returns the open meetings started at the moment or before it that no
// one has joined.
func (m *Meetings) NotJoinedStartedBy(ctx context.Context, startedAt time.Time) ([]meeting.Meeting, error) {
	rows, err := m.db.Query(ctx,
		`SELECT `+readColumns+` FROM meetings WHERE status = 'open' AND NOT has_room AND created_at <= $1 ORDER BY created_at`,
		startedAt,
	)
	if err != nil {
		return nil, fmt.Errorf("load the meetings nobody joined, started by %s: %w", startedAt.Format(time.RFC3339), err)
	}
	notJoined, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (meeting.Meeting, error) { return meetingIn(row) })
	if err != nil {
		return nil, fmt.Errorf("load the meetings nobody joined, started by %s: %w", startedAt.Format(time.RFC3339), err)
	}
	return notJoined, nil
}

// hold runs change with the meeting's row locked and commits what change wrote through
// tx; when change fails, nothing is kept.
func (m *Meetings) hold(
	ctx context.Context,
	id uuid.UUID,
	change func(ctx context.Context, tx pgx.Tx, held meeting.Meeting) (meeting.Meeting, error),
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
	row := tx.QueryRow(ctx, `SELECT `+readColumns+` FROM meetings WHERE id = $1 FOR UPDATE`, [16]byte(id))
	held, err := meetingIn(row)
	var refused *pgconn.PgError
	if errors.As(err, &refused) && refused.Code == lockNotAvailable {
		return meeting.Meeting{}, fmt.Errorf("hold meeting %s, for %s: %w", id, m.holdsWaitAtMost, meeting.ErrHeldTooLong)
	}
	if err != nil {
		return meeting.Meeting{}, fmt.Errorf("hold meeting %s: %w", id, err)
	}
	changed, err := change(ctx, tx, held)
	if err != nil {
		return meeting.Meeting{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return meeting.Meeting{}, fmt.Errorf("keep what became of meeting %s: %w", id, err)
	}
	return changed, nil
}

// meetingIn reads a row of readColumns; a row that is not there is meeting.ErrNotFound.
func meetingIn(row pgx.Row) (meeting.Meeting, error) {
	var (
		meetingID, workspaceID          [16]byte
		creatorID                       int64
		status                          string
		participantsLimit, minutesLimit *int
		endedAt, handedOverAt           *time.Time
		language, name                  *string
		found                           = meeting.Meeting{}
	)
	err := row.Scan(
		&meetingID, &workspaceID, &creatorID, &status, &participantsLimit, &minutesLimit, &found.CreatedAt, &found.HasRoom, &endedAt,
		&found.Recording.Recorded, &language, &name, &handedOverAt, &found.HasTracks,
	)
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
	if endedAt != nil {
		found.EndedAt = *endedAt
	}
	if handedOverAt != nil {
		found.HandedOverAt = *handedOverAt
	}
	if name != nil {
		found.Name = meeting.Name(*name)
	}
	if language != nil {
		found.Recording.Language = meeting.Language(*language)
	}
	return found, nil
}
