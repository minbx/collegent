package pluginmod

import (
	"errors"
	"net/http"
	"strings"

	"github.com/minbx/collegent/internal/auth"
	"github.com/minbx/collegent/internal/module"
	"github.com/minbx/collegent/internal/plugins"
)

// Routes are the plugins page's (工具 › 插件).
func (m *Module) Routes(mux *http.ServeMux, h module.HTTP) {
	m.h = h
	mux.HandleFunc("GET /api/settings/plugins", h.Admin(m.getPlugins))
	mux.HandleFunc("POST /api/settings/plugins", h.Admin(m.createPlugin))
	mux.HandleFunc("PUT /api/settings/plugins/{id}", h.Admin(m.updatePlugin))
	mux.HandleFunc("DELETE /api/settings/plugins/{id}", h.Admin(m.deletePlugin))
	mux.HandleFunc("POST /api/settings/plugins/{id}/check", h.Admin(m.checkPlugin))
	mux.HandleFunc("PUT /api/settings/plugins/{id}/tools/{tool}", h.Admin(m.setPluginPolicy))
	mux.HandleFunc("PUT /api/settings/plugins/{id}/grants/{team}", h.Admin(m.grantPlugin))
	mux.HandleFunc("DELETE /api/settings/plugins/{id}/grants/{team}", h.Admin(m.revokePlugin))
}

func (m *Module) pluginErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, plugins.ErrInvalid):
		module.WriteErr(w, http.StatusBadRequest, strings.TrimPrefix(err.Error(), plugins.ErrInvalid.Error()+": "))
	case errors.Is(err, plugins.ErrNotFound):
		module.WriteErr(w, http.StatusNotFound, "Plugin not found")
	default:
		m.h.Internal(w, err)
	}
}

func (m *Module) getPlugins(w http.ResponseWriter, r *http.Request, _ auth.User) {
	out := PluginOverview{Plugins: m.svc.Plugins(), Grants: []PluginGrant{}}
	teams, err := m.teams.ListTeams(r.Context(), "")
	if err != nil {
		m.h.Internal(w, err)
		return
	}
	names := map[string]string{}
	for _, t := range teams {
		names[t.ID] = t.Name
	}
	for team, ids := range m.svc.Grants() {
		name, ok := names[team]
		if !ok {
			name = "（已删除的团队）"
		}
		for _, id := range ids {
			out.Grants = append(out.Grants, PluginGrant{TeamID: team, TeamName: name, PluginID: id})
		}
	}
	module.WriteJSON(w, http.StatusOK, out)
}

func (m *Module) savePlugin(w http.ResponseWriter, r *http.Request, create bool) {
	var in PluginInput
	if !module.DecodeBody(w, r, &in) {
		return
	}
	if !create {
		in.Plugin.ID = r.PathValue("id")
	}
	p, err := m.svc.Save(r.Context(), in.Plugin, plugins.HeaderChange(in.Headers), create)
	if err != nil {
		m.pluginErr(w, err)
		return
	}
	module.WriteJSON(w, http.StatusOK, p)
}

func (m *Module) createPlugin(w http.ResponseWriter, r *http.Request, _ auth.User) {
	m.savePlugin(w, r, true)
}

func (m *Module) updatePlugin(w http.ResponseWriter, r *http.Request, _ auth.User) {
	m.savePlugin(w, r, false)
}

func (m *Module) deletePlugin(w http.ResponseWriter, r *http.Request, _ auth.User) {
	if err := m.svc.Delete(r.Context(), r.PathValue("id")); err != nil {
		m.pluginErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// checkPlugin connects and lists the tools. A failed connection is recorded
// on the plugin and returned with 200 so the page can show it.
func (m *Module) checkPlugin(w http.ResponseWriter, r *http.Request, _ auth.User) {
	p, err := m.svc.Check(r.Context(), r.PathValue("id"))
	if errors.Is(err, plugins.ErrNotFound) {
		m.pluginErr(w, err)
		return
	}
	module.WriteJSON(w, http.StatusOK, p)
}

func (m *Module) setPluginPolicy(w http.ResponseWriter, r *http.Request, _ auth.User) {
	var in PluginPolicyInput
	if !module.DecodeBody(w, r, &in) {
		return
	}
	p, err := m.svc.SetPolicy(r.Context(), r.PathValue("id"), r.PathValue("tool"), in.Policy)
	if err != nil {
		m.pluginErr(w, err)
		return
	}
	module.WriteJSON(w, http.StatusOK, p)
}

func (m *Module) grantPlugin(w http.ResponseWriter, r *http.Request, _ auth.User) {
	if _, err := m.teams.GetTeam(r.Context(), r.PathValue("team")); err != nil {
		module.WriteErr(w, http.StatusNotFound, "Team not found")
		return
	}
	if err := m.svc.Grant(r.Context(), r.PathValue("team"), r.PathValue("id")); err != nil {
		m.pluginErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (m *Module) revokePlugin(w http.ResponseWriter, r *http.Request, _ auth.User) {
	if err := m.svc.Revoke(r.Context(), r.PathValue("team"), r.PathValue("id")); err != nil {
		m.pluginErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
