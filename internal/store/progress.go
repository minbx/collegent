package store

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/minbx/collegent/internal/core"
)

// Progress snapshots live in one jsonb column of runs (migration 25). They
// are read and written here with plain SQL rather than through sqlc, the way
// the startup notices are: the column holds a document whose shape belongs to
// core.ProgressSnapshot, so a query generator would only get in the way, and
// nothing here needs regenerating when the snapshot grows.

// SetRunProgress records a run's progress snapshot.
func (s *Store) SetRunProgress(ctx context.Context, id string, snap json.RawMessage) error {
	_, err := s.pool.Exec(ctx, `UPDATE runs SET progress_snapshot = $2 WHERE id = $1`, id, snap)
	return err
}

// ClearRunProgress removes a run's snapshot. A run that ended normally has its
// report instead, and a snapshot left by an earlier attempt — a resume never
// overwrote it — would otherwise be shown as if it were this ending's.
func (s *Store) ClearRunProgress(ctx context.Context, id string) error {
	_, err := s.pool.Exec(ctx, `UPDATE runs SET progress_snapshot = NULL WHERE id = $1`, id)
	return err
}

// RunProgress returns a run's progress snapshot; nil when it has none (a run
// that is still going, or one that ended normally).
func (s *Store) RunProgress(ctx context.Context, id string) (*core.ProgressSnapshot, error) {
	var raw []byte
	err := s.pool.QueryRow(ctx, `SELECT progress_snapshot FROM runs WHERE id = $1`, id).Scan(&raw)
	switch {
	case errors.Is(err, pgx.ErrNoRows), isInvalidInput(err):
		return nil, ErrNotFound
	case err != nil:
		return nil, err
	}
	return toProgress(raw), nil
}

// ProgressOf returns the progress snapshots of the given runs, by run ID.
// Runs without one are simply absent from the map.
func (s *Store) ProgressOf(ctx context.Context, ids []string) (map[string]*core.ProgressSnapshot, error) {
	out := map[string]*core.ProgressSnapshot{}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := s.pool.Query(ctx,
		`SELECT id, progress_snapshot FROM runs WHERE id = ANY($1::uuid[]) AND progress_snapshot IS NOT NULL`, ids)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var raw []byte
		if err := rows.Scan(&id, &raw); err != nil {
			return out, err
		}
		if p := toProgress(raw); p != nil {
			out[id] = p
		}
	}
	return out, rows.Err()
}

// attachProgress fills in the snapshots of the runs that have one; a failure
// leaves them without, which no page depends on.
func (s *Store) attachProgress(ctx context.Context, runs []core.Run) {
	if len(runs) == 0 {
		return
	}
	ids := make([]string, 0, len(runs))
	for _, r := range runs {
		ids = append(ids, r.ID)
	}
	byID, err := s.ProgressOf(ctx, ids)
	if err != nil {
		return
	}
	for i := range runs {
		runs[i].Progress = byID[runs[i].ID]
	}
}

// toProgress decodes a stored snapshot; nil when there is none.
func toProgress(raw []byte) *core.ProgressSnapshot {
	if len(raw) == 0 {
		return nil
	}
	var p core.ProgressSnapshot
	if json.Unmarshal(raw, &p) != nil {
		return nil
	}
	return &p
}

// RecentRunEvents returns a run's latest events, oldest first: what the
// progress snapshot is built from. Reading the tail by ID stays on the
// (run_id, id) index however long the run was.
// RunToolEventsSince returns a run's tool.called and tool.result events logged
// after since, oldest first: the calls a resumed agent may not remember.
func (s *Store) RunToolEventsSince(ctx context.Context, runID string, since time.Time) ([]core.Event, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT id, ts, agent_id, type, payload FROM events
		 WHERE run_id = $1 AND type IN ('tool.called', 'tool.result') AND ts > $2 ORDER BY id`, runID, since)
	switch {
	case isInvalidInput(err):
		return nil, ErrNotFound
	case err != nil:
		return nil, err
	}
	defer rows.Close()
	var out []core.Event
	for rows.Next() {
		ev := core.Event{RunID: runID}
		var typ string
		var payload []byte
		if err := rows.Scan(&ev.ID, &ev.TS, &ev.AgentID, &typ, &payload); err != nil {
			return nil, err
		}
		ev.Type, ev.Payload = core.EventType(typ), payload
		out = append(out, ev)
	}
	return out, rows.Err()
}

func (s *Store) RecentRunEvents(ctx context.Context, runID string, limit int) ([]core.Event, error) {
	if limit <= 0 {
		limit = 400
	}
	rows, err := s.pool.Query(ctx,
		`SELECT id, ts, run_id, agent_id, parent_id, type, payload FROM events
		 WHERE run_id = $1 ORDER BY id DESC LIMIT $2`, runID, limit)
	switch {
	case isInvalidInput(err):
		return nil, ErrNotFound
	case err != nil:
		return nil, err
	}
	defer rows.Close()
	out := make([]core.Event, 0, limit)
	for rows.Next() {
		var ev core.Event
		var run *string
		var parentID *int64
		var typ string
		var payload []byte
		if err := rows.Scan(&ev.ID, &ev.TS, &run, &ev.AgentID, &parentID, &typ, &payload); err != nil {
			return nil, err
		}
		ev.Type, ev.Payload = core.EventType(typ), payload
		if run != nil {
			ev.RunID = *run
		}
		if parentID != nil {
			ev.ParentID = *parentID
		}
		out = append(out, ev)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// The query walks backwards to stay on the index; a snapshot reads
	// forwards, the way the run happened.
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out, nil
}
