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
	"github.com/minbx/collegent/internal/toolcfg"
	"github.com/minbx/collegent/internal/tools"
)

type fakePlugins struct {
	mu      sync.Mutex
	calls   []string
	plugins []core.Plugin
	grants  map[string][]string
}

func (f *fakePlugins) ForTeam(string) []core.Plugin { return nil }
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

func pluginRun(t *testing.T) (*Runner, *runState, *fakePlugins, *memStore) {
	t.Helper()
	st := newMemStore()
	r := newTestRunner(st, eventbus.New())
	fp := &fakePlugins{}
	r.plugins = fp
	rs := &runState{id: "run-p", r: r, plugins: []core.Plugin{{ID: "ctfd", Name: "CTFd", Enabled: true, Tools: []core.PluginTool{
		{Name: "ctf_challenges", Description: "list", Policy: core.PolicyAuto},
		{Name: "ctf_submit_last_try", Description: "last try", Policy: core.PolicyApprove},
		{Name: "ctf_unlock_hint", Description: "hint", Policy: core.PolicyOff},
	}}}}
	return r, rs, fp, st
}

func toolByName(ts []tools.Tool, name string) tools.Tool {
	for _, t := range ts {
		if t.Spec().Name == name {
			return t
		}
	}
	return nil
}

func TestPluginToolsFollowPolicy(t *testing.T) {
	r, rs, fp, _ := pluginRun(t)
	ts := r.pluginTools(rs)
	if len(ts) != 2 || toolByName(ts, "ctfd__ctf_unlock_hint") != nil {
		t.Fatalf("an off tool is not offered: %d tools", len(ts))
	}
	if !strings.Contains(toolByName(ts, "ctfd__ctf_submit_last_try").Spec().Description, "批准") {
		t.Fatal("an approve tool says so")
	}
	out, err := toolByName(ts, "ctfd__ctf_challenges").Call(context.Background(), tools.Env{AgentID: "m1"}, json.RawMessage(`{}`))
	if err != nil || out != "done" || fp.n() != 1 {
		t.Fatalf("auto tool: %q %v", out, err)
	}
	if _, err := toolByName(ts, "ctfd__ctf_challenges").Call(context.Background(), tools.Env{AgentID: "m1"}, json.RawMessage(`{"x":"bad"}`)); err == nil || !strings.Contains(err.Error(), "said no") {
		t.Fatalf("a tool error comes back as an error: %v", err)
	}
	if !strings.Contains(pluginLine(rs.plugins), "ctfd__") {
		t.Fatal("the brief names the tool prefix")
	}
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

func TestPluginApproval(t *testing.T) {
	r, rs, fp, st := pluginRun(t)
	tool := toolByName(r.pluginTools(rs), "ctfd__ctf_submit_last_try")
	args := json.RawMessage(`{"id":2,"flag":"flag{x}","why":"decoded from the pcap"}`)

	// approved: the call goes through after the decision
	done := make(chan error, 1)
	go func() { _, err := tool.Call(context.Background(), tools.Env{AgentID: "m1"}, args); done <- err }()
	p := waitPending(t, r)
	if p.RunID != "run-p" || p.Agent != "m1" || p.Ask.Reason != "decoded from the pcap" || !strings.Contains(p.Ask.Detail, "flag{x}") {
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

func TestPluginFilesGoToTheTeamNAS(t *testing.T) {
	r, rs, _, _ := pluginRun(t)
	sb := &fakeSandbox{}
	r.sandbox = sb
	call := func() string {
		out, err := toolByName(r.pluginTools(rs), "ctfd__ctf_challenges").Call(context.Background(), tools.Env{AgentID: "member-2"}, json.RawMessage(`{"x":"files"}`))
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	// Without a sandbox the agent is told the files were not kept.
	if out := call(); !strings.Contains(out, "没有保存") {
		t.Fatalf("no sandbox: %q", out)
	}
	rs.sandboxOn = true
	rs.kit = toolcfg.Kit{Snapshot: &core.ToolSnapshot{}}
	out := call()
	if !strings.HasPrefix(out, "here") || !strings.Contains(out, "/nas/files/ctfd/3/cat.png") || !strings.Contains(out, "view_image") ||
		!strings.Contains(out, "/nas/files/ctfd/4/cat.png") || !strings.Contains(out, "/nas/files/ctfd/etc/capture.pcap") {
		t.Fatalf("result: %q", out)
	}
	// Two challenges' files of the same name both stay; ".." cannot leave the plugin's folder.
	if sb.files["run-p/nas/files/ctfd/3/cat.png"] != "\x89PNG\r\n\x1a\n" || sb.files["run-p/nas/files/ctfd/4/cat.png"] != "\x89PNG\r\n\x1a\nother" ||
		len(sb.files["run-p/nas/files/ctfd/etc/capture.pcap"]) != 4 {
		t.Fatalf("saved: %v", sb.files)
	}
}
