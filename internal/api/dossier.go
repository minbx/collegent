package api

import (
	"errors"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/minbx/collegent/internal/auth"
	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/dossier"
	"github.com/minbx/collegent/internal/store"
)

// The model dossier: people score each model in each seat of a finished
// team run; the dossier page sums records and scores per model and track.
// Totals and the ranking are shown to people only.

// canScore: admins and scorers score runs.
func canScore(u auth.User) bool { return u.Role == auth.RoleAdmin || u.Role == auth.RoleScorer }

type RunScores struct {
	Entries  []dossier.Entry `json:"entries"`
	CanScore bool            `json:"can_score"`
	Me       string          `json:"me"`
}

func (s *Server) runEntries(r *http.Request, runID string) ([]dossier.Entry, error) {
	ctx := r.Context()
	recs, err := s.Store.ListRunAgentRecords(ctx, runID)
	if err != nil {
		return nil, err
	}
	if len(recs) == 0 && s.Runner != nil {
		// A run that ended before its records were written (or a moment ago).
		if err := s.Runner.RecordDossier(ctx, runID); err == nil {
			recs, _ = s.Store.ListRunAgentRecords(ctx, runID)
		}
	}
	scores, err := s.Store.ListRunAgentScores(ctx, runID)
	if err != nil {
		return nil, err
	}
	findings := map[string][]core.AuditFinding{}
	if as, err := s.Store.ListTargetAudits(ctx, runID); err == nil {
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

func (s *Server) runScores(w http.ResponseWriter, r *http.Request, u auth.User) {
	es, err := s.runEntries(r, r.PathValue("id"))
	if err != nil {
		s.internal(w, err)
		return
	}
	writeJSON(w, http.StatusOK, RunScores{Entries: es, CanScore: canScore(u), Me: u.ID})
}

func (s *Server) findRecord(r *http.Request, agentID, model string) (core.AgentRecord, bool) {
	recs, err := s.Store.ListRunAgentRecords(r.Context(), r.PathValue("id"))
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

func (s *Server) putScore(w http.ResponseWriter, r *http.Request, u auth.User) {
	if !canScore(u) {
		writeErr(w, http.StatusForbidden, "Only administrators and scorers can score")
		return
	}
	var in ScoreRequest
	if !decodeBody(w, r, &in) {
		return
	}
	rec, ok := s.findRecord(r, in.AgentID, in.Model)
	if !ok {
		writeErr(w, http.StatusNotFound, "record not found")
		return
	}
	allowed := map[string]bool{}
	for _, d := range core.ScoreDims[rec.Track] {
		allowed[d] = true
	}
	dims := map[string]int{}
	for d, v := range in.Dims {
		if !allowed[d] {
			writeErr(w, http.StatusBadRequest, "unknown dimension "+d)
			return
		}
		if v < core.ScorePoor || v > core.ScoreGood {
			writeErr(w, http.StatusBadRequest, "a level is 0, 1 or 2")
			return
		}
		dims[d] = v
	}
	note := strings.TrimSpace(in.Note)
	if utf8.RuneCountInString(note) > 2000 {
		writeErr(w, http.StatusBadRequest, "note too long (2000 characters at most)")
		return
	}
	if len(dims) == 0 && note == "" {
		writeErr(w, http.StatusBadRequest, "choose a level or write a note")
		return
	}
	err := s.Store.UpsertAgentScore(r.Context(), core.AgentScore{RunID: rec.RunID, AgentID: rec.AgentID, Model: rec.Model, RaterID: u.ID, Dims: dims, Note: note})
	if errors.Is(err, store.ErrNotFound) {
		writeErr(w, http.StatusNotFound, "record not found")
		return
	}
	if err != nil {
		s.internal(w, err)
		return
	}
	s.runScores(w, r, u)
}

func (s *Server) deleteScore(w http.ResponseWriter, r *http.Request, u auth.User) {
	if !canScore(u) {
		writeErr(w, http.StatusForbidden, "Only administrators and scorers can score")
		return
	}
	q := r.URL.Query()
	err := s.Store.DeleteAgentScore(r.Context(), r.PathValue("id"), q.Get("agent_id"), q.Get("model"), u.ID)
	if errors.Is(err, store.ErrNotFound) {
		writeErr(w, http.StatusNotFound, "score not found")
		return
	}
	if err != nil {
		s.internal(w, err)
		return
	}
	s.runScores(w, r, u)
}

func (s *Server) putRecordKind(w http.ResponseWriter, r *http.Request, u auth.User) {
	if !canScore(u) {
		writeErr(w, http.StatusForbidden, "Only administrators and scorers can change the kind of work")
		return
	}
	var in RecordKindRequest
	if !decodeBody(w, r, &in) {
		return
	}
	k, ok := core.ParseDutyKind(in.DutyKind)
	if !ok {
		writeErr(w, http.StatusBadRequest, "unknown duty kind")
		return
	}
	err := s.Store.SetAgentRecordDutyKind(r.Context(), r.PathValue("id"), in.AgentID, in.Model, k)
	if errors.Is(err, store.ErrNotFound) {
		writeErr(w, http.StatusNotFound, "record not found (leaders have no kind of work)")
		return
	}
	if err != nil {
		s.internal(w, err)
		return
	}
	s.runScores(w, r, u)
}

func (s *Server) dossierEntries(r *http.Request, model string) ([]dossier.Entry, error) {
	ctx := r.Context()
	project := strings.TrimSpace(r.URL.Query().Get("project"))
	if project == "all" {
		project = ""
	}
	recs, err := s.Store.ListAgentRecords(ctx, project, model)
	if err != nil {
		return nil, err
	}
	scores, err := s.Store.ListAgentScores(ctx, project, model)
	if err != nil {
		return nil, err
	}
	findings, err := s.Store.AuditFindingsByRun(ctx)
	if err != nil {
		return nil, err
	}
	return dossier.Entries(dossier.Input{Records: recs, Scores: scores, Findings: findings}), nil
}

type DossierOverview struct {
	Models []*dossier.Model `json:"models"`
}

func (s *Server) getDossier(w http.ResponseWriter, r *http.Request, _ auth.User) {
	es, err := s.dossierEntries(r, "")
	if err != nil {
		s.internal(w, err)
		return
	}
	writeJSON(w, http.StatusOK, DossierOverview{Models: dossier.Build(es)})
}

type DossierModelDetail struct {
	Model   *dossier.Model  `json:"model"`
	Entries []dossier.Entry `json:"entries"`
}

func (s *Server) getDossierModel(w http.ResponseWriter, r *http.Request, _ auth.User) {
	model := r.URL.Query().Get("model")
	if model == "" {
		writeErr(w, http.StatusBadRequest, "model is required")
		return
	}
	es, err := s.dossierEntries(r, model)
	if err != nil {
		s.internal(w, err)
		return
	}
	ms := dossier.Build(es)
	if len(ms) == 0 {
		writeErr(w, http.StatusNotFound, "no record of this model")
		return
	}
	// The rank is among all models, not just this one.
	if all, err := s.dossierEntries(r, ""); err == nil {
		for _, m := range dossier.Build(all) {
			if m.Model == model {
				ms[0].Rank = m.Rank
			}
		}
	}
	writeJSON(w, http.StatusOK, DossierModelDetail{Model: ms[0], Entries: es})
}
