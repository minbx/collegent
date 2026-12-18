package cost

import (
	"testing"
	"time"

	"github.com/minbx/collegent/internal/config"
	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/store"
)

func TestBuild(t *testing.T) {
	eps := map[string]config.Endpoint{
		"paid": {ID: "paid", Name: "按量", Protocol: config.ProtoOpenAIChat, Models: []config.Model{{ID: "m1", Price: config.Price{Input: 1, Output: 2, CacheRead: 0.1}}}},
		"sub":  {ID: "sub", Name: "订阅", Protocol: config.ProtoOpenAIChat, Billing: config.BillingSubscription, MonthlyFee: 10, Models: []config.Model{{ID: "m2", Price: config.Price{Input: 1, Output: 1}}}},
		"free": {ID: "free", Name: "没价格", Protocol: config.ProtoOpenAIChat},
	}
	u := func(in, cr, out int64) core.Usage {
		return core.Usage{InputTokens: in, CacheReadTokens: cr, OutputTokens: out}
	}
	ts := time.Date(2026, 11, 10, 23, 30, 0, 0, time.UTC)
	calls := []store.CostCall{
		// recorded cost wins
		{TS: ts, AgentID: "member-1", Endpoint: "paid", Model: "m1", Usage: u(1e6, 0, 0), Cost: 5, ProjectID: "p1", RunID: "r1", MissionID: "ms1", MissionTitle: "任务", TeamName: "红队", RunStatus: "failed", RunKind: "team"},
		// no recorded cost: estimated at today's prices (1 + 0.1 + 2)
		{TS: ts, AgentID: "leader", Endpoint: "paid", Model: "m1", Usage: u(1e6, 1e6, 1e6), ProjectID: "p1", RunID: "r1", MissionID: "ms1", RunStatus: "failed", RunKind: "team"},
		// subscription: list value, no spend
		{TS: ts, AgentID: "commander", Endpoint: "sub", Model: "m2", Usage: u(1e6, 0, 1e6), ProjectID: "p1", ConversationID: "c1"},
		// no price
		{TS: ts, AgentID: "member-2", Endpoint: "free", Model: "x", Usage: u(100, 0, 10), ProjectID: "p1", RunID: "r2", MissionID: "ms1", RunStatus: "succeeded", RunKind: "team"},
	}
	rep := Build(Inputs{
		Calls: calls, Endpoint: func(id string) (config.Endpoint, bool) { e, ok := eps[id]; return e, ok },
		Backends:    []core.SearchBackend{{ID: "tavily", PricePerCall: 0.01}},
		Tools:       []store.ToolUse{{Name: "web_search", Backend: "tavily", Calls: 10}, {Name: "sandbox_run", Calls: 2, DurationMS: 3000}},
		ProjectName: func(string) string { return "项目" }, Location: time.FixedZone("", 8*3600), Duplicates: 3,
	})
	if rep.Total.Spend != 5+3.1 || rep.Estimated != 3.1 || rep.Total.SubValue != 2 || rep.Total.Cost != 10.1 {
		t.Errorf("money: %+v estimated=%v", rep.Total, rep.Estimated)
	}
	if rep.Total.UnpricedTokens != 110 || len(rep.Unpriced) != 1 || rep.Unpriced[0].Model != "x" {
		t.Errorf("unpriced: %+v %+v", rep.Total, rep.Unpriced)
	}
	if rep.FeesTotal != 10 || len(rep.Fees) != 1 {
		t.Errorf("fees: %+v", rep.Fees)
	}
	if rep.ToolCost != 0.1 {
		t.Errorf("tool cost %v", rep.ToolCost)
	}
	if rep.Waste.FailedRuns.Calls != 2 || len(rep.Waste.FailedList) != 1 || rep.Waste.DuplicateFetches != 3 {
		t.Errorf("waste: %+v", rep.Waste)
	}
	if len(rep.ByDay) != 1 || rep.ByDay[0].Key != "2026-11-11" {
		t.Errorf("days use the local zone: %+v", rep.ByDay)
	}
	roles := map[string]int{}
	for _, l := range rep.ByRole {
		roles[l.Label] = l.Calls
	}
	if roles["队员"] != 2 || roles["队长"] != 1 || roles["主智能体"] != 1 {
		t.Errorf("roles: %v", roles)
	}
	var conv bool
	for _, l := range rep.ByMission {
		conv = conv || l.Label == "主智能体对话"
	}
	if !conv {
		t.Error("conversation calls should appear as 主智能体对话")
	}
}
