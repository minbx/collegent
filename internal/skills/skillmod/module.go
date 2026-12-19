// Package skillmod makes the skills a module: the project's enabled skills
// for its agents (a line listing them, skill_read), the Commander's skill
// tools, and the Skill page's routes (but for drafting from lessons, which
// stays with the lessons for now).
//
// Skills in a run: the project's enabled skills are listed in each agent's
// system prompt by name and description (about a hundred tokens each), and
// skill_read gives the whole text when the agent decides one applies. This is
// the Agent Skills spec's progressive disclosure, and it is also what a
// lessons database lacked: GAO found NASA's lessons system was there to be
// searched and was not used (GAO-02-195); here the list is in front of every
// agent from the start. The list is read once when the run starts.
package skillmod

import (
	"context"
	"log/slog"
	"strings"

	"github.com/minbx/collegent/internal/module"
	"github.com/minbx/collegent/internal/prompts"
	"github.com/minbx/collegent/internal/skillpkg"
	"github.com/minbx/collegent/internal/store"
	"github.com/minbx/collegent/internal/tools"
)

// Store is what skills need of the store.
type Store interface {
	ProjectSkills(ctx context.Context, projectID string) ([]store.ProjectSkill, error)
	ProjectSkillByName(ctx context.Context, projectID, name string) (store.Skill, error)
	LogSkillRead(ctx context.Context, r store.SkillRead) error
	SkillFiles(ctx context.Context, skillID string) ([]store.SkillFileInfo, error)
	SkillFileContent(ctx context.Context, skillID, path string) ([]byte, bool, error)
	ListSkills(ctx context.Context, withRetired bool) ([]store.Skill, error)
	GetSkill(ctx context.Context, id string) (store.Skill, error)
	LoadSkillLessons(ctx context.Context, skillID string) ([]store.SkillLesson, error)
	SetProjectSkill(ctx context.Context, projectID, skillID, userID string, enabled bool) error
	ImportSkill(ctx context.Context, in store.ImportedSkill, userID string) (store.Skill, error)
	ReviewSkill(ctx context.Context, id, userID string) (store.Skill, error)
	RetireSkill(ctx context.Context, id string) (store.Skill, error)
}

var _ Store = (*store.Store)(nil)

type Module struct {
	st     Store
	github *skillpkg.GitHub // nil: github.com, made when first needed
	log    *slog.Logger
	h      module.HTTP // set by Routes
}

// New: gh fetches skill folders for import (nil: github.com).
func New(st Store, gh *skillpkg.GitHub, log *slog.Logger) *Module {
	if log == nil {
		log = slog.Default()
	}
	return &Module{st: st, github: gh, log: log}
}

func (m *Module) ID() string { return "skills" }

func (m *Module) gh() *skillpkg.GitHub {
	if m.github == nil {
		m.github = skillpkg.NewGitHub()
	}
	return m.github
}

// skillListLimit caps how many skills one prompt lists: the list is resent
// with every model call.
const skillListLimit = 20

type stateKey struct{}

// enabled are the project's enabled skills when the run started.
func enabled(r module.Run) []store.ProjectSkill {
	ks, _ := r.Value(stateKey{}).([]store.ProjectSkill)
	return ks
}

func (m *Module) LoadRun(ctx context.Context, r module.Run) {
	if r.ProjectID() == "" {
		return
	}
	ks, err := m.st.ProjectSkills(ctx, r.ProjectID())
	if err != nil {
		m.log.Warn("read the project's skills", "project", r.ProjectID(), "err", err)
		return
	}
	if len(ks) > skillListLimit {
		ks = ks[:skillListLimit]
	}
	if len(ks) > 0 {
		r.SetValue(stateKey{}, ks)
	}
}

// research reports whether the role does the run's work (and reads skills).
func research(r module.Role) bool {
	return r == prompts.Researcher || r == prompts.Member || r == prompts.Leader
}

func (m *Module) Tools(_ context.Context, s module.Seat) []tools.Tool {
	if s.Role == prompts.Commander {
		return m.commanderTools(s)
	}
	if !research(s.Role) || len(enabled(s.Run)) == 0 {
		return nil
	}
	return []tools.Tool{m.skillReadTool(s)}
}

func (m *Module) PromptLine(s module.Seat) string {
	if !research(s.Role) {
		return ""
	}
	return skillLine(enabled(s.Run))
}

func (m *Module) ToolTraits() []module.ToolTrait {
	return []module.ToolTrait{
		{Name: "skill_read", Group: "all", Catalog: "读本项目启用的某个 Skill 的全文（SKILL.md）或它的其他文件；只在项目启用了 Skill 时才有。"},
		{Name: "list_skills", Group: "commander", Catalog: "看平台上的 Skill：用途、来源、状态（待审核 / 可用）、本项目有没有启用。"},
		{Name: "browse_skill_repo", Group: "commander", Catalog: "列出一个公开 GitHub 仓库里有哪些 Skill（带 SKILL.md 的目录）及其简介；只读。"},
		{Name: "import_skill", Group: "commander", Catalog: "从 GitHub 导入一个 Skill 目录，进「待审核」；主智能体不能审核通过，要人在 Skill 页审核。它自己的主意要先请你确认。"},
		{Name: "enable_skill", Group: "commander", Catalog: "在本项目启用或停用一个已审核通过的 Skill。它自己的主意要先请你确认。"},
	}
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }
