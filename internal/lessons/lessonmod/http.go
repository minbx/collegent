package lessonmod

// The routes: the Skill page drafts skills from reviewed lessons, and an
// administrator has a task's lesson written again.
//
//	GET  /api/skills/candidates?q=        reviewed lessons for a theme
//	POST /api/skills                      {theme, lesson_refs}: a draft, written in the background
//	POST /api/skills/{id}/redraft         write a pending or failed draft again
//	POST /api/missions/{id}/lesson        write a finished task's lesson again (admin)

import (
	"errors"
	"net/http"
	"strings"

	"github.com/minbx/collegent/internal/auth"
	"github.com/minbx/collegent/internal/module"
	"github.com/minbx/collegent/internal/store"
)

func (m *Module) Routes(mux *http.ServeMux, h module.HTTP) {
	m.http = h
	mux.HandleFunc("GET /api/skills/candidates", h.Viewer(m.skillCandidates))
	mux.HandleFunc("POST /api/skills", h.Operator(m.draftSkill))
	mux.HandleFunc("POST /api/skills/{id}/redraft", h.Operator(m.redraftSkill))
	mux.HandleFunc("POST /api/missions/{id}/lesson", h.Admin(m.rewriteMissionLesson))
}

func (m *Module) skillCandidates(w http.ResponseWriter, r *http.Request, _ auth.User) {
	out, err := m.SkillCandidates(r.Context(), r.URL.Query().Get("q"))
	if err != nil {
		m.http.Internal(w, err)
		return
	}
	module.WriteJSON(w, http.StatusOK, out)
}

func (m *Module) draftSkill(w http.ResponseWriter, r *http.Request, u auth.User) {
	var in SkillDraftRequest
	if !module.DecodeBody(w, r, &in) {
		return
	}
	k, err := m.DraftSkill(r.Context(), in.Theme, u.ID, in.LessonRefs, m.commanderModel(r.Context()))
	if m.skillErr(w, err) {
		return
	}
	module.WriteJSON(w, http.StatusAccepted, k)
}

func (m *Module) redraftSkill(w http.ResponseWriter, r *http.Request, _ auth.User) {
	k, err := m.RedraftSkill(r.Context(), r.PathValue("id"), m.commanderModel(r.Context()))
	if m.skillErr(w, err) {
		return
	}
	module.WriteJSON(w, http.StatusAccepted, k)
}

// skillErr writes the response for an error of the skill calls; false when
// there was none.
func (m *Module) skillErr(w http.ResponseWriter, err error) bool {
	switch {
	case err == nil:
		return false
	case errors.Is(err, store.ErrNotFound):
		module.WriteErr(w, http.StatusNotFound, "No such skill (or project)")
	case errors.Is(err, store.ErrSkillState):
		module.WriteErr(w, http.StatusConflict, "This skill cannot do that in its current state (only pending skills can be reviewed, only enabled ones given to projects, only pending or failed ones redrafted)")
	case errors.Is(err, errBadRequest):
		module.WriteErr(w, http.StatusBadRequest, badRequestText(err))
	default:
		m.http.Internal(w, err)
	}
	return true
}

func badRequestText(err error) string {
	return strings.TrimPrefix(err.Error(), errBadRequest.Error()+": ")
}

// rewriteMissionLesson: the platform writes the finished mission's lesson
// again, in the background — for a mission that ended before lessons
// existed, or after the lesson hook changed. A lesson a person already
// reviewed is kept (409).
func (m *Module) rewriteMissionLesson(w http.ResponseWriter, r *http.Request, _ auth.User) {
	err := m.RewriteMissionLesson(r.Context(), r.PathValue("id"))
	switch {
	case errors.Is(err, store.ErrNotFound):
		module.WriteErr(w, http.StatusNotFound, "Task not found")
	case errors.Is(err, store.ErrLessonReviewed):
		module.WriteErr(w, http.StatusConflict, "The lessons of this task have already been reviewed and will not be rewritten")
	case errors.Is(err, errBadRequest):
		module.WriteErr(w, http.StatusBadRequest, badRequestText(err))
	case err != nil:
		m.http.Internal(w, err)
	default:
		module.WriteJSON(w, http.StatusAccepted, map[string]any{"mission_id": r.PathValue("id"), "started": true})
	}
}
