package orchestrator

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"testing"

	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/eventbus"
	"github.com/minbx/collegent/internal/toolcfg"
	"github.com/minbx/collegent/internal/tools"
)

func untgz(t *testing.T, b []byte) map[string]string {
	t.Helper()
	zr, err := gzip.NewReader(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	tr := tar.NewReader(zr)
	out := map[string]string{}
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return out
		}
		if err != nil {
			t.Fatal(err)
		}
		data, _ := io.ReadAll(tr)
		out[h.Name] = string(data)
	}
}

// Run 01a1d34c: the files carried over from the earlier run were on the
// platform NAS, but $NAS on vps1 was empty, and the members went into the
// earlier run's directories on the machine instead.
func TestRemoteComputerGetsTheTeamNAS(t *testing.T) {
	r := New(Options{Store: newMemStore(), Bus: eventbus.New(), Endpoints: testEndpoints})
	fs := &fakeSandbox{files: map[string]string{
		"run-s/nas/tests/UniswapV2SwapBoundary.t.sol": "pragma solidity >=0.8.13;",
		"run-s/nas/report/old.md":                     "# 上一轮",
		"run-s/member-1/scratch.txt":                  "a member's own computer, not the NAS",
	}}
	withSandbox(r, fs)
	r.files = fs
	fr := newFakeRemote()
	withRemote(r, fr)
	rs := &runState{id: "run-s", r: r, sandboxOn: true,
		kit: toolcfg.Kit{Snapshot: &core.ToolSnapshot{}, Downloader: &tools.Downloader{}, Budget: tools.NewBudget(0)}}
	run := toolNamed(t, remoteToolsOf(r, rs, fr, "member-1"), "remote_run")
	ctx := context.Background()
	in, _ := json.Marshal(map[string]string{"command": "ls -R nas"})
	for i := 0; i < 2; i++ {
		if _, err := run.Call(ctx, tools.Env{RunID: "run-s", AgentID: "member-1"}, in); err != nil {
			t.Fatal(err)
		}
	}
	got := untgz(t, fr.seeds["gpu"])
	if len(got) != 2 || got["tests/UniswapV2SwapBoundary.t.sol"] == "" || got["report/old.md"] != "# 上一轮" {
		t.Fatalf("the computer must get the team NAS, and only it: %v", got)
	}
	fr.seeds = nil
	if _, err := run.Call(ctx, tools.Env{RunID: "run-s", AgentID: "member-2"}, in); err != nil {
		t.Fatal(err)
	}
	if fr.seeds != nil {
		t.Fatal("a computer is seeded once per run")
	}
}

// Run 01a25085…adba: a member downloaded attachments to the team NAS after
// the computer was seeded, and the leader waited for them in $NAS there.
// Every later use brings the new files, and only those.
func TestRemoteComputerGetsNewNASFiles(t *testing.T) {
	r := New(Options{Store: newMemStore(), Bus: eventbus.New(), Endpoints: testEndpoints})
	fs := &fakeSandbox{files: map[string]string{"run-s/nas/TASKLIST.md": "# 100 题"}}
	withSandbox(r, fs)
	r.files = fs
	fr := newFakeRemote()
	withRemote(r, fr)
	rs := &runState{id: "run-s", r: r, sandboxOn: true,
		kit: toolcfg.Kit{Snapshot: &core.ToolSnapshot{}, Downloader: &tools.Downloader{}, Budget: tools.NewBudget(0)}}
	run := toolNamed(t, remoteToolsOf(r, rs, fr, "leader"), "remote_run")
	ctx := context.Background()
	in, _ := json.Marshal(map[string]string{"command": "ls -R nas"})
	call := func() {
		t.Helper()
		if _, err := run.Call(ctx, tools.Env{RunID: "run-s", AgentID: "leader"}, in); err != nil {
			t.Fatal(err)
		}
	}
	call()
	if got := untgz(t, fr.seeds["gpu"]); len(got) != 1 {
		t.Fatalf("seed: %v", got)
	}
	fs.mu.Lock()
	fs.files["run-s/nas/files/ctfd/43/unknown.zip"] = "PK"
	fs.mu.Unlock()
	call()
	if len(fr.adds["gpu"]) != 1 {
		t.Fatalf("the new file must follow: %d adds", len(fr.adds["gpu"]))
	}
	if got := untgz(t, fr.adds["gpu"][0]); len(got) != 1 || got["files/ctfd/43/unknown.zip"] != "PK" {
		t.Fatalf("only the new file: %v", got)
	}
	call()
	if len(fr.adds["gpu"]) != 1 {
		t.Fatal("nothing new, nothing sent")
	}
}
