package orchestrator

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/eventbus"
	"github.com/minbx/collegent/internal/module"
	"github.com/minbx/collegent/internal/prompts"
	"github.com/minbx/collegent/internal/sandbox"
	"github.com/minbx/collegent/internal/sandbox/sandboxmod"
	"github.com/minbx/collegent/internal/toolcfg"
	"github.com/minbx/collegent/internal/tools"
)

// sandboxModules are the agents' computers on fs, as cmd/server registers
// them (without a host for native mode).
func sandboxModules(fs *fakeSandbox, st any) []module.Module {
	archive, _ := st.(sandboxmod.Store) // nil: only the tool list is looked at
	return []module.Module{sandboxmod.New(fs, nil, archive, nil, nil), sandboxmod.NewImages(fs)}
}

// sandboxTraits is what is known about the computers' tools.
var sandboxTraits = newTraitTable(module.MustRegistry(sandboxModules(&fakeSandbox{}, nil)...))

// onSandbox is o with computers on fs, and their files.
func onSandbox(o Options, fs *fakeSandbox) Options {
	o.Modules = module.MustRegistry(append(slices.Clone(o.Modules.All()), sandboxModules(fs, o.Store)...)...)
	o.Files = fs
	return o
}

// addModules gives a runner made for a test more modules.
func addModules(r *Runner, ms ...module.Module) {
	r.mods = module.MustRegistry(append(slices.Clone(r.mods.All()), ms...)...)
	r.traits, r.computers = newTraitTable(r.mods), computersOf(r.mods)
}

// withSandbox gives a runner made for a test computers on fs.
func withSandbox(r *Runner, fs *fakeSandbox) { addModules(r, sandboxModules(fs, r.store)...) }

// sandboxToolsOf are the tools an agent gets for its computer.
func sandboxToolsOf(r *Runner, rs *runState, agent string) []tools.Tool {
	role := prompts.Member
	switch agent {
	case "leader":
		role = prompts.Leader
	case "researcher":
		role = prompts.Researcher
	}
	m, _ := r.mods.Get("sandbox")
	return m.(module.ToolProvider).Tools(context.Background(), moduleSeat(rs, role, idSeat(agent)))
}

func idSeat(agent string) seat { return seat{info: core.TeamAgent{ID: agent}} }

// fakeSandbox records calls and keeps files in memory.
type fakeSandbox struct {
	mu       sync.Mutex
	execs    []sandbox.ExecRequest
	files    map[string]string // run/agent-or-nas/path
	released []string
	down     bool
}

func (f *fakeSandbox) Status(context.Context) sandbox.Status {
	if f.down {
		return sandbox.Status{Error: "down"}
	}
	return sandbox.Status{Available: true, Runtime: "runsc", GVisor: true}
}

func (f *fakeSandbox) Exec(_ context.Context, r sandbox.ExecRequest) (sandbox.ExecResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.execs = append(f.execs, r)
	return sandbox.ExecResult{ExitCode: 0, Stdout: "42\n", Runtime: "runsc"}, nil
}

func key(w sandbox.Who, p string) string {
	if strings.HasPrefix(p, "/nas") {
		return w.Run + "/nas" + strings.TrimPrefix(p, "/nas")
	}
	return w.Run + "/" + w.Agent + "/" + strings.TrimPrefix(p, "/workspace/")
}

func (f *fakeSandbox) Write(_ context.Context, r sandbox.WriteRequest) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.files == nil {
		f.files = map[string]string{}
	}
	f.files[key(r.Who, r.Path)] = string(r.Data)
	return r.Path, nil
}

func (f *fakeSandbox) Delete(_ context.Context, r sandbox.DeleteRequest) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.files, key(r.Who, r.Path))
	return nil
}

func (f *fakeSandbox) Read(_ context.Context, r sandbox.ReadRequest) (sandbox.ReadResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	t, ok := f.files[key(r.Who, r.Path)]
	if !ok {
		return sandbox.ReadResult{}, sandbox.ErrNotFound
	}
	if r.Raw {
		return sandbox.ReadResult{Path: r.Path, Data: []byte(t), Size: int64(len(t))}, nil
	}
	return sandbox.ReadResult{Path: r.Path, Text: t, Size: int64(len(t))}, nil
}

func (f *fakeSandbox) List(context.Context, sandbox.ListRequest) ([]sandbox.Entry, error) {
	return nil, nil
}
func (f *fakeSandbox) Tree(_ context.Context, run string) ([]sandbox.Entry, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []sandbox.Entry
	for k, v := range f.files {
		rest, ok := strings.CutPrefix(k, run+"/")
		if !ok {
			continue
		}
		if !strings.HasPrefix(rest, "nas/") {
			rest = "agents/" + rest
		}
		out = append(out, sandbox.Entry{Path: rest, Size: int64(len(v))})
	}
	return out, nil
}

func (f *fakeSandbox) Raw(_ context.Context, run, p string) (*http.Response, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	k := run + "/" + strings.TrimPrefix(p, "agents/")
	v, ok := f.files[k]
	if !ok {
		return nil, sandbox.ErrNotFound
	}
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(v))}, nil
}

func (f *fakeSandbox) CopyNAS(_ context.Context, from, to string) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for k, v := range f.files {
		if rest, ok := strings.CutPrefix(k, from+"/nas/"); ok {
			f.files[to+"/nas/"+rest] = v
			n++
		}
	}
	return n, nil
}

func (f *fakeSandbox) Import(context.Context, sandbox.ImportRequest) (string, error) {
	return "/workspace/kb/x", nil
}
func (f *fakeSandbox) Search(context.Context, sandbox.SearchRequest) ([]sandbox.SearchHit, error) {
	return nil, nil
}
func (f *fakeSandbox) Tools(context.Context, sandbox.ToolsRequest) (sandbox.ToolsResult, error) {
	return sandbox.ToolsResult{}, nil
}
func (f *fakeSandbox) Release(_ context.Context, run string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.released = append(f.released, run)
	return nil
}

type sandboxSource struct{ base []tools.Tool }

func (s sandboxSource) Research() (toolcfg.Kit, error) {
	st := toolcfg.Defaults()
	return toolcfg.Kit{Tools: s.base, Snapshot: &core.ToolSnapshot{Settings: st}, Budget: tools.NewBudget(0), Downloader: &tools.Downloader{}}, nil
}

func TestTeamRunGetsComputersAndNAS(t *testing.T) {
	st, bus := newMemStore(), eventbus.New()
	sb := &fakeSandbox{}
	r := New(onSandbox(Options{Store: st, Bus: bus, Endpoints: testEndpoints, Tools: sandboxSource{webTools(st)}}, sb))
	run := runTeam(t, r, bus, "固态电池进展", nil)
	r.Shutdown(5 * time.Second) // waits for the run goroutine: safe to read the fakes

	if run.Tools == nil || run.Tools.SandboxRuntime != "runsc" {
		t.Fatalf("snapshot must record the sandbox runtime: %+v", run.Tools)
	}
	if len(sb.released) != 1 || sb.released[0] != run.ID {
		t.Fatalf("sandboxes must be released when the run ends: %v", sb.released)
	}
	tools := map[string][]string{}
	for _, ev := range st.events {
		if ev.Type != core.EvAgentStarted {
			continue
		}
		var p core.AgentStartedPayload
		_ = json.Unmarshal(ev.Payload, &p)
		tools[p.Agent.ID] = p.Tools
	}
	has := func(agent, tool string) bool {
		for _, x := range tools[agent] {
			if x == tool {
				return true
			}
		}
		return false
	}
	if !has("member-1", "sandbox_run") || !has("member-1", "sandbox_download") || has("member-1", "nas_read") {
		t.Errorf("members get a computer: %v", tools["member-1"])
	}
	if !has("leader", "sandbox_run") || !has("leader", "project_import") || has("member-1", "project_files") || has("member-1", "sandbox_import") {
		t.Errorf("the leader has a computer and, alone in the team, the other teams' files: %v / %v", tools["leader"], tools["member-1"])
	}
}

func TestNoSandboxWhenServiceDown(t *testing.T) {
	st, bus := newMemStore(), eventbus.New()
	sb := &fakeSandbox{down: true}
	r := New(onSandbox(Options{Store: st, Bus: bus, Endpoints: testEndpoints, Tools: sandboxSource{webTools(st)}}, sb))
	run := runTeam(t, r, bus, "固态电池进展", nil)
	r.Shutdown(5 * time.Second)
	if run.Tools.SandboxRuntime != "" || len(sb.released) != 0 {
		t.Fatalf("a run must go on without sandboxes when the service is down: %+v %v", run.Tools, sb.released)
	}
	if st.finished[run.ID].Status != core.RunSucceeded {
		t.Fatalf("run: %+v", st.finished[run.ID])
	}
}

func (s *memStore) ListRuns(context.Context, string, int) ([]core.Run, error) { return nil, nil }
func (s *memStore) AddProjectTool(_ context.Context, t core.ProjectTool) (core.ProjectTool, error) {
	return t, nil
}
func (s *memStore) ListProjectTools(context.Context, string) ([]core.ProjectTool, error) {
	return nil, nil
}
func (s *memStore) DeleteProjectTool(context.Context, string, string) error { return nil }
