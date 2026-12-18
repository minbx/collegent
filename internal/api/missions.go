package api

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/minbx/collegent/internal/auth"
	"github.com/minbx/collegent/internal/kb"
	"github.com/minbx/collegent/internal/orchestrator"
	"github.com/minbx/collegent/internal/store"
)

func (s *Server) listMissions(w http.ResponseWriter, r *http.Request, _ auth.User) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 || limit > 200 {
		limit = 100
	}
	project, ok := s.projectFilter(w, r)
	if !ok {
		return
	}
	ms, err := s.Store.ListMissions(r.Context(), project, limit)
	if err != nil {
		s.internal(w, err)
		return
	}
	ids := make([]string, 0, len(ms))
	for _, m := range ms {
		ids = append(ids, m.ID)
	}
	counts, err := s.Store.MissionNoteCounts(r.Context(), ids)
	if err != nil {
		s.internal(w, err)
		return
	}
	out := make([]MissionSummary, 0, len(ms))
	for _, m := range ms {
		runs, err := s.Store.ListMissionRuns(r.Context(), m.ID)
		if err != nil {
			s.internal(w, err)
			return
		}
		sum := MissionSummary{Mission: m, Runs: []MissionRun{}, Notes: counts[m.ID]}
		for _, run := range runs {
			sum.Runs = append(sum.Runs, MissionRun{ID: run.ID, Kind: run.Kind, TeamName: run.TeamName, Model: run.Model, Status: run.Status})
		}
		out = append(out, sum)
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) getMission(w http.ResponseWriter, r *http.Request, _ auth.User) {
	m, err := s.Store.GetMission(r.Context(), r.PathValue("id"))
	if errors.Is(err, store.ErrNotFound) {
		writeErr(w, http.StatusNotFound, "Task not found")
		return
	}
	if err != nil {
		s.internal(w, err)
		return
	}
	runs, err := s.Store.ListMissionRuns(r.Context(), m.ID)
	if err != nil {
		s.internal(w, err)
		return
	}
	d := MissionDetail{Mission: m, Boards: []Board{}}
	for _, run := range runs {
		b := Board{Run: run, Agents: orchestrator.AgentNames(run)}
		if b.Notes, err = s.Store.ListRunNotes(r.Context(), run.ID); err == nil {
			if b.Memos, err = s.Store.ListRunMemos(r.Context(), run.ID); err == nil {
				b.Sources, err = s.Store.ListRunSources(r.Context(), run.ID)
			}
		}
		if err != nil {
			s.internal(w, err)
			return
		}
		d.Boards = append(d.Boards, b)
	}
	if d.Messages, err = s.Store.ListMissionMessages(r.Context(), m.ID); err != nil {
		s.internal(w, err)
		return
	}
	writeJSON(w, http.StatusOK, d)
}

// searchKB is the knowledge-base search the agents' kb_search tool uses.
func (s *Server) searchKB(w http.ResponseWriter, r *http.Request, _ auth.User) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if q == "" {
		writeJSON(w, http.StatusOK, []KBHit{})
		return
	}
	project, ok := s.projectFilter(w, r)
	if !ok {
		return
	}
	entries, err := s.Store.ListArchivedNotes(r.Context(), project, 5000)
	if err != nil {
		s.internal(w, err)
		return
	}
	out := []KBHit{}
	for _, h := range kb.Search(entries, q, 30) {
		out = append(out, KBHit{Entry: h.Entry, Score: h.Score})
	}
	writeJSON(w, http.StatusOK, out)
}

// rewriteMissionLesson serves POST /api/missions/{id}/lesson (admin): the
// platform writes the finished mission's lesson again, in the background — for
// a mission that ended before lessons existed, or after the lesson hook
// changed. A lesson a person already reviewed is kept (409).
func (s *Server) rewriteMissionLesson(w http.ResponseWriter, r *http.Request, _ auth.User) {
	err := s.Runner.RewriteMissionLesson(r.Context(), r.PathValue("id"))
	switch {
	case errors.Is(err, store.ErrNotFound):
		writeErr(w, http.StatusNotFound, "Task not found")
	case errors.Is(err, store.ErrLessonReviewed):
		writeErr(w, http.StatusConflict, "The lessons of this task have already been reviewed and will not be rewritten")
	case errors.Is(err, orchestrator.ErrBadRequest):
		writeErr(w, http.StatusBadRequest, strings.TrimPrefix(err.Error(), orchestrator.ErrBadRequest.Error()+": "))
	case err != nil:
		s.internal(w, err)
	default:
		writeJSON(w, http.StatusAccepted, map[string]any{"mission_id": r.PathValue("id"), "started": true})
	}
}
