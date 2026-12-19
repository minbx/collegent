package api

// Skills (00036): ways of doing a kind of work, distilled from reviewed
// lessons (internal/orchestrator/skill.go) and handed to the agents of the
// projects that enable them (the skills module, internal/skills/skillmod,
// serves the rest of the Skill page). Drafting stays here, with the lessons:
//
//	GET  /api/skills/candidates?q=        reviewed lessons for a theme
//	POST /api/skills                      {theme, lesson_refs}: a draft, written in the background
//	POST /api/skills/{id}/redraft         write a pending or failed draft again

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/minbx/collegent/internal/auth"
	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/kb"
	"github.com/minbx/collegent/internal/orchestrator"
	"github.com/minbx/collegent/internal/store"
)

func (s *Server) skillRoutes(mux *http.ServeMux, viewer, operator, admin func(handler) http.HandlerFunc) {
	mux.HandleFunc("GET /api/skills/candidates", viewer(s.skillCandidates))
	mux.HandleFunc("POST /api/skills", operator(s.draftSkill))
	mux.HandleFunc("POST /api/skills/{id}/redraft", operator(s.redraftSkill))
	mux.HandleFunc("GET /api/kb/topics", viewer(s.kbTopics))
}

// KBTopic is one topic of the vocabulary, for labels and links.
type KBTopic struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Zh    string `json:"zh"`
	Group string `json:"group,omitempty"`
	Vocab string `json:"vocab"`
	Href  string `json:"href"`
}

// kbTopics serves the topic vocabulary (CWE View-699 and ACM CCS 2012).
func (s *Server) kbTopics(w http.ResponseWriter, _ *http.Request, _ auth.User) {
	out := make([]KBTopic, 0, len(kb.Topics))
	for _, t := range kb.Topics {
		out = append(out, KBTopic{ID: t.ID, Name: t.Name, Zh: t.Zh, Group: t.Group, Vocab: kb.Vocab(t.ID), Href: kb.TopicHref(t.ID)})
	}
	writeJSON(w, http.StatusOK, out)
}

// SkillDraftRequest asks for a skill on a theme from chosen reviewed lessons.
type SkillDraftRequest struct {
	Theme      string   `json:"theme"`
	LessonRefs []string `json:"lesson_refs"`
}

func (s *Server) skillCandidates(w http.ResponseWriter, r *http.Request, _ auth.User) {
	out, err := s.Runner.SkillCandidates(r.Context(), r.URL.Query().Get("q"))
	if err != nil {
		s.internal(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// skillModel is the Commander's model, which drafts are written with (empty
// when none is set: the draft call then says so).
func (s *Server) skillModel(ctx context.Context) core.CommanderModel {
	cm, _ := s.commanderModel(ctx)
	return cm
}

func (s *Server) draftSkill(w http.ResponseWriter, r *http.Request, u auth.User) {
	var in SkillDraftRequest
	if !decodeBody(w, r, &in) {
		return
	}
	k, err := s.Runner.DraftSkill(r.Context(), in.Theme, u.ID, in.LessonRefs, s.skillModel(r.Context()))
	if s.skillErr(w, err) {
		return
	}
	writeJSON(w, http.StatusAccepted, k)
}

func (s *Server) redraftSkill(w http.ResponseWriter, r *http.Request, _ auth.User) {
	k, err := s.Runner.RedraftSkill(r.Context(), r.PathValue("id"), s.skillModel(r.Context()))
	if s.skillErr(w, err) {
		return
	}
	writeJSON(w, http.StatusAccepted, k)
}

// skillErr writes the response for an error of the skill calls; false when
// there was none.
func (s *Server) skillErr(w http.ResponseWriter, err error) bool {
	switch {
	case err == nil:
		return false
	case errors.Is(err, store.ErrNotFound):
		writeErr(w, http.StatusNotFound, "No such skill (or project)")
	case errors.Is(err, store.ErrSkillState):
		writeErr(w, http.StatusConflict, "This skill cannot do that in its current state (only pending skills can be reviewed, only enabled ones given to projects, only pending or failed ones redrafted)")
	case errors.Is(err, orchestrator.ErrBadRequest):
		writeErr(w, http.StatusBadRequest, strings.TrimPrefix(err.Error(), orchestrator.ErrBadRequest.Error()+": "))
	default:
		s.internal(w, err)
	}
	return true
}

// failStaleSkillDrafts ends drafts left by a server that stopped mid-draft:
// a draft is written by a goroutine of the server, so at start none is.
func (s *Server) failStaleSkillDrafts(ctx context.Context) {
	if n, err := s.Store.FailStaleSkillDrafts(ctx, 0); err != nil {
		s.Log.Warn("end stale skill drafts", "err", err)
	} else if n > 0 {
		s.Log.Info("ended skill drafts interrupted by a restart", "drafts", n)
	}
}
