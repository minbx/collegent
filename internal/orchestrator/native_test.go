package orchestrator

import (
	"context"
	"testing"

	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/eventbus"
	"github.com/minbx/collegent/internal/remote"
	"github.com/minbx/collegent/internal/sandbox"
)

// ExecIn records the directories and command of a native-mode command.
func (f *fakeRemote) ExecIn(_ context.Context, computer, workspace, nas, _, command string, _ int) (remote.Result, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.natives = append(f.natives, [4]string{computer, workspace, nas, command})
	return remote.Result{Stdout: "ok"}, nil
}

// A single agent's first command failed: its team directory did not exist
// and the host account may not create it in the run directory.
func TestNativeSoloHasNoTeamDir(t *testing.T) {
	fr := &fakeRemote{}
	r := newTestRunner(newMemStore(), eventbus.New())
	r.remote = fr
	r.sandbox = &fakeSandbox{files: map[string]string{}}
	rs := &runState{r: r, id: "run-1"}
	rs.kit.Snapshot = &core.ToolSnapshot{Settings: core.ToolSettings{SandboxMode: "native", NativeComputer: "host", NativeDataDir: "/srv/c"}}
	if _, err := r.nativeExec(context.Background(), rs, sandbox.Who{Run: "run-1", Agent: "solo", Access: sandbox.AccessSolo}, "ls /nas"); err != nil {
		t.Fatal(err)
	}
	if _, err := r.nativeExec(context.Background(), rs, sandbox.Who{Run: "run-1", Agent: "member-1", Access: sandbox.AccessMember}, "ls /nas"); err != nil {
		t.Fatal(err)
	}
	solo, member := fr.natives[0], fr.natives[1]
	if solo[2] != "/srv/c/runs/run-1/agents/solo/nas" || member[2] != "/srv/c/runs/run-1/nas" || member[3] != "export COLLEGENT_RUN=run-1\nls /srv/c/runs/run-1/nas" {
		t.Fatalf("solo keeps its own, members share the team's: %v %v", solo, member)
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

// In a native run the host is not also a remote computer of the team.
func TestWithoutNative(t *testing.T) {
	cs := []core.RemoteComputer{{ID: "host"}, {ID: "vps1"}}
	snap := &core.ToolSnapshot{Settings: core.ToolSettings{SandboxMode: "native", NativeComputer: "host"}}
	if got := withoutNative(cs, snap, true); len(got) != 1 || got[0].ID != "vps1" {
		t.Fatalf("native: %v", got)
	}
	if got := withoutNative(cs, snap, false); len(got) != 2 {
		t.Fatalf("no sandboxes, nothing runs on the host: %v", got)
	}
	snap.Settings.SandboxMode = "auto"
	if got := withoutNative(cs, snap, true); len(got) != 2 {
		t.Fatalf("container mode keeps it: %v", got)
	}
}
