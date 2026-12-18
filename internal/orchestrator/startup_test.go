package orchestrator

import (
	"strings"
	"testing"
	"time"
)

func TestStartupBriefPromptHasTheFacts(t *testing.T) {
	b := StartupBrief{
		StartedAt: time.Date(2026, 11, 15, 21, 30, 0, 0, time.Local),
		Reason:    "restart", Recovered: 2,
		MaxTurns: 30, LeaderMaxTurns: 90, TimeoutMinutes: 60,
		Tools: []string{"start_run", "get_run"},
	}
	p := b.prompt()
	for _, want := range []string{"2026-11-15 21:30:00", "重启", "2 个", "30", "90", "60", "start_run", "get_run"} {
		if !strings.Contains(p, want) {
			t.Fatalf("prompt misses %q:\n%s", want, p)
		}
	}
}

func TestOneLineText(t *testing.T) {
	if got := oneLineText("  平台已重启，\n恢复了 2 个任务。  "); got != "平台已重启， 恢复了 2 个任务。" {
		t.Fatalf("oneLineText = %q", got)
	}
	long := strings.Repeat("长", 300)
	if got := []rune(oneLineText(long)); len(got) != 201 {
		t.Fatalf("long note length = %d", len(got))
	}
}
