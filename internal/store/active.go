package store

import (
	"context"
	"time"

	"github.com/minbx/collegent/internal/core"
)

// activeSpan is the time a run worked, from run.created or run.resumed to the next run.finished or
// run.interrupted, and when the stretch still open began (nil if none is open).
func activeSpan(types []core.EventType, at []time.Time) (time.Duration, *time.Time) {
	var total time.Duration
	var start time.Time
	open := false
	for i, t := range types {
		switch t {
		case core.EvRunCreated, core.EvRunResumed:
			if !open {
				start, open = at[i], true
			}
		case core.EvRunFinished, core.EvRunInterrupted:
			if open {
				total += at[i].Sub(start)
				open = false
			}
		}
	}
	if open {
		return total, &start
	}
	return total, nil
}

// attachActive fills ActiveMS for runs; a run with no lifecycle events counts from creation to its end.
func (s *Store) attachActive(ctx context.Context, runs []core.Run) {
	if len(runs) == 0 || s.pool == nil {
		return
	}
	ids := make([]string, 0, len(runs))
	for _, r := range runs {
		ids = append(ids, r.ID)
	}
	rows, err := s.pool.Query(ctx, `SELECT run_id::text, type, ts FROM events
		WHERE run_id = ANY($1::uuid[]) AND type IN ('run.created', 'run.resumed', 'run.finished', 'run.interrupted')
		ORDER BY run_id, ts, id`, ids)
	if err != nil {
		return
	}
	defer rows.Close()
	types := map[string][]core.EventType{}
	at := map[string][]time.Time{}
	for rows.Next() {
		var id, typ string
		var ts time.Time
		if rows.Scan(&id, &typ, &ts) != nil {
			return
		}
		types[id] = append(types[id], core.EventType(typ))
		at[id] = append(at[id], ts)
	}
	if rows.Err() != nil {
		return
	}
	for i := range runs {
		r := &runs[i]
		if t, ok := types[r.ID]; ok {
			d, since := activeSpan(t, at[r.ID])
			r.ActiveMS, r.ActiveSince = d.Milliseconds(), since
		} else if r.FinishedAt != nil {
			r.ActiveMS = r.FinishedAt.Sub(r.CreatedAt).Milliseconds()
		} else {
			r.ActiveSince = &r.CreatedAt
		}
	}
}
