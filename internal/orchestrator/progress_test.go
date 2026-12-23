package orchestrator

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/minbx/collegent/internal/core"
)

// called builds a tool.called event; resulted builds the matching result.
func called(id, name string, input map[string]any) core.Event {
	raw, _ := json.Marshal(input)
	p, _ := json.Marshal(core.ToolCalledPayload{CallID: id, Name: name, Input: raw})
	return core.Event{Type: core.EvToolCalled, Payload: p}
}

func resulted(id, content string, isErr bool) core.Event {
	p, _ := json.Marshal(core.ToolResultPayload{CallID: id, Content: content, IsError: isErr})
	return core.Event{Type: core.EvToolResult, Payload: p}
}

func command(exit int) string {
	raw, _ := json.Marshal(map[string]any{"exit_code": exit, "stdout": "ok", "stderr": ""})
	return string(raw)
}

// A run out of turns: it read a file, ran typecheck, searched, wrote a report,
// then failed a test run and was cut off inside another command. The snapshot
// must say all of that, in words a person reads, from the events alone.
func TestBuildProgressSnapshotFromEvents(t *testing.T) {
	events := []core.Event{
		{Type: core.EvAgentStarted},
		called("c1", "sandbox_read_file", map[string]any{"path": "/workspace/notes.md"}),
		resulted("c1", "# notes", false),
		called("c2", "sandbox_run", map[string]any{"command": "cd web; npm run typecheck"}),
		resulted("c2", command(0), false),
		called("c3", "web_search", map[string]any{"query": "goose migration versions"}),
		resulted("c3", `{"results":[]}`, false),
		called("c4", "sandbox_write_file", map[string]any{"path": "/nas/report.md", "content": "…"}),
		resulted("c4", "已写入 /nas/report.md", false),
		called("c4b", "sandbox_write_file", map[string]any{"path": "/workspace/analysis.py", "content": "print(1)"}),
		resulted("c4b", "已写入 /workspace/analysis.py", false),
		called("c5", "sandbox_run", map[string]any{"command": "pytest -q"}),
		resulted("c5", command(1), false),
		called("c6", "sandbox_run", map[string]any{"command": "python3 analyze.py"}),
		// c6 never returned: the run was cut off inside it.
	}
	got := buildProgressSnapshot(ProgressInput{traits: sandboxTraits,
		Status: core.RunExhausted, Error: "reached the 30m0s time limit", Turns: 50,
		InterruptedAt: time.Date(2026, 11, 15, 10, 0, 0, 0, time.UTC),
		Events:        events,
		Files:         []string{"nas/report.md", "agents/member-1/scratch.py"},
	})

	if !got.Assembled {
		t.Fatal("a run with tool calls must be assembled")
	}
	if got.TurnsUsed != 50 || got.Status != core.RunExhausted {
		t.Errorf("status/turns: %+v", got)
	}
	for _, want := range []string{"读了 notes.md", "运行 cd web; npm run typecheck（通过）", "写了 report.md", "搜索「goose migration versions」"} {
		if !contains(got.Done, want) {
			t.Errorf("done lacks %q: %v", want, got.Done)
		}
	}
	if contains(got.Done, "运行 pytest -q（通过）") {
		t.Errorf("a command that exited non-zero must not be listed as done: %v", got.Done)
	}
	if len(got.InProgress) != 1 || !strings.Contains(got.InProgress[0], "python3 analyze.py") {
		t.Errorf("in_progress should name the call that never returned: %v", got.InProgress)
	}
	if len(got.Blocked) < 2 {
		t.Errorf("blocked should carry the run's error and the failed command: %v", got.Blocked)
	} else {
		if !strings.Contains(got.Blocked[0], "time limit") {
			t.Errorf("blocked[0] should be the run's error: %v", got.Blocked)
		}
		if !strings.Contains(got.Blocked[1], "pytest -q") || !strings.Contains(got.Blocked[1], "退出码 1") {
			t.Errorf("blocked[1] should name the failed command and its exit code: %v", got.Blocked)
		}
	}
	// The NAS file comes first (it is what the team delivers); a file written
	// in the sandbox appears even though no listing mentions it.
	if len(got.Artifacts) < 3 || got.Artifacts[0] != "nas/report.md" || !contains(got.Artifacts, "analysis.py") ||
		!contains(got.Artifacts, "agents/member-1/scratch.py") {
		t.Errorf("artifacts should be the NAS files plus the files written: %v", got.Artifacts)
	}
	for _, a := range got.Artifacts {
		if strings.HasPrefix(a, "/") {
			t.Errorf("paths are shown without a leading slash: %q", a)
		}
	}
	// The advice points at what the snapshot knows: the last finished action
	// and the failed one. It never invents a plan of its own.
	steps := strings.Join(got.NextSteps, " ")
	if !strings.Contains(steps, "report.md") || !strings.Contains(steps, "pytest -q") {
		t.Errorf("next steps should point at the last finished action and the failure: %v", got.NextSteps)
	}
	if got.Summary == "" || !strings.Contains(got.Summary, "已运行 50 回合") || !strings.Contains(got.Summary, "产出") {
		t.Errorf("summary: %q", got.Summary)
	}
	checkSizes(t, got)
}

// A run cut off before it called any tool (its first turn): the snapshot says
// so instead of guessing, and still records the status and the error.
func TestBuildProgressSnapshotWithoutEvents(t *testing.T) {
	got := buildProgressSnapshot(ProgressInput{traits: sandboxTraits, Status: core.RunFailed, Error: "server restarted while the run was in progress"})
	if got.Assembled {
		t.Error("no tool call means assembled: false")
	}
	if got.Note == "" || len(got.Done) != 0 {
		t.Errorf("a snapshot with nothing to work from must say so: %+v", got)
	}
	if len(got.Blocked) == 0 || !strings.Contains(got.Blocked[0], "server restarted") {
		t.Errorf("blocked should carry the error: %v", got.Blocked)
	}
	if len(got.NextSteps) == 0 {
		t.Error("even then there is a next step: check the files, do not assume")
	}
	checkSizes(t, got)
}

// Volume: a long run repeats itself; the snapshot keeps at most ten lines a
// category, one per distinct action, each at most 120 characters.
func TestBuildProgressSnapshotStaysSmall(t *testing.T) {
	events := []core.Event{}
	for i := 0; i < 40; i++ {
		id := "w" + strings.Repeat("x", i%5) + string(rune('a'+i%26))
		events = append(events,
			called(id, "sandbox_write_file", map[string]any{"path": "/nas/very/deep/path/with/a/long/name/file-" + strings.Repeat("z", 200) + ".md", "content": "…"}),
			resulted(id, "已写入", false),
			called(id+"-r", "sandbox_run", map[string]any{"command": "echo " + strings.Repeat("long ", 100)}),
			resulted(id+"-r", command(0), false),
		)
	}
	got := buildProgressSnapshot(ProgressInput{traits: sandboxTraits, Status: core.RunCancelled, Turns: 400, Events: events,
		Files: []string{"nas/a.md", "nas/b.md", "nas/c.md", "nas/d.md"}})
	checkSizes(t, got)
	if len(got.Done) > maxSnapshotItems {
		t.Errorf("done keeps at most %d actions: got %d", maxSnapshotItems, len(got.Done))
	}
	if len(got.Artifacts) > maxSnapshotItems {
		t.Errorf("artifacts: %d > %d", len(got.Artifacts), maxSnapshotItems)
	}
	// Repeated actions are said once: 40 identical writes cannot fill the list.
	if len(got.Done) > 2 {
		t.Errorf("the same action over and over should be said once: %d lines: %v", len(got.Done), got.Done)
	}
}

// What the agent that carries the run on is told: the done lines, the next
// step, and how to behave; nothing when the run kept no snapshot.
func TestProgressHint(t *testing.T) {
	if progressHint(nil) != "" {
		t.Error("a run without a snapshot adds nothing to the prompt")
	}
	snap := buildProgressSnapshot(ProgressInput{traits: sandboxTraits, Status: core.RunExhausted, Turns: 20,
		Events: []core.Event{called("c1", "sandbox_run", map[string]any{"command": "npm run typecheck"}), resulted("c1", command(0), false)}})
	hint := progressHint(&snap)
	for _, want := range []string{"上次停下的地方", "已完成：", "运行 npm run typecheck（通过）", "下一步建议：", "不要重新摸一遍"} {
		if !strings.Contains(hint, want) {
			t.Errorf("hint lacks %q:\n%s", want, hint)
		}
	}
	if n := len([]rune(hint)); n > snapshotHintChars+2 {
		t.Errorf("hint too long: %d characters", n)
	}
}

// keepsProgress: succeeded (its report says what was done) and refused (there
// is nothing to show) keep none.
func TestKeepsProgress(t *testing.T) {
	for _, s := range []core.RunStatus{core.RunExhausted, core.RunCancelled, core.RunFailed, core.RunPaused} {
		if !keepsProgress(s) {
			t.Errorf("%s should keep a snapshot", s)
		}
	}
	for _, s := range []core.RunStatus{core.RunSucceeded, core.RunRefused, core.RunRunning} {
		if keepsProgress(s) {
			t.Errorf("%s should not keep a snapshot", s)
		}
	}
}

func checkSizes(t *testing.T, p core.ProgressSnapshot) {
	t.Helper()
	groups := map[string][]string{"done": p.Done, "in_progress": p.InProgress, "blocked": p.Blocked,
		"next_steps": p.NextSteps, "artifacts": p.Artifacts}
	for name, items := range groups {
		if len(items) > maxSnapshotItems {
			t.Errorf("%s: %d lines > %d", name, len(items), maxSnapshotItems)
		}
		for _, it := range items {
			if n := len([]rune(it)); n > maxSnapshotChars+1 {
				t.Errorf("%s line too long (%d): %q", name, n, it)
			}
		}
	}
}

func contains(items []string, want string) bool {
	for _, it := range items {
		if it == want {
			return true
		}
	}
	return false
}
