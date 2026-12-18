package store

import (
	"context"
	"encoding/json"
	"time"

	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/store/dbgen"
)

// CostCall is one model call with what it is attributed to.
type CostCall struct {
	TS                               time.Time
	AgentID                          string
	Usage                            core.Usage
	Cost                             float64 // recorded when the call was made
	Endpoint, Model                  string
	ProjectID, RunID, ConversationID string
	MissionID, MissionTitle          string
	TeamName, RunStatus, RunKind     string
	ConversationTitle                string
}

func (s *Store) CostCalls(ctx context.Context, since time.Time, project string) ([]CostCall, error) {
	rows, err := s.q.CostCalls(ctx, dbgen.CostCallsParams{Since: since, Project: optPtr(project)})
	if err != nil {
		return nil, err
	}
	out := make([]CostCall, 0, len(rows))
	for _, r := range rows {
		c := CostCall{TS: r.Ts, AgentID: r.AgentID, Cost: r.Cost, Endpoint: r.Endpoint, Model: r.Model, ProjectID: r.ProjectID,
			RunID: r.RunID, ConversationID: r.ConversationID, MissionID: r.MissionID, MissionTitle: r.MissionTitle,
			TeamName: r.TeamName, RunStatus: r.RunStatus, RunKind: r.RunKind, ConversationTitle: r.ConversationTitle}
		_ = json.Unmarshal(r.Usage, &c.Usage)
		out = append(out, c)
	}
	return out, nil
}

// CostOverhead is platform work billed to conversations (titles, labels).
func (s *Store) CostOverhead(ctx context.Context, since time.Time, project string) (core.Usage, float64, int, error) {
	rows, err := s.q.CostOverhead(ctx, dbgen.CostOverheadParams{Since: since, Project: optPtr(project)})
	if err != nil {
		return core.Usage{}, 0, 0, err
	}
	var u core.Usage
	var cost float64
	for _, r := range rows {
		var x core.Usage
		_ = json.Unmarshal(r.Usage, &x)
		u.Add(x)
		cost += r.Cost
	}
	return u, cost, len(rows), nil
}

// ToolUse sums tool results by tool and search backend.
type ToolUse struct {
	Name, Backend string
	Calls, Errors int
	DurationMS    int64
	Chars         int64
}

func (s *Store) CostTools(ctx context.Context, since time.Time, project string) ([]ToolUse, error) {
	rows, err := s.q.CostTools(ctx, dbgen.CostToolsParams{Since: since, Project: optPtr(project)})
	if err != nil {
		return nil, err
	}
	out := make([]ToolUse, 0, len(rows))
	for _, r := range rows {
		out = append(out, ToolUse{Name: r.Name, Backend: r.Backend, Calls: int(r.Calls), Errors: int(r.Errors), DurationMS: r.DurationMs, Chars: r.Chars})
	}
	return out, nil
}

func (s *Store) CostDuplicateFetches(ctx context.Context, since time.Time, project string) (int, error) {
	n, err := s.q.CostDuplicateFetches(ctx, dbgen.CostDuplicateFetchesParams{Since: since, Project: optPtr(project)})
	return int(n), err
}
