package orchestrator

import (
	"context"
	"strings"
	"testing"

	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/eventbus"
	"github.com/minbx/collegent/internal/module"
)

// Run 01a250a5…ad4e: what a flag submission returned was not in the receipt,
// so members pasted it into their reports. Plugin calls that change
// something now are, with their results; read-only ones are left out.
func TestReceiptHasPluginCalls(t *testing.T) {
	r := newTestRunner(newMemStore(), eventbus.New())
	withPlugins(r, &fakePlugins{plugins: []core.Plugin{{ID: "ctfd", Tools: []core.PluginTool{
		{Name: "ctf_challenge", ReadOnly: true, Policy: core.PolicyAuto}, {Name: "ctf_submit_flag", Policy: core.PolicyAuto},
	}}}})
	rs := &runState{r: r, teamID: "t1"}
	r.loadModules(context.Background(), rs)
	if _, ok := r.runTrait(rs, "sandbox_run"); ok {
		t.Fatal("not a plugin tool")
	}
	tr := &trail{}
	for _, c := range []struct{ name, in, out string }{
		{"ctfd__ctf_challenge", `{"id":29}`, `{"name":"Sounds Nice"}`},
		{"ctfd__ctf_submit_flag", `{"id":29,"flag":"DUCTF{x}"}`, "{\n \"status\": \"correct\"\n}"},
	} {
		if mt, ok := r.runTrait(rs, c.name); ok && mt.Kind == module.KindExternal && !mt.ReadOnly {
			tr.recordPlugin(c.name, []byte(c.in), c.out, false)
		}
	}
	got := tr.receipt()
	if !strings.Contains(got, "插件调用（会改变状态的）1 次") ||
		!strings.Contains(got, `ctfd__ctf_submit_flag {"id":29,"flag":"DUCTF{x}"} → { "status": "correct" }`) ||
		strings.Contains(got, "ctf_challenge") {
		t.Fatalf("receipt:\n%s", got)
	}
}

// The Commander's list of teams says which plugins each may use, after
// the team's own fields.
func TestListTeamsNamesPlugins(t *testing.T) {
	red := core.Team{ID: "t1", Name: "红队", ProjectID: "p1", Config: core.TeamConfig{Topology: core.TopologyHierarchical,
		Leader: core.AgentConfig{Name: "队长", Endpoint: "mock", Model: "mock"}, Members: []core.AgentConfig{{Name: "队员A", Endpoint: "mock", Model: "mock"}}}}
	blue := core.Team{ID: "t2", Name: "蓝队", ProjectID: "p1", Config: red.Config}
	cs := newChatStore(red, blue)
	r := newTestRunner(cs.memStore, eventbus.New())
	withPlugins(r, &fakePlugins{plugins: []core.Plugin{{ID: "ctfd", Name: "CTFd 测试赛"}}, grants: map[string][]string{"t1": {"ctfd"}}})
	m := NewChatManager(r, cs, mockCommander)
	st := &chatState{project: "p1", rs: &runState{id: "conv-1", r: r, conv: true}}
	out, err := callTool(t, m.commanderTools("conv-1", st), "list_teams", map[string]any{})
	if err != nil || !strings.Contains(out, "\"members\": [") || strings.Count(out, "\"plugins\": [") != 1 ||
		strings.Index(out, "\"plugins\"") < strings.Index(out, "\"members\"") || !strings.Contains(out, "CTFd 测试赛") {
		t.Fatalf("list_teams: %s %v", out, err)
	}
}
