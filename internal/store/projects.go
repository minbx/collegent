package store

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"

	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/store/dbgen"
)

func toProject(p dbgen.Project) core.Project {
	return core.Project{ID: p.ID, Name: p.Name, Description: p.Description, IsDefault: p.IsDefault, CreatedAt: p.CreatedAt}
}

func (s *Store) ListProjects(ctx context.Context) ([]core.Project, error) {
	rows, err := s.q.ListProjects(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]core.Project, 0, len(rows))
	for _, r := range rows {
		out = append(out, core.Project{ID: r.ID, Name: r.Name, Description: r.Description, IsDefault: r.IsDefault, CreatedAt: r.CreatedAt,
			Teams: int(r.Teams), Missions: int(r.Missions), Conversations: int(r.Conversations)})
	}
	return out, nil
}

func (s *Store) GetProject(ctx context.Context, id string) (core.Project, error) {
	p, err := s.q.GetProject(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) || isInvalidInput(err) {
		return core.Project{}, ErrNotFound
	}
	if err != nil {
		return core.Project{}, err
	}
	return toProject(p), nil
}

// DefaultProject is where data goes when no project is named.
func (s *Store) DefaultProject(ctx context.Context) (core.Project, error) {
	p, err := s.q.DefaultProject(ctx)
	if err != nil {
		return core.Project{}, err
	}
	return toProject(p), nil
}

func (s *Store) CreateProject(ctx context.Context, name, description string) (core.Project, error) {
	p, err := s.q.CreateProject(ctx, dbgen.CreateProjectParams{Name: name, Description: description})
	if isUniqueViolation(err) {
		return core.Project{}, ErrConflict
	}
	if err != nil {
		return core.Project{}, err
	}
	return toProject(p), nil
}

func (s *Store) UpdateProject(ctx context.Context, id, name, description string) (core.Project, error) {
	p, err := s.q.UpdateProject(ctx, dbgen.UpdateProjectParams{ID: id, Name: name, Description: description})
	switch {
	case errors.Is(err, pgx.ErrNoRows) || isInvalidInput(err):
		return core.Project{}, ErrNotFound
	case isUniqueViolation(err):
		return core.Project{}, ErrConflict
	case err != nil:
		return core.Project{}, err
	}
	return toProject(p), nil
}

// Why DeleteProject refused.
var (
	ErrDefaultProject = errors.New("the default project cannot be deleted")
	ErrProjectWallets = errors.New("the project has wallets")
	ErrProjectBusy    = errors.New("the project has runs in progress")
)

// DeleteProject deletes a project. It used to take only empty ones, and
// opening a project's chat page creates a conversation, so in practice none
// could be deleted. Now:
//
//   - withData false: the project is only taken off the lists (deleted_at).
//     Its teams, missions, conversations, knowledge and agent records stay in
//     the database, still counted in costs and dossiers.
//   - withData true: all of it is deleted, and the IDs of the project's runs
//     come back so the caller can remove their sandbox files.
//
// Either way the default project, a project with wallets (real money, dealt
// with in the vault first) and one with runs going or paused are refused.
func (s *Store) DeleteProject(ctx context.Context, id string, withData bool) (runs []string, err error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	q := s.q.WithTx(tx)
	st, err := q.LockProjectForDelete(ctx, id)
	switch {
	case errors.Is(err, pgx.ErrNoRows) || isInvalidInput(err):
		return nil, ErrNotFound
	case err != nil:
		return nil, err
	case st.IsDefault:
		return nil, ErrDefaultProject
	case st.Wallets > 0:
		return nil, ErrProjectWallets
	case st.ActiveRuns > 0:
		return nil, ErrProjectBusy
	}
	if !withData {
		if err := q.MarkProjectDeleted(ctx, id); err != nil {
			return nil, err
		}
		return nil, tx.Commit(ctx)
	}
	if runs, err = q.ListProjectRunIDs(ctx, id); err != nil {
		return nil, err
	}
	// Knowledge and its access log first (their checks need the runs,
	// missions and teams those would otherwise null), then runs (missions and
	// teams are referenced by them), then what nothing else in the project
	// points at, the project row last.
	// (the access log's project_id is nullable, so its generated call takes a pointer)
	kbLog := func(ctx context.Context, id string) error { return q.DeleteProjectKBAccessLog(ctx, &id) }
	for _, del := range []func(context.Context, string) error{
		kbLog, q.DeleteProjectKBEntries, q.DeleteProjectRuns, q.DeleteProjectMissions, q.DeleteProjectConversations, q.DeleteProjectTeams, q.DeleteProjectRow,
	} {
		if err := del(ctx, id); err != nil {
			return nil, err
		}
	}
	return runs, tx.Commit(ctx)
}
