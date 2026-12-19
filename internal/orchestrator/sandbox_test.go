package orchestrator

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/png"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/minbx/collegent/internal/config"

	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/eventbus"
	"github.com/minbx/collegent/internal/sandbox"
	"github.com/minbx/collegent/internal/toolcfg"
	"github.com/minbx/collegent/internal/tools"
)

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
	r := New(Options{Store: st, Bus: bus, Endpoints: testEndpoints, Tools: sandboxSource{webTools(st)}, Sandbox: sb})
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
	if has("leader", "sandbox_run") || !has("leader", "nas_read") || !has("leader", "nas_list") {
		t.Errorf("the leader only gets read access to the NAS: %v", tools["leader"])
	}
}

func TestNoSandboxWhenServiceDown(t *testing.T) {
	st, bus := newMemStore(), eventbus.New()
	sb := &fakeSandbox{down: true}
	r := New(Options{Store: st, Bus: bus, Endpoints: testEndpoints, Tools: sandboxSource{webTools(st)}, Sandbox: sb})
	run := runTeam(t, r, bus, "固态电池进展", nil)
	r.Shutdown(5 * time.Second)
	if run.Tools.SandboxRuntime != "" || len(sb.released) != 0 {
		t.Fatalf("a run must go on without sandboxes when the service is down: %+v %v", run.Tools, sb.released)
	}
	if st.finished[run.ID].Status != core.RunSucceeded {
		t.Fatalf("run: %+v", st.finished[run.ID])
	}
}

func TestSandboxToolsPassIdentityAndLimits(t *testing.T) {
	st := newMemStore()
	sb := &fakeSandbox{}
	r := New(Options{Store: st, Bus: eventbus.New(), Endpoints: testEndpoints, Sandbox: sb})
	settings := toolcfg.Defaults()
	settings.SandboxTimeoutSec = 33
	rs := &runState{id: "run-9", r: r, sandboxOn: true, kit: toolcfg.Kit{Snapshot: &core.ToolSnapshot{Settings: settings}}}
	ts := r.sandboxTools(rs, "member-2", sandbox.AccessMember)
	var run tools.Tool
	for _, x := range ts {
		if x.Spec().Name == "sandbox_run" {
			run = x
		}
	}
	out, err := run.Call(context.Background(), tools.Env{}, json.RawMessage(`{"command":"python3 -c 'print(6*7)'"}`))
	if err != nil || !strings.Contains(out, "42") {
		t.Fatalf("%v %s", err, out)
	}
	e := sb.execs[0]
	if e.Run != "run-9" || e.Agent != "member-2" || e.Access != sandbox.AccessMember || e.Limits.TimeoutSec != 33 {
		t.Fatalf("exec request: %+v", e)
	}
}

func TestViewImageShowsPicturesToModelsThatSeeThem(t *testing.T) {
	fs := &fakeSandbox{files: map[string]string{}}
	r := newTestRunner(newMemStore(), eventbus.New())
	r.sandbox = fs
	rs := &runState{id: "run-img", r: r, sandboxOn: true}
	var png bytes.Buffer
	_ = pngEncode(&png)
	who := sandbox.Who{Run: rs.id, Agent: "member-1", Access: sandbox.AccessMember}
	fs.files[key(who, "/nas/shot.png")] = png.String()
	fs.files[key(who, "/nas/notes.txt")] = "not a picture"

	seeing := seat{info: core.TeamAgent{ID: "member-1"}, model: config.Model{ID: "m", Vision: true}}
	blind := seat{info: core.TeamAgent{ID: "member-1"}, model: config.Model{ID: "m"}}
	if ts := r.imageTools(rs, blind, sandbox.AccessMember); len(ts) != 0 {
		t.Fatal("a model that cannot see images should not get view_image")
	}
	ts := r.imageTools(rs, seeing, sandbox.AccessMember)
	if len(ts) != 1 || ts[0].Spec().Name != "view_image" {
		t.Fatalf("tools: %v", ts)
	}
	ctx, meta := tools.WithMeta(context.Background())
	out, err := ts[0].Call(ctx, tools.Env{RunID: rs.id, AgentID: "member-1"}, json.RawMessage(`{"path":"/nas/shot.png"}`))
	if err != nil || !strings.Contains(out, "4×3") {
		t.Fatalf("view_image: %q %v", out, err)
	}
	if ims := meta.Images(); len(ims) != 1 || ims[0].MediaType != "image/png" || !bytes.Equal(ims[0].Data, png.Bytes()) {
		t.Fatalf("the picture should go to the model: %+v", ims)
	}
	if _, err := ts[0].Call(context.Background(), tools.Env{}, json.RawMessage(`{"path":"/nas/notes.txt"}`)); err == nil {
		t.Error("a text file is not a picture")
	}
	// A PNG whose header checksum is wrong (a CTF picture) is refused before
	// it reaches the model: the model's API would refuse every later turn.
	bad := png.Bytes()
	bad[29] ^= 0xFF
	fs.files[key(who, "/nas/cropped.png")] = string(bad)
	ctx, meta = tools.WithMeta(context.Background())
	if _, err := ts[0].Call(ctx, tools.Env{RunID: rs.id, AgentID: "member-1"}, json.RawMessage(`{"path":"/nas/cropped.png"}`)); err == nil || !strings.Contains(err.Error(), "damaged") {
		t.Fatalf("a damaged picture: %v", err)
	}
	if len(meta.Images()) != 0 {
		t.Fatal("a damaged picture must not go to the model")
	}
}

func pngEncode(w *bytes.Buffer) error {
	return png.Encode(w, image.NewRGBA(image.Rect(0, 0, 4, 3)))
}

// Agents' computers are Linux containers: the sandbox_run description and
// the prompt describe sh and what is installed, and nothing else.
func TestSandboxTextIsLinux(t *testing.T) {
	if d := sandboxRunDesc(""); !strings.Contains(d, "isolated Linux sandbox") || strings.Contains(d, "PowerShell") {
		t.Fatalf("sandbox_run: %s", d)
	}
	if l := computerLine(true, false); !strings.Contains(l, "webshot") || strings.Contains(l, "PowerShell") {
		t.Fatalf("prompt: %s", l)
	}
}
