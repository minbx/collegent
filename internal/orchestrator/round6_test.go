package orchestrator

import (
	"context"
	"strings"
	"testing"

	"github.com/minbx/collegent/internal/config"
	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/eventbus"
	"github.com/minbx/collegent/internal/toolcfg"
)

// Run 01a250a5…ad4e: the leader, at 300 thousand tokens and not knowing the
// window, ended the run early. Agents now hear the size as it grows.
func TestContextLine(t *testing.T) {
	a := &agent{seat: seat{model: config.Model{ID: "m"}}}
	a.ctxTokens = 30_000
	if l := a.contextLine(); l != "" {
		t.Fatalf("below the first step: %q", l)
	}
	a.ctxTokens = 301_000
	if l := a.contextLine(); !strings.Contains(l, "约 30.1 万 token") || !strings.Contains(l, "不是提前结束任务的理由") {
		t.Fatalf("unknown window: %q", l)
	}
	a.ctxTokens = 320_000
	if l := a.contextLine(); l != "" {
		t.Fatalf("told once per step: %q", l)
	}
	a.seat.model.ContextTokens = 1_000_000
	a.ctxTokens = 360_000
	if l := a.contextLine(); !strings.Contains(l, "上限 100.0 万，还远") {
		t.Fatalf("known window: %q", l)
	}
	a.ctxTokens = 810_000
	if l := a.contextLine(); !strings.Contains(l, "81%") {
		t.Fatalf("near the window: %q", l)
	}
	a.ctxTokens = 812_000
	if l := a.contextLine(); l == "" {
		t.Fatal("near the window: every round")
	}
}

// The same run ended with 29 tasks out. The first report sent while work is
// out comes back with what is out; sent again, it goes through.
func TestReportWithWorkOut(t *testing.T) {
	r := New(Options{Store: newMemStore(), Bus: eventbus.New(), Endpoints: testEndpoints})
	m := &member{id: "member-1", name: "侦察手", busy: true, current: "题 3", queue: []inboxMsg{{TaskID: "t2"}, {TaskID: "t3"}}}
	tr := &teamRun{rs: &runState{id: "run-x", r: r}, members: []*member{m}}
	msg := tr.unfinishedWork()
	if !strings.Contains(msg, "1 个队员的任务正在进行，另有 2 个任务在排队") {
		t.Fatalf("first: %q", msg)
	}
	if msg := tr.unfinishedWork(); msg != "" {
		t.Fatalf("second: %q", msg)
	}
	idle := &teamRun{rs: &runState{id: "run-y", r: r}, members: []*member{{id: "member-1"}}}
	if msg := idle.unfinishedWork(); msg != "" {
		t.Fatalf("nothing out: %q", msg)
	}
}

// Long reports are saved whole in the NAS; the leader gets their start.
func TestLongReportIsFiled(t *testing.T) {
	r := New(Options{Store: newMemStore(), Bus: eventbus.New(), Endpoints: testEndpoints})
	fs := &fakeSandbox{files: map[string]string{}}
	withSandbox(r, fs)
	rs := &runState{id: "run-l", r: r, sandboxOn: true, kit: toolcfg.Kit{Snapshot: &core.ToolSnapshot{}}}
	m := &member{id: "member-2", name: "逆向手"}
	short := strings.Repeat("短", 1500)
	if got := r.fileReport(context.Background(), rs, m, "t4", short); got != short {
		t.Fatal("a report within the limit goes as it is")
	}
	long := strings.Repeat("长", 4000)
	got := r.fileReport(context.Background(), rs, m, "t4", long)
	if len([]rune(got)) > 1400 || !strings.Contains(got, "汇报共 4000 字") || !strings.Contains(got, "/nas/reports/t4-member-2.md") {
		t.Fatalf("filed: %q", got[len(got)-200:])
	}
	if fs.files["run-l/nas/reports/t4-member-2.md"] != long {
		t.Fatalf("saved whole: %v", keys(fs.files))
	}
}

func keys(m map[string]string) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	return out
}
