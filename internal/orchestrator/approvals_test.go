package orchestrator

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/eventbus"
	"github.com/minbx/collegent/internal/module"
	"github.com/minbx/collegent/internal/plugins"
	"github.com/minbx/collegent/internal/plugins/pluginmod"
	"github.com/minbx/collegent/internal/prompts"
	"github.com/minbx/collegent/internal/tools"
)

type fakePlugins struct {
	mu      sync.Mutex
	calls   []string
	plugins []core.Plugin
	grants  map[string][]string
}

// ForTeam: every plugin, granted or not.
func (f *fakePlugins) ForTeam(string) []core.Plugin { return f.plugins }
func (f *fakePlugins) Plugins() []core.Plugin       { return f.plugins }
func (f *fakePlugins) Grants() map[string][]string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := map[string][]string{}
	for k, v := range f.grants {
		out[k] = slices.Clone(v)
	}
	return out
}
func (f *fakePlugins) Grant(_ context.Context, team, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.grants == nil {
		f.grants = map[string][]string{}
	}
	f.grants[team] = append(f.grants[team], id)
	return nil
}
func (f *fakePlugins) Revoke(_ context.Context, team, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.grants[team] = slices.DeleteFunc(f.grants[team], func(x string) bool { return x == id })
	return nil
}

func (f *fakePlugins) Call(_ context.Context, id, tool string, args json.RawMessage) (core.PluginResult, error) {
	f.mu.Lock()
	f.calls = append(f.calls, id+"/"+tool+" "+string(args))
	f.mu.Unlock()
	if strings.Contains(string(args), "bad") {
		return core.PluginResult{Text: "the plugin said no", IsErr: true}, nil
	}
	if strings.Contains(string(args), "files") {
		return core.PluginResult{Text: "here", Files: []core.PluginFile{
			{Name: "3/cat.png", MIMEType: "image/png", Data: []byte("\x89PNG\r\n\x1a\n")},
			{Name: "4/cat.png", MIMEType: "image/png", Data: []byte("\x89PNG\r\n\x1a\nother")},
			{Name: "../../etc/../capture.pcap", Data: []byte{0xd4, 0xc3, 0xb2, 0xa1}}}}, nil
	}
	return core.PluginResult{Text: "done"}, nil
}

func (f *fakePlugins) n() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

// The plugins page's calls (pluginmod.Service), unused here.
func (f *fakePlugins) Save(_ context.Context, p core.Plugin, _ plugins.HeaderChange, _ bool) (core.Plugin, error) {
	return p, nil
}
func (f *fakePlugins) Delete(context.Context, string) error { return nil }
func (f *fakePlugins) Check(_ context.Context, id string) (core.Plugin, error) {
	return core.Plugin{ID: id}, nil
}
func (f *fakePlugins) SetPolicy(_ context.Context, id, _ string, _ core.PluginPolicy) (core.Plugin, error) {
	return core.Plugin{ID: id}, nil
}

// ctfdPlugin is a CTFd plugin with an auto, an approve and an off tool.
func ctfdPlugin() core.Plugin {
	return core.Plugin{ID: "ctfd", Name: "CTFd", Enabled: true, Tools: []core.PluginTool{
		{Name: "ctf_challenges", Description: "list", Policy: core.PolicyAuto, ReadOnly: true},
		{Name: "ctf_submit_last_try", Description: "last try", Policy: core.PolicyApprove},
		{Name: "ctf_unlock_hint", Description: "hint", Policy: core.PolicyOff},
	}}
}

// withPlugins gives a runner made for a test the plugins in fp, as
// cmd/server does.
func withPlugins(r *Runner, fp *fakePlugins) {
	r.mods = module.MustRegistry(pluginmod.New(fp, pluginTeams(r.store)))
	r.traits = newTraitTable(r.mods)
}

// pluginTeams is the store's teams when it has them.
func pluginTeams(st any) pluginmod.Teams {
	if t, ok := st.(pluginmod.Teams); ok {
		return t
	}
	return noTeams{}
}

func waitPending(t *testing.T, r *Runner) core.PendingApproval {
	t.Helper()
	for i := 0; i < 200; i++ {
		if p := r.PendingApprovals(); len(p) == 1 {
			return p[0]
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("no pending approval")
	return core.PendingApproval{}
}

// A plugin call under the approve policy waits for a person on the run page.
func TestRunPageApproval(t *testing.T) {
	st := newMemStore()
	r := newTestRunner(st, eventbus.New())
	fp := &fakePlugins{plugins: []core.Plugin{ctfdPlugin()}}
	withPlugins(r, fp)
	rs := &runState{id: "run-p", r: r, teamID: "t1"}
	r.loadModules(context.Background(), rs)
	tool := toolNamed(t, r.arrangeTools(context.Background(), moduleSeat(rs, prompts.Member, idSeat("m1")), nil), "ctfd__ctf_submit_last_try")
	args := json.RawMessage(`{"id":2,"flag":"flag{x}","why":"decoded from the pcap"}`)

	// approved: the call goes through after the decision
	done := make(chan error, 1)
	go func() { _, err := tool.Call(context.Background(), tools.Env{AgentID: "m1"}, args); done <- err }()
	p := waitPending(t, r)
	if p.RunID != "run-p" || p.Agent != "m1" || p.Ask.Reason != "decoded from the pcap" || !strings.Contains(p.Ask.Detail, "flag{x}") ||
		p.Ask.Action != "plugin:ctfd/ctf_submit_last_try" || !p.Ask.Initiative {
		t.Fatalf("pending %+v", p)
	}
	if fp.n() != 0 {
		t.Fatal("nothing is called before the approval")
	}
	if err := r.ResolveApproval("other-run", p.Ask.ApprovalID, true, "", "u"); err == nil {
		t.Fatal("another run cannot resolve it")
	}
	if err := r.ResolveApproval("run-p", p.Ask.ApprovalID, true, "", "alice"); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil || fp.n() != 1 {
		t.Fatalf("approved call: %v (%d calls)", err, fp.n())
	}
	if err := r.ResolveApproval("run-p", p.Ask.ApprovalID, false, "", "bob"); err == nil {
		t.Fatal("the first decision is the only one")
	}

	// rejected: not called, the agent hears why
	go func() { _, err := tool.Call(context.Background(), tools.Env{AgentID: "m1"}, args); done <- err }()
	p = waitPending(t, r)
	if err := r.ResolveApproval("run-p", p.Ask.ApprovalID, false, "先确认 flag 格式", "alice"); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err == nil || !strings.Contains(err.Error(), "先确认 flag 格式") || fp.n() != 1 {
		t.Fatalf("rejected call: %v (%d calls)", err, fp.n())
	}

	// the run ending ends the wait
	ctx, cancel := context.WithCancel(context.Background())
	go func() { _, err := tool.Call(ctx, tools.Env{AgentID: "m1"}, args); done <- err }()
	waitPending(t, r)
	cancel()
	if err := <-done; err == nil || len(r.PendingApprovals()) != 0 {
		t.Fatalf("a cancelled run: %v", err)
	}

	// every request and decision is on the run's record
	var asked, resolved int
	st.mu.Lock()
	for _, ev := range st.events {
		switch ev.Type {
		case core.EvApprovalRequested:
			asked++
		case core.EvApprovalResolved:
			resolved++
		}
	}
	st.mu.Unlock()
	if asked != 3 || resolved != 3 {
		t.Fatalf("events: %d requested, %d resolved", asked, resolved)
	}
}
