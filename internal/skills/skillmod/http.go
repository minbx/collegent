package skillmod

import (
	"errors"
	"net/http"

	"github.com/minbx/collegent/internal/auth"
	"github.com/minbx/collegent/internal/module"
	"github.com/minbx/collegent/internal/store"
)

// Routes are the Skill page's (知识库 › Skill), but for drafting from
// lessons (the lessons module, internal/lessons/lessonmod).
func (m *Module) Routes(mux *http.ServeMux, h module.HTTP) {
	m.h = h
	mux.HandleFunc("GET /api/skills", h.Viewer(m.listSkills))
	mux.HandleFunc("GET /api/skills/{id}", h.Viewer(m.getSkill))
	mux.HandleFunc("POST /api/skills/import", h.Operator(m.importSkill))
	mux.HandleFunc("POST /api/skills/{id}/review", h.Admin(m.reviewSkill))
	mux.HandleFunc("POST /api/skills/{id}/retire", h.Admin(m.retireSkill))
	mux.HandleFunc("PUT /api/projects/{id}/skills/{skill}", h.Operator(m.setProjectSkill))
}

func (m *Module) listSkills(w http.ResponseWriter, r *http.Request, _ auth.User) {
	ks, err := m.st.ListSkills(r.Context(), r.URL.Query().Get("retired") == "1")
	if err != nil {
		m.h.Internal(w, err)
		return
	}
	module.WriteJSON(w, http.StatusOK, ks)
}

func (m *Module) getSkill(w http.ResponseWriter, r *http.Request, _ auth.User) {
	k, err := m.st.GetSkill(r.Context(), r.PathValue("id"))
	if m.skillErr(w, err) {
		return
	}
	lessons, err := m.st.LoadSkillLessons(r.Context(), k.ID)
	if err != nil {
		m.h.Internal(w, err)
		return
	}
	if lessons == nil {
		lessons = []store.SkillLesson{}
	}
	files, err := m.st.SkillFiles(r.Context(), k.ID)
	if err != nil {
		m.h.Internal(w, err)
		return
	}
	md := ""
	switch {
	case k.Origin == "imported":
		if b, _, err := m.st.SkillFileContent(r.Context(), k.ID, "SKILL.md"); err == nil {
			md = string(b)
		}
	case k.Status != store.SkillDrafting && k.Status != store.SkillFailed:
		md = SkillMD(k)
	}
	module.WriteJSON(w, http.StatusOK, SkillDetail{Skill: k, SkillMD: md, Lessons: lessons, Files: files})
}

func (m *Module) reviewSkill(w http.ResponseWriter, r *http.Request, u auth.User) {
	k, err := m.st.ReviewSkill(r.Context(), r.PathValue("id"), u.ID)
	if m.skillErr(w, err) {
		return
	}
	module.WriteJSON(w, http.StatusOK, k)
}

func (m *Module) retireSkill(w http.ResponseWriter, r *http.Request, _ auth.User) {
	k, err := m.st.RetireSkill(r.Context(), r.PathValue("id"))
	if m.skillErr(w, err) {
		return
	}
	module.WriteJSON(w, http.StatusOK, k)
}

func (m *Module) setProjectSkill(w http.ResponseWriter, r *http.Request, u auth.User) {
	var in SkillEnableRequest
	if !module.DecodeBody(w, r, &in) {
		return
	}
	err := m.st.SetProjectSkill(r.Context(), r.PathValue("id"), r.PathValue("skill"), u.ID, in.Enabled)
	if m.skillErr(w, err) {
		return
	}
	module.WriteJSON(w, http.StatusOK, map[string]any{"project_id": r.PathValue("id"), "skill_id": r.PathValue("skill"), "enabled": in.Enabled})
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
	default:
		m.h.Internal(w, err)
	}
	return true
}
