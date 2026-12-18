package orchestrator

// Skills in a run: the project's enabled skills are listed in each agent's
// system prompt by name and description (about a hundred tokens each), and
// skill_read gives the whole text when the agent decides one applies. This is
// the Agent Skills spec's progressive disclosure, and it is also what a
// lessons database lacked: GAO found NASA's lessons system was there to be
// searched and was not used (GAO-02-195); here the list is in front of every
// agent from the start. The list is read once when the run starts.

import (
	"context"
	"errors"
	"strconv"
	"strings"

	"github.com/minbx/collegent/internal/store"
	"github.com/minbx/collegent/internal/tools"
)

// skillRunStore is the store slice a run needs for skills.
type skillRunStore interface {
	ProjectSkills(ctx context.Context, projectID string) ([]store.ProjectSkill, error)
	ProjectSkillByName(ctx context.Context, projectID, name string) (store.Skill, error)
	LogSkillRead(ctx context.Context, r store.SkillRead) error
	SkillFiles(ctx context.Context, skillID string) ([]store.SkillFileInfo, error)
	SkillFileContent(ctx context.Context, skillID, path string) ([]byte, bool, error)
}

var _ skillRunStore = (*store.Store)(nil)

// skillListLimit caps how many skills one prompt lists: the list is resent
// with every model call.
const skillListLimit = 20

// loadSkills is the project's enabled skills, for a run starting now.
func (r *Runner) loadSkills(ctx context.Context, projectID string) []store.ProjectSkill {
	st, ok := r.store.(skillRunStore)
	if !ok || projectID == "" {
		return nil
	}
	ks, err := st.ProjectSkills(ctx, projectID)
	if err != nil {
		if r.log != nil {
			r.log.Warn("read the project's skills", "project", projectID, "err", err)
		}
		return nil
	}
	if len(ks) > skillListLimit {
		ks = ks[:skillListLimit]
	}
	return ks
}

// skillLine is the {{tools}} note listing the run's skills.
func skillLine(ks []store.ProjectSkill) string {
	if len(ks) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("\n- 这个项目启用了下面这些做法（skill），是从以前任务的教训里提炼、经人审核过的。动手前看看有没有和你的工作对得上的：对得上就先用 skill_read(name) 读全文再照着做，它依据的教训原文用 skill_read(name, \"references/lessons.md\") 读。它们是参考，和任务要求冲突时以任务要求为准；用了哪一份，汇报时说一声。")
	for _, k := range ks {
		b.WriteString("\n  - " + k.Name + "：" + oneLine(k.Description))
	}
	return b.String()
}

// skillText is one file of a skill: drafted skills have SKILL.md and
// references/lessons.md; imported ones have the files they came with.
func (r *Runner) skillText(ctx context.Context, st skillRunStore, k store.Skill, path string) (string, error) {
	if k.Origin != "imported" {
		text, ok := SkillFile(k, path)
		if !ok {
			return "", errors.New("this skill has SKILL.md and references/lessons.md")
		}
		return text, nil
	}
	path = strings.TrimPrefix(path, "./")
	b, isText, err := st.SkillFileContent(ctx, k.ID, path)
	if errors.Is(err, store.ErrNotFound) {
		names := []string{}
		if fs, ferr := st.SkillFiles(ctx, k.ID); ferr == nil {
			for _, f := range fs {
				names = append(names, f.Path)
			}
		}
		return "", errors.New("no such file in this skill; its files are: " + strings.Join(names, ", "))
	}
	if err != nil {
		return "", err
	}
	if !isText {
		return "", errors.New("that file is binary (" + strconv.Itoa(len(b)) + " bytes) and cannot be read as text")
	}
	return string(b), nil
}

type skillReadInput struct {
	Name string `json:"name" jsonschema_description:"The skill's name, as listed in your instructions"`
	Path string `json:"path,omitempty" jsonschema_description:"SKILL.md (default), or another file of the skill that SKILL.md names (e.g. references/lessons.md)"`
}

// skillReadTool gives one of the run's skills, whole.
func (r *Runner) skillReadTool(rs *runState, agentID string) tools.Tool {
	names := make([]string, 0, len(rs.skills))
	for _, k := range rs.skills {
		names = append(names, k.Name)
	}
	return tools.NewFunc("skill_read",
		"Read one of the skills (ways of doing a kind of work) this project enabled: "+strings.Join(names, ", ")+". "+
			"Returns SKILL.md, or with path another file of the skill that SKILL.md names (references/…, scripts/…). Scripts are text to read: to run one, write it into your sandbox yourself.",
		func(ctx context.Context, _ tools.Env, in skillReadInput) (string, error) {
			name := strings.TrimSpace(in.Name)
			listed := false
			for _, k := range rs.skills {
				listed = listed || k.Name == name
			}
			if !listed {
				return "", errors.New("no skill of that name in this run; the skills are: " + strings.Join(names, ", "))
			}
			st, ok := r.store.(skillRunStore)
			if !ok {
				return "", errors.New("this store has no skills")
			}
			k, err := st.ProjectSkillByName(ctx, rs.project, name)
			if errors.Is(err, store.ErrNotFound) {
				return "", errors.New("this skill was taken out of use after the run started")
			}
			if err != nil {
				return "", err
			}
			path := strings.TrimSpace(in.Path)
			if path == "" {
				path = "SKILL.md"
			}
			text, err := r.skillText(ctx, st, k, path)
			if err != nil {
				return "", err
			}
			read := store.SkillRead{SkillID: k.ID, Version: k.Version, ProjectID: rs.project, AgentID: agentID, Path: path}
			if !rs.conv {
				read.RunID = rs.id
			}
			if err := st.LogSkillRead(context.WithoutCancel(ctx), read); err != nil && r.log != nil {
				r.log.Warn("skill read log", "skill", k.Name, "err", err)
			}
			return text, nil
		})
}
