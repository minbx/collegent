package orchestrator

import (
	"strings"
	"testing"

	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/eventbus"
)

// Run 01a250a5…ad4e: the leader queued all 22 OSINT challenges on one member
// and could not move them when the others ran out of work. Queued tasks now
// have ids and can be taken back, and the member skips a withdrawn one.
func TestWithdrawQueuedTask(t *testing.T) {
	r := New(Options{Store: newMemStore(), Bus: eventbus.New(), Endpoints: testEndpoints})
	rs := &runState{id: "run-w", r: r, mission: core.Mission{Acceptance: []string{"每题都试过"}}}
	a := &member{id: "member-1", name: "侦察手", inbox: make(chan inboxMsg, 8)}
	b := &member{id: "member-2", name: "密码手", inbox: make(chan inboxMsg, 8)}
	tr := &teamRun{rs: rs, leader: seat{info: core.TeamAgent{ID: "leader", Name: "队长"}}, members: []*member{a, b},
		byName: map[string]*member{"侦察手": a, "密码手": b}, notes: map[string]core.Note{}}
	lt := tr.leaderTools()
	for _, task := range []string{"题 3", "题 5", "题 8"} {
		if _, err := callTool(t, lt, "assign_task", map[string]any{"member": "侦察手", "task": task}); err != nil {
			t.Fatal(err)
		}
	}
	if tr.pending != 3 {
		t.Fatalf("pending %d", tr.pending)
	}
	q, _ := callTool(t, lt, "list_queue", map[string]any{})
	if !strings.Contains(q, "侦察手：空闲，排队 3 个") || !strings.Contains(q, "t2 题 5") || !strings.Contains(q, "密码手：空闲，排队 0 个") {
		t.Fatalf("queue: %s", q)
	}
	out, _ := callTool(t, lt, "withdraw_tasks", map[string]any{"task_ids": []string{"t2", "t9"}})
	if !strings.Contains(out, "已从 侦察手 撤回 t2，原文：\n题 5") || !strings.Contains(out, "没有撤回") || !strings.Contains(out, "t9") {
		t.Fatalf("withdraw: %s", out)
	}
	if tr.pending != 2 {
		t.Fatalf("a withdrawn task is not waited for: pending %d", tr.pending)
	}
	// The member's loop: t1 starts, t2 is skipped, t3 starts.
	var started []string
	for len(a.inbox) > 0 {
		task := <-a.inbox
		if a.startNext(task) {
			started = append(started, task.TaskID)
		}
	}
	if strings.Join(started, ",") != "t1,t3" {
		t.Fatalf("started %v", started)
	}
	if _, w := a.queued(); len(w) != 0 || len(a.withdrawn) != 0 {
		t.Fatalf("nothing left behind: %v %v", w, a.withdrawn)
	}
	if out, _ := callTool(t, lt, "withdraw_tasks", map[string]any{"task_ids": []string{"t1"}}); !strings.Contains(out, "没有撤回") {
		t.Fatalf("a started task cannot be withdrawn: %s", out)
	}
}
