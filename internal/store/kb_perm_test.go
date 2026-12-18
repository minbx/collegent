package store

// Live-database checks for 00028 (kb_can_read, 13 arguments). They skip unless
// MULTIAGENT_LIVE_DB=1, like the other live checks in this package:
//
//	MULTIAGENT_LIVE_DB=1 DATABASE_URL=postgres://app:app@127.0.0.1:5433/multiagent?sslmode=disable go test ./internal/store -run 'TestKB' -v
//
// Every test runs inside a transaction and rolls it back: the migration is
// applied, exercised and undone without touching the real database.

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
)

const kb00028Path = "../../db/migrations/00028_kb_perm_v2.sql"

// kbPart returns the text of a migration between two goose markers.
func kbPart(t *testing.T, marker, next string) string {
	t.Helper()
	raw, err := os.ReadFile(kb00028Path)
	if err != nil {
		t.Fatalf("read %s: %v", kb00028Path, err)
	}
	s := string(raw)
	i := strings.Index(s, marker)
	if i < 0 {
		t.Fatalf("%s: marker %q not found", kb00028Path, marker)
	}
	s = s[i+len(marker):]
	if next != "" {
		j := strings.Index(s, next)
		if j < 0 {
			t.Fatalf("%s: end marker %q not found", kb00028Path, next)
		}
		s = s[:j]
	}
	return s
}

// kbMigrateTx opens a live connection, begins a transaction and applies 00028
// Up in it. The caller defers the returned cleanup (rollback + close).
func kbMigrateTx(t *testing.T) (context.Context, pgx.Tx, func()) {
	t.Helper()
	conn := liveConn(t) // skips unless MULTIAGENT_LIVE_DB=1
	ctx := context.Background()
	tx, err := conn.Begin(ctx)
	if err != nil {
		conn.Close(ctx)
		t.Fatalf("begin: %v", err)
	}
	cleanup := func() {
		_ = tx.Rollback(ctx)
		_ = conn.Close(ctx)
	}
	if _, err := tx.Exec(ctx, "SET LOCAL lock_timeout = '10s'"); err != nil {
		cleanup()
		t.Fatalf("set lock_timeout: %v", err)
	}
	if _, err := tx.Exec(ctx, kbPart(t, "-- +goose Up", "-- +goose Down")); err != nil {
		cleanup()
		t.Fatalf("apply 00028 Up: %v", err)
	}
	return ctx, tx, cleanup
}

// kbPronargs logs and returns the argument count of every kb_can_read.
func kbPronargs(t *testing.T, ctx context.Context, tx pgx.Tx) []int32 {
	t.Helper()
	var n int
	var args []int32
	err := tx.QueryRow(ctx, `
		SELECT count(*), array_agg(pronargs ORDER BY pronargs)
		  FROM pg_proc
		 WHERE proname = 'kb_can_read' AND pronamespace = 'public'::regnamespace`).Scan(&n, &args)
	if err != nil {
		t.Fatalf("pronargs: %v", err)
	}
	t.Logf("pg_proc: kb_can_read overloads=%d pronargs=%v", n, args)
	return args
}

const (
	kpLeader   = "aaaaaaaa-0000-4000-8000-000000000001"
	kpMember   = "aaaaaaaa-0000-4000-8000-000000000002"
	kpOutsider = "aaaaaaaa-0000-4000-8000-000000000003"
	kpProject1 = "bbbbbbbb-0000-4000-8000-000000000001"
	kpProject2 = "bbbbbbbb-0000-4000-8000-000000000002"
	kpTeam1    = "cccccccc-0000-4000-8000-000000000001"
	kpTeam2    = "cccccccc-0000-4000-8000-000000000002"
	kpRun1     = "dddddddd-0000-4000-8000-000000000001"
	kpRun2     = "dddddddd-0000-4000-8000-000000000002"
	kpNoRun    = "dddddddd-0000-4000-8000-00000000dead"
)

// kbFixtures creates three humans in two projects with two teams:
//   - kpLeader leads kpTeam1 (project 1)
//   - kpMember is a member of kpTeam1
//   - kpOutsider leads kpTeam2 (project 2) and is a project member of project 2
func kbFixtures(t *testing.T, ctx context.Context, tx pgx.Tx) {
	t.Helper()
	must := func(sql string, args ...any) {
		t.Helper()
		if _, err := tx.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	must(`INSERT INTO users (id, username, password_hash, role) VALUES
		($1, 'kbperm-leader', 'x', 'viewer'),
		($2, 'kbperm-member', 'x', 'viewer'),
		($3, 'kbperm-outsider', 'x', 'viewer')`, kpLeader, kpMember, kpOutsider)
	must(`INSERT INTO projects (id, name) VALUES ($1, 'kbperm-p1'), ($2, 'kbperm-p2')`, kpProject1, kpProject2)
	must(`INSERT INTO teams (id, name, config, project_id) VALUES
		($1, 'kbperm-t1', '{}'::jsonb, $3),
		($2, 'kbperm-t2', '{}'::jsonb, $4)`, kpTeam1, kpTeam2, kpProject1, kpProject2)
	must(`INSERT INTO team_members (team_id, user_id, role) VALUES
		($1, $2, 'leader'), ($1, $3, 'member'), ($4, $5, 'leader')`,
		kpTeam1, kpLeader, kpMember, kpTeam2, kpOutsider)
	must(`INSERT INTO project_members (project_id, user_id, role) VALUES ($1, $2, 'member')`, kpProject2, kpOutsider)
	must(`INSERT INTO runs (id, status, endpoint, model, prompt, project_id, team_id) VALUES
		($1, 'running', 'e', 'm', 'kb perm', $3, $5),
		($2, 'running', 'e', 'm', 'kb perm', $4, $6)`,
		kpRun1, kpRun2, kpProject1, kpProject2, kpTeam1, kpTeam2)
}

// TestKBPermissionV2 applies 00028 Up in a transaction and checks every branch
// of the new function, including the old twelve-argument behaviour.
func TestKBPermissionV2(t *testing.T) {
	ctx, tx, done := kbMigrateTx(t)
	defer done()

	if args := kbPronargs(t, ctx, tx); len(args) != 1 || args[0] != 13 {
		t.Fatalf("after 00028 Up: want exactly one kb_can_read with 13 args, got %v", args)
	}
	kbFixtures(t, ctx, tx)

	canRead := func(scope string, eProject, eTeam, eOwner, eRun any, eAgent string,
		pUser any, admin, commander bool, pRun, pTeam any, pAgent, pRole string) bool {
		t.Helper()
		var ok bool
		err := tx.QueryRow(ctx, `
			SELECT kb_can_read($1::text, $2::uuid, $3::uuid, $4::uuid, $5::uuid, $6::text,
			                   $7::uuid, $8::boolean, $9::boolean, $10::uuid, $11::uuid, $12::text, $13::text)`,
			scope, eProject, eTeam, eOwner, eRun, eAgent,
			pUser, admin, commander, pRun, pTeam, pAgent, pRole).Scan(&ok)
		if err != nil {
			t.Fatalf("kb_can_read(%s, agent=%s): %v", scope, pAgent, err)
		}
		return ok
	}
	expect := func(name string, got, want bool) {
		t.Helper()
		if got != want {
			t.Errorf("%s: got %v, want %v", name, got, want)
			return
		}
		t.Logf("ok: %s = %v", name, got)
	}

	// ① agent side: the leader of a run reads a member's personal entry.
	expect("leader reads a teammate's agent entry (same run)",
		canRead("agent", kpProject1, nil, kpMember, kpRun1, "member-1", nil, false, false, kpRun1, kpTeam1, "leader", "leader"), true)
	// ② a plain member does not.
	expect("member cannot read a teammate's agent entry",
		canRead("agent", kpProject1, nil, kpMember, kpRun1, "member-1", nil, false, false, kpRun1, kpTeam1, "member-2", "member"), false)
	// ③ project scope: team membership counts; another project does not.
	expect("project: member of a team in the project",
		canRead("project", kpProject1, nil, nil, nil, "", kpMember, false, false, nil, nil, "", ""), true)
	expect("project: team member of another project denied",
		canRead("project", kpProject2, nil, nil, nil, "", kpMember, false, false, nil, nil, "", ""), false)
	expect("project: agent whose run belongs to the project",
		canRead("project", kpProject1, nil, nil, nil, "", nil, false, false, kpRun1, nil, "", "solo"), true)
	expect("project: a run id does not grant another project",
		canRead("project", kpProject2, nil, nil, nil, "", nil, false, false, kpRun1, nil, "", "solo"), false)
	expect("project: a run id not in runs is denied",
		canRead("project", kpProject1, nil, nil, nil, "", nil, false, false, kpNoRun, nil, "", "solo"), false)
	expect("project: project_members still works",
		canRead("project", kpProject2, nil, nil, nil, "", kpOutsider, false, false, nil, nil, "", ""), true)
	// ④ old twelve-argument behaviour stays: own library only, commander all.
	expect("agent: own personal entry",
		canRead("agent", kpProject1, nil, kpMember, nil, "", kpMember, false, false, nil, nil, "", ""), true)
	expect("agent: somebody else's personal entry",
		canRead("agent", kpProject1, nil, kpMember, nil, "", kpOutsider, false, false, nil, nil, "", ""), false)
	expect("commander reads a stranger's personal entry",
		canRead("agent", kpProject1, nil, kpMember, nil, "", nil, false, true, nil, nil, "", ""), true)
	expect("commander private layer",
		canRead("commander", kpProject1, nil, nil, nil, "", nil, false, true, nil, nil, "", ""), true)
	expect("admin reads the commander layer",
		canRead("commander", kpProject1, nil, nil, nil, "", nil, true, false, nil, nil, "", ""), true)
	expect("team: agent of the same team",
		canRead("team", kpProject1, kpTeam1, nil, nil, "", nil, false, false, nil, kpTeam1, "", "member"), true)
	expect("team: agent of another team denied",
		canRead("team", kpProject1, kpTeam1, nil, nil, "", nil, false, false, nil, kpTeam2, "", "member"), false)
	expect("team: human member of the team",
		canRead("team", kpProject1, kpTeam1, nil, nil, "", kpMember, false, false, nil, nil, "", ""), true)
	expect("team: leader of another team denied",
		canRead("team", kpProject1, kpTeam1, nil, nil, "", kpOutsider, false, false, nil, nil, "", ""), false)
	// the new human-side leader branch
	expect("human leader reads a team member's personal entry",
		canRead("agent", kpProject1, nil, kpMember, nil, "", kpLeader, false, false, nil, nil, "", ""), true)
	expect("human member cannot read the leader's personal entry",
		canRead("agent", kpProject1, nil, kpLeader, nil, "", kpMember, false, false, nil, nil, "", ""), false)
	expect("leader of another team cannot read this team's member",
		canRead("agent", kpProject1, nil, kpMember, nil, "", kpOutsider, false, false, nil, nil, "", ""), false)
}

// TestKBPermissionV2Down applies Up then the Down of 00028 in one transaction:
// the 13-argument function goes away and the 00027 definition comes back.
func TestKBPermissionV2Down(t *testing.T) {
	ctx, tx, done := kbMigrateTx(t)
	defer done()
	if _, err := tx.Exec(ctx, kbPart(t, "-- +goose Down", "")); err != nil {
		t.Fatalf("apply 00028 Down: %v", err)
	}
	if args := kbPronargs(t, ctx, tx); len(args) != 1 || args[0] != 12 {
		t.Fatalf("after 00028 Down: want exactly one kb_can_read with 12 args, got %v", args)
	}
	kbFixtures(t, ctx, tx)

	var leaderReads, ownReads bool
	if err := tx.QueryRow(ctx, `
		SELECT kb_can_read('agent', $1::uuid, NULL, $4::uuid, $2::uuid, 'member-1', NULL, false, false, $2::uuid, $3::uuid, 'leader')`,
		kpProject1, kpRun1, kpTeam1, kpMember).Scan(&leaderReads); err != nil {
		t.Fatalf("12-arg leader call: %v", err)
	}
	if err := tx.QueryRow(ctx, `
		SELECT kb_can_read('agent', $1::uuid, NULL, $2::uuid, NULL, '', $2::uuid, false, false, NULL, NULL, '')`,
		kpProject1, kpMember).Scan(&ownReads); err != nil {
		t.Fatalf("12-arg own call: %v", err)
	}
	t.Logf("after Down: leader reads teammate=%v (want false), own entry=%v (want true)", leaderReads, ownReads)
	if leaderReads {
		t.Error("old 12-arg function must not let a leader read a teammate's entry")
	}
	if !ownReads {
		t.Error("old 12-arg function must still let a person read their own entry")
	}
}
