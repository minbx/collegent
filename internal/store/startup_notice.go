package store

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

// StartupNotice is one "server is up" platform notice. It belongs to the
// process itself, not to a run or a conversation.
type StartupNotice struct {
	ID        string    `json:"id"`
	StartedAt time.Time `json:"started_at"`
	PID       int       `json:"pid"`
	Reason    string    `json:"reason"` // cold | restart (runs were interrupted)
	Recovered int       `json:"recovered"`
	// CommanderNote is the one-line report the Commander's model wrote for
	// this start; empty when the switch was off or the call failed. The cost
	// columns carry the usage of that single call.
	CommanderNote    string     `json:"commander_note"`
	CommanderModel   string     `json:"commander_model,omitempty"`
	CommanderTokens  int64      `json:"commander_tokens"`
	CommanderCostUSD float64    `json:"commander_cost_usd"`
	CommanderError   string     `json:"commander_error,omitempty"`
	CommanderAt      *time.Time `json:"commander_at,omitempty"`
	CreatedAt        time.Time  `json:"created_at"`
}

const startupNoticeColumns = `id, started_at, pid, reason, recovered,
	commander_note, commander_model, commander_tokens, commander_cost_usd, commander_error, commander_at,
	created_at`

// noticeRow is what pgx.Row and pgx.Rows have in common: one scan serves both
// the single-row and the list read, so the two can never drift apart.
type noticeRow interface {
	Scan(dest ...any) error
}

// scanStartupNotice reads one row of startupNoticeColumns. commander_at is
// NULL until the Commander reported, so it is scanned through a pointer.
func scanStartupNotice(row noticeRow) (StartupNotice, error) {
	var n StartupNotice
	err := row.Scan(&n.ID, &n.StartedAt, &n.PID, &n.Reason, &n.Recovered,
		&n.CommanderNote, &n.CommanderModel, &n.CommanderTokens, &n.CommanderCostUSD,
		&n.CommanderError, &n.CommanderAt, &n.CreatedAt)
	if err != nil {
		return StartupNotice{}, err
	}
	return n, nil
}

// RecordStartupNotice inserts exactly one row for this process start.
func (s *Store) RecordStartupNotice(ctx context.Context, n StartupNotice) (StartupNotice, error) {
	row := s.pool.QueryRow(ctx, `INSERT INTO startup_notices (started_at, pid, reason, recovered)
		VALUES ($1, $2, $3, $4)
		RETURNING `+startupNoticeColumns,
		n.StartedAt, n.PID, n.Reason, n.Recovered)
	out, err := scanStartupNotice(row)
	if err != nil {
		return StartupNotice{}, err
	}
	return out, nil
}

// SetStartupCommanderNote records the Commander's report for one start, or
// why there is none (errMsg). It is a separate update so the notice shows up
// immediately, without waiting for the model.
func (s *Store) SetStartupCommanderNote(ctx context.Context, id, note, model string, tokens int64, cost float64, errMsg string) error {
	_, err := s.pool.Exec(ctx, `UPDATE startup_notices
		SET commander_note = $2, commander_model = $3, commander_tokens = $4,
		    commander_cost_usd = $5, commander_error = $6, commander_at = now()
		WHERE id = $1`, id, note, model, tokens, cost, errMsg)
	return err
}

// LatestStartupNotice returns the most recent one (ErrNotFound before the
// first start that runs this code).
func (s *Store) LatestStartupNotice(ctx context.Context) (StartupNotice, error) {
	row := s.pool.QueryRow(ctx, `SELECT `+startupNoticeColumns+` FROM startup_notices ORDER BY created_at DESC, id DESC LIMIT 1`)
	n, err := scanStartupNotice(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return StartupNotice{}, ErrNotFound
	}
	return n, err
}

// ListStartupNotices returns the newest notices first; the UI shows the last
// few starts and never replays older ones by itself.
func (s *Store) ListStartupNotices(ctx context.Context, limit int) ([]StartupNotice, error) {
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	rows, err := s.pool.Query(ctx, `SELECT `+startupNoticeColumns+` FROM startup_notices ORDER BY created_at DESC, id DESC LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []StartupNotice{}
	for rows.Next() {
		n, err := scanStartupNotice(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}
