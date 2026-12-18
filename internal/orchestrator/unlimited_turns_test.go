package orchestrator

import (
	"strings"
	"testing"
	"time"

	"github.com/minbx/collegent/internal/core"
)

// With the turn limits switched off, runs get NoTurnLimit and are told only
// the time limit; a conversation reply keeps the saved numbers.
func TestUnlimitedTurns(t *testing.T) {
	on := true
	r := New(Options{
		MaxTurns: 20, RunTimeout: 30 * time.Minute,
		Limits:         func() (int, int, time.Duration) { return 20, 60, 30 * time.Minute },
		TurnsUnlimited: func() bool { return on },
	})
	mt, lt, to := r.runLimits()
	if mt != NoTurnLimit || lt != NoTurnLimit || to != 30*time.Minute {
		t.Fatalf("unlimited run: %d %d %v", mt, lt, to)
	}
	if mt, lt, _ := r.savedLimits(); mt != 20 || lt != 60 {
		t.Fatalf("saved limits changed: %d %d", mt, lt)
	}

	rs := &runState{maxTurns: mt, leaderMaxTurns: lt, timeout: to}
	for _, leader := range []bool{true, false} {
		for _, m := range []core.Mission{{}, {BudgetMinutes: 10}} {
			line := budgetLine(m, rs, leader)
			if strings.Contains(line, "轮") || strings.Contains(line, "1073741824") {
				t.Fatalf("an unlimited run is told about turns: %q", line)
			}
			if !strings.Contains(line, "30 分钟") {
				t.Fatalf("the time limit is missing: %q", line)
			}
		}
	}

	on = false
	if mt, lt, _ := r.runLimits(); mt != 20 || lt != 60 {
		t.Fatalf("limited again: %d %d", mt, lt)
	}
	rs = &runState{maxTurns: 20, leaderMaxTurns: 60, timeout: to}
	if line := budgetLine(core.Mission{}, rs, true); !strings.Contains(line, "你 60 轮") {
		t.Fatalf("a limited run lost its turn count: %q", line)
	}
}
