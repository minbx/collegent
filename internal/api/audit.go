package api

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/minbx/collegent/internal/auth"
	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/orchestrator"
	"github.com/minbx/collegent/internal/store"
)

// The auditor: off by default; a run is audited when someone asks (here),
// when the Commander proposes it and the user approves, or automatically in
// a project that turns that on (risky runs only).

func (s *Server) runAudits(w http.ResponseWriter, r *http.Request, _ auth.User) {
	as, err := s.Store.ListTargetAudits(r.Context(), r.PathValue("id"))
	if err != nil {
		s.internal(w, err)
		return
	}
	writeJSON(w, http.StatusOK, as)
}

func (s *Server) startAudit(w http.ResponseWriter, r *http.Request, u auth.User) {
	var in StartAuditRequest
	if r.ContentLength > 0 && !decodeBody(w, r, &in) {
		return
	}
	run, err := s.Runner.StartAudit(r.Context(), orchestrator.AuditRequest{TargetRunID: r.PathValue("id"), Endpoint: in.Endpoint, Model: in.Model,
		Trigger: core.AuditManual, Reasons: []string{u.Username + " 要求审计"}, UserID: u.ID})
	switch {
	case errors.Is(err, orchestrator.ErrNotFound):
		writeErr(w, http.StatusNotFound, "run not found")
	case errors.Is(err, orchestrator.ErrBadRequest):
		writeErr(w, http.StatusBadRequest, strings.TrimPrefix(err.Error(), orchestrator.ErrBadRequest.Error()+": "))
	case err != nil && strings.HasPrefix(err.Error(), "unknown run"):
		writeErr(w, http.StatusNotFound, "run not found")
	case err != nil:
		s.internal(w, err)
	default:
		writeJSON(w, http.StatusAccepted, run)
	}
}

func (s *Server) listAudits(w http.ResponseWriter, r *http.Request, _ auth.User) {
	project := strings.TrimSpace(r.URL.Query().Get("project"))
	if project == "all" {
		project = ""
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	as, err := s.Store.ListAudits(r.Context(), project, limit)
	if err != nil {
		s.internal(w, err)
		return
	}
	writeJSON(w, http.StatusOK, as)
}

func (s *Server) projectAuditor(w http.ResponseWriter, r *http.Request, _ auth.User) {
	a, err := s.Store.ProjectAuditor(r.Context(), r.PathValue("id"))
	switch {
	case errors.Is(err, store.ErrNotFound):
		writeErr(w, http.StatusNotFound, "Project not found")
	case err != nil:
		s.internal(w, err)
	default:
		writeJSON(w, http.StatusOK, a)
	}
}

func (s *Server) setProjectAuditor(w http.ResponseWriter, r *http.Request, _ auth.User) {
	var in core.ProjectAuditor
	if !decodeBody(w, r, &in) {
		return
	}
	in.Endpoint, in.Model = strings.TrimSpace(in.Endpoint), strings.TrimSpace(in.Model)
	if (in.Endpoint == "") != (in.Model == "") {
		writeErr(w, http.StatusBadRequest, "Choose an endpoint and a model together")
		return
	}
	if in.Endpoint != "" {
		ep, ok := s.Endpoints.Get(in.Endpoint)
		if !ok || !ep.Available() {
			writeErr(w, http.StatusBadRequest, "This model endpoint is not available")
			return
		}
	}
	if in.Auto && in.Model == "" {
		writeErr(w, http.StatusBadRequest, "Choose a model for the auditor before turning on automatic audits")
		return
	}
	id := r.PathValue("id")
	if _, err := s.Store.ProjectAuditor(r.Context(), id); errors.Is(err, store.ErrNotFound) {
		writeErr(w, http.StatusNotFound, "Project not found")
		return
	}
	if err := s.Store.SetProjectAuditor(r.Context(), id, in); err != nil {
		s.internal(w, err)
		return
	}
	writeJSON(w, http.StatusOK, in)
}
