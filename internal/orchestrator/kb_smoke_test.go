package orchestrator

import (
	"context"
	"encoding/json"
	"os"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/minbx/collegent/internal/eventbus"
	"github.com/minbx/collegent/internal/store"
	"github.com/minbx/collegent/internal/tools"
)

// TestKBSmokeRealDB is the S2a read-only smoke test against the real database.
// It is skipped unless KB_SMOKE_DSN is set.
func TestKBSmokeRealDB(t *testing.T) {
	dsn := os.Getenv("KB_SMOKE_DSN")
	if dsn == "" {
		t.Skip("KB_SMOKE_DSN not set")
	}
	ctx := context.Background()
	st, err := store.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()

	var adminID, projectID, srcRef string
	if err := pool.QueryRow(ctx, `select id::text from users where role='admin' and not disabled limit 1`).Scan(&adminID); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `select id::text from projects limit 1`).Scan(&projectID); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `select source_ref from kb_entry_sources where source_kind='note' order by id limit 1`).Scan(&srcRef); err != nil {
		t.Fatal(err)
	}
	var total int
	if err := pool.QueryRow(ctx, `select count(*) from kb_entries where kind='note'`).Scan(&total); err != nil {
		t.Fatal(err)
	}

	admin, err := st.ListKBSearchCandidates(ctx, projectID, []store.KBKind{store.KBKindNote}, store.Principal{UserID: adminID, IsAdmin: true}, 10)
	if err != nil {
		t.Fatal(err)
	}
	normal, err := st.ListKBSearchCandidates(ctx, projectID, []store.KBKind{store.KBKindNote}, store.Principal{UserID: "00000000-0000-0000-0000-000000000001"}, 10)
	if err != nil {
		t.Fatal(err)
	}
	defaults, err := st.ListKBSearchCandidates(ctx, projectID, []store.KBKind{store.KBKindSummary, store.KBKindProgress}, store.Principal{UserID: adminID, IsAdmin: true}, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(admin) == 0 || len(normal) != 0 {
		t.Fatalf("admin candidates=%d normal candidates=%d (entries=%d)", len(admin), len(normal), total)
	}
	t.Logf("real db: note entries=%d admin candidates=%d normal candidates=%d default(summary+progress) candidates=%d", total, len(admin), len(normal), len(defaults))

	r := New(Options{Store: st, Bus: eventbus.New(), Endpoints: testEndpoints, RunTimeout: time.Minute})
	read := r.kbReadTool(kbTestCommander(projectID))
	out, err := read.Call(ctx, tools.Env{}, json.RawMessage(`{"ref":"`+srcRef+`"}`))
	if err != nil {
		t.Fatal(err)
	}
	var got kbReadOutput
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatal(err)
	}
	n := utf8.RuneCountInString(got.Text)
	if got.Status != "active" || n == 0 || n > 500 || len(got.Sources) == 0 {
		t.Fatalf("kb_read(%s) = status=%q runes=%d sources=%d\n%s", srcRef, got.Status, n, len(got.Sources), out)
	}
	t.Logf("real db: kb_read(%s) -> ref=%s title=%q runes=%d sources=%d", srcRef, got.Ref, got.Title, n, len(got.Sources))

	search := r.kbSearchTool(kbTestCommander(projectID))
	q := []rune(got.Title)
	if len(q) > 2 {
		q = q[:2]
	}
	in, _ := json.Marshal(map[string]any{"query": string(q), "kinds": []string{"note"}, "limit": 5})
	hitJSON, err := search.Call(ctx, tools.Env{}, in)
	if err != nil {
		t.Fatal(err)
	}
	if json.Valid([]byte(hitJSON)) == false {
		t.Fatalf("kb_search returned invalid json: %s", hitJSON)
	}
	t.Logf("real db: kb_search(%q, kinds=[note]) -> %.300s", string(q), hitJSON)
}
