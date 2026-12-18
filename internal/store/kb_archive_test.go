package store

// Live-database check for 00029: deleting a team archives its knowledge instead
// of deleting it. Skipped unless MULTIAGENT_LIVE_DB=1, like the other live
// checks in this package:
//
//	$env:MULTIAGENT_LIVE_DB = "1"
//	$env:DATABASE_URL = "postgres://app:app@127.0.0.1:5433/multiagent?sslmode=disable"
//	go test ./internal/store -run 'TestKBTeamArchive|TestKBListArchiveMode' -v
//
// Everything runs inside one transaction that is rolled back: 00029 is applied,
// a team is deleted and the survivors are inspected, without touching the real
// database.

import (
	"context"
	"os"
	"strings"
	"testing"
)

const kb00029Path = "../../db/migrations/00029_kb_team_archive.sql"

// kb00029Up returns the Up half of the migration, markers and all (the goose
// lines are SQL comments, so pgx can run the block as one simple query).
func kb00029Up(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile(kb00029Path)
	if err != nil {
		t.Fatalf("read %s: %v", kb00029Path, err)
	}
	s := string(raw)
	i := strings.Index(s, "-- +goose Up")
	j := strings.Index(s, "-- +goose Down")
	if i < 0 || j < 0 || j < i {
		t.Fatalf("%s: goose markers not found (up=%d down=%d)", kb00029Path, i, j)
	}
	return s[i+len("-- +goose Up") : j]
}

// TestKBListArchiveMode is the pure unit test of the three values the query
// layer accepts; it needs no database.
func TestKBListArchiveMode(t *testing.T) {
	cases := []struct{ in, want string }{
		{"", "active"},       // default: the active shelf
		{"active", "active"}, // spelled out
		{"ACTIVE", "active"}, // case-insensitive
		{"only", "only"},     // archived only
		{" All ", "all"},     // trimmed + case-insensitive
		{"bogus", "active"},  // unknown -> default, never widen
	}
	for _, c := range cases {
		if got := (KBListFilter{Archived: c.in}).archiveMode(); got != c.want {
			t.Errorf("archiveMode(%q) = %q, want %q", c.in, got, c.want)
		} else {
			t.Logf("ok: archiveMode(%q) = %q", c.in, got)
		}
	}
}

// TestKBTeamArchiveOnDelete applies 00029 in a transaction, deletes a team with
// three entries and checks every promise of the migration: the rows survive,
// status/scope/meta moved (team scope -> project, agent scope kept), sources
// stayed, the default list hides them, the archived list shows them, kb_search
// ignores them and kb_read still opens them.
func TestKBTeamArchiveOnDelete(t *testing.T) {
	conn := liveConn(t)
	defer conn.Close(context.Background())
	ctx := context.Background()
	tx, err := conn.Begin(ctx)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, "SET LOCAL lock_timeout = '10s'"); err != nil {
		t.Fatalf("set lock_timeout: %v", err)
	}

	// 00029 may already be live on a later database: undo it first, so the Up
	// below applies cleanly and the assertions below hold either way. All of
	// this is transactional.
	if _, err := tx.Exec(ctx, `
		DROP TRIGGER IF EXISTS teams_archive_kb_entries ON teams;
		DROP FUNCTION IF EXISTS kb_archive_team_entries();
		DROP INDEX IF EXISTS kb_entries_project_status;
		ALTER TABLE kb_entries DROP CONSTRAINT IF EXISTS kb_entries_team_id_fkey;
		ALTER TABLE kb_entries ADD CONSTRAINT kb_entries_team_id_fkey
			FOREIGN KEY (team_id) REFERENCES teams(id) ON DELETE CASCADE;`); err != nil {
		t.Fatalf("reset 00029: %v", err)
	}

	if _, err := tx.Exec(ctx, kb00029Up(t)); err != nil {
		t.Fatalf("apply 00029 Up: %v", err)
	}

	// ① the foreign key is SET NULL and the trigger exists.
	var fkDef string
	if err := tx.QueryRow(ctx, `SELECT pg_get_constraintdef(oid) FROM pg_constraint
		WHERE conrelid = 'kb_entries'::regclass AND conname = 'kb_entries_team_id_fkey'`).Scan(&fkDef); err != nil {
		t.Fatalf("read fk: %v", err)
	}
	if !strings.Contains(fkDef, "ON DELETE SET NULL") {
		t.Fatalf("kb_entries_team_id_fkey = %q, want ON DELETE SET NULL", fkDef)
	}
	var triggerDef string
	if err := tx.QueryRow(ctx, `SELECT pg_get_triggerdef(oid) FROM pg_trigger
		WHERE tgrelid = 'teams'::regclass AND tgname = 'teams_archive_kb_entries' AND NOT tgisinternal`).Scan(&triggerDef); err != nil {
		t.Fatalf("read trigger: %v", err)
	}
	t.Logf("fk: %s", fkDef)
	t.Logf("trigger: %s", triggerDef)

	const (
		proj  = "eeeeeeee-0000-4000-8000-000000000029"
		team  = "ffffffff-0000-4000-8000-000000000029"
		run   = "dddddddd-0000-4000-8000-000000000029"
		owner = "cccccccc-0000-4000-8000-000000000029"
		strng = "cccccccc-0000-4000-8000-00000000002a"
		ref1  = "kb_00000000000000000000000000000029"
		ref2  = "kb_00000000000000000000000000000030"
		ref3  = "kb_00000000000000000000000000000031"
	)
	must := func(sql string, args ...any) {
		t.Helper()
		if _, err := tx.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("%s: %v", strings.TrimSpace(sql), err)
		}
	}

	// ② a temp project, a temp team and three entries attached to it: two team
	// scope and one agent scope (a personal library must not become project
	// knowledge just because its team was deleted).
	must(`INSERT INTO users (id, username, password_hash, role) VALUES
		($1, 'zz-kb-archive-owner', 'x', 'viewer'),
		($2, 'zz-kb-archive-stranger', 'x', 'viewer')`, owner, strng)
	must(`INSERT INTO projects (id, name) VALUES ($1, 'zz-kb-archive-test')`, proj)
	must(`INSERT INTO teams (id, name, config, project_id) VALUES ($1, 'zz-kb-archive-team', '{}'::jsonb, $2)`, team, proj)
	must(`INSERT INTO runs (id, status, endpoint, model, prompt, project_id, team_id)
		VALUES ($1, 'running', 'e', 'm', 'kb archive test', $2, $3)`, run, proj, team)
	must(`INSERT INTO kb_entries (ref, scope, kind, project_id, team_id, run_id, owner_user_id, title, body, status) VALUES
		($1, 'team',  'note',     $4, $5, $6, NULL,  'archive-test-one',   'body one', 'active'),
		($2, 'team',  'progress', $4, $5, $6, NULL,  'archive-test-two',   'body two', 'active'),
		($3, 'agent', 'note',     $4, $5, NULL, $7,  'archive-test-agent', 'body three', 'active')`,
		ref1, ref2, ref3, proj, team, run, owner)
	must(`INSERT INTO kb_entry_sources (entry_id, source_kind, source_ref, run_id)
		SELECT id, 'run', 'run:' || $1, $1::uuid FROM kb_entries WHERE ref = $2`, run, ref1)

	// ③ delete the team — the same statement the HTTP API and delete_team run.
	must(`DELETE FROM teams WHERE id = $1`, team)

	rows, err := tx.Query(ctx, `SELECT ref, scope, status, team_id, meta FROM kb_entries
		WHERE ref = ANY($1::text[]) ORDER BY ref`, []string{ref1, ref2})
	if err != nil {
		t.Fatalf("read archived rows: %v", err)
	}
	var seen int
	for rows.Next() {
		var ref, scope, status string
		var teamID *string
		var meta map[string]any
		if err := rows.Scan(&ref, &scope, &status, &teamID, &meta); err != nil {
			t.Fatalf("scan: %v", err)
		}
		seen++
		if status != "archived" {
			t.Errorf("%s: status = %q, want archived", ref, status)
		}
		if scope != "project" {
			t.Errorf("%s: scope = %q, want project", ref, scope)
		}
		if teamID != nil {
			t.Errorf("%s: team_id = %q, want NULL", ref, *teamID)
		}
		if got := meta["archived_from_team"]; got != "zz-kb-archive-team" {
			t.Errorf("%s: meta.archived_from_team = %v", ref, got)
		}
		if got := meta["archived_from_team_id"]; got != team {
			t.Errorf("%s: meta.archived_from_team_id = %v", ref, got)
		}
		if got := meta["archived_prev_status"]; got != "active" {
			t.Errorf("%s: meta.archived_prev_status = %v", ref, got)
		}
		t.Logf("ok: %s survived archived (scope=project, team_id NULL, meta=%v)", ref, meta)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("rows: %v", err)
	}
	rows.Close()
	if seen != 2 {
		t.Fatalf("after DELETE FROM teams: %d of 2 team entries survived; the archive trigger did not fire", seen)
	}

	// ③b the agent-scope entry keeps its scope: archiving must not turn a
	// personal library into project knowledge.
	var aScope, aStatus string
	var aTeam *string
	if err := tx.QueryRow(ctx, `SELECT scope, status, team_id FROM kb_entries WHERE ref = $1`, ref3).Scan(&aScope, &aStatus, &aTeam); err != nil {
		t.Fatalf("agent entry after delete: %v", err)
	}
	if aScope != "agent" || aStatus != "archived" || aTeam != nil {
		t.Errorf("agent entry = scope %q status %q team %v, want agent/archived/NULL", aScope, aStatus, aTeam)
	} else {
		t.Logf("ok: %s stayed scope=agent, archived, team_id NULL", ref3)
	}

	// ④ the sources of a surviving entry are still there.
	var sources int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM kb_entry_sources s
		JOIN kb_entries e ON e.id = s.entry_id WHERE e.ref = $1`, ref1).Scan(&sources); err != nil {
		t.Fatalf("sources: %v", err)
	}
	if sources != 1 {
		t.Errorf("kb_entry_sources for %s = %d, want 1 (the entry survived, so its sources must too)", ref1, sources)
	}

	// ⑤ the list filters, through the production predicate and argument list.
	count := func(mode string) int {
		t.Helper()
		f := KBListFilter{ProjectID: proj, Archived: mode}
		var n int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM kb_entries WHERE `+kbListPredicate,
			kbListArgs(f, Principal{BypassKBScope: true})...).Scan(&n); err != nil {
			t.Fatalf("count archived=%q: %v", mode, err)
		}
		t.Logf("GET /api/kb/entries?archived=%q -> %d rows", mode, n)
		return n
	}
	if got := count(""); got != 0 {
		t.Errorf("default list (archived=active) shows %d archived rows, want 0", got)
	}
	if got := count("active"); got != 0 {
		t.Errorf("archived=active shows %d archived rows, want 0", got)
	}
	if got := count("only"); got != 3 {
		t.Errorf("archived=only shows %d archived rows, want 3", got)
	}
	if got := count("all"); got != 3 {
		t.Errorf("archived=all shows %d archived rows, want 3", got)
	}

	// ⑥ kb_search's candidate query (ListKBSearchCandidates) excludes them.
	var candidates int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM kb_entries e
		WHERE e.project_id = $1 AND e.searchable AND e.status = 'active'
		  AND e.kind = ANY(ARRAY['summary','progress','note']::text[])`, proj).Scan(&candidates); err != nil {
		t.Fatalf("search candidates: %v", err)
	}
	if candidates != 0 {
		t.Errorf("kb_search candidates for the deleted team = %d, want 0", candidates)
	}

	// ⑦ kb_read by ref still opens the archived entry (GetEntryByRef does not
	// filter status) and kb_can_read allows a run of the project it fell back to.
	var scope, status string
	if err := tx.QueryRow(ctx, `SELECT scope, status FROM kb_entries WHERE ref = $1`, ref1).Scan(&scope, &status); err != nil {
		t.Fatalf("GetEntryByRef(%s): %v", ref1, err)
	}
	var readable bool
	if err := tx.QueryRow(ctx, `SELECT kb_can_read(scope, project_id, team_id, owner_user_id, run_id, agent_id,
			NULL, false, false, $1::uuid, NULL, '', 'solo') FROM kb_entries WHERE ref = $2`, run, ref1).Scan(&readable); err != nil {
		t.Fatalf("kb_can_read: %v", err)
	}
	if !readable {
		t.Errorf("kb_read(%s) = %s/%s is not readable by a run of project %s: archived knowledge must stay reachable", ref1, scope, status, proj)
	} else {
		t.Logf("ok: kb_read(%s) still readable by the project's run (status=%s scope=%s)", ref1, status, scope)
	}

	// ⑦b the agent-scope entry stays private: its owner reads it, a stranger does not.
	canRead := func(user string) bool {
		t.Helper()
		var ok bool
		if err := tx.QueryRow(ctx, `SELECT kb_can_read(scope, project_id, team_id, owner_user_id, run_id, agent_id,
				$1::uuid, false, false, NULL, NULL, '', '') FROM kb_entries WHERE ref = $2`, user, ref3).Scan(&ok); err != nil {
			t.Fatalf("kb_can_read(%s): %v", ref3, err)
		}
		return ok
	}
	if !canRead(owner) {
		t.Errorf("the owner can no longer kb_read(%s) after archiving", ref3)
	}
	if canRead(strng) {
		t.Errorf("a stranger can read the archived agent-scope entry %s: archiving leaked a personal library", ref3)
	}
	t.Logf("ok: %s stays private (owner reads, stranger does not)", ref3)

	// ⑧ body is intact (the archive is metadata-only).
	var body string
	if err := tx.QueryRow(ctx, `SELECT body FROM kb_entries WHERE ref = $1`, ref1).Scan(&body); err != nil {
		t.Fatalf("body: %v", err)
	}
	if body != "body one" {
		t.Errorf("body = %q, want %q", body, "body one")
	}
}
