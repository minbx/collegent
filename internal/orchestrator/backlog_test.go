package orchestrator

import (
	"context"
	"strings"
	"testing"

	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/eventbus"
)

func backlogTeam(t *testing.T) (*teamRun, *member, *member) {
	t.Helper()
	r := New(Options{Store: newMemStore(), Bus: eventbus.New(), Endpoints: testEndpoints})
	rs := &runState{id: "run-b", r: r, mission: core.Mission{Acceptance: []string{"每题都试过"}}}
	crypto := &member{id: "member-1", name: "密码手", inbox: make(chan inboxMsg, 8)}
	rev := &member{id: "member-2", name: "逆向手", inbox: make(chan inboxMsg, 8)}
	tr := &teamRun{rs: rs, leader: seat{info: core.TeamAgent{ID: "leader", Name: "队长"}}, members: []*member{crypto, rev},
		byName: map[string]*member{"密码手": crypto, "逆向手": rev}, notes: map[string]core.Note{}}
	return tr, crypto, rev
}

// Run 01a263e9…99d9: five members idle for 40 minutes with 25 workable
// challenges left, because every task went through the leader. Listed once,
// the work goes to whoever is free: highest priority first, a matching
// member preferred, someone who has not tried it before someone who has.
func TestBacklogPull(t *testing.T) {
	tr, crypto, rev := backlogTeam(t)
	lt := tr.leaderTools()
	out, err := callTool(t, lt, "backlog_add", map[string]any{"items": []map[string]any{
		{"title": "#3 rsa", "task": "解第 3 题", "category": "密码", "priority": 3, "time_limit_minutes": 20},
		{"title": "#7 crackme", "task": "解第 7 题", "category": "逆向", "priority": 3},
		{"title": "#9 warmup", "task": "解第 9 题", "priority": 5},
	}})
	if err != nil || !strings.Contains(out, "b1、b2、b3") {
		t.Fatalf("add: %s %v", out, err)
	}
	// Both members were idle: each was woken to look at the list.
	if len(crypto.inbox) != 1 || len(rev.inbox) != 1 || (<-crypto.inbox).Kind != pullKind {
		t.Fatal("idle members are woken")
	}
	<-rev.inbox
	crypto.pullQueued, rev.pullQueued = false, false

	task, ok := tr.pull(rev)
	if !ok || task.ItemID != "b3" || !task.Fresh {
		t.Fatalf("highest priority first: %+v", task)
	}
	task, ok = tr.pull(rev)
	if !ok || task.ItemID != "b2" || !strings.Contains(task.Text, "【待办 b2：#7 crackme】第 1 次尝试") {
		t.Fatalf("then the member's own kind: %+v", task)
	}
	task, ok = tr.pull(crypto)
	if !ok || task.ItemID != "b1" || task.TimeLimit != 20 || !strings.Contains(task.Text, "item_result") {
		t.Fatalf("crypto takes b1: %+v", task)
	}
	if _, ok := tr.pull(crypto); ok {
		t.Fatal("nothing ready is left")
	}
	if tr.pending != 3 {
		t.Fatalf("pending %d", tr.pending)
	}
	// A member with a task from the leader does that first.
	tr.backlog[0].State = core.BacklogReady
	crypto.queue = []inboxMsg{{TaskID: "t1"}}
	if _, ok := tr.pull(crypto); ok {
		t.Fatal("the leader's own task comes first")
	}
}

// An attempt comes back in fixed fields; a second one without a result
// blocks the item for the leader (Magentic-One replans after stalls), and
// the next attempt goes to someone else with the failed paths marked.
func TestItemResultFlow(t *testing.T) {
	tr, crypto, rev := backlogTeam(t)
	lt := tr.leaderTools()
	if _, err := callTool(t, lt, "backlog_add", map[string]any{"items": []map[string]any{{"title": "#4 yippee", "task": "解第 4 题"}}}); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	task, _ := tr.pull(crypto)
	crypto.item = task.ItemID
	mt := tr.memberTools(crypto.id)
	if _, err := callTool(t, mt, "item_result", map[string]any{"outcome": "stuck", "result": strings.Repeat("长", 500),
		"tried": []string{"反搜图片", "EXIF GPS"}, "next": "看海岬轮廓", "files": []string{"/nas/4/notes.md"}}); err != nil {
		t.Fatal(err)
	}
	digest := tr.finishItem(ctx, crypto, task, outcome{text: "写了一大段"}, nil, &trail{})
	for _, want := range []string{"【待办 b1「#4 yippee」· 密码手 · 第 1 次 · 卡住】 → 放回清单", "试过没成：反搜图片；EXIF GPS", "建议下一步：看海岬轮廓", "【平台回执】命令 0 条"} {
		if !strings.Contains(digest, want) {
			t.Fatalf("digest lacks %q:\n%s", want, digest)
		}
	}
	if n := len([]rune(tr.backlog[0].Attempts[0].Result)); n != itemResultRunes {
		t.Fatalf("result clipped to %d, got %d", itemResultRunes, n)
	}
	// Fresh eyes: the member who tried it is not first in line when another is free.
	task, ok := tr.pull(rev)
	if !ok || !strings.Contains(task.Text, "试过没成：反搜图片") || !strings.Contains(task.Text, "第 2 次尝试") {
		t.Fatalf("second attempt: %+v", task)
	}
	rev.item = task.ItemID
	digest = tr.finishItem(ctx, rev, task, outcome{text: "没找到"}, nil, nil)
	if !strings.Contains(digest, "（没有调用 item_result）没找到") || !strings.Contains(digest, "已试 2 次没有结果，标为受阻") {
		t.Fatalf("second: %s", digest)
	}
	if tr.backlog[0].State != core.BacklogBlocked {
		t.Fatalf("state %s", tr.backlog[0].State)
	}
	if _, ok := tr.pull(crypto); ok {
		t.Fatal("a blocked item is not handed out")
	}
	// The leader puts it back with a new lead; it is shown to the next one.
	if out, err := callTool(t, lt, "backlog_update", map[string]any{"ids": []string{"b1"}, "state": "ready", "note": "试试 beachsafe 的海滩照片"}); err != nil || !strings.Contains(out, "待领") {
		t.Fatalf("update: %s %v", out, err)
	}
	task, _ = tr.pull(crypto)
	if !strings.Contains(task.Text, "队长补充：\n- 试试 beachsafe 的海滩照片") {
		t.Fatalf("note: %s", task.Text)
	}
	crypto.item = task.ItemID
	if _, err := callTool(t, mt, "item_result", map[string]any{"outcome": "done", "result": "交了 flag，靶场判定 Correct"}); err != nil {
		t.Fatal(err)
	}
	tr.finishItem(ctx, crypto, task, outcome{}, nil, nil)
	if tr.backlog[0].State != core.BacklogDone {
		t.Fatalf("done: %s", tr.backlog[0].State)
	}
	list, _ := callTool(t, lt, "backlog_list", map[string]any{})
	if !strings.Contains(list, "b1 [完成] P3 #4 yippee · 已试 3 次，上次 密码手 完成") {
		t.Fatalf("list: %s", list)
	}
	if _, err := callTool(t, mt, "item_result", map[string]any{"outcome": "done", "result": "x"}); err == nil {
		t.Fatal("no item in hand: item_result is refused")
	}
}

// Ready items count as work out: the first report is sent back.
func TestReportWithBacklogLeft(t *testing.T) {
	tr, _, _ := backlogTeam(t)
	if _, err := callTool(t, tr.leaderTools(), "backlog_add", map[string]any{"items": []map[string]any{{"title": "#5", "task": "解第 5 题"}}}); err != nil {
		t.Fatal(err)
	}
	if msg := tr.unfinishedWork(); !strings.Contains(msg, "待办清单上还有 1 个") {
		t.Fatalf("first: %q", msg)
	}
	if msg := tr.unfinishedWork(); msg != "" {
		t.Fatalf("second goes through: %q", msg)
	}
}

// A resumed run gets its backlog back; an item cut off mid-attempt is ready.
func TestBacklogRestore(t *testing.T) {
	tr, _, _ := backlogTeam(t)
	tr.restoreBacklog([]core.BacklogItem{
		{ID: "b4", Title: "x", Task: "x", State: core.BacklogActive, Holder: "member-1"},
		{ID: "b9", Title: "y", Task: "y", State: core.BacklogDone},
	})
	if tr.backlog[0].State != core.BacklogReady || tr.backlog[0].Holder != "" || tr.itemSeq != 9 {
		t.Fatalf("restored: %+v seq %d", *tr.backlog[0], tr.itemSeq)
	}
}

func TestCategoryMatch(t *testing.T) {
	for _, c := range []struct {
		cat, name string
		want      bool
	}{{"密码", "密码手", true}, {"逆向", "密码手", false}, {"web", "WEB手", true}, {"", "密码手", false}, {"取证", "取证员", true}} {
		if got := matches(c.cat, c.name); got != c.want {
			t.Errorf("matches(%q, %q) = %v", c.cat, c.name, got)
		}
	}
}
