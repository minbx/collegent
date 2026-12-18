package store

// Real-database check for the two halves of the knowledge-base permission split:
// the web page shows a signed-in person everything, while the agent search path
// still obeys kb_can_read. Skipped unless KB_SMOKE_DSN (or KB_PROBE_DSN) is set.

import (
	"context"
	"os"
	"testing"
	"time"
)

func TestKBPageBypassesScopeButAgentSearchDoesNot(t *testing.T) {
	dsn := os.Getenv("KB_SMOKE_DSN")
	if dsn == "" {
		dsn = os.Getenv("KB_PROBE_DSN")
	}
	if dsn == "" {
		t.Skip("KB_SMOKE_DSN / KB_PROBE_DSN not set; this test talks to a real database")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	st, err := Open(ctx, dsn)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	defer st.Close()

	// A plain viewer who is in no team: every row is scope='team', so
	// kb_can_read denies everything.
	person := Principal{UserID: "00000000-0000-0000-0000-0000000000f1"}
	_, agentTotal, err := st.ListKBEntries(ctx, KBListFilter{}, person)
	if err != nil {
		t.Fatalf("ListKBEntries without bypass: %v", err)
	}

	person.BypassKBScope = true
	rows, total, err := st.ListKBEntries(ctx, KBListFilter{}, person)
	if err != nil {
		t.Fatalf("ListKBEntries with bypass: %v", err)
	}
	if total == 0 || len(rows) == 0 {
		t.Fatalf("web list is empty for a signed-in user (total=%d rows=%d)", total, len(rows))
	}
	t.Logf("web list total=%d (same person via kb_can_read: %d)", total, agentTotal)

	// The agent side must be unchanged: a principal with an unknown run/team
	// still sees no candidates.
	agent := Principal{
		RunID:   "00000000-0000-0000-0000-0000000000a1",
		TeamID:  "00000000-0000-0000-0000-0000000000a2",
		AgentID: "member-1",
	}
	cands, err := st.ListKBSearchCandidates(ctx, rows[0].ProjectID,
		[]KBKind{KBKindNote, KBKindSummary, KBKindProgress}, agent, 50)
	if err != nil {
		t.Fatalf("ListKBSearchCandidates: %v", err)
	}
	if len(cands) != 0 {
		t.Fatalf("agent without access saw %d candidates; kb_can_read must still filter", len(cands))
	}
}
