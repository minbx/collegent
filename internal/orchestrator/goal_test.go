package orchestrator

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/eventbus"
)

// A leader 18 minutes into a 30-minute run reckoned it had used about 29 and
// handed in early: the clock line tells it, once a minute.
func TestRunClock(t *testing.T) {
	r := newTestRunner(newMemStore(), eventbus.New())
	if c := r.runClock(&runState{r: r, id: "run-1"}); c != nil {
		t.Fatal("a run not launched has no clock")
	}
	rs := &runState{r: r, id: "run-1", timeout: 30 * time.Minute, launched: time.Now().Add(-18*time.Minute - time.Second)}
	clock := r.runClock(rs)
	if l := clock(); !strings.Contains(l, "已用 18 分钟，平台上限 30 分钟，还剩约 12 分钟") {
		t.Fatalf("first line: %q", l)
	}
	if l := clock(); l != "" {
		t.Fatalf("the same minute again: %q", l)
	}
}

func TestGoalOf(t *testing.T) {
	r := newTestRunner(newMemStore(), eventbus.New())
	r.runTimeout, r.limits = time.Hour, nil
	m := &ChatManager{r: r}
	if _, err := m.goalOf(nil, true, "", 0); err == nil || !strings.Contains(err.Error(), "acceptance is required") {
		t.Fatalf("no criteria: %v", err)
	}
	if _, err := m.goalOf([]string{"a"}, false, " ", 0); err == nil || !strings.Contains(err.Error(), "acceptance_why") {
		t.Fatalf("drafted without a reason: %v", err)
	}
	if _, err := m.goalOf([]string{"a"}, true, "", 3); err == nil {
		t.Fatal("a budget under 5 minutes should be refused")
	}
	g, err := m.goalOf([]string{" a ", ""}, true, "", 15)
	if err != nil || g.by != "user" || g.budget != 15 || len(g.acceptance) != 1 {
		t.Fatalf("user's: %+v %v", g, err)
	}
	// A budget at the platform's limit is the limit: no budget of its own.
	_, _, limit := r.runLimits()
	lim := int(limit.Minutes())
	if g, err := m.goalOf([]string{"a"}, true, "", lim); err != nil || g.budget != 0 {
		t.Fatalf("at the limit: %+v %v", g, err)
	}
	// Over it, the dispatch is refused with the real figure, so the user is
	// not promised hours the run does not have (a 240-minute budget was
	// dropped silently and the run stopped at 30).
	if _, err := m.goalOf([]string{"a"}, true, "", lim+1); err == nil || !strings.Contains(err.Error(), fmt.Sprintf("limit of %d minutes", lim)) {
		t.Fatalf("over the limit: %v", err)
	}

	explicit := gate{action: "start_run", title: "派出团队「红队」", detail: "调研", explicit: true}
	if got := g.gate(explicit); got.always || got.title != explicit.title || !strings.Contains(got.detail, "验收标准：\n1. a") || !strings.Contains(got.detail, "投入上限：约 15 分钟") {
		t.Fatalf("user's criteria need no confirmation: %+v", got)
	}
	d, _ := m.goalOf([]string{"a"}, false, "因为要比较", 0)
	got := d.gate(explicit)
	if !got.always || !strings.HasPrefix(got.title, "请确认验收标准：") || !strings.Contains(got.detail, "为什么这样定：因为要比较") || strings.Contains(got.detail, "投入上限") {
		t.Fatalf("drafted criteria are always confirmed: %+v", got)
	}
}

func TestGoalLines(t *testing.T) {
	rs := &runState{maxTurns: 20, leaderMaxTurns: 60, timeout: 30 * time.Minute}
	with := core.Mission{Acceptance: []string{"测试全过"}, BudgetMinutes: 10}
	if l := leaderGoal(with, rs); !strings.Contains(l, "验收标准（全部达到才算完成）") || !strings.Contains(l, "约 10 分钟（平台的硬上限是 30 分钟、你 60 轮）") || strings.Contains(l, "set_acceptance") {
		t.Fatalf("leader, with criteria: %s", l)
	}
	if l := leaderGoal(core.Mission{}, rs); !strings.Contains(l, "先用 set_acceptance") || !strings.Contains(l, "最多 30 分钟、你 60 轮") {
		t.Fatalf("leader, without: %s", l)
	}
	if l := soloGoal(with, rs); !strings.Contains(l, "最终回答的末尾逐条说明") || !strings.Contains(l, "你 20 轮") {
		t.Fatalf("solo, with: %s", l)
	}
	if l := soloGoal(core.Mission{}, rs); !strings.Contains(l, "动手前先写下你自己的完成标准") {
		t.Fatalf("solo, without: %s", l)
	}
}

func TestTeamSetsOwnAcceptance(t *testing.T) {
	st := newMemStore()
	r := newTestRunner(st, eventbus.New())
	tr := &teamRun{rs: &runState{r: r, id: "run-1"}, leader: seat{info: core.TeamAgent{ID: "leader"}}}
	if !tr.needsOwnAcceptance() {
		t.Fatal("a task without criteria needs the team's own")
	}
	if _, err := tr.setOwnAcceptance(t.Context(), nil); err == nil {
		t.Fatal("empty criteria")
	}
	if _, err := tr.setOwnAcceptance(t.Context(), []string{"报告列出三种方案"}); err != nil {
		t.Fatal(err)
	}
	if tr.needsOwnAcceptance() || tr.rs.mission.AcceptanceBy != "team" || len(tr.acceptance()) != 1 {
		t.Fatalf("set: %+v", tr.rs.mission)
	}
	if _, err := tr.setOwnAcceptance(t.Context(), []string{"别的"}); err == nil {
		t.Fatal("criteria already set must not be replaced")
	}
	reviewer := &teamRun{rs: &runState{r: r, stage: core.StageReview}}
	if reviewer.needsOwnAcceptance() {
		t.Fatal("reviewers judge others' work and set none of their own")
	}
}

// Before the platform's time limit, the leader is told to hand in what it
// has: at the limit the run stops where it is and an unsent report is lost.
func TestDeadlineWarnsTheLeaderBeforeTheLimit(t *testing.T) {
	for limit, want := range map[time.Duration]time.Duration{
		30 * time.Minute: 5 * time.Minute, 6 * time.Minute: 2 * time.Minute, 2 * time.Hour: 8 * time.Minute,
	} {
		if got := deadlineMargin(limit); got != want {
			t.Errorf("margin for %s: %s, want %s", limit, got, want)
		}
	}
	r := newTestRunner(newMemStore(), eventbus.New())
	if stop := r.startDeadlineTimer("run-short", &runState{r: r, id: "run-short", timeout: 3 * time.Minute}); stop == nil {
		t.Fatal("a stop func, even when no warning fits")
	}

	tr := &teamRun{rs: &runState{r: r, id: "run-d", timeout: 30 * time.Minute}, leader: seat{info: core.TeamAgent{ID: "leader"}}, leaderInbox: make(chan inboxMsg, 4)}
	r.mu.Lock()
	if r.live == nil {
		r.live = map[string]*teamRun{}
	}
	r.live["run-d"] = tr
	r.mu.Unlock()
	r.remindToWrapUp("run-d", "【平台提醒：离平台的时间上限（30 分钟）只剩约 5 分钟】")
	select {
	case m := <-tr.leaderInbox:
		if m.Kind != core.MsgSystem || !strings.Contains(m.Text, "只剩约 5 分钟") || !strings.Contains(m.Text, "submit_report") {
			t.Fatalf("reminder: %+v", m)
		}
	case <-time.After(time.Second):
		t.Fatal("the leader got no reminder")
	}
}
