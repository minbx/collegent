package orchestrator

import (
	"strings"
	"testing"

	"multiagent/internal/store"
)

func TestSkillName(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"ui-contrast-check", "ui-contrast-check"},
		{"  UI Contrast  Check!! ", "ui-contrast-check"},
		{"--a--b--", "a-b"},
		{"界面设计", "skill-89abcdef"},
		{strings.Repeat("ab-", 40), strings.TrimRight(strings.Repeat("ab-", 22), "-")[:64]},
	} {
		got := skillName(tc.in, "01234567-89ab-cdef-0123-456789abcdef")
		if got != tc.want || !skillNameRe.MatchString(got) || len(got) > 64 {
			t.Errorf("skillName(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func skillTestLessons() []store.SkillLesson {
	return []store.SkillLesson{
		{Ref: "kb_aaaa", Title: "对比度", Body: "# 教训：对比度\n## 1. a\n## 2. b", Meta: []byte(`{"lessons":[{},{}]}`)},
		{Ref: "kb_bbbb", Title: "字号", Body: "# 教训：字号\n## 1. a", Meta: []byte(`{}`)},
	}
}

func TestCheckSkillBasis(t *testing.T) {
	cited, unknown := checkSkillBasis([]string{"kb_aaaa#2", "kb_aaaa#3", "kb_bbbb", "kb_bbbb#1", "kb_cccc", "kb_aaaa#x", "kb_aaaa#2", " "}, skillTestLessons())
	if strings.Join(cited, ",") != "kb_aaaa#2,kb_bbbb,kb_bbbb#1" || strings.Join(unknown, ",") != "kb_aaaa#3,kb_cccc,kb_aaaa#x" {
		t.Fatalf("cited=%v unknown=%v", cited, unknown)
	}
}

func TestBuildSkillDraft(t *testing.T) {
	reply := skillReply{
		Name: "UI contrast check", Title: "界面对比度检查", Description: "做界面时检查文字和背景的对比度。contrast, WCAG",
		Steps: []skillStep{
			{Do: "先定配色再写页面", Why: "后改代价大", Basis: []string{"kb_aaaa#1"}},
			{Do: "用工具量对比度", Basis: []string{"kb_zzzz"}},
			{Do: "  "},
		},
		Avoid:  []skillStep{{Do: "只凭肉眼判断", Basis: []string{"kb_bbbb"}}},
		NotFor: []string{"品牌已定死配色的项目"},
		Topics: []string{"交互设计", "ACM-10011738", "bogus"},
	}
	d, checks, skip := buildSkillDraft("01234567-89ab-cdef-0123-456789abcdef", "界面设计", reply, skillTestLessons())
	if skip != "" {
		t.Fatal(skip)
	}
	if d.Name != "ui-contrast-check" || d.Title != "界面对比度检查" || strings.Join(d.Topics, ",") != "ACM-10003123,ACM-10011738" {
		t.Fatalf("draft: %+v", d)
	}
	for _, want := range []string{
		"## 做法\n\n1. 先定配色再写页面\n   - 为什么：后改代价大\n   - 依据：kb_aaaa#1\n",
		"2. 用工具量对比度\n   - 依据：无（没有引用给出的教训）\n",
		"## 避免\n\n1. 只凭肉眼判断\n   - 依据：kb_bbbb\n",
		"## 不适用的情况\n\n- 品牌已定死配色的项目\n",
	} {
		if !strings.Contains(d.Body, want) {
			t.Errorf("body lacks %q:\n%s", want, d.Body)
		}
	}
	if strings.Contains(d.Body, "3.") {
		t.Errorf("an empty step was kept:\n%s", d.Body)
	}
	if len(checks) != 3 || strings.Join(checks[1].Unknown, ",") != "kb_zzzz" {
		t.Fatalf("checks: %+v", checks)
	}
	if !strings.Contains(d.ReferencesMD, "ref：kb_aaaa\n\n# 教训：对比度") || !strings.Contains(d.ReferencesMD, "（2 条）") {
		t.Fatalf("references:\n%s", d.ReferencesMD)
	}

	if _, _, skip := buildSkillDraft("x", "t", skillReply{SkipReason: "说的不是同一类工作"}, skillTestLessons()); skip != "说的不是同一类工作" {
		t.Fatalf("skip: %q", skip)
	}
}

func TestSkillMDAndFiles(t *testing.T) {
	k := store.Skill{Name: "ui-contrast-check", Title: "界面：对比度", Description: "做界面时用。\"引号\" 和 #号", Version: 2, Origin: "internal",
		Topics: []string{"ACM-10003123"}, Body: "# 界面\n", ReferencesMD: "# 依据\n"}
	md := SkillMD(k)
	want := "---\nname: ui-contrast-check\ndescription: \"做界面时用。\\\"引号\\\" 和 #号\"\nmetadata:\n  title: \"界面：对比度\"\n  version: \"2\"\n  origin: \"internal\"\n  topics: \"ACM-10003123\"\n---\n\n# 界面\n"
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

func TestSkillLineAndTheme(t *testing.T) {
	if skillLine(nil) != "" {
		t.Fatal("no skills, no line")
	}
	l := skillLine([]store.ProjectSkill{{Name: "ui-contrast-check", Description: "做界面\n时用"}})
	if !strings.Contains(l, "skill_read(name)") || !strings.Contains(l, "\n  - ui-contrast-check：做界面 时用") {
		t.Fatalf("line: %q", l)
	}
	if got := strings.Join(splitTheme("界面设计，配色、 交互设计/ accessibility"), "|"); got != "界面设计|配色|交互设计|accessibility" {
		t.Fatalf("theme: %q", got)
	}
}
