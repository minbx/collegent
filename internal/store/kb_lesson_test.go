package store

import (
	"context"
	"os"
	"testing"
)

// Lessons on a real database (opt-in; everything it creates is deleted at the
// end): a lesson waits for review, keeping it in the project or sharing it
// both count as reviewed, and a lesson cannot be team-scoped.
func TestKBLessonReviewLive(t *testing.T) {
	if os.Getenv("MULTIAGENT_LIVE_DB") == "" {
		t.Skip("set MULTIAGENT_LIVE_DB=1 to run against the live database")
	}
	ctx := context.Background()
	st, err := Open(ctx, os.Getenv("DATABASE_URL"))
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
	var proj, team string
	must(st.pool.QueryRow(ctx, `INSERT INTO projects (name) VALUES ('lesson-test') RETURNING id::text`).Scan(&proj))
	dsn := os.Getenv("DATABASE_URL")
	t.Cleanup(func() {
		c, err := Open(context.Background(), dsn)
		if err != nil {
			return
		}
		defer c.Close()
		for _, q := range []string{
			`DELETE FROM kb_entries WHERE project_id = $1::uuid`,
			`DELETE FROM teams WHERE project_id = $1::uuid`,
			`DELETE FROM kb_entries WHERE project_id = $1::uuid`,
			`DELETE FROM projects WHERE id = $1::uuid`,
		} {
			if _, err := c.pool.Exec(context.Background(), q, proj); err != nil {
				t.Errorf("cleanup %q: %v", q, err)
			}
		}
	})
	must(st.pool.QueryRow(ctx, `INSERT INTO teams (name, config, project_id) VALUES ('lesson-team', '{}', $1::uuid) RETURNING id::text`, proj).Scan(&team))

	insert := func(title string) KBRecord {
		t.Helper()
		rec, _, err := st.InsertEntry(ctx, NewKBEntry{Scope: KBScopeProject, Kind: KBKindLesson, ProjectID: proj,
			Title: title, Body: "问题本质：两个事务以相反的顺序锁同一组记录", Searchable: true})
		must(err)
		return rec
	}
	keep, share := insert("教训：留在本项目"), insert("教训：共享")
	if keep.ReviewedAt != nil {
		t.Fatal("a new lesson must wait for review")
	}
	pending := func() int {
		t.Helper()
		_, n, err := st.ListKBEntries(ctx, KBListFilter{ProjectID: proj, Kinds: []KBKind{KBKindLesson}, Review: "pending"},
			Principal{IsAdmin: true, BypassKBScope: true})
		must(err)
		return n
	}
	if n := pending(); n != 2 {
		t.Fatalf("pending = %d, want 2", n)
	}
	rec, err := st.MarkKBReviewed(ctx, keep.Ref, "")
	must(err)
	if rec.ReviewedAt == nil || rec.SharedAt != nil {
		t.Fatalf("kept lesson = reviewed %v shared %v", rec.ReviewedAt, rec.SharedAt)
	}
	rec, err = st.SetKBShared(ctx, share.Ref, "", true)
	must(err)
	if rec.ReviewedAt == nil || rec.SharedAt == nil {
		t.Fatalf("shared lesson = reviewed %v shared %v", rec.ReviewedAt, rec.SharedAt)
	}
	if n := pending(); n != 0 {
		t.Fatalf("pending after review = %d, want 0", n)
	}
	if _, _, err := st.InsertEntry(ctx, NewKBEntry{Scope: KBScopeTeam, Kind: KBKindLesson, ProjectID: proj, TeamID: team,
		Title: "x", Body: "x"}); err == nil {
		t.Fatal("a team-scope lesson must be refused")
	}
}

// Tags on a mission summary survive the summary being written again (a
// resumed mission that ends a second time rebuilds its text and meta).
func TestTagMissionSummaryLive(t *testing.T) {
	if os.Getenv("MULTIAGENT_LIVE_DB") == "" {
		t.Skip("set MULTIAGENT_LIVE_DB=1 to run against the live database")
	}
	ctx := context.Background()
	st, err := Open(ctx, os.Getenv("DATABASE_URL"))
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
	var proj, mission string
	must(st.pool.QueryRow(ctx, `INSERT INTO projects (name) VALUES ('summary-tag-test') RETURNING id::text`).Scan(&proj))
	dsn := os.Getenv("DATABASE_URL")
	t.Cleanup(func() {
		c, err := Open(context.Background(), dsn)
		if err != nil {
			return
		}
		defer c.Close()
		for _, q := range []string{
			`DELETE FROM kb_entries WHERE project_id = $1::uuid`,
			`DELETE FROM missions WHERE project_id = $1::uuid`,
			`DELETE FROM projects WHERE id = $1::uuid`,
		} {
			if _, err := c.pool.Exec(context.Background(), q, proj); err != nil {
				t.Errorf("cleanup %q: %v", q, err)
			}
		}
	})
	must(st.pool.QueryRow(ctx, `INSERT INTO missions (title, kind, project_id) VALUES ('m', 'single', $1::uuid) RETURNING id::text`, proj).Scan(&mission))
	write := func(body string) {
		t.Helper()
		_, _, err := st.UpsertMissionSummary(ctx, MissionSummaryInput{MissionID: mission, ProjectID: proj, Title: "任务收尾：m",
			Body: body, DedupeKey: "mission:" + mission, Meta: []byte(`{"source":"mission_end_hook"}`)})
		must(err)
	}
	write("第一次")
	must(st.TagMissionSummary(ctx, mission, []string{"CWE-411"}, []string{"夜里跑批把白天的单子卡住"}))
	write("续跑后第二次")

	var body, topics, phr, source string
	must(st.pool.QueryRow(ctx, `SELECT body, array_to_string(topics, ','), meta->'other_phrasings'->>0, meta->>'source'
		FROM kb_entries WHERE dedupe_key = $1`, "mission:"+mission).Scan(&body, &topics, &phr, &source))
	if body != "续跑后第二次" || topics != "CWE-411" || phr != "夜里跑批把白天的单子卡住" || source != "mission_end_hook" {
		t.Fatalf("after rewrite: body=%q topics=%q phrasing=%q source=%q", body, topics, phr, source)
	}
}

// LoadLessonSource on a real finished mission (read-only): set
// MULTIAGENT_LESSON_MISSION to a mission id to see what the model would get.
func TestLoadLessonSourceLive(t *testing.T) {
	id := os.Getenv("MULTIAGENT_LESSON_MISSION")
	if os.Getenv("MULTIAGENT_LIVE_DB") == "" || id == "" {
		t.Skip("set MULTIAGENT_LIVE_DB=1 and MULTIAGENT_LESSON_MISSION")
	}
	ctx := context.Background()
	st, err := Open(ctx, os.Getenv("DATABASE_URL"))
	if err != nil {
		t.Skipf("live database not reachable: %v", err)
	}
	defer st.Close()
	src, err := st.LoadLessonSource(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range src.Runs {
		t.Logf("run %s %s %s/%s: notes=%d tool events=%d report=%dB", r.RunID, r.Status, r.Endpoint, r.Model, len(r.Notes), len(r.Tools), len(r.Report))
	}
	if len(src.Runs) == 0 {
		t.Fatal("no runs")
	}
}
