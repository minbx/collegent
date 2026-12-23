package orchestrator

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/eventbus"
	"github.com/minbx/collegent/internal/toolcfg"
	"github.com/minbx/collegent/internal/tools"
)

// goalTeam: three members on items of one goal and one on another; member
// "取证手" posts.
func goalTeam(t *testing.T, sharing bool) (*teamRun, []*member) {
	t.Helper()
	r := New(Options{Store: newMemStore(), Bus: eventbus.New(), Endpoints: testEndpoints})
	rs := &runState{id: "run-bt", r: r, mission: core.Mission{Acceptance: []string{"五段都拿到"}},
		kit: toolcfg.Kit{Snapshot: &core.ToolSnapshot{Settings: core.ToolSettings{NoBreakthroughPush: !sharing}}}}
	names := []string{"取证手", "密码手", "流量手", "杂项手"}
	var ms []*member
	tr := &teamRun{rs: rs, leader: seat{info: core.TeamAgent{ID: "leader", Name: "队长"}}, byName: map[string]*member{}, notes: map[string]core.Note{}}
	for i, n := range names {
		m := &member{id: "member-" + string(rune('1'+i)), name: n, inbox: make(chan inboxMsg, 8)}
		ms = append(ms, m)
		tr.members = append(tr.members, m)
		tr.byName[n] = m
	}
	goals := []string{"入侵调查", "入侵调查", "入侵调查", "别的"}
	for i, m := range ms {
		it := &core.BacklogItem{ID: "b" + string(rune('1'+i)), Title: "角度", Task: "x", Goal: goals[i], State: core.BacklogActive, Holder: m.id}
		tr.backlog = append(tr.backlog, it)
		m.busy, m.item = true, it.ID
	}
	return tr, ms
}

// callAs is callTool with the calling agent set, as the runner does.
func callAs(t *testing.T, ts []tools.Tool, name, agentID string, in any) (string, error) {
	t.Helper()
	for _, tl := range ts {
		if tl.Spec().Name == name {
			raw, _ := json.Marshal(in)
			return tl.Call(context.Background(), tools.Env{AgentID: agentID}, raw)
		}
	}
	t.Fatalf("no tool %s", name)
	return "", nil
}

func mailOf(m *member) string {
	var b strings.Builder
	for _, x := range m.takeMail() {
		b.WriteString(x.Text + "\n")
	}
	return b.String()
}

// A breakthrough reaches the teammates on the same goal at once, marked
// unverified, and nobody on another goal; it needs evidence; a refutation
// goes back to everyone who got it.
func TestBreakthroughPushAndRefute(t *testing.T) {
	tr, ms := goalTeam(t, true)
	ctx := context.Background()
	mt := tr.memberTools(ms[0].id)
	if _, err := callAs(t, mt, "note_add", ms[0].id, map[string]any{"content": "内存里有攻击者密码 Zq7…", "breakthrough": true}); err == nil ||
		!strings.Contains(err.Error(), "needs evidence") {
		t.Fatalf("no evidence: %v", err)
	}
	fs := &fakeSandbox{files: map[string]string{"run-bt/nas/mem/strings.txt": "pass=Zq7"}}
	withSandbox(tr.rs.r, fs)
	tr.rs.r.files = fs
	tr.rs.sandboxOn = true
	out, err := callAs(t, mt, "note_add", ms[0].id, map[string]any{"content": "内存里有攻击者密码 Zq7…", "breakthrough": true, "evidence": []string{"/nas/mem/strings.txt"}})
	if err != nil || !strings.Contains(out, "已作为突破推给") {
		t.Fatalf("post: %s %v", out, err)
	}
	for i, want := range []bool{false, true, true, false} {
		got := strings.Contains(mailOf(ms[i]), "【队友突破·未核实】n1（取证手）")
		if got != want {
			t.Errorf("%s got the push: %v, want %v", ms[i].name, got, want)
		}
	}
	if n := tr.notes[tr.breakthroughs[0].NoteID]; !strings.Contains(strings.Join(n.Tags, ","), breakthroughTag) {
		t.Fatalf("tagged: %v", n.Tags)
	}
	// The author cannot check its own; a teammate refutes it.
	if _, err := callAs(t, mt, "note_check", ms[0].id, map[string]any{"note": "n1", "result": "confirmed", "reason": "x"}); err == nil {
		t.Fatal("the author checks its own")
	}
	out, err = callAs(t, tr.memberTools(ms[1].id), "note_check", ms[1].id, map[string]any{"note": "n1", "result": "refuted", "reason": "这个密码打不开压缩包"})
	if err != nil || !strings.Contains(out, "撤回通知已发给收到过它的 2 人") {
		t.Fatalf("refute: %s %v", out, err)
	}
	if !strings.Contains(mailOf(ms[2]), "【撤回】突破 n1 被 密码手 推翻") || !strings.Contains(mailOf(ms[0]), "【撤回】") || mailOf(ms[3]) != "" {
		t.Fatal("the retraction goes to those who got it and the author only")
	}
	if tr.notes[tr.breakthroughs[0].NoteID].Status != core.NoteDisputed || tr.breakthroughs[0].Status != "refuted" {
		t.Fatalf("marked: %s %s", tr.notes[tr.breakthroughs[0].NoteID].Status, tr.breakthroughs[0].Status)
	}
	// The next attempt on the goal is told it is refuted.
	tr.mu.Lock()
	lines := tr.breakthroughLines("入侵调查")
	tr.mu.Unlock()
	if !strings.Contains(lines, "n1 已被推翻，别用") {
		t.Fatalf("handover: %s", lines)
	}
	_ = ctx
}

// At most three pushes per member in ten minutes; the rest go with the next.
func TestBreakthroughPushLimit(t *testing.T) {
	tr, ms := goalTeam(t, true)
	for i := 0; i < 5; i++ {
		tr.push(ms[1], "第"+string(rune('1'+i))+"条", true)
	}
	got := mailOf(ms[1])
	if strings.Count(got, "条") != 3 || strings.Contains(got, "第4条") {
		t.Fatalf("three delivered: %q", got)
	}
	ms[1].pushTimes = nil // the window passed
	tr.push(ms[1], "第6条", true)
	if got := mailOf(ms[1]); !strings.Contains(got, "第6条") || !strings.Contains(got, "之前没来得及送的：第4条；第5条") {
		t.Fatalf("held ones come along: %q", got)
	}
}

// Switched off (a comparison run): no tools, no tag, no push.
func TestBreakthroughOff(t *testing.T) {
	tr, ms := goalTeam(t, false)
	fs := &fakeSandbox{files: map[string]string{"run-bt/nas/a.txt": "x"}}
	withSandbox(tr.rs.r, fs)
	tr.rs.r.files = fs
	tr.rs.sandboxOn = true
	mt := tr.memberTools(ms[0].id)
	for _, tl := range mt {
		if tl.Spec().Name == "note_check" {
			t.Fatal("note_check offered while off")
		}
	}
	out, err := callAs(t, mt, "note_add", ms[0].id, map[string]any{"content": "密码", "breakthrough": true, "evidence": []string{"/nas/a.txt"}})
	if err != nil || strings.Contains(out, "突破") || mailOf(ms[1]) != "" || len(tr.breakthroughs) != 0 {
		t.Fatalf("off: %s %v", out, err)
	}
	if breakthroughLine(false, false) != "" {
		t.Fatal("no prompt line while off")
	}
}

// The leader can tell members now, within its limit.
func TestNotifyMembers(t *testing.T) {
	tr, ms := goalTeam(t, true)
	lt := tr.leaderTools()
	if _, err := callTool(t, lt, "notify_members", map[string]any{"members": []string{"杂项手"}, "text": "看 n1"}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(mailOf(ms[3]), "【队长】看 n1") {
		t.Fatal("delivered")
	}
	if _, err := callTool(t, lt, "notify_members", map[string]any{"members": []string{"谁"}, "text": "x"}); err == nil {
		t.Fatal("unknown member")
	}
	for i := 0; i < 9; i++ {
		_, _ = callTool(t, lt, "notify_members", map[string]any{"members": []string{"密码手"}, "text": "x"})
	}
	if _, err := callTool(t, lt, "notify_members", map[string]any{"members": []string{"密码手"}, "text": "x"}); err == nil {
		t.Fatal("limit")
	}
}
