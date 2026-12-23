package store

import (
	"context"

	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/store/dbgen"
)

// AddProjectTool records what an agent installed for its project.
func (s *Store) AddProjectTool(ctx context.Context, t core.ProjectTool) (core.ProjectTool, error) {
	r, err := s.q.AddProjectTool(ctx, dbgen.AddProjectToolParams{ID: t.ID, ProjectID: t.ProjectID, Packages: t.Packages, Installed: t.Installed,
		Commands: t.Commands, Bytes: t.Bytes, Why: t.Why, AgentID: t.AgentID, RunID: optPtr(t.RunID), ConversationID: optPtr(t.ConversationID)})
	return toProjectTool(r), err
}

// ListProjectTools: newest first.
func (s *Store) ListProjectTools(ctx context.Context, project string) ([]core.ProjectTool, error) {
	rows, err := s.q.ListProjectTools(ctx, project)
	out := make([]core.ProjectTool, 0, len(rows))
	for _, r := range rows {
		out = append(out, toProjectTool(r))
	}
	return out, err
}

func (s *Store) DeleteProjectTool(ctx context.Context, project, id string) error {
	n, err := s.q.DeleteProjectTool(ctx, dbgen.DeleteProjectToolParams{ProjectID: project, ID: id})
	if err == nil && n == 0 || isInvalidInput(err) {
		return ErrNotFound
	}
	return err
}

func toProjectTool(r dbgen.ProjectTool) core.ProjectTool {
	t := core.ProjectTool{ID: r.ID, ProjectID: r.ProjectID, Packages: r.Packages, Installed: r.Installed, Commands: r.Commands,
		Bytes: r.Bytes, Why: r.Why, AgentID: r.AgentID, CreatedAt: r.CreatedAt}
	if r.RunID != nil {
		t.RunID = *r.RunID
	}
	if r.ConversationID != nil {
		t.ConversationID = *r.ConversationID
	}
	return t
}
