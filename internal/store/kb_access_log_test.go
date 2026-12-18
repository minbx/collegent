package store

import (
	"context"
	"os"
	"testing"
)

// The access log on a real database (opt-in; everything it creates is deleted
// at the end): an agent's search with its hits, a read from another project
// and a denied read are written, and the per-entry counts add them up.
func TestKBAccessLogLive(t *testing.T) {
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

	var proj, run string
	must(st.pool.QueryRow(ctx, `INSERT INTO projects (name) VALUES ('access-log-test') RETURNING id::text`).Scan(&proj))
	dsn := os.Getenv("DATABASE_URL")
	t.Cleanup(func() {
		c, err := Open(context.Background(), dsn)
		if err != nil {
			t.Logf("cleanup: %v", err)
			return
		}
		defer c.Close()
		for _, q := range []string{
			`DELETE FROM kb_access_log WHERE project_id = $1::uuid`,
			`DELETE FROM runs WHERE project_id = $1::uuid`,
			`DELETE FROM projects WHERE id = $1::uuid`,
		} {
			if _, err := c.pool.Exec(context.Background(), q, proj); err != nil {
				t.Errorf("cleanup %q: %v", q, err)
			}
		}
	})
	must(st.pool.QueryRow(ctx, `INSERT INTO runs (status, endpoint, model, prompt, kind, project_id) VALUES ('running', 'mock', 'mock', 'x', 'solo', $1::uuid) RETURNING id::text`, proj).Scan(&run))

	const a, b = "kb_aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "kb_bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	long := ""
	for range 1200 {
		long += "死"
	}
	for _, row := range []KBAccess{
		{RunID: run, AgentID: "solo", ProjectID: proj, AsRole: "agent", Action: "search", Query: long, HitRefs: []string{a, b}, CrossProject: true},
		{RunID: run, AgentID: "solo", ProjectID: proj, AsRole: "agent", Action: "search", Query: "x"},
		{RunID: run, AgentID: "solo", ProjectID: proj, AsRole: "agent", Action: "read", EntryRef: a, EntryScope: KBScopeProject, Result: "ok", CrossProject: true},
		{RunID: run, AgentID: "solo", ProjectID: proj, AsRole: "agent", Action: "read", EntryRef: b, EntryScope: KBScopeTeam, Result: "forbidden"},
		{AgentID: "commander", ProjectID: proj, AsRole: "commander", Action: "read", EntryRef: b, EntryScope: KBScopeTeam, Result: "ok", CrossScope: true},
	} {
		must(st.LogKBAccess(ctx, row))
	}

	var qlen int
	must(st.pool.QueryRow(ctx, `SELECT max(char_length(query)) FROM kb_access_log WHERE project_id = $1::uuid`, proj).Scan(&qlen))
	if qlen != 1000 {
		t.Fatalf("query stored with %d runes, want 1000", qlen)
	}
	got, err := st.KBUsageByRef(ctx, []string{a, b, "kb_cccccccccccccccccccccccccccccccc"})
	must(err)
	if got[a] != (KBUsage{SearchHits: 1, Reads: 1, CrossReads: 1}) {
		t.Fatalf("usage of a = %+v", got[a])
	}
	if got[b] != (KBUsage{SearchHits: 1, Reads: 1}) {
		t.Fatalf("usage of b = %+v (the denied read must not count)", got[b])
	}
	if _, ok := got["kb_cccccccccccccccccccccccccccccccc"]; ok {
		t.Fatal("an entry nobody met must be left out")
	}
}
