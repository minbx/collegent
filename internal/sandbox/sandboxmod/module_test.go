package sandboxmod

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/png"
	"strings"
	"sync"
	"testing"

	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/module"
	"github.com/minbx/collegent/internal/module/moduletest"
	"github.com/minbx/collegent/internal/prompts"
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
	imports  []sandbox.ImportRequest
	searched []string
	tools    sandbox.ToolsResult
	asked    sandbox.ToolsRequest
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

func (f *fakeSandbox) List(_ context.Context, r sandbox.ListRequest) ([]sandbox.Entry, error) {
	var out []sandbox.Entry
	for k := range f.files {
		if rest, ok := strings.CutPrefix(k, r.Run+"/nas/"); ok && r.Path == "/nas" {
			out = append(out, sandbox.Entry{Path: "/nas/" + rest, Size: 1})
		}
	}
	return out, nil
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

func (f *fakeSandbox) Import(_ context.Context, r sandbox.ImportRequest) (string, error) {
	f.imports = append(f.imports, r)
	return "/workspace/kb/x", nil
}
func (f *fakeSandbox) Search(_ context.Context, r sandbox.SearchRequest) ([]sandbox.SearchHit, error) {
	f.searched = r.Runs
	return []sandbox.SearchHit{{Run: r.Runs[0], Path: "/nas/a.md", Excerpt: "…"}}, nil
}
func (f *fakeSandbox) Tools(_ context.Context, r sandbox.ToolsRequest) (sandbox.ToolsResult, error) {
	f.asked = r
	return f.tools, nil
}
func (f *fakeSandbox) Release(_ context.Context, run string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.released = append(f.released, run)
	return nil
}

// fakeHost is the host of native mode.
type fakeHost struct {
	hidden, tools string
	last          HostCommand
	answer        func(HostCommand) HostResult
	execs         [][5]string // computer, run, workspace, nas, fallback
	reaped        []string
}

func (f *fakeHost) ExecIn(_ context.Context, computer, run string, c HostCommand) (HostResult, error) {
	f.hidden, f.tools, f.last = c.Hide, c.Tools, c
	f.execs = append(f.execs, [5]string{computer, run, c.Workspace, c.NAS, c.Fallback})
	if f.answer != nil {
		return f.answer(c), nil
	}
	return HostResult{Stdout: "ok", Warnings: []string{"慢"}}, nil
}

func (f *fakeHost) Reap(_ context.Context, computer, run string) (int, error) {
	f.reaped = append(f.reaped, computer+"/"+run)
	return 1, nil
}

type archive []core.ArchivedRun

func (a archive) ListArchivedTeamRuns(context.Context, string) ([]core.ArchivedRun, error) {
	return a, nil
}

func (a archive) AddProjectTool(_ context.Context, t core.ProjectTool) (core.ProjectTool, error) {
	return t, nil
}
func (a archive) ListProjectTools(context.Context, string) ([]core.ProjectTool, error) {
	return nil, nil
}
func (a archive) DeleteProjectTool(context.Context, string, string) error { return nil }
func (a archive) ListRuns(context.Context, string, int) ([]core.Run, error) {
	return []core.Run{{ID: "live", Kind: core.RunTeam, Label: "正在做的", TeamName: "蓝队", Status: core.RunRunning}, {ID: "solo", Kind: core.RunSolo}}, nil
}

// boxRun is a run with computers.
type boxRun struct {
	moduletest.Run
	off bool
}

func (r *boxRun) Sandbox() bool { return !r.off }

func newRun(set core.ToolSettings) *boxRun {
	return &boxRun{Run: moduletest.Run{RunID: "run-9", Team: "team-1", Project: "p", KB: true, Snapshot: &core.ToolSnapshot{Settings: set},
		Download: &tools.Downloader{}, CallBudget: tools.NewBudget(0)}}
}

func names(ts []tools.Tool) string {
	var out []string
	for _, t := range ts {
		out = append(out, t.Spec().Name)
	}
	return strings.Join(out, " ")
}

func call(t *testing.T, ts []tools.Tool, name, in string) (string, error) {
	t.Helper()
	for _, x := range ts {
		if x.Spec().Name == name {
			return x.Call(context.Background(), tools.Env{}, json.RawMessage(in))
		}
	}
	t.Fatalf("no tool %s", name)
	return "", nil
}

// Who gets a computer, and what the prompt says about it.
func TestSeats(t *testing.T) {
	m, im := New(&fakeSandbox{}, nil, archive{}, nil, nil), NewImages(&fakeSandbox{})
	on, off := newRun(toolcfg.Defaults()), newRun(toolcfg.Defaults())
	off.off = true
	const computer = "sandbox_run sandbox_write_file sandbox_read_file sandbox_list_files sandbox_download install_tools"
	const alone = "sandbox_run sandbox_write_file sandbox_read_file sandbox_list_files sandbox_download install_tools sandbox_import"
	for role, want := range map[prompts.Role]string{prompts.Member: computer, prompts.Researcher: alone,
		prompts.Leader: computer + " project_files project_read_file project_import", prompts.Auditor: ""} {
		s := module.Seat{Role: role, AgentID: "a", Run: on, Files: &moduletest.Files{}, Vision: true}
		if got := names(m.Tools(context.Background(), s)); got != want {
			t.Errorf("%s: %q, want %q", role, got, want)
		}
		if (m.PromptLine(s) != "") != (want != "") || (im.PromptLine(s) != "") != (want != "") || (len(im.Tools(context.Background(), s)) == 1) != (want != "") {
			t.Errorf("%s: the lines and pictures go with the computer", role)
		}
		s.Run = off
		if m.Tools(context.Background(), s) != nil || m.PromptLine(s) != "" || im.Tools(context.Background(), s) != nil || im.PromptLine(s) != "" {
			t.Errorf("%s: a run without computers", role)
		}
	}
	on.KB, on.Download = false, nil
	if got := names(m.Tools(context.Background(), module.Seat{Role: prompts.Leader, Run: on, Files: &moduletest.Files{}})); got != "sandbox_run sandbox_write_file sandbox_read_file sandbox_list_files install_tools" {
		t.Errorf("without the knowledge base and the web: %s", got)
	}
}

func TestReady(t *testing.T) {
	ctx, set := context.Background(), toolcfg.Defaults()
	snap := &core.ToolSnapshot{Settings: set}
	if !New(&fakeSandbox{}, nil, nil, nil, nil).Ready(ctx, snap) || snap.SandboxRuntime != "runsc" {
		t.Fatalf("ready: %+v", snap)
	}
	if New(&fakeSandbox{down: true}, nil, nil, nil, nil).Ready(ctx, &core.ToolSnapshot{Settings: set}) {
		t.Fatal("the service is down")
	}
	set.SandboxMode, set.NativeComputer, set.NativeDataDir = toolcfg.SandboxModeNative, "host", "/srv/c"
	snap = &core.ToolSnapshot{Settings: set}
	if New(&fakeSandbox{}, nil, nil, nil, nil).Ready(ctx, snap) {
		t.Fatal("native mode needs a host")
	}
	if !New(&fakeSandbox{}, &fakeHost{}, nil, nil, nil).Ready(ctx, snap) || snap.SandboxRuntime != "native:host" {
		t.Fatalf("native: %+v", snap)
	}
	set.SandboxEnabled = false
	if New(&fakeSandbox{}, nil, nil, nil, nil).Ready(ctx, &core.ToolSnapshot{Settings: set}) || New(&fakeSandbox{}, nil, nil, nil, nil).Ready(ctx, nil) {
		t.Fatal("turned off")
	}
}

func TestToolsPassIdentityAndLimits(t *testing.T) {
	sb, set := &fakeSandbox{}, toolcfg.Defaults()
	set.SandboxTimeoutSec = 33
	files := &moduletest.Files{}
	ts := New(sb, nil, archive{}, nil, nil).Tools(context.Background(), module.Seat{Role: prompts.Member, AgentID: "member-2", Run: newRun(set), Files: files})
	out, err := call(t, ts, "sandbox_run", `{"command":"python3 -c 'print(6*7)'"}`)
	if err != nil || !strings.Contains(out, "42") {
		t.Fatalf("%v %s", err, out)
	}
	e := sb.execs[0]
	if e.Run != "run-9" || e.Agent != "member-2" || e.Access != sandbox.AccessMember || e.Limits.TimeoutSec != 33 || files.Commands != 1 {
		t.Fatalf("exec request: %+v, recorded %d", e, files.Commands)
	}
}

// Only files of finished missions can be imported.
func TestImport(t *testing.T) {
	sb := &fakeSandbox{}
	ts := New(sb, nil, archive{{RunID: "old"}}, nil, nil).Tools(context.Background(), module.Seat{Role: prompts.Researcher, AgentID: "researcher", Run: newRun(toolcfg.Defaults()), Files: &moduletest.Files{}})
	if _, err := call(t, ts, "sandbox_import", `{"ref":"live:/nas/a"}`); err == nil || len(sb.imports) != 0 {
		t.Fatal("a mission still going")
	}
	if out, err := call(t, ts, "sandbox_import", `{"ref":"old:/nas/a"}`); err != nil || !strings.Contains(out, "已复制到") || sb.imports[0].FromRun != "old" {
		t.Fatalf("import: %s %v", out, err)
	}
}

// The platform's own use of the shared directory.
func TestComputers(t *testing.T) {
	ctx, sb, r := context.Background(), &fakeSandbox{}, newRun(toolcfg.Defaults())
	m := New(sb, nil, nil, nil, nil)
	if _, err := m.WriteShared(ctx, r, "member-1", "/nas/a.txt", []byte("x")); err != nil {
		t.Fatal(err)
	}
	if p, b, err := m.ReadShared(ctx, r, "leader", "/nas/a.txt", 10); err != nil || p != "/nas/a.txt" || string(b) != "x" {
		t.Fatalf("read: %s %q %v", p, b, err)
	}
	if n, err := m.CopyShared(ctx, "run-9", "run-10"); err != nil || n != 1 || sb.files["run-10/nas/a.txt"] != "x" {
		t.Fatalf("copy: %d %v", n, err)
	}
	if err := m.DeleteShared(ctx, r, "member-1", "/nas/a.txt"); err != nil || sb.files["run-9/nas/a.txt"] != "" {
		t.Fatalf("delete: %v", err)
	}
	_ = m.Attach(ctx, r, "", "/nas/attachments/f", []byte("team"))
	_ = m.Attach(ctx, r, "researcher", "attachments/f", []byte("solo"))
	if sb.files["run-9/nas/attachments/f"] != "team" || sb.files["run-9/researcher/attachments/f"] != "solo" {
		t.Fatalf("attachments: %v", sb.files)
	}
	if _ = m.Release(ctx, "run-9"); len(sb.released) != 1 {
		t.Fatal("release")
	}
}

// A single agent's first command failed: its team directory did not exist
// and the host account may not create it in the run directory.
func TestNativeMode(t *testing.T) {
	h, set := &fakeHost{}, core.ToolSettings{SandboxMode: "native", NativeComputer: "host", NativeDataDir: "/srv/c"}
	m, r := New(&fakeSandbox{}, h, nil, nil, nil), newRun(set)
	for _, s := range []module.Seat{{Role: prompts.Researcher, AgentID: "solo"}, {Role: prompts.Member, AgentID: "member-1"}} {
		s.Run, s.Files = r, &moduletest.Files{}
		if out, err := call(t, m.Tools(context.Background(), s), "sandbox_run", `{"command":"ls /nas"}`); err != nil || !strings.Contains(out, "慢") {
			t.Fatalf("%s: %s %v", s.AgentID, out, err)
		}
	}
	if h.execs[0][3] != "/srv/c/runs/run-9/agents/solo/nas" || h.execs[1] != [5]string{"host", "run-9", "/srv/c/runs/run-9/agents/member-1", "/srv/c/runs/run-9/nas", "ls /srv/c/runs/run-9/nas"} {
		t.Fatalf("solo keeps its own, members share the team's: %v", h.execs)
	}
	if h.last.Home != "/srv/c/runs/run-9/homes/member-1" {
		t.Fatalf("a home of its own: %q", h.last.Home)
	}
	if h.hidden != "/srv/c/runs" {
		t.Fatalf("the other runs are hidden: %q", h.hidden)
	}
	m.FinishRun(context.Background(), r)
	m.FinishRun(context.Background(), newRun(toolcfg.Defaults()))
	if len(h.reaped) != 1 || h.reaped[0] != "host/run-9" {
		t.Fatalf("what it left running ends with the run: %v", h.reaped)
	}
}

func TestViewImageShowsPicturesToModelsThatSeeThem(t *testing.T) {
	fs := &fakeSandbox{files: map[string]string{}}
	var png bytes.Buffer
	_ = pngEncode(&png)
	who := sandbox.Who{Run: "run-9", Agent: "member-1", Access: sandbox.AccessMember}
	fs.files[key(who, "/nas/shot.png")] = png.String()
	fs.files[key(who, "/nas/notes.txt")] = "not a picture"
	seat := module.Seat{Role: prompts.Member, AgentID: "member-1", Run: newRun(toolcfg.Defaults())}
	if ts := NewImages(fs).Tools(context.Background(), seat); len(ts) != 0 {
		t.Fatal("a model that cannot see images should not get view_image")
	}
	seat.Vision = true
	ts := NewImages(fs).Tools(context.Background(), seat)
	ctx, meta := tools.WithMeta(context.Background())
	out, err := ts[0].Call(ctx, tools.Env{RunID: "run-9", AgentID: "member-1"}, json.RawMessage(`{"path":"/nas/shot.png"}`))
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
	if _, err := ts[0].Call(ctx, tools.Env{RunID: "run-9", AgentID: "member-1"}, json.RawMessage(`{"path":"/nas/cropped.png"}`)); err == nil || !strings.Contains(err.Error(), "damaged") {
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

func TestNativeDirsAndCommand(t *testing.T) {
	ws, nas := nativeDirs("/srv/collegent/data", sandbox.Who{Run: "run-1", Agent: "member-2"})
	if ws != "/srv/collegent/data/runs/run-1/agents/member-2" || nas != "/srv/collegent/data/runs/run-1/nas" {
		t.Fatalf("laid out as the sandbox service keeps them: %s %s", ws, nas)
	}
	for in, want := range map[string]string{
		"ls /workspace":                          "ls " + ws,
		"python3 /workspace/a.py > /nas/out.txt": "python3 " + ws + "/a.py > " + nas + "/out.txt",
		"cat '/nas/x y.txt'":                     "cat '" + nas + "/x y.txt'",
		"cd /nas && ls":                          "cd " + nas + " && ls",
		"tar -C/workspace -xf f.tar":             "tar -C/workspace -xf f.tar", // not at a path start: left alone
		"ls /home/u/workspace /nasty":            "ls /home/u/workspace /nasty",
		"ls -la /workspace /nas":                 "ls -la " + ws + " " + nas,
		"X=/nas/a.txt; echo $X":                  "X=" + nas + "/a.txt; echo $X",
		"convert x.png /tmp/spec.png":            "convert x.png " + ws + "/tmp/spec.png",
		"python3 -c \"open('/tmp/a','w')\"":      "python3 -c \"open('" + ws + "/tmp/a','w')\"",
		"ls /var/tmp /tmpfile":                   "ls /var/tmp /tmpfile",
	} {
		if got := nativeCommand(in, ws, nas); got != want {
			t.Errorf("%q → %q, want %q", in, got, want)
		}
	}
}

// The file tools find what commands put in /tmp: both are tmp/ in the
// workspace, not the host's own /tmp.
func TestNativeFilePathTmp(t *testing.T) {
	for in, want := range map[string]string{
		"/tmp/spec89.png": "/workspace/tmp/spec89.png",
		"/tmp":            "/workspace/tmp",
		"/tmp/../etc/x":   "/tmp/../etc/x",
		"/nas/a.png":      "/nas/a.png",
		"tmp/a.png":       "tmp/a.png",
	} {
		if got := nativeFilePath(in); got != want {
			t.Errorf("%q → %q, want %q", in, got, want)
		}
	}
}

// Who sees which other teams' files (12-23: only leaders and the Commander).
func TestOtherTeamsFiles(t *testing.T) {
	ctx, sb := context.Background(), &fakeSandbox{files: map[string]string{
		"old/nas/a.md": "交付的", "peer/nas/draft.md": "半成品", "live/nas/x.md": "别人的半成品", "old/member-1/secret.txt": "队员自己的"}}
	m := New(sb, nil, archive{{RunID: "old", MissionTitle: "上一次"}, {RunID: "run-9"}}, nil, nil)
	files, r := &moduletest.Files{}, newRun(toolcfg.Defaults())
	leader := module.Seat{Role: prompts.Leader, AgentID: "leader", Run: r, Files: files}
	ts := m.Tools(ctx, leader)

	out, err := call(t, ts, "project_files", `{}`)
	if err != nil || !strings.Contains(out, `"old"`) || strings.Contains(out, "run-9") || strings.Contains(out, "live") {
		t.Fatalf("delivered work, without its own and without unfinished: %s %v", out, err)
	}
	if out, err := call(t, ts, "project_read_file", `{"ref":"old:/nas/a.md"}`); err != nil || !strings.Contains(out, "交付的") {
		t.Fatalf("read: %s %v", out, err)
	}
	for _, ref := range []string{"live:/nas/x.md", "peer:/nas/draft.md", "old:/nas/../member-1/secret.txt", "old:/workspace/x", "a.md"} {
		for _, name := range []string{"project_read_file", "project_import"} {
			if out, err := call(t, ts, name, `{"ref":"`+ref+`"}`); err == nil {
				t.Errorf("%s %s: %s", name, ref, out)
			}
		}
	}
	if _, err := call(t, ts, "project_files", `{"run_id":"live"}`); err == nil {
		t.Error("listing an unfinished run")
	}

	// Bringing a file in: copied by the platform, with where it came from.
	if out, err := call(t, ts, "project_import", `{"ref":"old:/nas/a.md"}`); err != nil || !strings.Contains(out, "上一次") {
		t.Fatalf("import: %s %v", out, err)
	}
	if im := sb.imports[0]; im.FromRun != "old" || im.To != "/nas/imported/a.md" || im.Run != "run-9" || im.Access != sandbox.AccessMember {
		t.Fatalf("import request: %+v", im)
	}
	if o := files.Origins(ctx)["nas/imported/a.md"]; o.How != module.MadeByImport || !strings.Contains(module.DescribeOrigin(o, nil), "上一次") {
		t.Fatalf("origin: %+v", o)
	}
	if _, err := call(t, ts, "project_import", `{"ref":"old:/nas/a.md","to":"/workspace/a.md"}`); err == nil {
		t.Error("it goes to the team, not to the leader alone")
	}

	// Teams working together see each other's work in progress; a mission
	// that starts from nothing sees no earlier work.
	r.Mates, r.KB = []module.Peer{{Run: "peer", Name: "板2"}}, false
	ts = m.Tools(ctx, leader)
	if out, err := call(t, ts, "project_read_file", `{"ref":"peer:/nas/draft.md"}`); err != nil || !strings.Contains(out, "半成品") {
		t.Fatalf("a peer's: %s %v", out, err)
	}
	if _, err := call(t, ts, "project_read_file", `{"ref":"old:/nas/a.md"}`); err == nil {
		t.Error("without the knowledge base there are no earlier results")
	}

	// The Commander sees every team run, live ones too, and only looks.
	cts := m.Tools(ctx, module.Seat{Role: prompts.Commander, AgentID: "commander", Run: &moduletest.Run{RunID: "conv", Project: "p"}})
	if names(cts) != "project_files" {
		t.Fatalf("commander: %s", names(cts))
	}
	if out, err := call(t, cts, "project_files", `{"query":"x"}`); err != nil || strings.Join(sb.searched, " ") != "live" || !strings.Contains(out, "蓝队") || !strings.Contains(out, "running") {
		t.Fatalf("commander search: %s %v", out, err)
	}
	if out, err := call(t, cts, "project_files", `{"run_id":"live"}`); err != nil || !strings.Contains(out, "live:/nas/x.md") {
		t.Fatalf("commander list: %s %v", out, err)
	}
}

// The Commander's computer (12-23): to look into things, given up when the
// reply is over; files of the teams come as copies.
func TestCommandersComputer(t *testing.T) {
	ctx, h := context.Background(), &fakeHost{}
	sb := &fakeSandbox{files: map[string]string{"live/nas/x.md": "半成品"}}
	r := newRun(core.ToolSettings{SandboxMode: "native", NativeComputer: "host", NativeDataDir: "/srv/c"})
	r.RunID, r.Team, r.KB = "conv", "", false
	m := New(sb, h, archive{}, nil, nil)
	files := &moduletest.Files{}
	ts := m.Tools(ctx, module.Seat{Role: prompts.Commander, AgentID: "commander", Run: r, Files: files})
	if names(ts) != "sandbox_run sandbox_write_file sandbox_read_file sandbox_list_files sandbox_download install_tools project_files project_import" {
		t.Fatalf("tools: %s", names(ts))
	}
	m.ReplyEnded(ctx, r)
	if len(sb.released)+len(h.reaped) != 0 {
		t.Fatal("a reply that ran nothing has nothing to end")
	}
	if _, err := call(t, ts, "sandbox_run", `{"command":"ls"}`); err != nil {
		t.Fatal(err)
	}
	if e := h.execs[0]; e[1] != "conv" || e[2] != "/srv/c/runs/conv/agents/commander" || e[3] != "/srv/c/runs/conv/agents/commander/nas" || h.hidden != "/srv/c/runs" {
		t.Fatalf("a workspace of its own, without the runs: %v", e)
	}
	m.ReplyEnded(ctx, r)
	m.ReplyEnded(ctx, r)
	if len(sb.released) != 1 || len(h.reaped) != 1 || h.reaped[0] != "host/conv" {
		t.Fatalf("ended once, after the reply that used it: %v %v", sb.released, h.reaped)
	}
	if out, err := call(t, ts, "project_import", `{"ref":"live:/nas/x.md"}`); err != nil || !strings.Contains(out, "蓝队") {
		t.Fatalf("import: %s %v", out, err)
	}
	if im := sb.imports[0]; im.To != "/workspace/runs/live/nas/x.md" || im.Run != "conv" || im.Agent != "commander" || im.Access != sandbox.AccessSolo {
		t.Fatalf("a copy on its own computer: %+v", im)
	}
}
