package sandboxmod

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/module"
	"github.com/minbx/collegent/internal/module/moduletest"
	"github.com/minbx/collegent/internal/prompts"
	"github.com/minbx/collegent/internal/sandbox"
	"github.com/minbx/collegent/internal/store"
	"github.com/minbx/collegent/internal/tools"
)

// toolStore keeps the record of installed tools.
type toolStore struct {
	archive
	tools []core.ProjectTool
}

func (s *toolStore) AddProjectTool(_ context.Context, t core.ProjectTool) (core.ProjectTool, error) {
	s.tools = append(s.tools, t)
	return t, nil
}
func (s *toolStore) ListProjectTools(_ context.Context, project string) ([]core.ProjectTool, error) {
	var out []core.ProjectTool
	for _, t := range s.tools {
		if t.ProjectID == project {
			out = append(out, t)
		}
	}
	return out, nil
}
func (s *toolStore) DeleteProjectTool(_ context.Context, _, id string) error {
	for i, t := range s.tools {
		if t.ID == id {
			s.tools = append(s.tools[:i], s.tools[i+1:]...)
			return nil
		}
	}
	return store.ErrNotFound
}

var nativeSettings = core.ToolSettings{SandboxMode: "native", NativeComputer: "host", NativeDataDir: "/srv/c"}

func installing(answer HostResult) (*fakeHost, *toolStore, *Module, []tools.Tool) {
	h, st := &fakeHost{answer: func(HostCommand) HostResult { return answer }}, &toolStore{}
	m := New(&fakeSandbox{}, h, st, func() core.ToolSettings { return nativeSettings }, nil)
	ts := m.Tools(context.Background(), module.Seat{Role: prompts.Member, AgentID: "member-1", Run: newRun(nativeSettings), Files: &moduletest.Files{}})
	return h, st, m, ts
}

func TestInstallTools(t *testing.T) {
	h, st, _, ts := installing(HostResult{Stdout: "@bytes 2048\n@cmd uudecode\n@cmd uudecode\n@cmd shar\n@pkg sharutils 1:4.15\n@done\n"})
	out, err := call(t, ts, "install_tools", `{"packages":["sharutils"," Sharutils "],"why":"解码附件"}`)
	if err != nil || strings.Count(out, "uudecode") != 1 || !strings.Contains(out, "sharutils 1:4.15") {
		t.Fatalf("install: %s %v", out, err)
	}
	// It runs as the project's, sees no agent's files and no earlier tools,
	// and does nothing where the tools could not be shown.
	e := h.execs[0]
	if e[1] != "p" || e[2] != "/srv/c/runs/p/agents/tools" || h.last.Tools != "" || !strings.Contains(h.last.Command, "PKGS='sharutils'") || h.last.Fallback != "exit 97" {
		t.Fatalf("installer: %v %+v", e, h.last.Command[:80])
	}
	if len(st.tools) != 1 || st.tools[0].Why != "解码附件" || st.tools[0].AgentID != "member-1" || st.tools[0].RunID != "run-9" || st.tools[0].Bytes != 2048 || len(st.tools[0].Commands) != 2 {
		t.Fatalf("on record: %+v", st.tools)
	}
	// Every command of the project's agents gets them.
	if _, err := call(t, ts, "sandbox_run", `{"command":"uudecode x"}`); err != nil || h.tools != "/srv/c/runs/p/agents/tools" {
		t.Fatalf("tools dir %q %v", h.tools, err)
	}
	for _, bad := range []string{`[]`, `["a; rm -rf /"]`, `["$(id)"]`, `["-o"]`, `["x'y"]`, `["../x"]`} {
		n := len(h.execs)
		if _, err := call(t, ts, "install_tools", `{"packages":`+bad+`,"why":"x"}`); err == nil || len(h.execs) != n {
			t.Errorf("%s must not reach the host: %v", bad, err)
		}
	}
}

func TestInstallToolsSaysWhyNot(t *testing.T) {
	for _, c := range []struct {
		res  HostResult
		want string
	}{
		{HostResult{ExitCode: 3, Stdout: "@missing uudecode sharutils \n"}, "uudecode（可能是这些包：sharutils）"},
		{HostResult{ExitCode: 3, Stdout: "@missing nope \n"}, "没找到"},
		{HostResult{ExitCode: 4, Stdout: "@log E: Unable to fetch\n"}, "Unable to fetch"},
		{HostResult{ExitCode: 5}, "已经撤回"},
		{HostResult{ExitCode: 6, Stdout: "@bytes 3221225472\n"}, "超过"},
		{HostResult{ExitCode: 97}, "请管理员"},
		{HostResult{ExitCode: 98, Stdout: "@system Fedora Linux 41\n"}, "Fedora Linux 41，没有 apt"},
	} {
		_, st, _, ts := installing(c.res)
		if _, err := call(t, ts, "install_tools", `{"packages":["uudecode"],"why":"x"}`); err == nil || !strings.Contains(err.Error(), c.want) || len(st.tools) != 0 {
			t.Errorf("%+v: %v", c.res, err)
		}
	}
	if _, st, _, ts := installing(HostResult{Stdout: "@already\n"}); true {
		if out, err := call(t, ts, "install_tools", `{"packages":["fping"],"why":"x"}`); err != nil || !strings.Contains(out, "已经装好") || len(st.tools) != 0 {
			t.Errorf("already: %s %v", out, err)
		}
	}
}

// In containers the sandbox service makes the project an image with everything
// it is to have.
func TestInstallToolsInContainers(t *testing.T) {
	sb := &fakeSandbox{tools: sandbox.ToolsResult{Stdout: "@pkg fping 5\n@cmd fping\n@done\n"}}
	st := &toolStore{tools: []core.ProjectTool{{ID: "old", ProjectID: "p", Packages: []string{"sharutils", "fping"}, Commands: []string{"uudecode"}}}}
	set := core.ToolSettings{SandboxMode: "runc"}
	m := New(sb, nil, st, func() core.ToolSettings { return set }, nil)
	ts := m.Tools(context.Background(), module.Seat{Role: prompts.Member, AgentID: "member-1", Run: newRun(set), Files: &moduletest.Files{}})
	if out, err := call(t, ts, "install_tools", `{"packages":["fping"],"why":"x"}`); err != nil || !strings.Contains(out, "重新启动过") {
		t.Fatalf("install: %s %v", out, err)
	}
	if r := sb.asked; r.Project != "p" || r.Run != "run-9" || r.Agent != "member-1" || strings.Join(r.Packages, " ") != "fping" || strings.Join(r.All, " ") != "fping sharutils" {
		t.Fatalf("request: %+v", r)
	}
	if h := m.missingHint(context.Background(), "p", false, "sh: 1: uudecode: not found"); !strings.Contains(h, "再填一次 sharutils") {
		t.Fatalf("a teammate installed it: %s", h)
	}
	mux := http.NewServeMux()
	m.Routes(mux, moduletest.HTTP{})
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest("DELETE", "/api/projects/p/tools/old", nil))
	if w.Code != 204 || len(sb.asked.Packages) != 0 || strings.Join(sb.asked.All, " ") != "fping" {
		t.Fatalf("remove: %d %+v", w.Code, sb.asked)
	}
}

func TestMissingHint(t *testing.T) {
	for out, want := range map[string]string{
		"sh: 1: xxd: not found\nsh: 2: bkcrack: not found": "没有 xxd、bkcrack",
		"/workspace/a.sh: line 3: jq: command not found":   "没有 jq",
		"sudo: /etc/sudo.conf is owned by uid 65534, should be 0\nsudo: /usr/bin/sudo must be owned by uid 0 and have the setuid bit set": "不能用 sudo",
		"sudo: a password is required":    "不能用 sudo",
		"404 page not found":              "",
		"error: package foo not found":    "",
		"grep: pattern not found in file": "",
		"ModuleNotFoundError: No module":  "",
	} {
		if got := New(nil, nil, archive{}, nil, nil).missingHint(context.Background(), "p", true, out); (want == "") != (got == "") || !strings.Contains(got, want) {
			t.Errorf("%q: %q, want %q", out, got, want)
		}
	}
}

func TestToolsPage(t *testing.T) {
	h, st, m, ts := installing(HostResult{Stdout: "@pkg a 1\n@done\n"})
	if _, err := call(t, ts, "install_tools", `{"packages":["fping"],"why":"x"}`); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	m.Routes(mux, moduletest.HTTP{})
	do := func(method, path string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(method, path, nil))
		return w
	}
	id := st.tools[0].ID
	if w := do("GET", "/api/projects/p/tools"); w.Code != 200 || !strings.Contains(w.Body.String(), "fping") {
		t.Fatalf("list: %d %s", w.Code, w.Body)
	}
	n := len(h.execs)
	if w := do("DELETE", "/api/projects/other/tools/"+id); w.Code != 404 || len(h.execs) != n {
		t.Fatalf("another project's: %d", w.Code)
	}
	if w := do("DELETE", "/api/projects/p/tools/"+id); w.Code != 204 || len(st.tools) != 0 || !strings.Contains(h.last.Command, "ACT=remove") || !strings.Contains(h.last.Command, "PKGS='"+id+"'") {
		t.Fatalf("remove: %d %s", w.Code, w.Body)
	}
}

// The script itself, with stand-ins for apt: what it installs is where
// commands look for it. (/etc/os-release once replaced $ID, and the link
// they follow led nowhere although the install said it was done.)
func TestInstallScriptLeadsToTheTools(t *testing.T) {
	dir, bin := t.TempDir(), t.TempDir()
	for name, body := range map[string]string{
		"apt-cache": `echo "  Candidate: 1"`,
		"apt-get": `for a; do case "$a" in Dir::Cache::archives=*) d=${a#*=} ;; --print-uris) echo "'http://x' x_1_amd64.deb 10 H"; exit ;; esac; done
: >"$d/$PKG_1.deb"`,
		"dpkg-deb": `case "$1" in -x) mkdir -p "$3/usr/bin"; n=$(basename "$2"); : >"$3/usr/bin/${n%%_*}" ;; -f) echo v ;; esac`,
		"unshare":  "exit 0",
	} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	run := func(act, id, pkg string) string {
		cmd := exec.Command("sh", "-c", strings.ReplaceAll(sandbox.ArchiveScript+installScript, "/workspace", dir))
		cmd.Env = append(os.Environ(), "PATH="+bin+":"+os.Getenv("PATH"), "ACT="+act, "ID="+id, "PKGS="+pkg, "MAX=1000", "PKG_1="+pkg+"_1_amd64")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%s %s: %v\n%s", act, pkg, err, out)
		}
		return string(out)
	}
	has := func(names ...string) {
		t.Helper()
		es, err := os.ReadDir(filepath.Join(dir, "current", "usr", "bin"))
		var got []string
		for _, e := range es {
			got = append(got, e.Name())
		}
		if err != nil && len(names) > 0 || strings.Join(got, " ") != strings.Join(names, " ") {
			t.Fatalf("commands find %v (%v), want %v", got, err, names)
		}
	}
	if out := run("add", "one", "fping"); !strings.Contains(out, "@done") || !strings.Contains(out, "@cmd fping") {
		t.Fatalf("add:\n%s", out)
	}
	has("fping")
	run("add", "two", "shar")
	has("fping", "shar")
	if out := run("add", "three", "shar"); !strings.Contains(out, "@already") {
		t.Fatalf("again:\n%s", out)
	}
	run("remove", "four", "one")
	has("shar")
	run("remove", "five", "two")
	has()
}
