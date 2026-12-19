package dossiermod

import (
	"errors"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/minbx/collegent/internal/auth"
	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/dossier"
	"github.com/minbx/collegent/internal/module"
	"github.com/minbx/collegent/internal/store"
)

// Routes are the scoring on the run page and the dossier page.
func (m *Module) Routes(mux *http.ServeMux, h module.HTTP) {
	m.http = h
	mux.HandleFunc("GET /api/runs/{id}/scores", h.Viewer(m.runScores))
	mux.HandleFunc("PUT /api/runs/{id}/scores", h.Viewer(m.putScore))       // admins and scorers (checked inside)
	mux.HandleFunc("DELETE /api/runs/{id}/scores", h.Viewer(m.deleteScore)) // one's own score
	mux.HandleFunc("PUT /api/runs/{id}/records/kind", h.Viewer(m.putRecordKind))
	mux.HandleFunc("GET /api/dossier", h.Viewer(m.getDossier))
	mux.HandleFunc("GET /api/dossier/model", h.Viewer(m.getDossierModel))
}

// canScore: admins and scorers score runs.
func canScore(u auth.User) bool { return u.Role == auth.RoleAdmin || u.Role == auth.RoleScorer }

func (m *Module) runEntries(r *http.Request, runID string) ([]dossier.Entry, error) {
	ctx := r.Context()
	recs, err := m.st.ListRunAgentRecords(ctx, runID)
	if err != nil {
		return nil, err
	}
	if len(recs) == 0 && m.h != nil {
		// A run that ended before its records were written (or a moment ago).
		if err := m.Record(ctx, runID); err == nil {
			recs, _ = m.st.ListRunAgentRecords(ctx, runID)
		}
	}
	scores, err := m.st.ListRunAgentScores(ctx, runID)
	if err != nil {
		return nil, err
	}
	findings := map[string][]core.AuditFinding{}
	if as, err := m.st.ListTargetAudits(ctx, runID); err == nil {
		for _, a := range as {
			if a.FinishedAt != nil {
				findings[runID] = append(findings[runID], a.Findings...)
			}
		}
	}
	drs := make([]store.DossierRecord, 0, len(recs))
	for _, rec := range recs {
		drs = append(drs, store.DossierRecord{AgentRecord: rec})
	}
	return dossier.Entries(dossier.Input{Records: drs, Scores: scores, Findings: findings}), nil
}

func (m *Module) runScores(w http.ResponseWriter, r *http.Request, u auth.User) {
	es, err := m.runEntries(r, r.PathValue("id"))
	if err != nil {
		m.http.Internal(w, err)
		return
	}
	module.WriteJSON(w, http.StatusOK, RunScores{Entries: es, CanScore: canScore(u), Me: u.ID})
}

func (m *Module) findRecord(r *http.Request, agentID, model string) (core.AgentRecord, bool) {
	recs, err := m.st.ListRunAgentRecords(r.Context(), r.PathValue("id"))
	if err != nil {
		return core.AgentRecord{}, false
	}
	for _, rec := range recs {
		if rec.AgentID == agentID && rec.Model == model {
			return rec, true
		}
	}
	return core.AgentRecord{}, false
}

func (m *Module) putScore(w http.ResponseWriter, r *http.Request, u auth.User) {
	if !canScore(u) {
		module.WriteErr(w, http.StatusForbidden, "Only administrators and scorers can score")
		return
	}
	var in ScoreRequest
	if !module.DecodeBody(w, r, &in) {
		return
	}
	rec, ok := m.findRecord(r, in.AgentID, in.Model)
	if !ok {
		module.WriteErr(w, http.StatusNotFound, "record not found")
		return
	}
	allowed := map[string]bool{}
	for _, d := range core.ScoreDims[rec.Track] {
		allowed[d] = true
	}
	dims := map[string]int{}
	for d, v := range in.Dims {
		if !allowed[d] {
			module.WriteErr(w, http.StatusBadRequest, "unknown dimension "+d)
			return
		}
		if v < core.ScorePoor || v > core.ScoreGood {
			module.WriteErr(w, http.StatusBadRequest, "a level is 0, 1 or 2")
			return
		}
		dims[d] = v
	}
	note := strings.TrimSpace(in.Note)
	if utf8.RuneCountInString(note) > 2000 {
		module.WriteErr(w, http.StatusBadRequest, "note too long (2000 characters at most)")
		return
	}
	if len(dims) == 0 && note == "" {
		module.WriteErr(w, http.StatusBadRequest, "choose a level or write a note")
		return
	}
	err := m.st.UpsertAgentScore(r.Context(), core.AgentScore{RunID: rec.RunID, AgentID: rec.AgentID, Model: rec.Model, RaterID: u.ID, Dims: dims, Note: note})
	if errors.Is(err, store.ErrNotFound) {
		module.WriteErr(w, http.StatusNotFound, "record not found")
		return
	}
	if err != nil {
		m.http.Internal(w, err)
		return
	}
	m.runScores(w, r, u)
}

func (m *Module) deleteScore(w http.ResponseWriter, r *http.Request, u auth.User) {
	if !canScore(u) {
		module.WriteErr(w, http.StatusForbidden, "Only administrators and scorers can score")
		return
	}
	q := r.URL.Query()
	err := m.st.DeleteAgentScore(r.Context(), r.PathValue("id"), q.Get("agent_id"), q.Get("model"), u.ID)
	if errors.Is(err, store.ErrNotFound) {
		module.WriteErr(w, http.StatusNotFound, "score not found")
		return
	}
	if err != nil {
		m.http.Internal(w, err)
		return
	}
	m.runScores(w, r, u)
}

func (m *Module) putRecordKind(w http.ResponseWriter, r *http.Request, u auth.User) {
	if !canScore(u) {
		module.WriteErr(w, http.StatusForbidden, "Only administrators and scorers can change the kind of work")
		return
	}
	var in RecordKindRequest
	if !module.DecodeBody(w, r, &in) {
		return
	}
	k, ok := core.ParseDutyKind(in.DutyKind)
	if !ok {
		module.WriteErr(w, http.StatusBadRequest, "unknown duty kind")
		return
	}
	err := m.st.SetAgentRecordDutyKind(r.Context(), r.PathValue("id"), in.AgentID, in.Model, k)
	if errors.Is(err, store.ErrNotFound) {
		module.WriteErr(w, http.StatusNotFound, "record not found (leaders have no kind of work)")
		return
	}
	if err != nil {
		m.http.Internal(w, err)
		return
	}
	m.runScores(w, r, u)
}

func (m *Module) dossierEntries(r *http.Request, model string) ([]dossier.Entry, error) {
	ctx := r.Context()
	project := strings.TrimSpace(r.URL.Query().Get("project"))
	if project == "all" {
		project = ""
	}
	recs, err := m.st.ListAgentRecords(ctx, project, model)
	if err != nil {
		return nil, err
	}
	scores, err := m.st.ListAgentScores(ctx, project, model)
	if err != nil {
		return nil, err
	}
	findings, err := m.st.AuditFindingsByRun(ctx)
	if err != nil {
		return nil, err
	}
	return dossier.Entries(dossier.Input{Records: recs, Scores: scores, Findings: findings}), nil
}

func (m *Module) getDossier(w http.ResponseWriter, r *http.Request, _ auth.User) {
	es, err := m.dossierEntries(r, "")
	if err != nil {
		m.http.Internal(w, err)
		return
	}
	module.WriteJSON(w, http.StatusOK, DossierOverview{Models: dossier.Build(es)})
}

func (m *Module) getDossierModel(w http.ResponseWriter, r *http.Request, _ auth.User) {
	model := r.URL.Query().Get("model")
	if model == "" {
		module.WriteErr(w, http.StatusBadRequest, "model is required")
		return
	}
	es, err := m.dossierEntries(r, model)
	if err != nil {
		m.http.Internal(w, err)
		return
	}
	ms := dossier.Build(es)
	if len(ms) == 0 {
		module.WriteErr(w, http.StatusNotFound, "no record of this model")
		return
	}
	// The rank is among all models, not just this one.
	if all, err := m.dossierEntries(r, ""); err == nil {
		for _, m := range dossier.Build(all) {
			if m.Model == model {
				ms[0].Rank = m.Rank
			}
		}
	}
	module.WriteJSON(w, http.StatusOK, DossierModelDetail{Model: ms[0], Entries: es})
}
