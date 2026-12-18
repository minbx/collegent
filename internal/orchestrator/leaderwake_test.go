package orchestrator

import (
	"context"
	"strings"
	"testing"
	"time"
)

// waitAsync starts the leader's wait_for_messages and returns its result channel.
func waitAsync(ctx context.Context, tr *teamRun) chan string {
	done := make(chan string, 1)
	go func() {
		out, _ := tr.wait(ctx, waitInput{TimeoutSeconds: 30})
		done <- out
	}()
	return done
}

// waitBlocked waits until the leader is marked as waiting.
func waitBlocked(t *testing.T, tr *teamRun) {
	t.Helper()
	for i := 0; i < 200; i++ {
		tr.mu.Lock()
		on := tr.leaderWaiting
		tr.mu.Unlock()
		if on {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("the leader never started waiting")
}

// Members' messages to each other wake a waiting leader, at most once a
// minute; a breakthrough wakes it every time; a nudge while it is not waiting
// does not end its next wait.
func TestLeaderWake(t *testing.T) {
	tr, ms := goalTeam(t, true)
	tr.leaderWake = make(chan struct{}, 1)
	tr.pending = 1
	mt := tr.memberTools(ms[1].id)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	done := waitAsync(ctx, tr)
	waitBlocked(t, tr)
	_, _ = callAs(t, mt, "send_message", ms[1].id, map[string]any{"to": "流量手", "text": "a"})
	select {
	case out := <-done:
		if !strings.Contains(out, "队员有新进展") {
			t.Fatalf("woken by chat: %s", out)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("chat did not wake the leader")
	}
	_ = tr.takeChatNews()

	// Within the minute, chat does not wake it again; a breakthrough does.
	done = waitAsync(ctx, tr)
	waitBlocked(t, tr)
	_, _ = callAs(t, mt, "send_message", ms[1].id, map[string]any{"to": "流量手", "text": "b"})
	select {
	case out := <-done:
		t.Fatalf("woken again so soon: %s", out)
	case <-time.After(300 * time.Millisecond):
	}
	tr.nudgeLeader(false)
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("a breakthrough did not wake the leader")
	}

	// A nudge while the leader is busy is not left over for its next wait.
	tr.leaderChatWake = time.Time{}
	tr.nudgeLeader(false)
	tr.nudgeLeader(true)
	done = waitAsync(ctx, tr)
	waitBlocked(t, tr)
	select {
	case out := <-done:
		t.Fatalf("a stale nudge ended the wait: %s", out)
	case <-time.After(300 * time.Millisecond):
	}
	cancel()
	<-done
}

// The leader is told to hand in once every criterion has checkable evidence.
func TestClosingLine(t *testing.T) {
	tr, _ := goalTeam(t, true)
	if g := leaderGoal(tr.rs.mission, tr.rs); !strings.Contains(g, "直接调用 submit_report") {
		t.Fatalf("closing rule missing: %s", g)
	}
}
