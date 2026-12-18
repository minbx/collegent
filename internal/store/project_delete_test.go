package store

import (
	"context"
	"errors"
	"os"
	"testing"
)

// Deleting a project with and without its data, and what refuses it. Needs a
// database (MULTIAGENT_LIVE_DB=1, DATABASE_URL); it makes its own projects.
func TestDeleteProject(t *testing.T) {
	if os.Getenv("MULTIAGENT_LIVE_DB") != "1" {
		t.Skip("set MULTIAGENT_LIVE_DB=1 to run against a database")
	}
	ctx := context.Background()
	st, err := Open(ctx, os.Getenv("DATABASE_URL"))
	if err != nil {
		t.Skipf("database not reachable: %v", err)
	}
	defer st.Close()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	count := func(q, id string) int {
		t.Helper()
		var n int
		must(st.pool.QueryRow(ctx, q, id).Scan(&n))
		return n
	}
	// A project with a team, a mission, a finished run with an event and a
	// note, and a conversation with an event.
	fill := func(name, status string) (proj, run string) {
		t.Helper()
		p, err := st.CreateProject(ctx, name, "")
		must(err)
		var team, mission, conv string
		must(st.pool.QueryRow(ctx, `INSERT INTO teams (name, config, project_id) VALUES ($1, '{}', $2::uuid) RETURNING id::text`, name+"-team", p.ID).Scan(&team))
		must(st.pool.QueryRow(ctx, `INSERT INTO missions (title, kind, project_id) VALUES ('m', 'team', $1::uuid) RETURNING id::text`, p.ID).Scan(&mission))
		must(st.pool.QueryRow(ctx, `INSERT INTO runs (status, endpoint, model, prompt, project_id, team_id, mission_id) VALUES ($1, 'e', 'm', 'p', $2::uuid, $3::uuid, $4::uuid) RETURNING id::text`, status, p.ID, team, mission).Scan(&run))
		must(st.pool.QueryRow(ctx, `INSERT INTO conversations (endpoint, model, project_id) VALUES ('e', 'm', $1::uuid) RETURNING id::text`, p.ID).Scan(&conv))
		_, err = st.pool.Exec(ctx, `INSERT INTO events (type, payload, run_id) VALUES ('run.created', '{}', $1::uuid)`, run)
		must(err)
		_, err = st.pool.Exec(ctx, `INSERT INTO events (type, payload, conversation_id) VALUES ('chat.user', '{}', $1::uuid)`, conv)
		must(err)
		// Knowledge whose checks broke the first version: two mission
		// summaries (nulling their mission makes two active project summaries),
		// a team entry, a progress entry, and an agent's access-log row.
		var mission2 string
		must(st.pool.QueryRow(ctx, `INSERT INTO missions (title, kind, project_id) VALUES ('m2', 'team', $1::uuid) RETURNING id::text`, p.ID).Scan(&mission2))
		for _, m := range []string{mission, mission2} {
			_, err = st.pool.Exec(ctx, `INSERT INTO kb_entries (ref, scope, kind, project_id, body, mission_id) VALUES ('kb_' || md5(random()::text), 'project', 'summary', $1::uuid, 's', $2::uuid)`, p.ID, m)
			must(err)
		}
		_, err = st.pool.Exec(ctx, `INSERT INTO kb_entries (ref, scope, kind, project_id, body, team_id) VALUES ('kb_' || md5(random()::text), 'team', 'note', $1::uuid, 't', $2::uuid)`, p.ID, team)
		must(err)
		_, err = st.pool.Exec(ctx, `INSERT INTO kb_entries (ref, scope, kind, project_id, body, run_id) VALUES ('kb_' || md5(random()::text), 'project', 'progress', $1::uuid, 'p', $2::uuid)`, p.ID, run)
		must(err)
		_, err = st.pool.Exec(ctx, `INSERT INTO kb_access_log (as_role, action, run_id, project_id) VALUES ('agent', 'read', $1::uuid, $2::uuid)`, run, p.ID)
		must(err)
		return p.ID, run
	}
	listed := func(id string) bool {
		ps, err := st.ListProjects(ctx)
		must(err)
		for _, p := range ps {
			if p.ID == id {
				return true
			}
		}
		return false
	}

	// Only the project: it disappears, its data stays, and the name is free again.
	keep, _ := fill("delete-test-keep", "succeeded")
	runs, err := st.DeleteProject(ctx, keep, false)
	must(err)
	if len(runs) != 0 {
		t.Fatalf("deleting only the project returned runs to purge: %v", runs)
	}
	if _, err := st.GetProject(ctx, keep); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a deleted project is still found: %v", err)
	}
	if listed(keep) {
		t.Fatal("a deleted project is still listed")
	}
	if n := count(`SELECT count(*) FROM runs WHERE project_id = $1::uuid`, keep); n != 1 {
		t.Fatalf("runs of a project deleted without its data: %d, want 1", n)
	}
	if n := count(`SELECT count(*) FROM conversations WHERE project_id = $1::uuid`, keep); n != 1 {
		t.Fatalf("conversations of a project deleted without its data: %d, want 1", n)
	}
	again, err := st.CreateProject(ctx, "delete-test-keep", "")
	must(err)
	if _, err := st.DeleteProject(ctx, keep, true); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a deleted project was deleted again: %v", err)
	}

	// With the data: everything goes, and the runs come back for their files.
	gone, run := fill("delete-test-gone", "succeeded")
	runs, err = st.DeleteProject(ctx, gone, true)
	must(err)
	if len(runs) != 1 || runs[0] != run {
		t.Fatalf("runs to purge: %v, want [%s]", runs, run)
	}
	for _, q := range []string{
		`SELECT count(*) FROM projects WHERE id = $1::uuid`,
		`SELECT count(*) FROM teams WHERE project_id = $1::uuid`,
		`SELECT count(*) FROM missions WHERE project_id = $1::uuid`,
		`SELECT count(*) FROM runs WHERE project_id = $1::uuid`,
		`SELECT count(*) FROM conversations WHERE project_id = $1::uuid`,
		`SELECT count(*) FROM kb_entries WHERE project_id = $1::uuid`,
	} {
		if n := count(q, gone); n != 0 {
			t.Fatalf("%s: %d left", q, n)
		}
	}
	if n := count(`SELECT count(*) FROM events WHERE run_id = $1::uuid`, run); n != 0 {
		t.Fatalf("events of a deleted run: %d left", n)
	}

	// Refused: a run still going, and the default project.
	busy, _ := fill("delete-test-busy", "running")
	for _, data := range []bool{false, true} {
		if _, err := st.DeleteProject(ctx, busy, data); !errors.Is(err, ErrProjectBusy) {
			t.Fatalf("a project with a running run (data %v): %v", data, err)
		}
	}
	def, err := st.DefaultProject(ctx)
	must(err)
	if _, err := st.DeleteProject(ctx, def.ID, false); !errors.Is(err, ErrDefaultProject) {
		t.Fatalf("the default project: %v", err)
	}

	// Clean up what the test made.
	_, err = st.pool.Exec(ctx, `UPDATE runs SET status = 'failed' WHERE project_id = $1::uuid`, busy)
	must(err)
	for _, id := range []string{keep, busy, again.ID} {
		if _, err := st.pool.Exec(ctx, `UPDATE projects SET deleted_at = NULL WHERE id = $1::uuid AND name <> 'delete-test-keep'`, id); err != nil {
			t.Error(err)
		}
		if _, err := st.DeleteProject(ctx, id, true); err != nil && !errors.Is(err, ErrNotFound) {
			t.Errorf("cleanup %s: %v", id, err)
		}
	}
	// keep was soft-deleted; take its rows out by hand.
	for _, q := range []string{
		`DELETE FROM kb_access_log WHERE project_id = $1::uuid`, `DELETE FROM kb_entries WHERE project_id = $1::uuid`,
		`DELETE FROM runs WHERE project_id = $1::uuid`, `DELETE FROM missions WHERE project_id = $1::uuid`,
		`DELETE FROM conversations WHERE project_id = $1::uuid`, `DELETE FROM teams WHERE project_id = $1::uuid`,
		`DELETE FROM projects WHERE id = $1::uuid`,
	} {
		if _, err := st.pool.Exec(ctx, q, keep); err != nil {
			t.Error(err)
		}
	}
}
