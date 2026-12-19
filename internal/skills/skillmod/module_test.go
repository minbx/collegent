package skillmod

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/minbx/collegent/internal/module"
	"github.com/minbx/collegent/internal/module/moduletest"
	"github.com/minbx/collegent/internal/prompts"
	"github.com/minbx/collegent/internal/store"
	"github.com/minbx/collegent/internal/tools"
)

// fakeStore has two skills, ui-contrast-check enabled in project p1.
type fakeStore struct {
	reads   []store.SkillRead
	enabled []string // project/skill/user/on
}

var ui = store.Skill{ID: "s1", Name: "ui-contrast-check", Title: "界面：对比度", Description: "做界面\n时用", Version: 2, Origin: "internal",
	Status: store.SkillActive, Body: "# 界面\n", ReferencesMD: "# 依据\n", Projects: []string{"p1"}}
var pending = store.Skill{ID: "s2", Name: "pcap-triage", Status: "pending", Origin: "imported"}

func (f *fakeStore) ProjectSkills(_ context.Context, p string) ([]store.ProjectSkill, error) {
	if p != "p1" {
		return nil, nil
	}
	return []store.ProjectSkill{{Name: ui.Name, Description: ui.Description}}, nil
}
func (f *fakeStore) ProjectSkillByName(_ context.Context, p, name string) (store.Skill, error) {
	if p == "p1" && name == ui.Name {
		return ui, nil
	}
	return store.Skill{}, store.ErrNotFound
}
func (f *fakeStore) LogSkillRead(_ context.Context, r store.SkillRead) error {
	f.reads = append(f.reads, r)
	return nil
}
func (f *fakeStore) SkillFiles(context.Context, string) ([]store.SkillFileInfo, error) {
	return nil, nil
}
func (f *fakeStore) SkillFileContent(context.Context, string, string) ([]byte, bool, error) {
	return nil, false, store.ErrNotFound
}
func (f *fakeStore) ListSkills(context.Context, bool) ([]store.Skill, error) {
	return []store.Skill{ui, pending}, nil
}
func (f *fakeStore) GetSkill(_ context.Context, id string) (store.Skill, error) {
	if id == ui.ID {
		return ui, nil
	}
	return store.Skill{}, store.ErrNotFound
}
func (f *fakeStore) LoadSkillLessons(context.Context, string) ([]store.SkillLesson, error) {
	return nil, nil
}
func (f *fakeStore) SetProjectSkill(_ context.Context, p, k, u string, on bool) error {
	f.enabled = append(f.enabled, strings.Join([]string{p, k, u, map[bool]string{true: "on", false: "off"}[on]}, "/"))
	return nil
}
func (f *fakeStore) ImportSkill(context.Context, store.ImportedSkill, string) (store.Skill, error) {
	return store.Skill{}, nil
}
func (f *fakeStore) ReviewSkill(_ context.Context, id, _ string) (store.Skill, error) {
	if id != pending.ID {
		return store.Skill{}, store.ErrSkillState
	}
	return pending, nil
}
func (f *fakeStore) RetireSkill(context.Context, string) (store.Skill, error) { return ui, nil }

func call(t *testing.T, ts []tools.Tool, name string, in any) (string, error) {
	t.Helper()
	for _, tl := range ts {
		if tl.Spec().Name == name {
			b, _ := json.Marshal(in)
			return tl.Call(context.Background(), tools.Env{}, b)
		}
	}
	t.Fatalf("no tool %s", name)
	return "", nil
}

func TestRunGetsTheProjectsSkills(t *testing.T) {
	fs := &fakeStore{}
	m := New(fs, nil, nil)
	r := &moduletest.Run{Project: "p1", Team: "t1"}
	m.LoadRun(context.Background(), r) // at start: no ID yet
	r.RunID = "run-1"
	for _, role := range []prompts.Role{prompts.Researcher, prompts.Member, prompts.Leader} {
		s := module.Seat{Role: role, AgentID: "a1", Run: r}
		if l := m.PromptLine(s); !strings.Contains(l, "skill_read(name)") || !strings.Contains(l, "\n  - ui-contrast-check：做界面 时用") {
			t.Fatalf("%s line: %q", role, l)
		}
		if ts := m.Tools(context.Background(), s); len(ts) != 1 || ts[0].Spec().Name != "skill_read" {
			t.Fatalf("%s tools", role)
		}
	}
	ts := m.Tools(context.Background(), module.Seat{Role: prompts.Member, AgentID: "member-1", Run: r})
	if out, err := call(t, ts, "skill_read", map[string]string{"name": "ui-contrast-check", "path": "references/lessons.md"}); err != nil || out != "# 依据\n" {
		t.Fatalf("read: %q %v", out, err)
	}
	if rd := fs.reads[0]; rd.RunID != "run-1" || rd.AgentID != "member-1" || rd.ProjectID != "p1" || rd.Path != "references/lessons.md" || rd.Version != 2 {
		t.Fatalf("read log: %+v", rd)
	}
	if _, err := call(t, ts, "skill_read", map[string]string{"name": "pcap-triage"}); err == nil || !strings.Contains(err.Error(), "ui-contrast-check") {
		t.Fatalf("a skill not in the run: %v", err)
	}

	// Another project: nothing.
	other := &moduletest.Run{Project: "p2"}
	m.LoadRun(context.Background(), other)
	if s := (module.Seat{Role: prompts.Member, Run: other}); m.PromptLine(s) != "" || m.Tools(context.Background(), s) != nil {
		t.Fatal("a project without skills")
	}
}

func TestSkillMDAndFiles(t *testing.T) {
	k := store.Skill{Name: "ui-contrast-check", Title: "界面：对比度", Description: "做界面时用。\"引号\" 和 #号", Version: 2, Origin: "internal",
		Topics: []string{"CWE-411"}, Body: "# 界面\n", ReferencesMD: "# 依据\n"}
	md := SkillMD(k)
	want := "---\nname: ui-contrast-check\ndescription: \"做界面时用。\\\"引号\\\" 和 #号\"\nmetadata:\n  title: \"界面：对比度\"\n  version: \"2\"\n  origin: \"internal\"\n  topics: \"CWE-411\"\n---\n\n# 界面\n"
	if md != want {
		t.Fatalf("SKILL.md:\n%s\nwant:\n%s", md, want)
	}
	if s, ok := SkillFile(k, "./references/lessons.md"); !ok || s != "# 依据\n" {
		t.Fatal("references")
	}
	if s, ok := SkillFile(k, ""); !ok || s != md {
		t.Fatal("default file")
	}
	if _, ok := SkillFile(k, "../etc/passwd"); ok {
		t.Fatal("other path")
	}
}

func TestCommanderSkillTools(t *testing.T) {
	fs := &fakeStore{}
	m := New(fs, nil, nil)
	g := &moduletest.Gate{UserID: "u-alice", Refuse: "用户还没有确认"}
	ts := m.Tools(context.Background(), module.Seat{Role: prompts.Commander, AgentID: "commander", Run: &moduletest.Run{RunID: "conv-1", Project: "p1"}, Gate: g})
	out, err := call(t, ts, "list_skills", struct{}{})
	if err != nil || !strings.Contains(out, `"enabled_here": true`) || !strings.Contains(out, "pcap-triage") {
		t.Fatalf("list: %s %v", out, err)
	}
	// Its own idea waits for the user; what the user asked for goes ahead, on the user's behalf.
	if out, err := call(t, ts, "enable_skill", map[string]any{"name": "ui-contrast-check", "enabled": false}); err != nil || out != "用户还没有确认" || len(fs.enabled) != 0 {
		t.Fatalf("own idea: %s %v", out, err)
	}
	if out, err := call(t, ts, "enable_skill", map[string]any{"name": "ui-contrast-check", "enabled": false, "requested_by_user": true}); err != nil || !strings.Contains(out, "Stopped") ||
		!slices.Equal(fs.enabled, []string{"p1/s1/u-alice/off"}) {
		t.Fatalf("asked: %s %v %v", out, err, fs.enabled)
	}
	if _, err := call(t, ts, "enable_skill", map[string]any{"name": "pcap-triage", "requested_by_user": true}); err == nil || !strings.Contains(err.Error(), "only a skill a person approved") {
		t.Fatalf("a pending skill: %v", err)
	}
	if _, err := call(t, ts, "import_skill", map[string]any{"url": "https://example.com/x", "requested_by_user": true}); err == nil {
		t.Fatal("only github.com")
	}
}

func TestTraitsCoverTools(t *testing.T) {
	m := New(&fakeStore{}, nil, nil)
	r := &moduletest.Run{RunID: "run-1", Project: "p1"}
	m.LoadRun(context.Background(), r)
	var given, traits []string
	for _, s := range []module.Seat{{Role: prompts.Member, Run: r}, {Role: prompts.Commander, Run: r, Gate: &moduletest.Gate{}}} {
		for _, tl := range m.Tools(context.Background(), s) {
			given = append(given, tl.Spec().Name)
		}
	}
	for _, tr := range m.ToolTraits() {
		traits = append(traits, tr.Name)
	}
	if !slices.Equal(given, traits) {
		t.Fatalf("tools %v, traits %v", given, traits)
	}
}

func TestRoutes(t *testing.T) {
	mux := http.NewServeMux()
	New(&fakeStore{}, nil, nil).Routes(mux, moduletest.HTTP{})
	do := func(method, path, body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader(body)))
		return w
	}
	if w := do("GET", "/api/skills", ""); w.Code != 200 || !strings.Contains(w.Body.String(), "pcap-triage") {
		t.Fatalf("list: %d", w.Code)
	}
	w := do("GET", "/api/skills/s1", "")
	var d SkillDetail
	_ = json.Unmarshal(w.Body.Bytes(), &d)
	if w.Code != 200 || !strings.HasPrefix(d.SkillMD, "---\nname: ui-contrast-check") || d.Lessons == nil {
		t.Fatalf("get: %d %s", w.Code, w.Body)
	}
	if w := do("GET", "/api/skills/nope", ""); w.Code != 404 {
		t.Fatalf("missing: %d", w.Code)
	}
	if w := do("POST", "/api/skills/s1/review", ""); w.Code != 409 {
		t.Fatalf("review of an active skill: %d", w.Code)
	}
	if w := do("PUT", "/api/projects/p1/skills/s1", `{"enabled":true}`); w.Code != 200 {
		t.Fatalf("enable: %d", w.Code)
	}
	if w := do("POST", "/api/skills/import", `{"url":"https://example.com/x"}`); w.Code != 400 {
		t.Fatalf("import from elsewhere: %d", w.Code)
	}
}
