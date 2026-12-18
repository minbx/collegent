package store

import (
	"context"
	"errors"
	"os"
	"testing"
)

// A conversation's effort on a real database (opt-in; deleted at the end):
// new conversations start on the model's own setting (''), the chosen level
// is stored and read back, and an unknown conversation is not found.
func TestConversationEffortLive(t *testing.T) {
	if os.Getenv("MULTIAGENT_LIVE_DB") == "" {
		t.Skip("set MULTIAGENT_LIVE_DB=1 to run against the live database")
	}
	ctx := context.Background()
	st, err := Open(ctx, os.Getenv("DATABASE_URL"))
	if err != nil {
		t.Skipf("live database not reachable: %v", err)
	}
	defer st.Close()
	p, err := st.DefaultProject(ctx)
	if err != nil {
		t.Fatal(err)
	}
	c, err := st.CreateConversation(ctx, p.ID, "effort-test", "", "ep", "m")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.pool.Exec(context.Background(), `DELETE FROM conversations WHERE id = $1`, c.ID) }) //nolint:errcheck
	if c.Effort != "" {
		t.Fatalf("new conversation effort = %q, want the model's own", c.Effort)
	}
	got, err := st.SetConversationEffort(ctx, c.ID, "max")
	if err != nil || got.Effort != "max" {
		t.Fatalf("set: %+v %v", got, err)
	}
	back, _, err := st.GetConversation(ctx, c.ID)
	if err != nil || back.Effort != "max" || back.Model != "m" {
		t.Fatalf("read back: %+v %v", back, err)
	}
	if _, err := st.SetConversationEffort(ctx, "00000000-0000-0000-0000-000000000000", "low"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown conversation: %v", err)
	}
	if _, err := st.SetConversationEffort(ctx, "not-a-uuid", "low"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("malformed id: %v", err)
	}
}
