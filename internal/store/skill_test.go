package store

import (
	"context"
	"errors"
	"os"
	"testing"
)

// Skills on a real database (opt-in; everything it creates is deleted at the
// end): only reviewed lessons can be grounds, a draft becomes pending with a
// free name, only an active skill can be enabled, and a project hands out
// exactly its enabled, active skills.
func TestSkillLifecycleLive(t *testing.T) {
	if os.Getenv("MULTIAGENT_LIVE_DB") == "" {
		t.Skip("set MULTIAGENT_LIVE_DB=1 to run against the live database")
	}
	ctx := context.Background()
	dsn := os.Getenv("DATABASE_URL")
	st, err := Open(ctx, dsn)
	if err != nil {
		t.Skipf("live database not reachable: %v", err)
	}
	defer st.Close()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	var proj, other string
	must(st.pool.QueryRow(ctx, `INSERT INTO projects (name) VALUES ('skill-test') RETURNING id::text`).Scan(&proj))
	must(st.pool.QueryRow(ctx, `INSERT INTO projects (name) VALUES ('skill-test-2') RETURNING id::text`).Scan(&other))
	var skills []string
	t.Cleanup(func() {
		c, err := Open(context.Background(), dsn)
		if err != nil {
			return
		}
		defer c.Close()
		for _, id := range skills {
			c.pool.Exec(context.Background(), `DELETE FROM skills WHERE id = $1`, id) //nolint:errcheck
		}
		for _, p := range []string{proj, other} {
			c.pool.Exec(context.Background(), `DELETE FROM kb_entries WHERE project_id = $1::uuid`, p) //nolint:errcheck
			c.pool.Exec(context.Background(), `DELETE FROM projects WHERE id = $1::uuid`, p)           //nolint:errcheck
		}
	})
	lesson := func(title string, reviewed bool) string {
		rec, _, err := st.InsertEntry(ctx, NewKBEntry{Scope: KBScopeProject, Kind: KBKindLesson, ProjectID: proj,
			Title: title, Body: "# " + title + "\n\n## 1. a\n## 2. b\n", Meta: []byte(`{"lessons":[{},{}]}`), Topics: []string{"ACM-10003123"}})
		must(err)
		if reviewed {
			_, err = st.MarkKBReviewed(ctx, rec.Ref, "")
			must(err)
		}
		return rec.Ref
	}
	a, b, pending := lesson("对比度", true), lesson("字号", true), lesson("没审核", false)

	if _, err := st.CreateSkillDraft(ctx, "界面设计", "", []string{a, pending}); !errors.Is(err, ErrSkillSources) {
		t.Fatalf("an unreviewed lesson as grounds: %v", err)
	}
	cands, err := st.ListReviewedLessons(ctx, 500)
	must(err)
	found := map[string]bool{}
	for _, c := range cands {
		found[c.Ref] = true
	}
	if !found[a] || !found[b] || found[pending] {
		t.Fatalf("reviewed lessons: %v", found)
	}

	draft := func() Skill {
		k, err := st.CreateSkillDraft(ctx, "界面设计", "", []string{a, b, a})
		must(err)
		skills = append(skills, k.ID)
		if k.Status != SkillDrafting || k.SourceCount != 2 {
			t.Fatalf("draft: %+v", k)
		}
		return k
	}
	k1 := draft()
	ls, err := st.LoadSkillLessons(ctx, k1.ID)
	must(err)
	if len(ls) != 2 || ls[0].Ref != a || !ls[0].Live || ls[0].ProjectName != "skill-test" {
		t.Fatalf("lessons: %+v", ls)
	}
	if err := st.SetProjectSkill(ctx, proj, k1.ID, "", true); !errors.Is(err, ErrSkillState) {
		t.Fatalf("enable a draft: %v", err)
	}
	k1, err = st.FinishSkillDraft(ctx, k1.ID, SkillDraft{Name: "ui-contrast-check", Title: "t", Description: "d", Body: "b", ReferencesMD: "r"})
	must(err)
	if k1.Status != SkillPending || k1.Name != "ui-contrast-check" {
		t.Fatalf("finished: %+v", k1)
	}
	if _, err := st.FinishSkillDraft(ctx, k1.ID, SkillDraft{Name: "x"}); !errors.Is(err, ErrSkillState) {
		t.Fatalf("finish twice: %v", err)
	}
	// A second live skill of the same name gets a suffix.
	k2 := draft()
	k2, err = st.FinishSkillDraft(ctx, k2.ID, SkillDraft{Name: "ui-contrast-check", Description: "d2"})
	must(err)
	if k2.Name != "ui-contrast-check-2" {
		t.Fatalf("second name: %q", k2.Name)
	}

	k1, err = st.ReviewSkill(ctx, k1.ID, "")
	must(err)
	if k1.Status != SkillActive || k1.ReviewedAt == nil {
		t.Fatalf("reviewed: %+v", k1)
	}
	if _, err := st.ReviewSkill(ctx, k1.ID, ""); !errors.Is(err, ErrSkillState) {
		t.Fatalf("review twice: %v", err)
	}
	if _, err := st.StartSkillRedraft(ctx, k1.ID); !errors.Is(err, ErrSkillState) {
		t.Fatalf("redraft an active skill: %v", err)
	}
	must(st.SetProjectSkill(ctx, proj, k1.ID, "", true))
	must(st.SetProjectSkill(ctx, proj, k1.ID, "", true)) // again: no error
	if err := st.SetProjectSkill(ctx, proj, k2.ID, "", true); !errors.Is(err, ErrSkillState) {
		t.Fatalf("enable a pending skill: %v", err)
	}
	ps, err := st.ProjectSkills(ctx, proj)
	must(err)
	if len(ps) != 1 || ps[0].Name != "ui-contrast-check" {
		t.Fatalf("project skills: %+v", ps)
	}
	if ps, _ := st.ProjectSkills(ctx, other); len(ps) != 0 {
		t.Fatalf("other project: %+v", ps)
	}
	got, err := st.ProjectSkillByName(ctx, proj, "ui-contrast-check")
	must(err)
	if got.Body != "b" || got.ReferencesMD != "r" {
		t.Fatalf("by name: %+v", got)
	}
	if _, err := st.ProjectSkillByName(ctx, other, "ui-contrast-check"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("not enabled in other: %v", err)
	}
	must(st.LogSkillRead(ctx, SkillRead{SkillID: k1.ID, Version: 1, ProjectID: proj, AgentID: "member-1", Path: "SKILL.md"}))
	list, err := st.ListSkills(ctx, false)
	must(err)
	var row Skill
	for _, k := range list {
		if k.ID == k1.ID {
			row = k
		}
	}
	if row.Reads != 1 || len(row.Projects) != 1 || row.Projects[0] != proj || row.Body != "" {
		t.Fatalf("list row: %+v", row)
	}

	// Retired: no project hands it out, and its name is free again.
	_, err = st.RetireSkill(ctx, k1.ID)
	must(err)
	if ps, _ := st.ProjectSkills(ctx, proj); len(ps) != 0 {
		t.Fatalf("retired still handed out: %+v", ps)
	}
	k3 := draft()
	k3, err = st.FinishSkillDraft(ctx, k3.ID, SkillDraft{Name: "ui-contrast-check"})
	must(err)
	if k3.Name != "ui-contrast-check" {
		t.Fatalf("name after retiring: %q", k3.Name)
	}

	// Failing and drafting again.
	k4 := draft()
	must(st.FailSkillDraft(ctx, k4.ID, "boom", []byte(`{"model":"m"}`)))
	k4, err = st.GetSkill(ctx, k4.ID)
	must(err)
	if k4.Status != SkillFailed || k4.Error != "boom" {
		t.Fatalf("failed: %+v", k4)
	}
	k4, err = st.StartSkillRedraft(ctx, k4.ID)
	must(err)
	if k4.Status != SkillDrafting || k4.Error != "" {
		t.Fatalf("redraft: %+v", k4)
	}
	n, err := st.FailStaleSkillDrafts(ctx, 0)
	must(err)
	if n < 1 {
		t.Fatalf("stale drafts ended: %d", n)
	}
}
