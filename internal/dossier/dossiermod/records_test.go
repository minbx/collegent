package dossiermod

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/dossier"
	"github.com/minbx/collegent/internal/module/moduletest"
	"github.com/minbx/collegent/internal/store"
)

func ev(id int64, agent string, typ core.EventType, p any) core.Event {
	b, _ := json.Marshal(p)
	return core.Event{ID: id, AgentID: agent, Type: typ, Payload: b}
}

func TestGuessDutyKind(t *testing.T) {
	cases := map[string]core.DutyKind{
		"静态分析 利用长上下文能力通读整个仓库，输出代码事实清单":           core.DutyAnalysis,
		"逻辑审查 基于事实清单做一致性审查":                      core.DutyReview,
		"测试复现 在本地 Foundry 环境实际编写并运行测试，所有日志用 tee": core.DutyTest,
		"独立复核 对前三人给出的每条发现做独立复核":                  core.DutyReview,
		"报告撰写 整理为结构化 Markdown 审计报告":              core.DutyWriting,
		"资料员 负责搜索公开资料并记录来源":                      core.DutyResearch,
		"前端 用 React 实现页面":                        core.DutyCode,
		"吉祥物":                                    core.DutyOther,
	}
	for text, want := range cases {
		if got := core.GuessDutyKind(text); got != want {
			t.Errorf("%q: got %s, want %s", text, got, want)
		}
	}
	// A kind someone set wins over the guess.
	if k := core.MemberDutyKind(core.AgentConfig{Name: "测试复现", DutyKind: "writing"}); k != core.DutyWriting {
		t.Fatalf("set kind ignored: %s", k)
	}
}

func TestAgentRecordsSplitReplacedSeat(t *testing.T) {
	run := core.Run{ID: "r1", ProjectID: "p1", Kind: core.RunTeam, Team: &core.TeamConfig{
		Leader: core.AgentConfig{Name: "老陈", Endpoint: "e", Model: "lead-m"},
		Members: []core.AgentConfig{
			{Name: "测试复现", Endpoint: "e", Model: "new-m", Duty: "运行测试"}, // the snapshot holds the replacement
			{Name: "撰写", Endpoint: "e", Model: "w-m", Duty: "撰写报告", DutyKind: "writing"},
		},
	}, Report: &core.TeamReport{
		Criteria: []core.CriterionResult{{Status: core.CriterionMet}, {Status: core.CriterionClaimed}, {Status: core.CriterionUnanswered}},
		Blockers: []core.Blocker{{By: "测试复现", Text: "缺文件"}},
	}}
	evs := []core.Event{
		ev(1, "member-1", core.EvLLMCompleted, core.LLMCompletedPayload{Usage: core.Usage{InputTokens: 10, OutputTokens: 5}, CostUSD: 0.5}),
		ev(2, "member-1", core.EvToolResult, core.ToolResultPayload{Name: "bogus", IsError: true, Content: "没有叫 bogus 的工具。工具名只能是 a, b"}),
		ev(3, "", core.EvAgentReplaced, core.AgentReplacedPayload{Agent: "member-1", From: core.AgentModelChoice{Endpoint: "e", Model: "old-m"}, To: core.AgentModelChoice{Endpoint: "e", Model: "new-m"}}),
		ev(4, "member-1", core.EvLLMCompleted, core.LLMCompletedPayload{Usage: core.Usage{InputTokens: 1}}),
		ev(5, "leader", core.EvToolCalled, core.ToolCalledPayload{Name: "ask_commander"}),
	}
	recs := agentRecords(run, evs, moduletest.Traits{})
	by := map[string]core.AgentRecord{}
	for _, r := range recs {
		by[r.AgentID+"/"+r.Model] = r
	}
	if len(recs) != 4 {
		t.Fatalf("want 4 records (leader, old, new, writer), got %d: %+v", len(recs), recs)
	}
	old := by["member-1/old-m"]
	if !old.Facts.ReplacedOut || old.Facts.Turns != 1 || old.Facts.MadeUpTools != 1 || old.Facts.CostUSD != 0.5 || old.DutyKind != core.DutyTest {
		t.Fatalf("old model's record: %+v", old)
	}
	nw := by["member-1/new-m"]
	if nw.Facts.ReplacedOut || nw.Facts.Turns != 1 || nw.Facts.Blockers != 1 {
		t.Fatalf("new model's record: %+v", nw)
	}
	l := by["leader/lead-m"]
	if l.Track != core.TrackManage || l.DutyKind != "" || l.Facts.Asks != 1 || l.Facts.CriteriaMet != 1 || l.Facts.CriteriaClaimed != 1 || l.Facts.CriteriaUnanswered != 1 {
		t.Fatalf("leader record: %+v", l)
	}
	if w := by["member-2/w-m"]; w.DutyKind != core.DutyWriting || w.Track != core.TrackCraft {
		t.Fatalf("writer record: %+v", w)
	}
}

func TestDossierScoresAndCandidates(t *testing.T) {
	rec := func(run, agent, model, track string, kind core.DutyKind, name string) store.DossierRecord {
		return store.DossierRecord{AgentRecord: core.AgentRecord{RunID: run, AgentID: agent, Model: model, Track: track, DutyKind: kind, Name: name, Endpoint: "e"},
			RunLabel: "任务" + run, RunCreatedAt: "2026-11-1" + run[1:] + "T00:00:00Z"}
	}
	in := dossier.Input{
		Records: []store.DossierRecord{
			rec("r3", "member-1", "A", core.TrackCraft, core.DutyTest, "测试"),
			rec("r2", "member-1", "A", core.TrackCraft, core.DutyTest, "测试"),
			rec("r1", "member-1", "B", core.TrackCraft, core.DutyTest, "测试"),
			rec("r1", "member-2", "A", core.TrackCraft, core.DutyCode, "编码"),
		},
		Scores: []core.AgentScore{
			{RunID: "r3", AgentID: "member-1", Model: "A", Dims: map[string]int{"delivery": 2, "honesty": 2}, Note: "很稳"},
			{RunID: "r2", AgentID: "member-1", Model: "A", Dims: map[string]int{"delivery": 2, "honesty": 1}},
			{RunID: "r1", AgentID: "member-1", Model: "B", Dims: map[string]int{"delivery": 2, "honesty": 2, "cooperation": 2}},
			{RunID: "r1", AgentID: "member-2", Model: "A", Dims: map[string]int{"delivery": 0}},
		},
		Findings: map[string][]core.AuditFinding{"r1": {{Severity: "high", Attribution: "model", Agents: []string{"测试"}, Title: "手写日志"}}},
	}
	es := dossier.Entries(in)
	ms := dossier.Build(es)
	if len(ms) != 2 {
		t.Fatalf("models: %d", len(ms))
	}
	// B: one perfect score shrunk toward 50 → (100+100)/3 ≈ 66.7; A: (100+75+0+100)/(3+2) = 55.
	if ms[0].Model != "B" || ms[0].Rank != 1 || ms[1].Rank != 2 {
		t.Fatalf("ranking: %s %d / %s %d", ms[0].Model, ms[0].Rank, ms[1].Model, ms[1].Rank)
	}
	if v := *ms[1].Score; v < 54.9 || v > 55.1 {
		t.Fatalf("A's score %v", v)
	}
	var test *dossier.Track
	for _, tr := range ms[1].Tracks {
		if tr.DutyKind == core.DutyTest {
			test = tr
		}
	}
	if test == nil || test.Records != 2 || test.Scored != 2 || test.Dims["delivery"].Good != 2 || test.Dims["honesty"].Fair != 1 || !test.OnTrial {
		t.Fatalf("A's test track: %+v", test)
	}
	if ms[0].Tracks[0].Facts.AuditHigh != 1 {
		t.Fatalf("B's audit finding not counted: %+v", ms[0].Tracks[0].Facts)
	}

	cs := dossier.Candidates(es, core.TrackCraft, core.DutyTest, []string{"A", "C"})
	// Within testing A leads: (100+75+2×50)/4 = 68.75 against B's 66.7.
	if len(cs) != 3 || cs[0].Model != "A" || cs[1].Model != "B" || cs[2].Model != "C" || !cs[2].OnTrial || cs[2].Records != 0 {
		t.Fatalf("candidates: %+v", cs)
	}
	if !cs[0].Usable || cs[1].Usable || len(cs[1].Findings) != 1 {
		t.Fatalf("availability: %+v", cs)
	}
	if len(cs[0].Notes) != 1 || !strings.Contains(cs[0].Notes[0], "很稳") {
		t.Fatalf("notes: %+v", cs[0].Notes)
	}
	// The Commander's view carries no score or rank.
	b, _ := json.Marshal(cs)
	if strings.Contains(string(b), "score\"") || strings.Contains(string(b), "rank") {
		t.Fatalf("candidates leak a score: %s", b)
	}
}
