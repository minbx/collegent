package store

// Live check for the mission-end project summary: the real upsert runs inside a
// transaction that is always rolled back, so the database is left untouched.
//
//	MULTIAGENT_LIVE_DB=1 DATABASE_URL=postgres://app:app@127.0.0.1:5433/multiagent?sslmode=disable go test ./internal/store -run TestMissionSummary -v

import (
	"context"
	"os"
	"testing"
	"time"
)

func TestMissionSummaryUpsertIsIdempotentLive(t *testing.T) {
	if os.Getenv("MULTIAGENT_LIVE_DB") != "1" {
		t.Skip("MULTIAGENT_LIVE_DB=1 not set; this test talks to a real database")
	}
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	st, err := Open(ctx, dsn)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	defer st.Close()

	tx, err := st.pool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	defer func() { _ = tx.Rollback(context.Background()) }()

	var missionID, projectID string
	if err := tx.QueryRow(ctx, `
		SELECT m.id::text, m.project_id::text
		  FROM missions m
		 WHERE m.finished_at IS NOT NULL
		   AND EXISTS (SELECT 1 FROM runs r WHERE r.mission_id = m.id AND r.report IS NOT NULL)
		   AND NOT EXISTS (SELECT 1 FROM kb_entries e WHERE e.dedupe_key = 'mission:' || m.id::text)
		 ORDER BY m.finished_at DESC
		 LIMIT 1`).Scan(&missionID, &projectID); err != nil {
		t.Fatalf("pick mission: %v", err)
	}
	src, runs, err := st.LoadMissionSummarySource(ctx, missionID)
	if err != nil {
		t.Fatalf("LoadMissionSummarySource: %v", err)
	}
	if len(runs) == 0 {
		t.Fatal("picked a mission without runs")
	}

	var before int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM kb_entries WHERE dedupe_key = $1`, "mission:"+missionID).Scan(&before); err != nil {
		t.Fatalf("count before: %v", err)
	}
	if before != 0 {
		t.Fatalf("dedupe key mission:%s already has %d rows; a previous drill leaked", missionID, before)
	}

	in := MissionSummaryInput{
		MissionID: src.MissionID, ProjectID: src.ProjectID,
		Title: "演练：任务收尾项目汇总", Body: "第一版：结论 / 关键发现 / 未决问题",
		TokenCount: 12, DedupeKey: "mission:" + src.MissionID, Runs: runs,
	}
	rec1, inserted, err := upsertMissionSummary(ctx, tx, in)
	if err != nil {
		t.Fatalf("first upsert: %v", err)
	}
	if !inserted {
		t.Fatal("first upsert reported inserted=false")
	}
	if rec1.Scope != KBScopeProject || rec1.Kind != KBKindSummary || rec1.Status != KBStatusActive || !rec1.Searchable {
		t.Fatalf("row = scope %s kind %s status %s searchable %v", rec1.Scope, rec1.Kind, rec1.Status, rec1.Searchable)
	}
	if rec1.MissionID != src.MissionID || rec1.TeamID != "" || rec1.RunID != "" || rec1.OwnerUserID != "" || rec1.AgentID != "" {
		t.Fatalf("project/summary shape wrong: team=%q run=%q owner=%q agent=%q", rec1.TeamID, rec1.RunID, rec1.OwnerUserID, rec1.AgentID)
	}

	in.Body = "第二版：内容已更新"
	rec2, inserted2, err := upsertMissionSummary(ctx, tx, in)
	if err != nil {
		t.Fatalf("second upsert: %v", err)
	}
	if inserted2 || rec2.ID != rec1.ID {
		t.Fatalf("second upsert inserted=%v id=%s want false / %s", inserted2, rec2.ID, rec1.ID)
	}
	var rows, sources, active int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM kb_entries WHERE dedupe_key = $1`, in.DedupeKey).Scan(&rows); err != nil {
		t.Fatalf("count rows: %v", err)
	}
	if rows != 1 {
		t.Fatalf("dedupe key has %d rows, want 1", rows)
	}
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM kb_entry_sources WHERE entry_id = $1::uuid`, rec1.ID).Scan(&sources); err != nil {
		t.Fatalf("count sources: %v", err)
	}
	if sources != len(runs)+1 {
		t.Fatalf("sources = %d, want mission + %d runs", sources, len(runs))
	}
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM kb_entries WHERE project_id = $1::uuid AND kind = 'summary' AND scope = 'project' AND status = 'active'`, src.ProjectID).Scan(&active); err != nil {
		t.Fatalf("count active: %v", err)
	}
	if active < 1 {
		t.Fatalf("active project summaries = %d, want at least this one", active)
	}

	// A second mission in the same project gets its own active summary and
	// leaves the first one active (00031): earlier missions stay searchable.
	var mission2 string
	err = tx.QueryRow(ctx, `SELECT id::text FROM missions m WHERE project_id = $1::uuid AND id <> $2::uuid AND finished_at IS NOT NULL
		   AND NOT EXISTS (SELECT 1 FROM kb_entries e WHERE e.dedupe_key = 'mission:' || m.id::text) LIMIT 1`, src.ProjectID, src.MissionID).Scan(&mission2)
	if err != nil {
		t.Logf("no second mission in project %s; second-summary check skipped", src.ProjectID)
	} else {
		src2, runs2, err := st.LoadMissionSummarySource(ctx, mission2)
		if err != nil {
			t.Fatalf("load second mission: %v", err)
		}
		rec3, inserted3, err := upsertMissionSummary(ctx, tx, MissionSummaryInput{
			MissionID: src2.MissionID, ProjectID: src2.ProjectID, Title: "演练：第二个任务", Body: "第二个任务",
			TokenCount: 3, DedupeKey: "mission:" + src2.MissionID, Runs: runs2,
		})
		if err != nil {
			t.Fatalf("second mission upsert: %v", err)
		}
		if !inserted3 {
			t.Fatal("second mission reported inserted=false")
		}
		var status, supersededBy string
		if err := tx.QueryRow(ctx, `SELECT status, COALESCE(superseded_by::text, '') FROM kb_entries WHERE id = $1::uuid`, rec1.ID).Scan(&status, &supersededBy); err != nil {
			t.Fatalf("read first row: %v", err)
		}
		if status != "active" || supersededBy != "" {
			t.Fatalf("first summary status=%s superseded_by=%s, want it still active", status, supersededBy)
		}
		var active2 int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM kb_entries WHERE project_id = $1::uuid AND kind = 'summary' AND scope = 'project' AND status = 'active'`, src.ProjectID).Scan(&active2); err != nil {
			t.Fatalf("count active after the second mission: %v", err)
		}
		if active2 != active+1 {
			t.Fatalf("active project summaries = %d after the second mission, want %d", active2, active+1)
		}
		t.Logf("both active: %s and %s", rec1.ID, rec3.ID)
	}

	if err := tx.Rollback(ctx); err != nil {
		t.Fatalf("rollback: %v", err)
	}
	var after int
	if err := st.pool.QueryRow(ctx, `SELECT count(*) FROM kb_entries WHERE dedupe_key = $1`, in.DedupeKey).Scan(&after); err != nil {
		t.Fatalf("count after rollback: %v", err)
	}
	if after != 0 {
		t.Fatalf("rollback left %d rows", after)
	}
	t.Logf("real db: mission %s -> one row, updated in place, rolled back (count=%d)", missionID, after)
}
