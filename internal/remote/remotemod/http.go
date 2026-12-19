package remotemod

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/minbx/collegent/internal/auth"
	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/module"
	"github.com/minbx/collegent/internal/remote"
)

// Routes serve the 远程电脑 admin page: the computers, their host keys
// and the teams' authorizations.
func (m *Module) Routes(mux *http.ServeMux, h module.HTTP) {
	m.h = h
	mux.HandleFunc("GET /api/settings/remote", h.Admin(m.getRemote))
	mux.HandleFunc("POST /api/settings/remote", h.Admin(m.createRemote))
	mux.HandleFunc("PUT /api/settings/remote/{id}", h.Admin(m.updateRemote))
	mux.HandleFunc("DELETE /api/settings/remote/{id}", h.Admin(m.deleteRemote))
	mux.HandleFunc("POST /api/settings/remote/{id}/scan", h.Admin(m.scanRemote))
	mux.HandleFunc("POST /api/settings/remote/{id}/trust", h.Admin(m.trustRemote))
	mux.HandleFunc("POST /api/settings/remote/{id}/test", h.Admin(m.testRemote))
	mux.HandleFunc("DELETE /api/settings/remote/{id}/grants/{team}", h.Admin(m.revokeRemote))
}

func (m *Module) remoteErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, remote.ErrInvalid):
		module.WriteErr(w, http.StatusBadRequest, strings.TrimPrefix(err.Error(), remote.ErrInvalid.Error()+": "))
	case errors.Is(err, remote.ErrNotFound):
		module.WriteErr(w, http.StatusNotFound, "Remote computer not found")
	default:
		m.h.Internal(w, err)
	}
}

func (m *Module) remoteOverview(ctx context.Context) (RemoteOverview, error) {
	out := RemoteOverview{Computers: m.svc.Computers(), Grants: []RemoteGrant{}}
	teams, err := m.teams.ListTeams(ctx, "")
	if err != nil {
		return out, err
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
			out.Grants = append(out.Grants, RemoteGrant{TeamID: team, TeamName: name, ComputerID: id})
		}
	}
	return out, nil
}

func (m *Module) getRemote(w http.ResponseWriter, r *http.Request, _ auth.User) {
	out, err := m.remoteOverview(r.Context())
	if err != nil {
		m.h.Internal(w, err)
		return
	}
	module.WriteJSON(w, http.StatusOK, out)
}

func (m *Module) saveRemote(w http.ResponseWriter, r *http.Request, create bool) {
	var in core.RemoteComputer
	if !module.DecodeBody(w, r, &in) {
		return
	}
	if !create {
		in.ID = r.PathValue("id")
	}
	c, err := m.svc.Save(r.Context(), in, create)
	if err != nil {
		m.remoteErr(w, err)
		return
	}
	module.WriteJSON(w, http.StatusOK, c)
}

func (m *Module) createRemote(w http.ResponseWriter, r *http.Request, _ auth.User) {
	m.saveRemote(w, r, true)
}
func (m *Module) updateRemote(w http.ResponseWriter, r *http.Request, _ auth.User) {
	m.saveRemote(w, r, false)
}

func (m *Module) deleteRemote(w http.ResponseWriter, r *http.Request, _ auth.User) {
	if err := m.svc.Delete(r.Context(), r.PathValue("id")); err != nil {
		m.remoteErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (m *Module) scanRemote(w http.ResponseWriter, r *http.Request, _ auth.User) {
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	fp, err := m.svc.ScanHostKey(ctx, r.PathValue("id"))
	if errors.Is(err, remote.ErrNotFound) {
		m.remoteErr(w, err)
		return
	}
	if err != nil {
		module.WriteErr(w, http.StatusBadGateway, err.Error())
		return
	}
	module.WriteJSON(w, http.StatusOK, TrustRequest{Fingerprint: fp})
}

func (m *Module) trustRemote(w http.ResponseWriter, r *http.Request, _ auth.User) {
	var req TrustRequest
	if !module.DecodeBody(w, r, &req) {
		return
	}
	c, err := m.svc.ConfirmHostKey(r.Context(), r.PathValue("id"), req.Fingerprint)
	if err != nil {
		m.remoteErr(w, err)
		return
	}
	module.WriteJSON(w, http.StatusOK, c)
}

func (m *Module) testRemote(w http.ResponseWriter, r *http.Request, _ auth.User) {
	ctx, cancel := context.WithTimeout(r.Context(), 40*time.Second)
	defer cancel()
	res, err := m.svc.Test(ctx, r.PathValue("id"))
	if err != nil {
		msg := err.Error()
		if errors.Is(err, remote.ErrNotReady) {
			msg = "这台电脑未启用，或还没有确认主机指纹"
		}
		module.WriteJSON(w, http.StatusOK, RemoteTestResult{Error: msg})
		return
	}
	out := strings.TrimSpace(res.Stdout + "\n" + res.Stderr)
	module.WriteJSON(w, http.StatusOK, RemoteTestResult{OK: res.ExitCode == 0, Output: out})
}

func (m *Module) revokeRemote(w http.ResponseWriter, r *http.Request, _ auth.User) {
	if err := m.svc.Revoke(r.Context(), r.PathValue("team"), r.PathValue("id")); err != nil {
		m.remoteErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
