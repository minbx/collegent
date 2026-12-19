package orchestrator

import (
	"context"

	"github.com/minbx/collegent/internal/store"
)

// skillMemStore is a memStore whose project has skills enabled.
type skillMemStore struct {
	*memStore
	skills []store.ProjectSkill
	reads  []store.SkillRead
}

func (s *skillMemStore) ProjectSkills(context.Context, string) ([]store.ProjectSkill, error) {
	return s.skills, nil
}
func (s *skillMemStore) ProjectSkillByName(_ context.Context, _, name string) (store.Skill, error) {
	for _, k := range s.skills {
		if k.Name == name {
			return store.Skill{ID: "sk-" + name, Name: name, Description: k.Description, Body: "# " + name + "\n", Version: 1, Origin: "internal", ReferencesMD: "# 依据\n"}, nil
		}
	}
	return store.Skill{}, store.ErrNotFound
}
func (s *skillMemStore) LogSkillRead(_ context.Context, r store.SkillRead) error {
	s.reads = append(s.reads, r)
	return nil
}
func (s *skillMemStore) SkillFiles(context.Context, string) ([]store.SkillFileInfo, error) {
	return nil, nil
}
func (s *skillMemStore) SkillFileContent(context.Context, string, string) ([]byte, bool, error) {
	return nil, false, store.ErrNotFound
}
func (s *skillMemStore) ListSkills(context.Context, bool) ([]store.Skill, error) { return nil, nil }
func (s *skillMemStore) GetSkill(context.Context, string) (store.Skill, error) {
	return store.Skill{}, store.ErrNotFound
}
func (s *skillMemStore) LoadSkillLessons(context.Context, string) ([]store.SkillLesson, error) {
	return nil, nil
}
func (s *skillMemStore) SetProjectSkill(context.Context, string, string, string, bool) error {
	return nil
}
func (s *skillMemStore) ImportSkill(context.Context, store.ImportedSkill, string) (store.Skill, error) {
	return store.Skill{}, nil
}
func (s *skillMemStore) ReviewSkill(context.Context, string, string) (store.Skill, error) {
	return store.Skill{}, nil
}
func (s *skillMemStore) RetireSkill(context.Context, string) (store.Skill, error) {
	return store.Skill{}, nil
}

func snapSkills() []store.ProjectSkill {
	return []store.ProjectSkill{{Name: "ui-contrast-check", Description: "做界面时用：检查对比度"}, {Name: "pcap-triage", Description: "拿到抓包文件\n先这样看"}}
}
