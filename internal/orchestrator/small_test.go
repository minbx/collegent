package orchestrator

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/sandbox"
)

func TestTeamChangesSaySeatBySeat(t *testing.T) {
	old := core.TeamConfig{Leader: core.AgentConfig{Name: "老陈", Endpoint: "mv", Model: "vibe"}, Members: []core.AgentConfig{
		{Name: "报告撰写", Endpoint: "mv", Model: "mistral-large-2512", Duty: "写报告"},
		{Name: "测试复现", Endpoint: "mv", Model: "vibe"},
	}}
	nw := core.TeamConfig{Leader: old.Leader, Members: []core.AgentConfig{
		{Name: "报告撰写", Endpoint: "mv", Model: "deepseek-v4-1-flash-1017", Duty: "只引用日志"},
		{Name: "独立复核", Endpoint: "mv", Model: "codestral"},
	}}
	got := strings.Join(teamChanges(old, nw), "\n")
	for _, want := range []string{"报告撰写」：mv/mistral-large-2512 → mv/deepseek-v4-1-flash-1017", "报告撰写」：职责改了", "新增队员「独立复核」", "移除队员「测试复现」"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	if same := teamChanges(old, old); len(same) != 1 || !strings.Contains(same[0], "没有变化") {
		t.Errorf("no change: %v", same)
	}
}

func TestShellWritesCountAsHandWritten(t *testing.T) {
	for cmd, want := range map[string]bool{
		"cat > $NAS/logs/run.log << 'EOF'\n[PASS]\nEOF":          true,
		"python3 - <<'PY'\nopen('r.md','w').write('x')\nPY":      true,
		`echo "[PASS] (gas: 123456)" > $NAS/tests/logs/x.log`:    true,
		"printf 'a\\n' >> nas/notes.txt":                         true,
		"forge test -vv 2>&1 | tee $NAS/tests/logs/real.log":     false,
		"echo done 2>&1; forge test > $NAS/out.txt":              false,
		"echo starting > /dev/null; forge test | tee $NAS/x.log": false,
		"ls -la $NAS": false,
	} {
		if got := writesByHand(cmd); got != want {
			t.Errorf("%q: hand-written=%v, want %v", cmd, got, want)
		}
	}
}

// A new run for a team whose last run left files: refused when the task
// points at shared paths, otherwise started with a hint.
func TestNewRunRemindsOfEarlierFiles(t *testing.T) {
	cs, m := setupChat(t)
	ctx := context.Background()
	fs := &fakeSandbox{files: map[string]string{}}
	m.r.files = fs
	first, err := m.r.Start(ctx, StartRequest{Prompt: "先做一版", Team: testTeam(2)})
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the first run to end", func() bool { _, ok := cs.finished[first.ID]; return ok })
	fs.files[key(sandbox.Who{Run: first.ID}, "/nas/report/a.md")] = "报告"

	st := &chatState{userID: "u1"}
	call := func(in startRunInput) (string, error) { return m.startRun(ctx, "cn", st, in) }
	_, err = call(startRunInput{Teams: []string{"红队"}, Prompt: "把 /nas/report/a.md 里的结论改短", Title: "改报告", RequestedByUser: true, Acceptance: []string{"报告写完"}, AcceptanceFromUser: true})
	if err == nil || !strings.Contains(err.Error(), "continue_from="+first.ID) {
		t.Fatalf("a task pointing at old paths should be refused: %v", err)
	}
	out, err := call(startRunInput{Teams: []string{"红队"}, Prompt: "换个角度重新调研", Title: "重新调研", RequestedByUser: true, Acceptance: []string{"报告写完"}, AcceptanceFromUser: true})
	if err != nil {
		t.Fatal(err)
	}
	var res map[string]any
	_ = json.Unmarshal([]byte(out), &res)
	if h, _ := res["hint"].(string); !strings.Contains(h, first.ID) {
		t.Fatalf("a new run should carry a hint about the earlier files: %s", out)
	}
	out, err = call(startRunInput{Teams: []string{"红队"}, Prompt: "从零开始，结果放 /nas/new.md", Title: "从零开始", RequestedByUser: true, Acceptance: []string{"报告写完"}, AcceptanceFromUser: true, FreshStart: true})
	if err != nil || strings.Contains(out, "hint") {
		t.Fatalf("fresh_start: %s %v", out, err)
	}
}
