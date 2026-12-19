package auditmod

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/minbx/collegent/internal/auth"
	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/module"
	"github.com/minbx/collegent/internal/store"
)

// Routes are the audits of a run (its page), the audit page, and a
// project's auditor setting.
func (m *Module) Routes(mux *http.ServeMux, h module.HTTP) {
	m.http = h
	mux.HandleFunc("GET /api/runs/{id}/audits", h.Viewer(m.runAudits))
	mux.HandleFunc("POST /api/runs/{id}/audit", h.Operator(m.startAudit))
	mux.HandleFunc("GET /api/audits", h.Viewer(m.listAudits))
	mux.HandleFunc("GET /api/projects/{id}/auditor", h.Viewer(m.projectAuditor))
	mux.HandleFunc("PUT /api/projects/{id}/auditor", h.Operator(m.setProjectAuditor))
}

// The auditor: off by default; a run is audited when someone asks (here),
// when the Commander proposes it and the user approves, or automatically in
// a project that turns that on (risky runs only).

func (m *Module) runAudits(w http.ResponseWriter, r *http.Request, _ auth.User) {
	as, err := m.st.ListTargetAudits(r.Context(), r.PathValue("id"))
	if err != nil {
		m.http.Internal(w, err)
		return
	}
	module.WriteJSON(w, http.StatusOK, as)
}

func (m *Module) startAudit(w http.ResponseWriter, r *http.Request, u auth.User) {
	var in StartAuditRequest
	if r.ContentLength > 0 && !module.DecodeBody(w, r, &in) {
		return
	}
	run, err := m.StartAudit(r.Context(), AuditRequest{TargetRunID: r.PathValue("id"), Endpoint: in.Endpoint, Model: in.Model,
		Trigger: core.AuditManual, Reasons: []string{u.Username + " 要求审计"}, UserID: u.ID})
	switch {
	case errors.Is(err, store.ErrNotFound):
		module.WriteErr(w, http.StatusNotFound, "run not found")
	case errors.Is(err, module.ErrBadRequest):
		module.WriteErr(w, http.StatusBadRequest, module.BadRequestText(err))
	case err != nil && strings.HasPrefix(err.Error(), "unknown run"):
		module.WriteErr(w, http.StatusNotFound, "run not found")
	case err != nil:
		m.http.Internal(w, err)
	default:
		module.WriteJSON(w, http.StatusAccepted, run)
	}
}

func (m *Module) listAudits(w http.ResponseWriter, r *http.Request, _ auth.User) {
	project := strings.TrimSpace(r.URL.Query().Get("project"))
	if project == "all" {
		project = ""
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	as, err := m.st.ListAudits(r.Context(), project, limit)
	if err != nil {
		m.http.Internal(w, err)
		return
	}
	module.WriteJSON(w, http.StatusOK, as)
}

func (m *Module) projectAuditor(w http.ResponseWriter, r *http.Request, _ auth.User) {
	a, err := m.st.ProjectAuditor(r.Context(), r.PathValue("id"))
	switch {
	case errors.Is(err, store.ErrNotFound):
		module.WriteErr(w, http.StatusNotFound, "Project not found")
	case err != nil:
		m.http.Internal(w, err)
	default:
		module.WriteJSON(w, http.StatusOK, a)
	}
}

func (m *Module) setProjectAuditor(w http.ResponseWriter, r *http.Request, _ auth.User) {
	var in core.ProjectAuditor
	if !module.DecodeBody(w, r, &in) {
		return
	}
	in.Endpoint, in.Model = strings.TrimSpace(in.Endpoint), strings.TrimSpace(in.Model)
	if (in.Endpoint == "") != (in.Model == "") {
		module.WriteErr(w, http.StatusBadRequest, "Choose an endpoint and a model together")
		return
	}
	if in.Endpoint != "" {
		if !m.endpointOK(in.Endpoint) {
			module.WriteErr(w, http.StatusBadRequest, "This model endpoint is not available")
			return
		}
	}
	if in.Auto && in.Model == "" {
		module.WriteErr(w, http.StatusBadRequest, "Choose a model for the auditor before turning on automatic audits")
		return
	}
	id := r.PathValue("id")
	if _, err := m.st.ProjectAuditor(r.Context(), id); errors.Is(err, store.ErrNotFound) {
		module.WriteErr(w, http.StatusNotFound, "Project not found")
		return
	}
	if err := m.st.SetProjectAuditor(r.Context(), id, in); err != nil {
		m.http.Internal(w, err)
		return
	}
	module.WriteJSON(w, http.StatusOK, in)
}
