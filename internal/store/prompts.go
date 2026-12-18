package store

import (
	"context"
	"encoding/json"

	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/store/dbgen"
)

// PromptOverrides lists one layer's overrides (teamID "" = the project layer).
func (s *Store) PromptOverrides(ctx context.Context, projectID, teamID string) ([]core.PromptOverride, error) {
	rows, err := s.q.ListPromptOverrides(ctx, dbgen.ListPromptOverridesParams{ProjectID: projectID, TeamID: strPtr(teamID)})
	if isInvalidInput(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	out := make([]core.PromptOverride, 0, len(rows))
	for _, r := range rows {
		out = append(out, core.PromptOverride{Role: r.Role, Text: r.Text, UpdatedBy: r.UpdatedBy, UpdatedAt: r.UpdatedAt})
	}
	return out, nil
}

func (s *Store) SetPromptOverride(ctx context.Context, projectID, teamID, role, text, by string) error {
	n, err := s.q.UpdatePromptOverride(ctx, dbgen.UpdatePromptOverrideParams{ProjectID: projectID, TeamID: strPtr(teamID), Role: role, Text: text, UpdatedBy: by})
	if err != nil || n > 0 {
		return err
	}
	return s.q.InsertPromptOverride(ctx, dbgen.InsertPromptOverrideParams{ProjectID: projectID, TeamID: strPtr(teamID), Role: role, Text: text, UpdatedBy: by})
}

func (s *Store) DeletePromptOverride(ctx context.Context, projectID, teamID, role string) (bool, error) {
	n, err := s.q.DeletePromptOverride(ctx, dbgen.DeletePromptOverrideParams{ProjectID: projectID, TeamID: strPtr(teamID), Role: role})
	return n > 0, err
}

// AddPromptVersion records a change and drops all but the newest keep versions of that item.
func (s *Store) AddPromptVersion(ctx context.Context, projectID, teamID string, v core.PromptVersion, keep int) error {
	if err := s.q.AddPromptVersion(ctx, dbgen.AddPromptVersionParams{ProjectID: projectID, TeamID: strPtr(teamID), Role: v.Role, Seat: v.Seat,
		Text: v.Text, Author: v.Author, Reason: v.Reason}); err != nil {
		return err
	}
	return s.q.PrunePromptVersions(ctx, dbgen.PrunePromptVersionsParams{ProjectID: projectID, TeamID: strPtr(teamID), Role: v.Role, Seat: v.Seat, Keep: int32(keep)})
}

func (s *Store) PromptVersions(ctx context.Context, projectID, teamID, role, seat string, limit int) ([]core.PromptVersion, error) {
	rows, err := s.q.ListPromptVersions(ctx, dbgen.ListPromptVersionsParams{ProjectID: projectID, TeamID: strPtr(teamID), Role: role, Seat: seat, Lim: int32(limit)})
	if isInvalidInput(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	out := make([]core.PromptVersion, 0, len(rows))
	for _, r := range rows {
		out = append(out, core.PromptVersion{ID: r.ID, Role: r.Role, Seat: r.Seat, Text: r.Text, Author: r.Author, Reason: r.Reason, CreatedAt: r.CreatedAt})
	}
	return out, nil
}

// AddDefaultPromptVersion records an admin default's new state and keeps
// only the newest keep versions of that role.
func (s *Store) AddDefaultPromptVersion(ctx context.Context, v core.DefaultPromptVersion, keep int) error {
	vs := v.Variants
	if vs == nil {
		vs = []core.PromptVariant{}
	}
	raw, err := json.Marshal(vs)
	if err != nil {
		return err
	}
	if err := s.q.AddDefaultPromptVersion(ctx, dbgen.AddDefaultPromptVersionParams{Role: v.Role, Text: v.Text, Variants: raw, Author: v.Author, Reason: v.Reason}); err != nil {
		return err
	}
	return s.q.PruneDefaultPromptVersions(ctx, dbgen.PruneDefaultPromptVersionsParams{Role: v.Role, Keep: int32(keep)})
}

func (s *Store) DefaultPromptVersions(ctx context.Context, role string, limit int) ([]core.DefaultPromptVersion, error) {
	rows, err := s.q.ListDefaultPromptVersions(ctx, dbgen.ListDefaultPromptVersionsParams{Role: role, Lim: int32(limit)})
	if err != nil {
		return nil, err
	}
	out := make([]core.DefaultPromptVersion, 0, len(rows))
	for _, r := range rows {
		v := core.DefaultPromptVersion{ID: r.ID, Role: r.Role, Text: r.Text, Author: r.Author, Reason: r.Reason, CreatedAt: r.CreatedAt, Variants: []core.PromptVariant{}}
		_ = json.Unmarshal(r.Variants, &v.Variants)
		out = append(out, v)
	}
	return out, nil
}
