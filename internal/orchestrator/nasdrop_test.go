package orchestrator

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/eventbus"
	"github.com/minbx/collegent/internal/toolcfg"
	"github.com/minbx/collegent/internal/tools"
)

// Run 01a1d374: on vps1 a member moved contracts/IUniswapV2Pair.sol into
// contracts/interfaces/ and deleted probe files; the platform NAS kept the
// old paths next to the new ones.
func TestFilesRemovedOnTheComputerLeaveThePlatformNAS(t *testing.T) {
	st := newMemStore()
	r := newTestRunner(st, eventbus.New())
	fs := &fakeSandbox{files: map[string]string{
		"run-d/nas/contracts/IUniswapV2Pair.sol": "interface IUniswapV2Pair {}", // carried over, seeded to the computer
	}}
	withSandbox(r, fs)
	r.files = fs
	fr := newFakeRemote()
	withRemote(r, fr)
	rs := &runState{id: "run-d", r: r, sandboxOn: true,
		kit: toolcfg.Kit{Snapshot: &core.ToolSnapshot{}, Downloader: &tools.Downloader{}, Budget: tools.NewBudget(0)}}
	ctx := context.Background()
	ts := remoteToolsOf(r, rs, fr, "member-1")
	// The first use of the computer seeds it.
	if _, err := toolNamed(t, ts, "remote_list_files").Call(ctx, tools.Env{}, json.RawMessage(`{}`)); err != nil {
		t.Fatal(err)
	}
	// A command syncs the team directory back.
	syncNASAs := func() (int, string) {
		out, err := toolNamed(t, ts, "remote_run").Call(ctx, tools.Env{}, json.RawMessage(`{"command":"forge test"}`))
		if err != nil {
			t.Fatal(err)
		}
		var res struct {
			Synced   int      `json:"nas_synced"`
			Warnings []string `json:"warnings"`
		}
		_ = json.Unmarshal([]byte(out), &res)
		return res.Synced, strings.Join(res.Warnings, " ")
	}
	// Later: a probe synced back from the computer, and a note a member wrote on its own sandbox.
	fs.files["run-d/nas/test/probe.t.sol"] = "probe"
	r.setOrigin(rs, "nas/test/probe.t.sol", "member-1", madeByCommand, "gpu")
	fs.files["run-d/nas/notes/sandbox.md"] = "written on a sandbox"
	r.setOrigin(rs, "nas/notes/sandbox.md", "member-2", madeByHand, "")

	// On the computer: the interface moved, the probe deleted.
	fr.pull = tgz(map[string]string{"./contracts/interfaces/IUniswapV2Pair.sol": "interface IUniswapV2Pair {}"})
	fr.listed = []string{"contracts/interfaces/IUniswapV2Pair.sol"}
	n, warn := syncNASAs()
	if warn != "" {
		t.Fatal(warn)
	}
	if n != 3 { // one written, two dropped
		t.Fatalf("synced %d", n)
	}
	for k, want := range map[string]bool{
		"run-d/nas/contracts/interfaces/IUniswapV2Pair.sol": true,
		"run-d/nas/contracts/IUniswapV2Pair.sol":            false, // moved away there
		"run-d/nas/test/probe.t.sol":                        false, // deleted there
		"run-d/nas/notes/sandbox.md":                        true,  // never on that computer
	} {
		if _, ok := fs.files[k]; ok != want {
			t.Errorf("%s present = %v, want %v", k, ok, want)
		}
	}

	// A directory too big to list drops nothing.
	fs.files["run-d/nas/test/other.t.sol"] = "x"
	r.setOrigin(rs, "nas/test/other.t.sol", "member-1", madeByCommand, "gpu")
	fr.listed = nil
	syncNASAs()
	if _, ok := fs.files["run-d/nas/test/other.t.sol"]; !ok {
		t.Fatal("without a file list nothing may be dropped")
	}
}
