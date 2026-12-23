package sandbox

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// toolsDockerd is Docker as installing tools sees it: images by name,
// containers with the image they started from, and one answer for commands.
type toolsDockerd struct {
	images  map[string]imageJSON // by tag and by ID
	started []map[string]any     // the containers asked for
	removed []string
	output  string
	exit    int
	command string
	commits int
}

func (d *toolsDockerd) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p := strings.TrimPrefix(r.URL.Path, apiVersion)
	body, _ := io.ReadAll(r.Body)
	switch {
	case r.Method == "GET" && strings.HasPrefix(p, "/images/"):
		im, ok := d.images[strings.TrimSuffix(strings.TrimPrefix(p, "/images/"), "/json")]
		if !ok {
			http.Error(w, `{"message":"no such image"}`, 404)
			return
		}
		_ = json.NewEncoder(w).Encode(im)
	case r.Method == "POST" && p == "/commit":
		d.commits++
		im := imageJSON{ID: "sha256:made" + string(rune('0'+d.commits))}
		_ = json.Unmarshal(body, &im.Config)
		d.images[r.URL.Query().Get("repo")+":"+r.URL.Query().Get("tag")], d.images[im.ID] = im, im
		_, _ = w.Write([]byte(`{"Id":"` + im.ID + `"}`))
	case p == "/containers/create":
		var spec map[string]any
		_ = json.Unmarshal(body, &spec)
		d.started = append(d.started, spec)
		_, _ = w.Write([]byte(`{"Id":"` + r.URL.Query().Get("name") + `"}`))
	case strings.HasPrefix(p, "/containers/") && strings.HasSuffix(p, "/exec"):
		var in struct{ Cmd []string }
		_ = json.Unmarshal(body, &in)
		d.command = strings.Join(in.Cmd, " ")
		_, _ = w.Write([]byte(`{"Id":"x"}`))
	case p == "/exec/x/start":
		h := make([]byte, 8)
		h[0] = 1
		binary.BigEndian.PutUint32(h[4:], uint32(len(d.output)))
		_, _ = w.Write(append(h, d.output...))
	case p == "/exec/x/json":
		_ = json.NewEncoder(w).Encode(map[string]any{"ExitCode": d.exit})
	case r.Method == "DELETE":
		d.removed = append(d.removed, p)
		if n, ok := strings.CutPrefix(p, "/images/"); ok {
			delete(d.images, n)
		}
	}
}

const project = "01a28cbc-bcdc-7905-ba1d-b7f9b84e117b"

func toolsManager(t *testing.T) (*Manager, *toolsDockerd) {
	t.Helper()
	d := &toolsDockerd{images: map[string]imageJSON{"base": {ID: "sha256:base"}}, output: "@pkg fping 5\n@done\n"}
	socket := filepath.Join(t.TempDir(), "docker.sock")
	l, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: d}
	go func() { _ = srv.Serve(l) }()
	t.Cleanup(func() { _ = srv.Close() })
	return &Manager{cfg: Config{DataRoot: t.TempDir(), Image: "base", Log: slog.New(slog.DiscardHandler)}, d: newDocker(socket), volume: "vol", runtime: "runsc",
		boxes: map[string]*box{}, creating: map[string]chan struct{}{}, freed: make(chan struct{}, 1)}, d
}

func imageOf(spec map[string]any) string { s, _ := spec["Image"].(string); return s }

func TestToolsBecomeTheProjectsImage(t *testing.T) {
	ctx := context.Background()
	m, d := toolsManager(t)
	me := Who{Run: "01a28cbc-0000-7905-ba1d-b7f9b84e117b", Agent: "member-1", Access: AccessSolo, Project: project}
	mate := me
	mate.Agent = "member-2"
	lim := Limits{MaxContainers: 9}
	for _, w := range []Who{me, mate} {
		b, err := m.acquire(ctx, w, lim)
		if err != nil || b.image != "base" {
			t.Fatalf("before: %+v %v", b, err)
		}
		m.release(b)
	}
	ask := func(pkgs, all string) ToolsResult {
		t.Helper()
		res, err := m.Tools(ctx, ToolsRequest{Project: project, Run: me.Run, Agent: me.Agent, Packages: strings.Fields(pkgs), All: strings.Fields(all), MaxBytes: 99})
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	ask("fping", "fping")
	in := d.started[2]
	host, _ := in["HostConfig"].(map[string]any)
	if imageOf(in) != "base" || in["User"] != "0:0" || host["Runtime"] != "runc" || host["NetworkMode"] != nil || !strings.Contains(d.command, "PKGS='fping'") {
		t.Fatalf("the installer: %v", in)
	}
	// Whoever asked has it at once; the others keep what they are running.
	b, _ := m.acquire(ctx, me, lim)
	if b.image != "sha256:made1" {
		t.Fatalf("the agent that asked: %+v", b)
	}
	if b, _ := m.acquire(ctx, mate, lim); b.image != "base" {
		t.Fatalf("a teammate's computer was replaced: %+v", b)
	}
	if spec := d.started[3]; imageOf(spec) != "sha256:made1" || spec["User"] != "1000:1000" || spec["NetworkDisabled"] != true {
		t.Fatalf("still an agent's closed computer: %v", spec)
	}

	// The next goes on top; taking one away, or a new sandbox image, starts over.
	ask("shar", "shar fping")
	if s := d.started[4]; imageOf(s) != "sha256:made1" || !strings.Contains(d.command, "PKGS='shar'") {
		t.Fatalf("on top: %s", imageOf(s))
	}
	ask("", "shar")
	if s := d.started[len(d.started)-1]; imageOf(s) != "base" || !strings.Contains(d.command, "PKGS='shar'") {
		t.Fatalf("without one: %s", imageOf(s))
	}
	d.images["base"] = imageJSON{ID: "sha256:base2"}
	ask("x11", "x11 shar")
	if s := d.started[len(d.started)-1]; imageOf(s) != "base" || !strings.Contains(d.command, "PKGS='x11 shar'") {
		t.Fatalf("on the new sandbox image, with everything: %s %s", imageOf(s), d.command[:40])
	}

	// A failed install changes nothing.
	was := m.imageFor(ctx, project)
	d.output, d.exit = "@missing nope \n", 3
	if res := ask("nope", "nope shar"); res.ExitCode != 3 || m.imageFor(ctx, project) != was {
		t.Fatalf("failed: %+v", res)
	}
	// Nothing left, or the project deleted: back to the sandbox image.
	ask("", "")
	if m.imageFor(ctx, project) != "base" || d.images[m.toolsTag(project)].ID != "" {
		t.Fatal("the image stays although nothing is installed")
	}
	if _, err := m.Tools(ctx, ToolsRequest{Project: project, Packages: []string{"a;reboot"}, All: []string{"a"}}); err == nil {
		t.Fatal("a bad name")
	}
	// The installer never stays.
	n := 0
	for _, r := range d.removed {
		if strings.Contains(r, "ma-sbx-tools-") {
			n++
		}
	}
	if n < 5 {
		t.Fatalf("installers removed: %d", n)
	}
}

// An agent's home is kept with its run, but is not among the run's files.
func TestHomesAreNotFiles(t *testing.T) {
	ctx := context.Background()
	m := &Manager{cfg: Config{DataRoot: t.TempDir(), Log: slog.New(slog.DiscardHandler)}}
	w := Who{Run: project, Agent: "member-1", Access: AccessSolo, Home: true}
	if _, err := m.List(ctx, ListRequest{Who: w, Path: "/workspace"}); err != nil {
		t.Skip("needs to hand directories to the agents' account: ", err)
	}
	home := filepath.Join(m.runDir(project), HomesDir, "member-1")
	if err := os.WriteFile(filepath.Join(home, ".netrc"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(m.agentDir(w), HomesDir), 0o755); err != nil {
		t.Fatal(err)
	}
	es, err := m.Tree(ctx, project)
	var got []string
	for _, e := range es {
		got = append(got, e.Path)
	}
	if err != nil || strings.Join(got, " ") != "agents agents/member-1 agents/member-1/homes" {
		t.Fatalf("tree: %v %v", got, err)
	}
	if err := os.RemoveAll(m.runDir(project)); err != nil {
		t.Fatal(err)
	}
	w.Home = false
	if _, err := m.List(ctx, ListRequest{Who: w, Path: "/workspace"}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(home); err == nil {
		t.Fatal("a home nobody needs")
	}
}
