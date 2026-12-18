package api

// Skills (00036): ways of doing a kind of work, distilled from reviewed
// lessons (internal/orchestrator/skill.go) and handed to the agents of the
// projects that enable them (skill_agent.go).
//
//	GET  /api/skills                      every skill but the retired (?retired=1: those too)
//	GET  /api/skills/candidates?q=        reviewed lessons for a theme
//	GET  /api/skills/{id}                 one skill: SKILL.md, references/lessons.md, its lessons
//	POST /api/skills                      {theme, lesson_refs}: a draft, written in the background
//	POST /api/skills/import               a zip, a SKILL.md or a GitHub folder (skill_import.go)
//	POST /api/skills/{id}/redraft         write a pending or failed draft again
//	POST /api/skills/{id}/review          a person read it: projects may enable it (admin)
//	POST /api/skills/{id}/retire          take it out of use (admin)
//	PUT  /api/projects/{id}/skills/{skill} {enabled}: hand it to the project's agents, or stop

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
	mux.HandleFunc("GET /api/skills", viewer(s.listSkills))
	mux.HandleFunc("GET /api/skills/candidates", viewer(s.skillCandidates))
	mux.HandleFunc("GET /api/skills/{id}", viewer(s.getSkill))
	mux.HandleFunc("POST /api/skills", operator(s.draftSkill))
	mux.HandleFunc("POST /api/skills/import", operator(s.importSkill))
	mux.HandleFunc("POST /api/skills/{id}/redraft", operator(s.redraftSkill))
	mux.HandleFunc("POST /api/skills/{id}/review", admin(s.reviewSkill))
	mux.HandleFunc("POST /api/skills/{id}/retire", admin(s.retireSkill))
	mux.HandleFunc("PUT /api/projects/{id}/skills/{skill}", operator(s.setProjectSkill))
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

// SkillDetail is one skill with its files and the lessons it rests on.
type SkillDetail struct {
	Skill   store.Skill         `json:"skill"`
	SkillMD string              `json:"skill_md"`
	Lessons []store.SkillLesson `json:"lessons"`
	// Files of an imported skill, as they arrived.
	Files []store.SkillFileInfo `json:"files"`
}

func (s *Server) listSkills(w http.ResponseWriter, r *http.Request, _ auth.User) {
	ks, err := s.Store.ListSkills(r.Context(), r.URL.Query().Get("retired") == "1")
	if err != nil {
		s.internal(w, err)
		return
	}
	writeJSON(w, http.StatusOK, ks)
}

func (s *Server) skillCandidates(w http.ResponseWriter, r *http.Request, _ auth.User) {
	out, err := s.Runner.SkillCandidates(r.Context(), r.URL.Query().Get("q"))
	if err != nil {
		s.internal(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) getSkill(w http.ResponseWriter, r *http.Request, _ auth.User) {
	k, err := s.Store.GetSkill(r.Context(), r.PathValue("id"))
	if s.skillErr(w, err) {
		return
	}
	lessons, err := s.Store.LoadSkillLessons(r.Context(), k.ID)
	if err != nil {
		s.internal(w, err)
		return
	}
	if lessons == nil {
		lessons = []store.SkillLesson{}
	}
	files, err := s.Store.SkillFiles(r.Context(), k.ID)
	if err != nil {
		s.internal(w, err)
		return
	}
	md := ""
	switch {
	case k.Origin == "imported":
		if b, _, err := s.Store.SkillFileContent(r.Context(), k.ID, "SKILL.md"); err == nil {
			md = string(b)
		}
	case k.Status != store.SkillDrafting && k.Status != store.SkillFailed:
		md = orchestrator.SkillMD(k)
	}
	writeJSON(w, http.StatusOK, SkillDetail{Skill: k, SkillMD: md, Lessons: lessons, Files: files})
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

func (s *Server) reviewSkill(w http.ResponseWriter, r *http.Request, u auth.User) {
	k, err := s.Store.ReviewSkill(r.Context(), r.PathValue("id"), u.ID)
	if s.skillErr(w, err) {
		return
	}
	writeJSON(w, http.StatusOK, k)
}

func (s *Server) retireSkill(w http.ResponseWriter, r *http.Request, _ auth.User) {
	k, err := s.Store.RetireSkill(r.Context(), r.PathValue("id"))
	if s.skillErr(w, err) {
		return
	}
	writeJSON(w, http.StatusOK, k)
}

// SkillEnableRequest turns a skill on or off for one project.
type SkillEnableRequest struct {
	Enabled bool `json:"enabled"`
}

func (s *Server) setProjectSkill(w http.ResponseWriter, r *http.Request, u auth.User) {
	var in SkillEnableRequest
	if !decodeBody(w, r, &in) {
		return
	}
	err := s.Store.SetProjectSkill(r.Context(), r.PathValue("id"), r.PathValue("skill"), u.ID, in.Enabled)
	if s.skillErr(w, err) {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"project_id": r.PathValue("id"), "skill_id": r.PathValue("skill"), "enabled": in.Enabled})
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
