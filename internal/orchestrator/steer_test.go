package orchestrator

import (
	"fmt"
	"strings"
	"testing"

	"github.com/minbx/collegent/internal/eventbus"
)

// TestSteerRunUnknownRunIsOver keeps the old wording for a run that is gone.
func TestSteerRunUnknownRunIsOver(t *testing.T) {
	r := New(Options{Store: newMemStore(), Bus: eventbus.New(), Endpoints: testEndpoints})
	err := r.SteerRun("run-gone", "换个方向")
	if err == nil || !strings.Contains(err.Error(), "已经结束") {
		t.Fatalf("want the ended error, got %v", err)
	}
}

// TestSteerRunRunningWithoutReceiver covers a run that is still going but has
// no team and no solo inbox: it must say so, not claim the run has ended.
func TestSteerRunRunningWithoutReceiver(t *testing.T) {
	r := New(Options{Store: newMemStore(), Bus: eventbus.New(), Endpoints: testEndpoints})
	r.mu.Lock()
	r.cancels["run-busy"] = func(error) {}
	r.mu.Unlock()
	t.Cleanup(func() {
		r.mu.Lock()
		delete(r.cancels, "run-busy")
		r.mu.Unlock()
	})
	err := r.SteerRun("run-busy", "换个方向")
	if err == nil || !strings.Contains(err.Error(), "还在运行") || strings.Contains(err.Error(), "已经结束") {
		t.Fatalf("want the still-running error, got %v", err)
	}
}

// TestSoloInboxTakesSteer checks the solo channel end to end: SteerRun puts
// the message in the run's inbox, the agent's mail hook drains it without
// blocking, and a full inbox is refused instead of blocking the caller.
func TestSoloInboxTakesSteer(t *testing.T) {
	r := New(Options{Store: newMemStore(), Bus: eventbus.New(), Endpoints: testEndpoints})
	rs := &runState{id: "run-solo", r: r}
	in := r.registerSoloInbox(rs.id, rs, "researcher")
	defer r.dropSoloInbox(rs.id)

	if err := r.SteerRun(rs.id, "改查 BSC 上的池子"); err != nil {
		t.Fatalf("steer a solo run: %v", err)
	}
	got := in.take()
	if !strings.Contains(got, "改查 BSC 上的池子") || !strings.Contains(got, "主智能体调整要求") {
		t.Fatalf("inbox got %q", got)
	}
	if rest := in.take(); rest != "" {
		t.Fatalf("inbox was not drained: %q", rest)
	}

	for i := 0; i < soloInboxSize; i++ {
		if err := r.SteerRun(rs.id, fmt.Sprintf("第 %d 条", i)); err != nil {
			t.Fatalf("fill the inbox (%d): %v", i, err)
		}
	}
	if err := r.SteerRun(rs.id, "装不下了"); err == nil || !strings.Contains(err.Error(), "消息箱已满") {
		t.Fatalf("want the full-inbox error, got %v", err)
	}
}

// TestSteerReachesEveryMember: a steer goes to the leader's inbox (for the
// read receipt), to the leader's next tool results and to every member's mail
// at once, so a busy member does not keep going the old way until the leader
// next calls wait_for_messages.
func TestSteerReachesEveryMember(t *testing.T) {
	r := New(Options{Store: newMemStore(), Bus: eventbus.New(), Endpoints: testEndpoints})
	rs := &runState{id: "run-team", r: r}
	tr := &teamRun{rs: rs, leaderInbox: make(chan inboxMsg, 4)}
	for _, id := range []string{"member-1", "member-2"} {
		tr.members = append(tr.members, &member{id: id, name: id, inbox: make(chan inboxMsg, 4)})
	}
	r.setLiveTeam(rs.id, tr)
	defer r.setLiveTeam(rs.id, nil)

	if err := r.SteerRun(rs.id, "不要搜题解"); err != nil {
		t.Fatal(err)
	}
	for _, m := range tr.members {
		if got := formatMail(m.takeMail()); !strings.Contains(got, "不要搜题解") || !strings.Contains(got, "主智能体") {
			t.Fatalf("%s mail: %q", m.id, got)
		}
		if len(m.inbox) != 0 {
			t.Fatalf("%s was woken; an idle member sees the steer with its next task", m.id)
		}
	}
	if news := tr.takeSteerNews(); !strings.Contains(news, "不要搜题解") || !strings.Contains(news, "全体队员") {
		t.Fatalf("leader news: %q", news)
	}
	if again := tr.takeSteerNews(); again != "" {
		t.Fatalf("shown twice: %q", again)
	}
	if msg := <-tr.leaderInbox; !strings.Contains(msg.Text, "不要搜题解") {
		t.Fatalf("leader inbox: %+v", msg)
	}
}
