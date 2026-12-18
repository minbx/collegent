package store

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// fakeRow stands in for pgx.Row: it fills the scan destinations the way the
// driver does, writing nil for commander_at when it is SQL NULL.
type fakeRow struct{ notice StartupNotice }

func (f fakeRow) Scan(dest ...any) error {
	if len(dest) != 12 {
		return fmt.Errorf("fakeRow: got %d destinations, want 12", len(dest))
	}
	*(dest[0].(*string)) = f.notice.ID
	*(dest[1].(*time.Time)) = f.notice.StartedAt
	*(dest[2].(*int)) = f.notice.PID
	*(dest[3].(*string)) = f.notice.Reason
	*(dest[4].(*int)) = f.notice.Recovered
	*(dest[5].(*string)) = f.notice.CommanderNote
	*(dest[6].(*string)) = f.notice.CommanderModel
	*(dest[7].(*int64)) = f.notice.CommanderTokens
	*(dest[8].(*float64)) = f.notice.CommanderCostUSD
	*(dest[9].(*string)) = f.notice.CommanderError
	*(dest[10].(**time.Time)) = f.notice.CommanderAt
	*(dest[11].(*time.Time)) = f.notice.CreatedAt
	return nil
}

// A notice before the Commander reported (commander_at NULL) reads back.
func TestStartupNoticeScan(t *testing.T) {
	now := time.Now()
	n, err := scanStartupNotice(fakeRow{StartupNotice{ID: "x", StartedAt: now, PID: 7, Reason: "restart", Recovered: 2, CreatedAt: now}})
	if err != nil {
		t.Fatal(err)
	}
	if n.ID != "x" || n.Reason != "restart" || n.Recovered != 2 || n.CommanderAt != nil {
		t.Fatalf("read back wrong: %+v", n)
	}
}

func liveConn(t *testing.T) *pgx.Conn {
	t.Helper()
	if os.Getenv("MULTIAGENT_LIVE_DB") == "" {
		t.Skip("set MULTIAGENT_LIVE_DB=1 to run against the live database")
	}
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		dsn = "postgres://app:app@localhost:5432/multiagent?sslmode=disable"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Skipf("live database not reachable: %v", err)
	}
	return conn
}

// TestStartupNoticeScanLiveRoundTrip runs the real pgx scan against a real
// schema inside a transaction that is rolled back.
func TestStartupNoticeScanLiveRoundTrip(t *testing.T) {
	conn := liveConn(t)
	defer conn.Close(context.Background())
	ctx := context.Background()
	tx, err := conn.Begin(ctx)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	defer tx.Rollback(ctx)
	var id string
	if err := tx.QueryRow(ctx, `INSERT INTO startup_notices (started_at, pid, reason, recovered)
		VALUES (now(), 1, 'cold', 0) RETURNING id`).Scan(&id); err != nil {
		t.Fatalf("insert notice: %v", err)
	}
	n, err := scanStartupNotice(tx.QueryRow(ctx, `SELECT `+startupNoticeColumns+` FROM startup_notices WHERE id = $1`, id))
	if err != nil {
		t.Fatalf("read back: %v", err)
	}
	if n.ID != id || n.Reason != "cold" {
		t.Fatalf("read back wrong: %+v", n)
	}
}

// TestStartupNoticeReadExistingLive reads the notices already in the live
// database, the way the bell does, and reports what it got.
func TestStartupNoticeReadExistingLive(t *testing.T) {
	conn := liveConn(t)
	defer conn.Close(context.Background())
	ctx := context.Background()
	rows, err := conn.Query(ctx, `SELECT `+startupNoticeColumns+` FROM startup_notices ORDER BY created_at DESC, id DESC LIMIT 20`)
	if err != nil {
		t.Fatalf("query: %v", err)
	}
	defer rows.Close()
	count := 0
	for rows.Next() {
		n, err := scanStartupNotice(rows)
		if err != nil {
			t.Fatalf("row %d: %v", count+1, err)
		}
		count++
		t.Logf("row %d: id=%s reason=%s recovered=%d", count, n.ID, n.Reason, n.Recovered)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("rows: %v", err)
	}
	t.Logf("%d startup_notices rows read without error", count)
}
