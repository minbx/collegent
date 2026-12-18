package orchestrator

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/minbx/collegent/internal/config"
	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/eventbus"
	"github.com/minbx/collegent/internal/tools"
)

func TestCommanderSeesAndGrantsPlugins(t *testing.T) {
	red := core.Team{ID: "t1", Name: "红队", ProjectID: "p1", Config: core.TeamConfig{Topology: core.TopologyHierarchical,
		Leader: core.AgentConfig{Name: "队长", Endpoint: "mock", Model: "mock"}, Members: []core.AgentConfig{{Name: "队员A", Endpoint: "mock", Model: "mock"}}}}
	blue := core.Team{ID: "t2", Name: "蓝队", ProjectID: "p1", Config: red.Config}
	cs := newChatStore(red, blue)
	r := newTestRunner(cs.memStore, eventbus.New())
	now := time.Now()
	fp := &fakePlugins{
		plugins: []core.Plugin{{ID: "ctfd", Name: "CTFd 测试赛", Enabled: true, CheckedAt: &now, Tools: []core.PluginTool{
			{Name: "ctf_challenges", Description: "List challenges", Policy: core.PolicyAuto},
			{Name: "ctf_submit_last_try", Description: "Submit when few tries are left", Policy: core.PolicyApprove},
		}}},
		grants: map[string][]string{"t1": {"ctfd"}},
	}
	r.plugins = fp
	m := NewChatManager(r, cs, mockCommander)
	st := &chatState{project: "p1", rs: &runState{id: "conv-1", r: r, conv: true}}
	st.agent = &agent{rs: st.rs, seat: seat{info: core.TeamAgent{ID: "commander", Name: "主智能体"}, ep: config.Endpoint{ID: "mock"}, model: config.Model{ID: "mock"}}}
	ts := m.pluginTools("conv-1", st)

	out, err := callTool(t, ts, "list_plugins", map[string]any{})
	if err != nil || !strings.Contains(out, "CTFd 测试赛") || !strings.Contains(out, "ctfd__ctf_submit_last_try") ||
		!strings.Contains(out, `"approve"`) || !strings.Contains(out, "红队") || strings.Contains(out, "蓝队") {
		t.Fatalf("list_plugins: %s %v", out, err)
	}
	out, err = callTool(t, m.commanderTools("conv-1", st), "list_teams", map[string]any{})
	if err != nil || !strings.Contains(out, `"plugins": [`) || !strings.Contains(out, "CTFd 测试赛") {
		t.Fatalf("list_teams: %s %v", out, err)
	}

	// Granting always waits for the user, even when asked.
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	for _, tl := range ts {
		if tl.Spec().Name == "grant_plugin" {
			_, _ = tl.Call(ctx, tools.Env{}, []byte(`{"team":"蓝队","plugin":"ctfd","reason":"x"}`))
		}
	}
	if len(fp.Grants()["t2"]) != 0 {
		t.Fatal("granted without the user's approval")
	}
	if _, err := callTool(t, ts, "grant_plugin", map[string]any{"team": "蓝队", "plugin": "nope"}); err == nil || !strings.Contains(err.Error(), "ctfd（CTFd 测试赛）") {
		t.Fatalf("unknown plugin: %v", err)
	}

	// Revoking what the user asked for happens at once.
	out, err = callTool(t, ts, "revoke_plugin", map[string]any{"team": "红队", "plugin": "CTFd 测试赛", "requested_by_user": true})
	if err != nil || !strings.Contains(out, "已取消") || len(fp.Grants()["t1"]) != 0 {
		t.Fatalf("revoke: %s %v %v", out, err, fp.Grants())
	}
}

func TestNoPluginToolsWithoutPlugins(t *testing.T) {
	cs := newChatStore()
	r := newTestRunner(cs.memStore, eventbus.New())
	m := NewChatManager(r, cs, mockCommander)
	if ts := m.pluginTools("conv-1", &chatState{project: "p1"}); ts != nil {
		t.Fatalf("tools without a plugin service: %d", len(ts))
	}
}
