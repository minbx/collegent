package skillmod

import (
	"github.com/minbx/collegent/internal/skillpkg"
	"github.com/minbx/collegent/internal/store"
)

// The Skill page's request and response bodies (web/src/gen/skills.ts).

// SkillDetail is one skill with its files and the lessons it rests on.
type SkillDetail struct {
	Skill   store.Skill         `json:"skill"`
	SkillMD string              `json:"skill_md"`
	Lessons []store.SkillLesson `json:"lessons"`
	// Files of an imported skill, as they arrived.
	Files []store.SkillFileInfo `json:"files"`
}

// SkillEnableRequest turns a skill on or off for one project.
type SkillEnableRequest struct {
	Enabled bool `json:"enabled"`
}

// SkillImportRequest imports a skill folder from GitHub.
type SkillImportRequest struct {
	URL string `json:"url"`
}

// SkillImportResult is the stored skill and what the check marked.
type SkillImportResult struct {
	Skill store.Skill     `json:"skill"`
	Flags []skillpkg.Flag `json:"flags"`
	Notes []string        `json:"notes"`
}
