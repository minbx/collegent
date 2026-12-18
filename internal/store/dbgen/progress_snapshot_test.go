package dbgen

import (
	"os"
	"strings"
	"testing"
)

// ReopenRun must drop the progress snapshot of the attempt that ended: a
// resumed run only writes a new one if it ends badly, so a run that carries on
// and finishes normally would otherwise show the old summary for ever.
func TestProgressSnapshotClearedByReopenRun(t *testing.T) {
	if !strings.Contains(reopenRun, "progress_snapshot = NULL") {
		t.Fatalf("the generated ReopenRun query does not clear progress_snapshot:\n%s", reopenRun)
	}
	raw, err := os.ReadFile("../../../db/queries/queries.sql")
	if err != nil {
		t.Fatalf("read queries.sql: %v", err)
	}
	src := string(raw)
	start := strings.Index(src, "-- name: ReopenRun")
	if start < 0 {
		t.Fatal("queries.sql has no ReopenRun query")
	}
	end := strings.Index(src[start:], "-- name: ReopenMission")
	if end < 0 {
		t.Fatal("queries.sql has no ReopenMission after ReopenRun")
	}
	if block := src[start : start+end]; !strings.Contains(block, "progress_snapshot = NULL") {
		t.Fatalf("ReopenRun in queries.sql does not clear progress_snapshot:\n%s", block)
	}
}
