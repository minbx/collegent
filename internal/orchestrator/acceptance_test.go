package orchestrator

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/eventbus"
	"github.com/minbx/collegent/internal/module"
)

// eventMemStore lets lookupCommand read recorded events.
type eventMemStore struct{ *memStore }

func (s eventMemStore) ListRunEvents(_ context.Context, runID string, after int64, limit int) ([]core.Event, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []core.Event
	for _, ev := range s.events {
		if ev.RunID == runID && ev.ID > after && len(out) < limit {
			out = append(out, ev)
		}
	}
	return out, nil
}

func call(name string, in any) core.ToolCall {
	raw, _ := json.Marshal(in)
	return core.ToolCall{Name: name, Input: raw}
}

func TestCommandRecordReadsResults(t *testing.T) {
	ok := commandRecord("m1", 7, call("sandbox_run", map[string]string{"command": "forge test"}), `{"exit_code":0,"stdout":"ok"}`, false)
	if ok.ID != "c7" || !ok.OK() || ok.Command != "forge test" {
		t.Fatalf("passing command: %+v", ok)
	}
	bad := commandRecord("m1", 8, call("remote_run", map[string]string{"command": "make", "computer": "vps1"}), `{"computer":"vps1","exit_code":2}`, false)
	if bad.OK() || bad.Exit != 2 || bad.Computer != "vps1" || bad.Outcome() != "退出码 2" {
		t.Fatalf("failing command: %+v", bad)
	}
	slow := commandRecord("m1", 9, call("sandbox_run", map[string]string{"command": "sleep 999"}), `{"exit_code":137,"timed_out":"killed after 60 s"}`, false)
	if slow.OK() || !slow.TimedOut {
		t.Fatalf("timed-out command: %+v", slow)
	}
	broken := commandRecord("m1", 10, call("sandbox_run", map[string]string{"command": "ls"}), "sandbox unavailable", true)
	if broken.OK() || !strings.Contains(broken.Outcome(), "sandbox unavailable") {
		t.Fatalf("failed call: %+v", broken)
	}
}

func TestReceiptSaysWhatWasDone(t *testing.T) {
	idle := (&trail{}).receipt()
	if !strings.Contains(idle, "没有运行任何命令") {
		t.Fatalf("a member that ran nothing must be shown as such:\n%s", idle)
	}
	tr := &trail{}
	c1 := commandRecord("m1", 11, call("sandbox_run", map[string]string{"command": "forge test"}), `{"exit_code":1}`, false)
	tr.record(core.ToolCall{Name: "sandbox_run"}, module.KindCommand, false, &c1)
	tr.record(call("sandbox_write_file", map[string]string{"path": "/nas/report.md"}), module.KindWrite, false, nil)
	tr.record(call("web_fetch", map[string]string{"url": "https://x"}), "", true, nil)
	got := tr.receipt()
	for _, want := range []string{"c11 forge test → 退出码 1", "1 条没有成功", "/nas/report.md", "抓取网页 1 次（1 次失败）"} {
		if !strings.Contains(got, want) {
			t.Errorf("receipt lacks %q:\n%s", want, got)
		}
	}
}

func TestCriteriaAreCheckedAgainstEvidence(t *testing.T) {
	st := eventMemStore{newMemStore()}
	r := New(Options{Store: st, Bus: eventbus.New(), Endpoints: testEndpoints})
	fs := &fakeSandbox{files: map[string]string{"run-a/nas/logs/test.log": "PASS"}}
	r.files = fs
	criteria := []string{"forge test 全部通过", "构建成功", "测试日志在 NAS 上", "有官方来源", "部署到线上"}
	rs := &runState{id: "run-a", r: r, mission: core.Mission{Acceptance: criteria}}
	tr := &teamRun{rs: rs, notes: map[string]core.Note{"note-1": {ID: "note-1", Ref: "n1"}}, byName: map[string]*member{}}
	tr.cmds.add(cmdRecord{ID: "c5", Command: "forge test"})
	tr.cmds.add(cmdRecord{ID: "c6", Command: "forge build", Exit: 1})
	st.sources["src-1"] = true
	ctx := context.Background()

	got, err := tr.checkCriteria(ctx, criteria, []criterionInput{
		{Number: 1, Met: true, Evidence: []string{"c5"}},
		{Number: 2, Met: true, Evidence: []string{"c6"}},
		{Number: 3, Met: true, Evidence: []string{"/nas/logs/test.log", "/nas/logs/missing.log"}},
		{Number: 4, Met: true, Evidence: []string{"src-1", "n1"}},
		{Number: 9, Met: true}, // no such criterion
	})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{core.CriterionMet, core.CriterionClaimed, core.CriterionClaimed, core.CriterionMet, core.CriterionUnanswered}
	for i, w := range want {
		if got[i].Status != w {
			t.Errorf("criterion %d: %s, want %s (%v)", i+1, got[i].Status, w, got[i].Problems)
		}
	}
	if !strings.Contains(strings.Join(got[1].Problems, ""), "退出码 1") {
		t.Errorf("a failed command must be named: %v", got[1].Problems)
	}
	if !strings.Contains(strings.Join(got[2].Problems, ""), "missing.log") || len(got[2].Evidence) != 1 {
		t.Errorf("a missing file must be named, the present one kept: %+v", got[2])
	}

	// Saying it is not met is an answer, and claiming without evidence is not proof.
	got, _ = tr.checkCriteria(ctx, criteria[:2], []criterionInput{{Number: 1, Met: false, Note: "没跑通"}, {Number: 2, Met: true}})
	if got[0].Status != core.CriterionUnmet || got[1].Status != core.CriterionClaimed {
		t.Fatalf("unmet / bare claim: %+v", got)
	}
}

func TestCommandNumbersSurviveAResume(t *testing.T) {
	st := eventMemStore{newMemStore()}
	r := New(onSandbox(Options{Store: st, Bus: eventbus.New(), Endpoints: testEndpoints}, &fakeSandbox{}))
	ctx := context.Background()
	add := func(ev core.Event) int64 {
		_ = st.AppendEvent(ctx, &ev)
		return ev.ID
	}
	in, _ := json.Marshal(map[string]string{"command": "forge test -vv"})
	called := add(core.Event{RunID: "run-r", AgentID: "member-2", Type: core.EvToolCalled, Payload: mustJSON(core.ToolCalledPayload{Name: "sandbox_run", Input: in})})
	result := add(core.Event{RunID: "run-r", AgentID: "member-2", ParentID: called, Type: core.EvToolResult,
		Payload: mustJSON(core.ToolResultPayload{Name: "sandbox_run", Content: `{"exit_code":0}`})})
	other := add(core.Event{RunID: "run-other", Type: core.EvToolResult, Payload: mustJSON(core.ToolResultPayload{Name: "sandbox_run", Content: `{"exit_code":0}`})})

	tr := &teamRun{rs: &runState{id: "run-r", r: r}} // a fresh teamRun: nothing in memory
	c, ok := tr.lookupCommand(ctx, "c"+itoa(result))
	if !ok || !c.OK() || c.Command != "forge test -vv" || c.Agent != "member-2" {
		t.Fatalf("command from before the resume: %+v %v", c, ok)
	}
	if _, ok := tr.lookupCommand(ctx, "c"+itoa(other)); ok {
		t.Fatal("another run's command must not count")
	}
	if _, ok := tr.lookupCommand(ctx, "c"+itoa(called)); ok {
		t.Fatal("a tool.called event is not a command result")
	}
}

func mustJSON(v any) json.RawMessage {
	b, _ := json.Marshal(v)
	return b
}

func itoa(n int64) string {
	b, _ := json.Marshal(n)
	return string(b)
}

func TestMemberReportsCarryAReceipt(t *testing.T) {
	st, bus := newMemStore(), eventbus.New()
	r := newTestRunner(st, bus)
	run := runTeam(t, r, bus, "固态电池进展", nil)
	r.Shutdown(5 * time.Second)
	reports := 0
	for _, ev := range st.events {
		if ev.Type != core.EvMessageSent {
			continue
		}
		var p core.MessageSentPayload
		_ = json.Unmarshal(ev.Payload, &p)
		if p.Kind != core.MsgReport {
			continue
		}
		reports++
		if !strings.Contains(p.Text, "【平台回执】") || !strings.Contains(p.Text, "抓取网页") {
			t.Errorf("a member's report must carry what it actually did:\n%s", p.Text)
		}
	}
	if reports == 0 || st.finished[run.ID].Status != core.RunSucceeded {
		t.Fatalf("no member reports (%d) or the run failed: %+v", reports, st.finished[run.ID])
	}
}

// Every criterion met on checked evidence: the report goes through with a
// member's task still out, and says the task ends with it. Anything short of
// that is sent back once, as before.
func TestReportThroughWhenAllMet(t *testing.T) {
	st := eventMemStore{newMemStore()}
	r := New(Options{Store: st, Bus: eventbus.New(), Endpoints: testEndpoints})
	criteria := []string{"forge test 全部通过"}
	team := func() *teamRun {
		m := &member{id: "member-1", name: "侦察手", busy: true, current: "旧任务"}
		tr := &teamRun{rs: &runState{id: "run-a", r: r, mission: core.Mission{Acceptance: criteria}}, members: []*member{m},
			notes: map[string]core.Note{}, byName: map[string]*member{}}
		tr.cmds.add(cmdRecord{ID: "c5", Command: "forge test"})
		tr.cmds.add(cmdRecord{ID: "c6", Command: "forge test", Exit: 1})
		return tr
	}
	ctx := context.Background()

	out, err := team().submit(ctx, reportInput{Summary: "通过", Confidence: "high",
		Criteria: []criterionInput{{Number: 1, Met: true, Evidence: []string{"c5"}}}})
	if err != nil || !strings.Contains(out, "进行中的 1 个任务和排队的 0 个任务随报告一起结束") {
		t.Fatalf("all met: %q %v", out, err)
	}
	if _, err := team().submit(ctx, reportInput{Summary: "通过", Confidence: "high",
		Criteria: []criterionInput{{Number: 1, Met: true, Evidence: []string{"c6"}}}}); err == nil || !strings.Contains(err.Error(), "还没交") {
		t.Fatalf("evidence that fails is sent back: %v", err)
	}
	if allMet(nil) {
		t.Fatal("no criteria is not all met")
	}
}
