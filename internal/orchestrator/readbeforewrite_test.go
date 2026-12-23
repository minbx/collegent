package orchestrator

// read-before-write: the file tools refuse to replace a file the agent did
// not read in this run, and refuse one that changed since it was read.

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/eventbus"
	"github.com/minbx/collegent/internal/sandbox"
	"github.com/minbx/collegent/internal/toolcfg"
	"github.com/minbx/collegent/internal/tools"
)

// newWriteRun builds a run whose member can write files, with the sandbox
// tools it gets.
func newWriteRun(t *testing.T, fs *fakeSandbox, runID string, ms core.Mission) (*Runner, *runState, map[string]tools.Tool) {
	t.Helper()
	st := newMemStore()
	r := New(onSandbox(Options{Store: st, Bus: eventbus.New(), Endpoints: testEndpoints}, fs))
	rs := &runState{id: runID, r: r, sandboxOn: true, mission: ms,
		kit: toolcfg.Kit{Snapshot: &core.ToolSnapshot{Settings: toolcfg.Defaults()}, Downloader: &tools.Downloader{}, Budget: tools.NewBudget(0)}}
	ts := map[string]tools.Tool{}
	for _, x := range sandboxToolsOf(r, rs, "member-1") {
		ts[x.Spec().Name] = x
	}
	return r, rs, ts
}

func memberWho(runID string) sandbox.Who {
	return sandbox.Who{Run: runID, Agent: "member-1", Access: sandbox.AccessMember}
}

func callFileTool(t *testing.T, tl tools.Tool, in map[string]string) (string, error) {
	t.Helper()
	if tl == nil {
		t.Fatal("the tool is not there")
	}
	raw, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	return tl.Call(context.Background(), tools.Env{RunID: "run-rbw", AgentID: "member-1"}, raw)
}

// TestReadBeforeWriteRefusesUnreadFile: writing a file nobody read is refused,
// the message names the path, and the file is left alone.
func TestReadBeforeWriteRefusesUnreadFile(t *testing.T) {
	fs := &fakeSandbox{files: map[string]string{}}
	_, rs, ts := newWriteRun(t, fs, "run-rbw", core.Mission{})
	who := memberWho("run-rbw")
	fs.files[key(who, "/workspace/app.py")] = "print(1)\n"

	_, err := callFileTool(t, ts["sandbox_write_file"], map[string]string{"path": "/workspace/app.py", "content": "print(2)\n"})
	if err == nil {
		t.Fatal("a write to a file that was not read must be refused")
	}
	if !strings.Contains(err.Error(), "/workspace/app.py") {
		t.Fatalf("the error must name the path: %v", err)
	}
	if !strings.Contains(err.Error(), "必须先读取该文件才能修改") {
		t.Fatalf("the error must say the file has to be read first: %v", err)
	}
	if got := fs.files[key(who, "/workspace/app.py")]; got != "print(1)\n" {
		t.Fatalf("the file must not be touched: %q", got)
	}
	if n := rs.reads.RefusedCount(); n != 1 {
		t.Fatalf("the refusal must be counted: %d", n)
	}
}

// TestReadBeforeWriteAllowsWriteAfterRead: read, then write, works.
func TestReadBeforeWriteAllowsWriteAfterRead(t *testing.T) {
	fs := &fakeSandbox{files: map[string]string{}}
	_, rs, ts := newWriteRun(t, fs, "run-rbw", core.Mission{})
	who := memberWho("run-rbw")
	fs.files[key(who, "/workspace/app.py")] = "print(1)\n"

	if out, err := callFileTool(t, ts["sandbox_read_file"], map[string]string{"path": "/workspace/app.py"}); err != nil || !strings.Contains(out, "print(1)") {
		t.Fatalf("read: %v %s", err, out)
	}
	if _, err := callFileTool(t, ts["sandbox_write_file"], map[string]string{"path": "/workspace/app.py", "content": "print(2)\n"}); err != nil {
		t.Fatalf("a file that was read may be written: %v", err)
	}
	if got := fs.files[key(who, "/workspace/app.py")]; got != "print(2)\n" {
		t.Fatalf("the write must land: %q", got)
	}
	if n := rs.reads.RefusedCount(); n != 0 {
		t.Fatalf("nothing should have been refused: %d", n)
	}
	// A second write without reading again is fine: the gate knows the new hash.
	if _, err := callFileTool(t, ts["sandbox_write_file"], map[string]string{"path": "/workspace/app.py", "content": "print(3)\n"}); err != nil {
		t.Fatalf("a write after our own write must pass: %v", err)
	}
}

// TestReadBeforeWriteRefusesStaleHash: the file changed on disk after the
// read (someone else's write, a command) — the write is refused.
func TestReadBeforeWriteRefusesStaleHash(t *testing.T) {
	fs := &fakeSandbox{files: map[string]string{}}
	_, rs, ts := newWriteRun(t, fs, "run-rbw", core.Mission{})
	who := memberWho("run-rbw")
	fs.files[key(who, "/workspace/app.py")] = "print(1)\n"

	if _, err := callFileTool(t, ts["sandbox_read_file"], map[string]string{"path": "/workspace/app.py"}); err != nil {
		t.Fatal(err)
	}
	// Something else changes the file under the agent: a teammate, a command.
	fs.files[key(who, "/workspace/app.py")] = "print(1)\n# someone else was here\n"

	_, err := callFileTool(t, ts["sandbox_write_file"], map[string]string{"path": "/workspace/app.py", "content": "print(2)\n"})
	if err == nil {
		t.Fatal("a file that changed after the read must be refused")
	}
	if !strings.Contains(err.Error(), "该文件在你读取之后已被修改") || !strings.Contains(err.Error(), "/workspace/app.py") {
		t.Fatalf("the error must say the file changed and name it: %v", err)
	}
	if got := fs.files[key(who, "/workspace/app.py")]; !strings.Contains(got, "someone else") {
		t.Fatalf("the other change must survive: %q", got)
	}
	// Reading again makes the write possible.
	if _, err := callFileTool(t, ts["sandbox_read_file"], map[string]string{"path": "/workspace/app.py"}); err != nil {
		t.Fatal(err)
	}
	if _, err := callFileTool(t, ts["sandbox_write_file"], map[string]string{"path": "/workspace/app.py", "content": "print(2)\n"}); err != nil {
		t.Fatalf("after reading it again the write must pass: %v", err)
	}
	if n := rs.reads.RefusedCount(); n != 1 {
		t.Fatalf("one refusal expected: %d", n)
	}
}

// TestReadBeforeWriteAllowsNewFile: a file that is not there yet needs no read.
func TestReadBeforeWriteAllowsNewFile(t *testing.T) {
	fs := &fakeSandbox{files: map[string]string{}}
	_, _, ts := newWriteRun(t, fs, "run-rbw", core.Mission{})
	who := memberWho("run-rbw")

	if _, err := callFileTool(t, ts["sandbox_write_file"], map[string]string{"path": "/workspace/new.py", "content": "print(1)\n"}); err != nil {
		t.Fatalf("a new file may be written without reading: %v", err)
	}
	if got := fs.files[key(who, "/workspace/new.py")]; got != "print(1)\n" {
		t.Fatalf("the new file: %q", got)
	}
	// In a directory that does not exist yet either.
	if _, err := callFileTool(t, ts["sandbox_write_file"], map[string]string{"path": "/workspace/deep/dir/x.py", "content": "x"}); err != nil {
		t.Fatalf("a new file in a new directory: %v", err)
	}
}

// TestReadBeforeWriteIsPerRun: what one run read says nothing about another
// run (same path, same agent name).
func TestReadBeforeWriteIsPerRun(t *testing.T) {
	fs := &fakeSandbox{files: map[string]string{}}
	r, _, first := newWriteRun(t, fs, "run-rbw", core.Mission{})
	rs2 := &runState{id: "run-rbw2", r: r, sandboxOn: true,
		kit: toolcfg.Kit{Snapshot: &core.ToolSnapshot{Settings: toolcfg.Defaults()}, Downloader: &tools.Downloader{}, Budget: tools.NewBudget(0)}}
	second := map[string]tools.Tool{}
	for _, x := range sandboxToolsOf(r, rs2, "member-1") {
		second[x.Spec().Name] = x
	}
	fs.files[key(memberWho("run-rbw"), "/workspace/app.py")] = "print(1)\n"
	fs.files[key(memberWho("run-rbw2"), "/workspace/app.py")] = "print(1)\n"

	if _, err := callFileTool(t, first["sandbox_read_file"], map[string]string{"path": "/workspace/app.py"}); err != nil {
		t.Fatal(err)
	}
	if _, err := callFileTool(t, first["sandbox_write_file"], map[string]string{"path": "/workspace/app.py", "content": "print(2)\n"}); err != nil {
		t.Fatalf("run 1 read it, run 1 may write it: %v", err)
	}
	_, err := callFileTool(t, second["sandbox_write_file"], map[string]string{"path": "/workspace/app.py", "content": "print(9)\n"})
	if err == nil || !strings.Contains(err.Error(), "必须先读取该文件才能修改") {
		t.Fatalf("the second run must read the file itself: %v", err)
	}
	if got := fs.files[key(memberWho("run-rbw2"), "/workspace/app.py")]; got != "print(1)\n" {
		t.Fatalf("the second run's file must be untouched: %q", got)
	}
}

// TestWriteGateCoversEveryWriteTool: every tool that writes a file goes
// through the gate — write, download and import on a sandbox, write and
// download on a remote computer.
func TestWriteGateCoversEveryWriteTool(t *testing.T) {
	fs := &fakeSandbox{files: map[string]string{}}
	r, rs, ts := newWriteRun(t, fs, "run-rbw", core.Mission{ID: "ms-2", ProjectID: "p1", UseKB: true})
	who := memberWho("run-rbw")
	fin := time.Now()
	st := r.store.(*memStore)
	st.missions["ms-1"] = &core.Mission{ID: "ms-1", Title: "old mission", FinishedAt: &fin}
	st.runMission["run-old"] = "ms-1"

	fs.files[key(who, "/workspace/dl.csv")] = "old"
	alone := sandbox.Who{Run: "run-rbw", Agent: "researcher"}
	fs.files[key(alone, "/workspace/kb/notes.md")] = "old kb file"
	fs.files["run-rbw/nas/imported/notes.md"] = "the team's own"

	if _, err := callFileTool(t, ts["sandbox_write_file"], map[string]string{"path": "/workspace/dl.csv", "content": "new"}); err == nil || !strings.Contains(err.Error(), "必须先读取") {
		t.Fatalf("sandbox_write_file: %v", err)
	}
	// Refused before the download is spent (the URL is never fetched here).
	if _, err := callFileTool(t, ts["sandbox_download"], map[string]string{"url": "http://example.com/x.csv", "path": "/workspace/dl.csv"}); err == nil || !strings.Contains(err.Error(), "必须先读取") {
		t.Fatalf("sandbox_download: %v", err)
	}
	// Imports land in /workspace/kb/<name> and /nas/imported/<name>: an
	// existing file there must be read first.
	for agent, name := range map[string]string{"researcher": "sandbox_import", "leader": "project_import"} {
		for _, x := range sandboxToolsOf(r, rs, agent) {
			if x.Spec().Name == name {
				ts[name] = x
			}
		}
	}
	if _, err := callFileTool(t, ts["project_import"], map[string]string{"ref": "run-old:/nas/notes.md"}); err == nil || !strings.Contains(err.Error(), "必须先读取") {
		t.Fatalf("project_import: %v", err)
	}
	if _, err := callFileTool(t, ts["sandbox_import"], map[string]string{"ref": "run-old:/nas/notes.md"}); err == nil || !strings.Contains(err.Error(), "必须先读取") {
		t.Fatalf("sandbox_import: %v", err)
	}
	if n := rs.reads.RefusedCount(); n != 4 {
		t.Fatalf("four refusals expected: %d", n)
	}

	// The remote computer: same rule for its write and download tools.
	fr := newFakeRemote()
	fr.files = map[string]string{"home/u/a.txt": "old"}
	rr := New(Options{Store: newMemStore(), Bus: eventbus.New(), Endpoints: testEndpoints, Modules: remoteModules(fr, nil)})
	rrs := &runState{id: "run-rbw", r: rr,
		kit: toolcfg.Kit{Snapshot: &core.ToolSnapshot{Settings: toolcfg.Defaults()}, Downloader: &tools.Downloader{}, Budget: tools.NewBudget(0)}}
	rts := map[string]tools.Tool{}
	for _, x := range remoteToolsOf(rr, rrs, fr, "member-1") {
		rts[x.Spec().Name] = x
	}
	if _, err := callFileTool(t, rts["remote_write_file"], map[string]string{"path": "home/u/a.txt", "content": "new"}); err == nil || !strings.Contains(err.Error(), "必须先读取") {
		t.Fatalf("remote_write_file: %v", err)
	}
	if _, err := callFileTool(t, rts["remote_download"], map[string]string{"url": "http://example.com/x.csv", "path": "home/u/a.txt"}); err == nil || !strings.Contains(err.Error(), "必须先读取") {
		t.Fatalf("remote_download: %v", err)
	}
	// Read it, then the same write goes through.
	if _, err := callFileTool(t, rts["remote_read_file"], map[string]string{"path": "home/u/a.txt"}); err != nil {
		t.Fatalf("remote read: %v", err)
	}
	if _, err := callFileTool(t, rts["remote_write_file"], map[string]string{"path": "home/u/a.txt", "content": "new"}); err != nil {
		t.Fatalf("remote write after read: %v", err)
	}
	if got := fr.files["home/u/a.txt"]; got != "new" {
		t.Fatalf("the remote file: %q", got)
	}
	// And a change made behind its back is refused.
	if _, err := callFileTool(t, rts["remote_read_file"], map[string]string{"path": "home/u/a.txt"}); err != nil {
		t.Fatal(err)
	}
	fr.files["home/u/a.txt"] = "someone else"
	if _, err := callFileTool(t, rts["remote_write_file"], map[string]string{"path": "home/u/a.txt", "content": "mine"}); err == nil || !strings.Contains(err.Error(), "已被修改") {
		t.Fatalf("remote write over a changed file: %v", err)
	}
	if n := rrs.reads.RefusedCount(); n != 3 {
		t.Fatalf("remote refusals: %d", n)
	}
}
