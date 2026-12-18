package api

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/minbx/collegent/internal/auth"
	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/remote"
)

func (s *Server) remoteErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, remote.ErrInvalid):
		writeErr(w, http.StatusBadRequest, strings.TrimPrefix(err.Error(), remote.ErrInvalid.Error()+": "))
	case errors.Is(err, remote.ErrNotFound):
		writeErr(w, http.StatusNotFound, "Remote computer not found")
	default:
		s.internal(w, err)
	}
}

func (s *Server) remoteOverview(ctx context.Context) (RemoteOverview, error) {
	out := RemoteOverview{Computers: s.Remote.Computers(), Grants: []RemoteGrant{}}
	teams, err := s.Store.ListTeams(ctx, "")
	if err != nil {
		return out, err
	}
	names := map[string]string{}
	for _, t := range teams {
		names[t.ID] = t.Name
	}
	for team, ids := range s.Remote.Grants() {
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

func (s *Server) getRemote(w http.ResponseWriter, r *http.Request, _ auth.User) {
	out, err := s.remoteOverview(r.Context())
	if err != nil {
		s.internal(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) saveRemote(w http.ResponseWriter, r *http.Request, create bool) {
	var in core.RemoteComputer
	if !decodeBody(w, r, &in) {
		return
	}
	if !create {
		in.ID = r.PathValue("id")
	}
	c, err := s.Remote.Save(r.Context(), in, create)
	if err != nil {
		s.remoteErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, c)
}

func (s *Server) createRemote(w http.ResponseWriter, r *http.Request, _ auth.User) {
	s.saveRemote(w, r, true)
}
func (s *Server) updateRemote(w http.ResponseWriter, r *http.Request, _ auth.User) {
	s.saveRemote(w, r, false)
}

func (s *Server) deleteRemote(w http.ResponseWriter, r *http.Request, _ auth.User) {
	if err := s.Remote.Delete(r.Context(), r.PathValue("id")); err != nil {
		s.remoteErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) scanRemote(w http.ResponseWriter, r *http.Request, _ auth.User) {
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	fp, err := s.Remote.ScanHostKey(ctx, r.PathValue("id"))
	if errors.Is(err, remote.ErrNotFound) {
		s.remoteErr(w, err)
		return
	}
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, TrustRequest{Fingerprint: fp})
}

func (s *Server) trustRemote(w http.ResponseWriter, r *http.Request, _ auth.User) {
	var req TrustRequest
	if !decodeBody(w, r, &req) {
		return
	}
	c, err := s.Remote.ConfirmHostKey(r.Context(), r.PathValue("id"), req.Fingerprint)
	if err != nil {
		s.remoteErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, c)
}

func (s *Server) testRemote(w http.ResponseWriter, r *http.Request, _ auth.User) {
	ctx, cancel := context.WithTimeout(r.Context(), 40*time.Second)
	defer cancel()
	res, err := s.Remote.Test(ctx, r.PathValue("id"))
	if err != nil {
		msg := err.Error()
		if errors.Is(err, remote.ErrNotReady) {
			msg = "这台电脑未启用，或还没有确认主机指纹"
		}
		writeJSON(w, http.StatusOK, RemoteTestResult{Error: msg})
		return
	}
	out := strings.TrimSpace(res.Stdout + "\n" + res.Stderr)
	writeJSON(w, http.StatusOK, RemoteTestResult{OK: res.ExitCode == 0, Output: out})
}

func (s *Server) revokeRemote(w http.ResponseWriter, r *http.Request, _ auth.User) {
	if err := s.Remote.Revoke(r.Context(), r.PathValue("team"), r.PathValue("id")); err != nil {
		s.remoteErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
