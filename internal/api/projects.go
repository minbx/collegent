package api

import (
	"errors"
	"net/http"
	"strings"

	"github.com/minbx/collegent/internal/auth"
	"github.com/minbx/collegent/internal/store"
)

// projectFilter reads ?project= for list endpoints: "" or "all" means every
// project; otherwise the project must exist.
func (s *Server) projectFilter(w http.ResponseWriter, r *http.Request) (string, bool) {
	p := strings.TrimSpace(r.URL.Query().Get("project"))
	if p == "" || p == "all" {
		return "", true
	}
	if _, err := s.Store.GetProject(r.Context(), p); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeErr(w, http.StatusNotFound, "Project not found")
		} else {
			s.internal(w, err)
		}
		return "", false
	}
	return p, true
}

// projectFor resolves the project something new is created in: the one
// named, or the default project.
func (s *Server) projectFor(w http.ResponseWriter, r *http.Request, id string) (string, bool) {
	id = strings.TrimSpace(id)
	if id == "" || id == "all" {
		p, err := s.Store.DefaultProject(r.Context())
		if err != nil {
			s.internal(w, err)
			return "", false
		}
		return p.ID, true
	}
	if _, err := s.Store.GetProject(r.Context(), id); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeErr(w, http.StatusBadRequest, "Project not found")
		} else {
			s.internal(w, err)
		}
		return "", false
	}
	return id, true
}

func (s *Server) listProjects(w http.ResponseWriter, r *http.Request, _ auth.User) {
	ps, err := s.Store.ListProjects(r.Context())
	if err != nil {
		s.internal(w, err)
		return
	}
	writeJSON(w, http.StatusOK, ps)
}

func normalizeProject(in *ProjectInput) error {
	in.Name, in.Description = strings.TrimSpace(in.Name), strings.TrimSpace(in.Description)
	if in.Name == "" || len([]rune(in.Name)) > 40 {
		return errors.New("项目名称不能为空，且不超过 40 个字符")
	}
	if len([]rune(in.Description)) > 500 {
		return errors.New("项目说明不超过 500 字")
	}
	return nil
}

func (s *Server) createProject(w http.ResponseWriter, r *http.Request, _ auth.User) {
	var in ProjectInput
	if !decodeBody(w, r, &in) {
		return
	}
	if err := normalizeProject(&in); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	p, err := s.Store.CreateProject(r.Context(), in.Name, in.Description)
	if errors.Is(err, store.ErrConflict) {
		writeErr(w, http.StatusConflict, "A project with this name already exists")
		return
	}
	if err != nil {
		s.internal(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, p)
}

func (s *Server) updateProject(w http.ResponseWriter, r *http.Request, _ auth.User) {
	var in ProjectInput
	if !decodeBody(w, r, &in) {
		return
	}
	if err := normalizeProject(&in); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	p, err := s.Store.UpdateProject(r.Context(), r.PathValue("id"), in.Name, in.Description)
	switch {
	case errors.Is(err, store.ErrNotFound):
		writeErr(w, http.StatusNotFound, "Project not found")
	case errors.Is(err, store.ErrConflict):
		writeErr(w, http.StatusConflict, "A project with this name already exists")
	case err != nil:
		s.internal(w, err)
	default:
		writeJSON(w, http.StatusOK, p)
	}
}

// deleteProject deletes a project: by default only the project (its data
// stays), with ?data=1 its teams, tasks, conversations, knowledge and the
// sandbox files of its runs too. See store.DeleteProject.
func (s *Server) deleteProject(w http.ResponseWriter, r *http.Request, _ auth.User) {
	withData := r.URL.Query().Get("data") == "1"
	runs, err := s.Store.DeleteProject(r.Context(), r.PathValue("id"), withData)
	switch {
	case errors.Is(err, store.ErrNotFound):
		writeErr(w, http.StatusNotFound, "Project not found")
		return
	case errors.Is(err, store.ErrDefaultProject):
		writeErr(w, http.StatusConflict, "The default project cannot be deleted")
		return
	case errors.Is(err, store.ErrProjectWallets):
		writeErr(w, http.StatusConflict, "The project still has wallets (real money); deal with them in the vault before deleting it")
		return
	case errors.Is(err, store.ErrProjectBusy):
		writeErr(w, http.StatusConflict, "The project still has running or paused tasks; end them before deleting it")
		return
	case err != nil:
		s.internal(w, err)
		return
	}
	// The rows are gone; the files of its runs (workspaces and team NAS)
	// follow. One that cannot be removed is logged, not reported: the project
	// is deleted either way, and the files are unreachable without it.
	if s.Sandbox != nil {
		for _, id := range runs {
			if err := s.Sandbox.Purge(r.Context(), id); err != nil {
				s.Log.Warn("project deleted, run files left behind", "run", id, "err", err)
			}
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

// cloneTeam copies a team's configuration into a project (the same one or
// another). The copy shares nothing with the original.
func (s *Server) cloneTeam(w http.ResponseWriter, r *http.Request, _ auth.User) {
	src, err := s.Store.GetTeam(r.Context(), r.PathValue("id"))
	if errors.Is(err, store.ErrNotFound) {
		writeErr(w, http.StatusNotFound, "Team not found")
		return
	}
	if err != nil {
		s.internal(w, err)
		return
	}
	var in CloneTeamInput
	if !decodeBody(w, r, &in) {
		return
	}
	project, ok := s.projectFor(w, r, in.ProjectID)
	if !ok {
		return
	}
	name := strings.TrimSpace(in.Name)
	if name == "" {
		name = src.Name
		if project == src.ProjectID {
			name += "（副本）"
		}
	}
	t, err := s.Store.CreateTeam(r.Context(), project, name, src.Config)
	if errors.Is(err, store.ErrConflict) {
		writeErr(w, http.StatusConflict, "The target project already has a team with this name; choose another name")
		return
	}
	if err != nil {
		s.internal(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, t)
}
