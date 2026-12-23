package remotemod

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/module"
	"github.com/minbx/collegent/internal/module/moduletest"
	"github.com/minbx/collegent/internal/prompts"
	"github.com/minbx/collegent/internal/remote"
	"github.com/minbx/collegent/internal/tools"
)

// fakeService is a remote computers' manager with computer gpu, granted to
// team t-red.
type fakeService struct {
	mu     sync.Mutex
	comps  []core.RemoteComputer
	grants map[string][]string
	execs  []remote.Where
	reaped []string
	saved  []core.RemoteComputer
}

func newService() *fakeService {
	return &fakeService{
		comps:  []core.RemoteComputer{{ID: "gpu", Name: "GPU 机器", Host: "10.0.0.5", User: "agent", Enabled: true, HostFingerprint: "SHA256:x"}, {ID: "host", Name: "宿主机", Enabled: true}},
		grants: map[string][]string{"t-red": {"gpu", "host"}},
	}
}

func (f *fakeService) Computers() []core.RemoteComputer { return f.comps }
func (f *fakeService) Grants() map[string][]string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := map[string][]string{}
	for k, v := range f.grants {
		out[k] = slices.Clone(v)
	}
	return out
}
func (f *fakeService) ForTeam(team string) []core.RemoteComputer {
	var out []core.RemoteComputer
	for _, c := range f.comps {
		if slices.Contains(f.Grants()[team], c.ID) {
			out = append(out, c)
		}
	}
	return out
}
func (f *fakeService) Grant(_ context.Context, team, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.grants[team] = append(f.grants[team], id)
	return nil
}
func (f *fakeService) Revoke(_ context.Context, team, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.grants[team] = slices.DeleteFunc(f.grants[team], func(x string) bool { return x == id })
	return nil
}
func (f *fakeService) Exec(_ context.Context, w remote.Where, _ string) (remote.Result, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.execs = append(f.execs, w)
	return remote.Result{Stdout: "ok"}, nil
}
func (f *fakeService) Read(context.Context, remote.Where, string, int) (remote.File, error) {
	return remote.File{}, nil
}
func (f *fakeService) Write(_ context.Context, _ remote.Where, p string, _ []byte) (string, error) {
	return p, nil
}
func (f *fakeService) ListFiles(context.Context, remote.Where, string) (string, []remote.Entry, error) {
	return "", nil, nil
}
func (f *fakeService) PullNAS(context.Context, remote.Where) (remote.NASPull, error) {
	return remote.NASPull{}, nil
}
func (f *fakeService) SeedNAS(context.Context, remote.Where, []byte) (bool, error) { return true, nil }
func (f *fakeService) AddNAS(context.Context, remote.Where, []byte) (bool, error)  { return true, nil }
func (f *fakeService) Reap(_ context.Context, computer, run string) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reaped = append(f.reaped, computer+"/"+run)
	return 1, nil
}
func (f *fakeService) Save(_ context.Context, c core.RemoteComputer, _ bool) (core.RemoteComputer, error) {
	f.saved = append(f.saved, c)
	return c, nil
}
func (f *fakeService) Delete(context.Context, string) error                { return nil }
func (f *fakeService) ScanHostKey(context.Context, string) (string, error) { return "SHA256:y", nil }
func (f *fakeService) ConfirmHostKey(_ context.Context, id, fp string) (core.RemoteComputer, error) {
	return core.RemoteComputer{ID: id, HostFingerprint: fp}, nil
}
func (f *fakeService) Test(context.Context, string) (remote.Result, error) {
	return remote.Result{Stdout: "hi"}, nil
}

// emptyNAS is a team NAS without files.
type emptyNAS struct{}

func (emptyNAS) Tree(context.Context) ([]module.NASFile, error)                 { return nil, nil }
func (emptyNAS) Raw(context.Context, string, int64) ([]byte, error)             { return nil, nil }
func (emptyNAS) Write(_ context.Context, _, p string, _ []byte) (string, error) { return p, nil }
func (emptyNAS) Delete(context.Context, string, string) error                   { return nil }
func (emptyNAS) Read(context.Context, string, string, int) (string, []byte, error) {
	return "", nil, nil
}

type teams []core.Team

func (t teams) ListTeams(context.Context, string) ([]core.Team, error) { return t, nil }

func names(ts []tools.Tool) []string {
	var out []string
	for _, tl := range ts {
		out = append(out, tl.Spec().Name)
	}
	return out
}

// A native run's host is not also one of the team's remote computers, and
// the run's tool snapshot records the computers it may use.
func TestLoadRun(t *testing.T) {
	m := New(newService(), teams{}, nil)
	snap := &core.ToolSnapshot{Settings: core.ToolSettings{SandboxMode: "native", NativeComputer: "host"}}
	r := &moduletest.Run{Team: "t-red", Snapshot: snap, Shared: emptyNAS{}}
	m.LoadRun(context.Background(), r)
	if len(snap.Remote) != 1 || snap.Remote[0].ID != "gpu" {
		t.Fatalf("snapshot: %+v", snap.Remote)
	}
	if line := m.PromptLine(module.Seat{Role: prompts.Member, Run: r}); !strings.Contains(line, "GPU 机器") || strings.Contains(line, "宿主机") {
		t.Fatalf("member note: %q", line)
	}

	// Without sandboxes nothing runs on the host: it stays a remote computer.
	snap2 := &core.ToolSnapshot{Settings: snap.Settings}
	r2 := &moduletest.Run{Team: "t-red", Snapshot: snap2}
	m.LoadRun(context.Background(), r2)
	if len(snap2.Remote) != 2 {
		t.Fatalf("no sandboxes: %+v", snap2.Remote)
	}

	// Not authorized, or no team: nothing.
	for _, team := range []string{"t-blue", ""} {
		r := &moduletest.Run{Team: team, Snapshot: &core.ToolSnapshot{}}
		m.LoadRun(context.Background(), r)
		s := module.Seat{Role: prompts.Member, AgentID: "member-1", Run: r}
		if ts := m.Tools(context.Background(), s); ts != nil || m.PromptLine(s) != "" || r.Snapshot.Remote != nil {
			t.Fatalf("team %q got the remote computers: %v", team, names(ts))
		}
	}
}

// Every tool the module gives has its traits, and the traits name nothing
// else; members and the leader have the same tools.
func TestTraitsCoverTools(t *testing.T) {
	m := New(newService(), teams{}, nil)
	r := &moduletest.Run{RunID: "run-1", Team: "t-red", Snapshot: &core.ToolSnapshot{}, Download: &tools.Downloader{}, CallBudget: tools.NewBudget(0)}
	m.LoadRun(context.Background(), r)
	member := names(m.Tools(context.Background(), module.Seat{Role: prompts.Member, AgentID: "member-1", Run: r, Files: &moduletest.Files{}}))
	leader := names(m.Tools(context.Background(), module.Seat{Role: prompts.Leader, AgentID: "leader", Run: r, Files: &moduletest.Files{}}))
	if !slices.Equal(member, leader) {
		t.Fatalf("member %v, leader %v", member, leader)
	}
	if ts := m.Tools(context.Background(), module.Seat{Role: prompts.Researcher, AgentID: "researcher", Run: r}); ts != nil {
		t.Fatalf("a solo researcher has no remote computers: %v", names(ts))
	}
	given := append(member, names(m.Tools(context.Background(), module.Seat{Role: prompts.Commander, AgentID: "commander", Run: r}))...)
	slices.Sort(given)
	given = slices.Compact(given) // remote_run: the Commander has its own
	var traits []string
	for _, tr := range m.ToolTraits() {
		traits = append(traits, tr.Name)
		if tr.Group == "" || tr.Catalog == "" {
			t.Errorf("%s: no group or catalog line", tr.Name)
		}
	}
	slices.Sort(given)
	slices.Sort(traits)
	if !slices.Equal(given, traits) {
		t.Fatalf("tools %v, traits %v", given, traits)
	}
}

func TestToolsUseTheRunsDirectories(t *testing.T) {
	fs := newService()
	m := New(fs, teams{}, nil)
	r := &moduletest.Run{RunID: "run-7", Team: "t-red", Snapshot: &core.ToolSnapshot{}}
	m.LoadRun(context.Background(), r)
	ts := m.Tools(context.Background(), module.Seat{Role: prompts.Member, AgentID: "member-2", Run: r, Files: &moduletest.Files{}})
	var run tools.Tool
	for _, tl := range ts {
		if tl.Spec().Name == "remote_run" {
			run = tl
		}
	}
	if _, err := run.Call(context.Background(), tools.Env{}, json.RawMessage(`{"computer":"gpu","command":"nvidia-smi"}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := run.Call(context.Background(), tools.Env{}, json.RawMessage(`{"computer":"other","command":"x"}`)); err == nil {
		t.Fatal("a computer the team is not authorized for must be refused")
	}
	if w := fs.execs[0]; w.Computer != "gpu" || w.Run != "run-7" || w.Agent != "member-2" {
		t.Fatalf("where: %+v", w)
	}
}

// A finished run's processes end on each of the team's computers.
func TestFinishRunReaps(t *testing.T) {
	fs := newService()
	m := New(fs, teams{}, nil)
	r := &moduletest.Run{Team: "t-red", Snapshot: &core.ToolSnapshot{}}
	m.LoadRun(context.Background(), r) // at start: no ID yet
	r.RunID = "run-9"
	m.FinishRun(context.Background(), r)
	if !slices.Equal(fs.reaped, []string{"gpu/run-9", "host/run-9"}) {
		t.Fatalf("reaped: %v", fs.reaped)
	}
	other := &moduletest.Run{RunID: "run-10", Team: "t-blue"}
	m.LoadRun(context.Background(), other)
	m.FinishRun(context.Background(), other)
	if len(fs.reaped) != 2 {
		t.Fatalf("a team without computers reaps nothing: %v", fs.reaped)
	}
}

func TestPreviewLine(t *testing.T) {
	m := New(newService(), teams{}, nil)
	if l := m.PreviewLine(prompts.Member); !strings.Contains(l, "gpu-box") {
		t.Fatalf("member preview: %q", l)
	}
	if l := m.PreviewLine(prompts.Researcher); l != "" {
		t.Fatalf("researcher preview: %q", l)
	}
}

func TestRoutes(t *testing.T) {
	fs := newService()
	mux := http.NewServeMux()
	New(fs, teams{{ID: "t-red", Name: "红队"}}, nil).Routes(mux, moduletest.HTTP{})
	do := func(method, path, body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader(body)))
		return w
	}
	w := do("GET", "/api/settings/remote", "")
	if w.Code != 200 {
		t.Fatalf("overview: %d %s", w.Code, w.Body)
	}
	var ov RemoteOverview
	_ = json.Unmarshal(w.Body.Bytes(), &ov)
	if len(ov.Computers) != 2 || len(ov.Grants) == 0 {
		t.Fatalf("overview: %s", w.Body)
	}
	if w := do("POST", "/api/settings/remote/gpu/test", ""); w.Code != 200 || !strings.Contains(w.Body.String(), "hi") {
		t.Fatalf("test: %d %s", w.Code, w.Body)
	}
	if w := do("DELETE", "/api/settings/remote/gpu/grants/t-red", ""); w.Code >= 300 || slices.Contains(fs.Grants()["t-red"], "gpu") {
		t.Fatalf("revoke: %d %v", w.Code, fs.Grants())
	}
}

// The Commander looks at a remote computer one command at a time, each
// allowed by the user (12-23).
func TestCommanderRunsWhatTheUserAllows(t *testing.T) {
	ctx, svc := context.Background(), newService()
	svc.comps[1].HostFingerprint = "SHA256:y"
	m := New(svc, teams{}, nil)
	set := core.ToolSettings{SandboxMode: "native", NativeComputer: "host"}
	r := &nativeRun{moduletest.Run{RunID: "conv", Project: "p", Snapshot: &core.ToolSnapshot{Settings: set}}}
	gate := &moduletest.Gate{UserID: "u1", Refuse: "用户没有同意"}
	var run tools.Tool
	for _, x := range m.Tools(ctx, module.Seat{Role: prompts.Commander, AgentID: "commander", Run: r, Gate: gate, Files: &moduletest.Files{}}) {
		if x.Spec().Name == "remote_run" {
			run = x
		}
	}
	call := func(in string) (string, error) { return run.Call(ctx, tools.Env{}, json.RawMessage(in)) }

	out, err := call(`{"computer":"gpu","command":"df -h","why":"看磁盘"}`)
	if err != nil || out != "用户没有同意" || len(svc.execs) != 0 {
		t.Fatalf("refused: %q %v, ran %d", out, err, len(svc.execs))
	}
	if a := gate.Asked[0]; !a.Always || a.Detail != "df -h" || !strings.Contains(a.Reason, "看磁盘") || !strings.Contains(a.Reason, "agent@10.0.0.5") {
		t.Fatalf("the user sees the command and decides each time: %+v", a)
	}
	gate.Refuse = ""
	if _, err := call(`{"computer":"GPU 机器","command":"df -h","why":"看磁盘"}`); err != nil || len(svc.execs) != 1 || svc.execs[0] != (remote.Where{Computer: "gpu", Run: "conv", Agent: "commander"}) {
		t.Fatalf("allowed: %v %v", err, svc.execs)
	}
	if len(gate.Asked) != 2 {
		t.Fatal("allowing one does not allow the next")
	}
	if _, err := call(`{"computer":"host","command":"ls","why":"x"}`); err == nil || !strings.Contains(err.Error(), "sandbox_run") || len(gate.Asked) != 2 {
		t.Fatalf("the host of its own computer: %v", err)
	}
	m.ReplyEnded(ctx, r)
	m.ReplyEnded(ctx, r)
	if !slices.Equal(svc.reaped, []string{"gpu/conv"}) {
		t.Fatalf("what it left running ends with the reply: %v", svc.reaped)
	}
}

type nativeRun struct{ moduletest.Run }

func (*nativeRun) Sandbox() bool { return true }
