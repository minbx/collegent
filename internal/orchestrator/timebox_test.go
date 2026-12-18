package orchestrator

import (
	"strings"
	"testing"
	"time"
)

// A member spent 63 minutes on one challenge under a 25-minute rule it had
// no way to keep: it did not know how long it had been on the task.
func TestTaskTimeBox(t *testing.T) {
	m := &member{name: "侦察手"}
	if c := m.taskClock(true); c != "" {
		t.Fatalf("no task, no task clock: %q", c)
	}
	m.taskStart, m.taskLimit = time.Now().Add(-11*time.Minute), 20
	if c := m.taskClock(false); c != "" {
		t.Fatalf("within the limit it only rides along with the run clock: %q", c)
	}
	if c := m.taskClock(true); c != "【这个任务已用 11 分钟，时限 20 分钟】" {
		t.Fatalf("with the run clock: %q", c)
	}
	m.taskStart = time.Now().Add(-21 * time.Minute)
	if c := m.taskClock(false); !strings.Contains(c, "时限到：这个任务已用 21 分钟，队长给的时限是 20 分钟") {
		t.Fatalf("limit up, said at once: %q", c)
	}
	if c := m.taskClock(false); c != "" {
		t.Fatalf("said once: %q", c)
	}

	tr := &teamRun{members: []*member{m, {name: "空闲的"}}}
	busy := tr.onTasks()
	if len(busy) != 1 || busy[0]["member"] != "侦察手" || busy[0]["minutes_on_task"] != 21 || busy[0]["time_limit_minutes"] != 20 {
		t.Fatalf("the leader sees who is on what for how long: %v", busy)
	}
}
