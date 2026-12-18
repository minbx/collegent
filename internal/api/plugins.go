package api

import (
	"errors"
	"net/http"
	"strings"

	"github.com/minbx/collegent/internal/auth"
	"github.com/minbx/collegent/internal/orchestrator"
	"github.com/minbx/collegent/internal/plugins"
)

func (s *Server) pluginErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, plugins.ErrInvalid):
		writeErr(w, http.StatusBadRequest, strings.TrimPrefix(err.Error(), plugins.ErrInvalid.Error()+": "))
	case errors.Is(err, plugins.ErrNotFound):
		writeErr(w, http.StatusNotFound, "Plugin not found")
	default:
		s.internal(w, err)
	}
}

func (s *Server) getPlugins(w http.ResponseWriter, r *http.Request, _ auth.User) {
	out := PluginOverview{Plugins: s.Plugins.Plugins(), Grants: []PluginGrant{}}
	teams, err := s.Store.ListTeams(r.Context(), "")
	if err != nil {
		s.internal(w, err)
		return
	}
	names := map[string]string{}
	for _, t := range teams {
		names[t.ID] = t.Name
	}
	for team, ids := range s.Plugins.Grants() {
		name, ok := names[team]
		if !ok {
			name = "（已删除的团队）"
		}
		for _, id := range ids {
			out.Grants = append(out.Grants, PluginGrant{TeamID: team, TeamName: name, PluginID: id})
		}
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) savePlugin(w http.ResponseWriter, r *http.Request, create bool) {
	var in PluginInput
	if !decodeBody(w, r, &in) {
		return
	}
	if !create {
		in.Plugin.ID = r.PathValue("id")
	}
	p, err := s.Plugins.Save(r.Context(), in.Plugin, plugins.HeaderChange(in.Headers), create)
	if err != nil {
		s.pluginErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, p)
}

func (s *Server) createPlugin(w http.ResponseWriter, r *http.Request, _ auth.User) {
	s.savePlugin(w, r, true)
}

func (s *Server) updatePlugin(w http.ResponseWriter, r *http.Request, _ auth.User) {
	s.savePlugin(w, r, false)
}

func (s *Server) deletePlugin(w http.ResponseWriter, r *http.Request, _ auth.User) {
	if err := s.Plugins.Delete(r.Context(), r.PathValue("id")); err != nil {
		s.pluginErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// checkPlugin connects and lists the tools. A failed connection is recorded
// on the plugin and returned with 200 so the page can show it.
func (s *Server) checkPlugin(w http.ResponseWriter, r *http.Request, _ auth.User) {
	p, err := s.Plugins.Check(r.Context(), r.PathValue("id"))
	if errors.Is(err, plugins.ErrNotFound) {
		s.pluginErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, p)
}

func (s *Server) setPluginPolicy(w http.ResponseWriter, r *http.Request, _ auth.User) {
	var in PluginPolicyInput
	if !decodeBody(w, r, &in) {
		return
	}
	p, err := s.Plugins.SetPolicy(r.Context(), r.PathValue("id"), r.PathValue("tool"), in.Policy)
	if err != nil {
		s.pluginErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, p)
}

func (s *Server) grantPlugin(w http.ResponseWriter, r *http.Request, _ auth.User) {
	if _, err := s.Store.GetTeam(r.Context(), r.PathValue("team")); err != nil {
		writeErr(w, http.StatusNotFound, "Team not found")
		return
	}
	if err := s.Plugins.Grant(r.Context(), r.PathValue("team"), r.PathValue("id")); err != nil {
		s.pluginErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) revokePlugin(w http.ResponseWriter, r *http.Request, _ auth.User) {
	if err := s.Plugins.Revoke(r.Context(), r.PathValue("team"), r.PathValue("id")); err != nil {
		s.pluginErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// ---- approvals of plugin calls ----

func (s *Server) listRunApprovals(w http.ResponseWriter, _ *http.Request, _ auth.User) {
	writeJSON(w, http.StatusOK, s.Runner.PendingApprovals())
}

func (s *Server) resolveRunApproval(w http.ResponseWriter, r *http.Request, u auth.User) {
	var in ApprovalDecision
	if !decodeBody(w, r, &in) {
		return
	}
	err := s.Runner.ResolveApproval(r.PathValue("id"), r.PathValue("approval"), in.Approve, in.Comment, u.Username)
	if errors.Is(err, orchestrator.ErrNotFound) {
		writeErr(w, http.StatusNotFound, "This request has already been handled or has expired")
		return
	}
	if err != nil {
		s.internal(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
