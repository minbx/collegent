package lessonmod

import "time"

// SkillCandidate is a reviewed lesson offered for a theme.
type SkillCandidate struct {
	Ref         string    `json:"ref"`
	Title       string    `json:"title"`
	Excerpt     string    `json:"excerpt"`
	ProjectName string    `json:"project_name,omitempty"`
	Mission     string    `json:"mission,omitempty"`
	Topics      []string  `json:"topics,omitempty"`
	Score       float64   `json:"score"`
	CreatedAt   time.Time `json:"created_at"`
}

// SkillDraftRequest asks for a skill on a theme from chosen reviewed lessons.
type SkillDraftRequest struct {
	Theme      string   `json:"theme"`
	LessonRefs []string `json:"lesson_refs"`
}
