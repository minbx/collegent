package api

import (
	"errors"
	"net/http"
	"strings"

	"github.com/minbx/collegent/internal/auth"
	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/prompts"
	"github.com/minbx/collegent/internal/store"
)

// recordDuties keeps the history of members' duties changed in the web UI.
func (s *Server) recordDuties(r *http.Request, u auth.User, t core.Team, before core.TeamConfig) {
	if s.Layers == nil {
		return
	}
	if err := s.Layers.RecordDuties(r.Context(), t.ProjectID, t.ID, before, t.Config, "user:"+u.Username, ""); err != nil {
		s.Log.Warn("record duties", "team", t.ID, "err", err)
	}
}

// layerScope reads ?project= and ?team= (or the body's) and checks the
// team belongs to the project.
func (s *Server) layerScope(w http.ResponseWriter, r *http.Request, project, team string) (string, string, bool) {
	project, team = strings.TrimSpace(project), strings.TrimSpace(team)
	if team != "" {
		t, err := s.Store.GetTeam(r.Context(), team)
		if err != nil {
			writeErr(w, http.StatusNotFound, "Team not found")
			return "", "", false
		}
		if project == "" {
			project = t.ProjectID
		}
		if t.ProjectID != project {
			writeErr(w, http.StatusBadRequest, "The team is not in this project")
			return "", "", false
		}
	}
	if _, err := s.Store.GetProject(r.Context(), project); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeErr(w, http.StatusNotFound, "Project not found")
		} else {
			s.internal(w, err)
		}
		return "", "", false
	}
	return project, team, true
}

func (s *Server) layerErr(w http.ResponseWriter, err error) {
	if errors.Is(err, prompts.ErrInvalid) {
		writeErr(w, http.StatusBadRequest, strings.TrimPrefix(err.Error(), prompts.ErrInvalid.Error()+": "))
		return
	}
	s.internal(w, err)
}

func (s *Server) layerView(r *http.Request, project, team string) ([]PromptLayerRole, error) {
	roles, err := s.Layers.Scope(r.Context(), project, team)
	if err != nil {
		return nil, err
	}
	out := make([]PromptLayerRole, 0, len(roles))
	for _, lr := range roles {
		v := PromptLayerRole{Role: string(lr.Role), Label: lr.Label, Description: lr.Description, Override: lr.Override,
			Inherited: lr.Inherited, InheritedFrom: lr.InheritedFrom, DefaultVariants: lr.DefaultVariants}
		for _, p := range lr.Placeholders {
			v.Placeholders = append(v.Placeholders, PromptPlaceholder{Key: p.Key, Desc: p.Desc})
		}
		out = append(out, v)
	}
	return out, nil
}

func (s *Server) getPromptLayer(w http.ResponseWriter, r *http.Request, _ auth.User) {
	q := r.URL.Query()
	project, team, ok := s.layerScope(w, r, q.Get("project"), q.Get("team"))
	if !ok {
		return
	}
	out, err := s.layerView(r, project, team)
	if err != nil {
		s.internal(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) putPromptLayer(w http.ResponseWriter, r *http.Request, u auth.User) {
	var in SavePromptLayerRequest
	if !decodeBody(w, r, &in) {
		return
	}
	project, team, ok := s.layerScope(w, r, in.ProjectID, in.TeamID)
	if !ok {
		return
	}
	var err error
	if in.Reset {
		_, err = s.Layers.Reset(r.Context(), project, team, prompts.Role(in.Role), "user:"+u.Username, in.Reason)
	} else {
		_, err = s.Layers.Set(r.Context(), project, team, prompts.Role(in.Role), in.Text, "user:"+u.Username, in.Reason)
	}
	if err != nil {
		s.layerErr(w, err)
		return
	}
	out, err := s.layerView(r, project, team)
	if err != nil {
		s.internal(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) promptLayerVersions(w http.ResponseWriter, r *http.Request, _ auth.User) {
	q := r.URL.Query()
	project, team, ok := s.layerScope(w, r, q.Get("project"), q.Get("team"))
	if !ok {
		return
	}
	vs, err := s.Layers.Versions(r.Context(), project, team, prompts.Role(q.Get("role")), q.Get("seat"))
	if err != nil {
		s.internal(w, err)
		return
	}
	if vs == nil {
		vs = []core.PromptVersion{}
	}
	writeJSON(w, http.StatusOK, vs)
}
