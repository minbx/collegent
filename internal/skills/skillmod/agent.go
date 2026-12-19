package skillmod

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/minbx/collegent/internal/module"
	"github.com/minbx/collegent/internal/store"
	"github.com/minbx/collegent/internal/tools"
)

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
func (m *Module) skillText(ctx context.Context, k store.Skill, path string) (string, error) {
	if k.Origin != "imported" {
		text, ok := SkillFile(k, path)
		if !ok {
			return "", errors.New("this skill has SKILL.md and references/lessons.md")
		}
		return text, nil
	}
	path = strings.TrimPrefix(path, "./")
	b, isText, err := m.st.SkillFileContent(ctx, k.ID, path)
	if errors.Is(err, store.ErrNotFound) {
		names := []string{}
		if fs, ferr := m.st.SkillFiles(ctx, k.ID); ferr == nil {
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
func (m *Module) skillReadTool(s module.Seat) tools.Tool {
	run, agentID := s.Run, s.AgentID
	ks := enabled(run)
	names := make([]string, 0, len(ks))
	for _, k := range ks {
		names = append(names, k.Name)
	}
	return tools.NewFunc("skill_read",
		"Read one of the skills (ways of doing a kind of work) this project enabled: "+strings.Join(names, ", ")+". "+
			"Returns SKILL.md, or with path another file of the skill that SKILL.md names (references/…, scripts/…). Scripts are text to read: to run one, write it into your sandbox yourself.",
		func(ctx context.Context, _ tools.Env, in skillReadInput) (string, error) {
			name := strings.TrimSpace(in.Name)
			listed := false
			for _, k := range ks {
				listed = listed || k.Name == name
			}
			if !listed {
				return "", errors.New("no skill of that name in this run; the skills are: " + strings.Join(names, ", "))
			}
			k, err := m.st.ProjectSkillByName(ctx, run.ProjectID(), name)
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
			text, err := m.skillText(ctx, k, path)
			if err != nil {
				return "", err
			}
			read := store.SkillRead{SkillID: k.ID, Version: k.Version, ProjectID: run.ProjectID(), AgentID: agentID, Path: path, RunID: run.ID()}
			if err := m.st.LogSkillRead(context.WithoutCancel(ctx), read); err != nil {
				m.log.Warn("skill read log", "skill", k.Name, "err", err)
			}
			return text, nil
		})
}

// SkillFile is a skill's SKILL.md (frontmatter and body) or one of its files,
// by path: "SKILL.md" (or "") and "references/lessons.md".
func SkillFile(k store.Skill, path string) (string, bool) {
	switch strings.TrimPrefix(strings.TrimSpace(path), "./") {
	case "", "SKILL.md":
		return SkillMD(k), true
	case "references/lessons.md":
		return k.ReferencesMD, true
	}
	return "", false
}

// SkillMD is the skill as an Agent Skills SKILL.md: YAML frontmatter (name,
// description, metadata as string pairs) and the Markdown body.
func SkillMD(k store.Skill) string {
	var b strings.Builder
	b.WriteString("---\n")
	fmt.Fprintf(&b, "name: %s\n", k.Name)
	fmt.Fprintf(&b, "description: %s\n", yamlString(k.Description))
	b.WriteString("metadata:\n")
	fmt.Fprintf(&b, "  title: %s\n", yamlString(k.Title))
	fmt.Fprintf(&b, "  version: %s\n", yamlString(strconv.Itoa(k.Version)))
	fmt.Fprintf(&b, "  origin: %s\n", yamlString(k.Origin))
	if len(k.Topics) > 0 {
		fmt.Fprintf(&b, "  topics: %s\n", yamlString(strings.Join(k.Topics, " ")))
	}
	b.WriteString("---\n\n")
	b.WriteString(k.Body)
	return b.String()
}

// yamlString is s as a double-quoted YAML scalar.
func yamlString(s string) string {
	raw, _ := json.Marshal(s) // a JSON string is a valid double-quoted YAML scalar
	return string(raw)
}
