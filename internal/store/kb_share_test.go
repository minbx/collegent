package store

import (
	"context"
	"errors"
	"os"
	"testing"
)

// Sharing on a real database (opt-in, like the other live tests; everything
// it creates is deleted at the end). An agent of project B does not find a
// project-A entry until an admin shares it; then it finds and may read it.
// Team-scope entries cannot be shared.
func TestKBShareAcrossProjectsLive(t *testing.T) {
	if os.Getenv("MULTIAGENT_LIVE_DB") == "" {
		t.Skip("set MULTIAGENT_LIVE_DB=1 to run against the live database")
	}
	ctx := context.Background()
	st, err := Open(ctx, os.Getenv("DATABASE_URL"))
	if err != nil {
		t.Skipf("live database not reachable: %v", err)
	}
	defer st.Close()

	var projA, projB, team, run string
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(st.pool.QueryRow(ctx, `INSERT INTO projects (name) VALUES ('share-test-A') RETURNING id::text`).Scan(&projA))
	must(st.pool.QueryRow(ctx, `INSERT INTO projects (name) VALUES ('share-test-B') RETURNING id::text`).Scan(&projB))
	// Registered before anything else is created, so it runs last (cleanups
	// run in reverse order) and after st.Close's cleanup would have — it uses
	// its own connection.
	dsn := os.Getenv("DATABASE_URL")
	t.Cleanup(func() {
		c, err := Open(context.Background(), dsn)
		if err != nil {
			t.Logf("cleanup: %v", err)
			return
		}
		defer c.Close()
		for _, q := range []string{
			`DELETE FROM kb_entries WHERE project_id IN ($1::uuid, $2::uuid)`,
			`DELETE FROM runs WHERE project_id IN ($1::uuid, $2::uuid)`,
			`DELETE FROM teams WHERE project_id IN ($1::uuid, $2::uuid)`,
			`DELETE FROM kb_entries WHERE project_id IN ($1::uuid, $2::uuid)`, // archived by the team delete trigger
			`DELETE FROM projects WHERE id IN ($1::uuid, $2::uuid)`,
		} {
			if _, err := c.pool.Exec(context.Background(), q, projA, projB); err != nil {
				t.Errorf("cleanup %q: %v", q, err)
			}
		}
	})
	must(st.pool.QueryRow(ctx, `INSERT INTO teams (name, config, project_id) VALUES ('share-test-team', '{}', $1::uuid) RETURNING id::text`, projA).Scan(&team))
	must(st.pool.QueryRow(ctx, `INSERT INTO runs (status, endpoint, model, prompt, kind, project_id) VALUES ('succeeded', 'mock', 'mock', 'x', 'solo', $1::uuid) RETURNING id::text`, projB).Scan(&run))

	lesson, _, err := st.InsertEntry(ctx, NewKBEntry{Scope: KBScopeProject, Kind: KBKindSummary, ProjectID: projA,
		Title: "share-test lesson", Body: "订单表并发写入死锁", Searchable: true})
	must(err)
	teamEntry, _, err := st.InsertEntry(ctx, NewKBEntry{Scope: KBScopeTeam, Kind: KBKindNote, ProjectID: projA, TeamID: team,
		Title: "share-test team note", Body: "x", Searchable: true})
	must(err)

	agentB := Principal{RunID: run, AgentID: "researcher", Role: "solo"}
	sees := func() bool {
		cands, err := st.ListKBSearchCandidates(ctx, projB, []KBKind{KBKindSummary}, agentB, 500)
		must(err)
		for _, c := range cands {
			if c.Ref == lesson.Ref {
				return true
			}
		}
		return false
	}
	if sees() {
		t.Fatal("another project's entry must not be visible before it is shared")
	}
	shared, err := st.SetKBShared(ctx, lesson.Ref, "", true)
	must(err)
	if shared.SharedAt == nil {
		t.Fatal("shared_at not set")
	}
	if !sees() {
		t.Fatal("a shared entry should be a search candidate in every project")
	}
	ok, err := st.CanReadKBEntry(ctx, shared, agentB)
	must(err)
	if !ok {
		t.Fatal("a shared entry should be readable from every project")
	}
	if _, err := st.SetKBShared(ctx, teamEntry.Ref, "", true); !errors.Is(err, ErrKBNotShareable) {
		t.Fatalf("a team entry must not be shareable, got %v", err)
	}
	if _, err := st.SetKBShared(ctx, lesson.Ref, "", false); err != nil {
		t.Fatal(err)
	}
	if sees() {
		t.Fatal("taking the share back should hide it again")
	}
}
