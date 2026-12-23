package sandboxmod

import (
	"context"
	"errors"
	"fmt"
	"path"
	"regexp"
	"strings"
	"time"

	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/module"
	"github.com/minbx/collegent/internal/sandbox"
	"github.com/minbx/collegent/internal/toolcfg"
	"github.com/minbx/collegent/internal/tools"
)

// NativeHost runs native-mode sandboxes on a remote computer.
type NativeHost interface {
	// ExecIn runs a command of a run. What it leaves running can be ended
	// with Reap.
	ExecIn(ctx context.Context, computer, run string, c HostCommand) (HostResult, error)
	// Reap ends the processes a finished run left on a computer.
	Reap(ctx context.Context, computer, run string) (int, error)
}

// HostCommand is a command in an agent's directories on the host.
type HostCommand struct {
	Workspace, NAS string
	// Hide is the directory of all runs: the command sees nothing of it but
	// its own two. Tools is what the project's agents installed (install.go).
	// "": none.
	Hide, Tools string
	// Home is the agent's own in place of the account's home, which all
	// agents share; "": the account's.
	Home    string
	Command string
	// Fallback runs where the machine cannot give a command its own
	// /workspace, /nas and /tmp: the command with those paths rewritten.
	Fallback string
	// TimeoutSec > 0 replaces the computer's time limit.
	TimeoutSec int
}

// HostResult is how a command on the host went.
type HostResult struct {
	ExitCode            int
	Stdout, Stderr      string
	TimedOut, Truncated bool
	DurationMS          int64
	Warnings            []string
}

// nativeExec runs an agent's command on the host (native sandbox mode), in
// the host's view of its sandbox directories.
func (m *Module) nativeExec(ctx context.Context, set core.ToolSettings, project string, who sandbox.Who, command string) (sandbox.ExecResult, error) {
	res, err := m.nativeRun(ctx, set, project, who, command, set.SandboxTimeoutSec)
	if err != nil {
		return sandbox.ExecResult{}, err
	}
	out := sandbox.ExecResult{ExitCode: res.ExitCode, Stdout: res.Stdout, Stderr: res.Stderr, TimedOut: res.TimedOut, Truncated: res.Truncated, DurationMS: res.DurationMS}
	if len(res.Warnings) > 0 {
		out.Warning = strings.Join(res.Warnings, " ")
	}
	return out, nil
}

// nativeRun runs a command on the host in the agent's directories, with the
// given time limit (seconds). The sandbox service creates the directories
// first (with the owner the host account shares), so the file tools and the
// commands see the same files.
func (m *Module) nativeRun(ctx context.Context, set core.ToolSettings, project string, who sandbox.Who, command string, timeoutSec int) (HostResult, error) {
	if m.host == nil {
		return HostResult{}, errors.New("native mode: remote computers are not available")
	}
	who.Home = true
	if _, err := m.sv.List(ctx, sandbox.ListRequest{Who: who, Path: "/workspace"}); err != nil {
		return HostResult{}, fmt.Errorf("prepare the workspace: %w", err)
	}
	ws, nas := nativeDirs(set.NativeDataDir, who)
	if who.Access == sandbox.AccessSolo {
		// A single agent has no team directory, and the run directory is not
		// the host account's to create one in: keep it inside the workspace.
		nas = path.Join(ws, "nas")
	}
	return m.host.ExecIn(ctx, set.NativeComputer, who.Run, HostCommand{Workspace: ws, NAS: nas, Hide: path.Join(set.NativeDataDir, "runs"),
		Home:  path.Join(set.NativeDataDir, "runs", who.Run, sandbox.HomesDir, who.Agent),
		Tools: toolsDir(set, project), Command: command, Fallback: nativeCommand(command, ws, nas), TimeoutSec: timeoutSec})
}

// shellResult is a command's result as tools.StreamDownload sees it.
func shellResult(res HostResult, err error) (tools.ShellResult, error) {
	return tools.ShellResult{Stdout: res.Stdout, Stderr: res.Stderr, ExitCode: res.ExitCode, TimedOut: res.TimedOut}, err
}

// FinishRun ends what a finished run left running on the host.
func (m *Module) FinishRun(_ context.Context, r module.Run) {
	set := settingsOf(r)
	if m.host == nil || !r.Sandbox() || set.SandboxMode != toolcfg.SandboxModeNative || set.NativeComputer == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	n, err := m.host.Reap(ctx, set.NativeComputer, r.ID())
	switch {
	case err != nil:
		m.log.Warn("end a finished run's processes", "run", r.ID(), "computer", set.NativeComputer, "err", err)
	case n > 0:
		m.log.Info("ended a finished run's processes", "run", r.ID(), "computer", set.NativeComputer, "count", n)
	}
}

// nativeDirs: the host's paths of an agent's workspace and its team's NAS,
// laid out as the sandbox service keeps them (runs/<run>/agents/<agent>,
// runs/<run>/nas).
func nativeDirs(dataDir string, who sandbox.Who) (workspace, nas string) {
	run := path.Join(dataDir, "runs", who.Run)
	return path.Join(run, "agents", who.Agent), path.Join(run, "nas")
}

// nativePath finds /workspace and /nas in a command; nativeCommand maps the
// ones where a path starts (at the start, after a space, quote, =, :, ( or >)
// and that end there or continue with /, so the paths agents are told about
// reach the host's directories. The neighbours are checked by hand: a regexp
// that consumed them would miss the second of two adjacent paths.
// /tmp goes to tmp/ in the workspace (nativeTmp): the host's /tmp is a
// memory disk shared with everything else on the machine, and the file tools
// cannot see it (run 01a25085…adba: view_image of /tmp/spec89.png failed).
var nativePath = regexp.MustCompile(`/(workspace|nas|tmp)`)

// nativeTmp is where an agent's /tmp is, inside its workspace.
const nativeTmp = "tmp"

// nativeFilePath gives the file tools' path for a path an agent uses in
// native mode: /tmp/… is in its workspace, like in its commands.
func nativeFilePath(p string) string {
	c := path.Clean(strings.TrimSpace(p))
	if c == "/tmp" || strings.HasPrefix(c, "/tmp/") {
		return "/workspace/" + nativeTmp + strings.TrimPrefix(c, "/tmp")
	}
	return p
}

func nativeCommand(command, workspace, nas string) string {
	var b strings.Builder
	last := 0
	for _, m := range nativePath.FindAllStringSubmatchIndex(command, -1) {
		i, j := m[0], m[1]
		if i > 0 && !strings.ContainsRune(" \t\n'\"=:(>", rune(command[i-1])) {
			continue
		}
		if j < len(command) && !strings.ContainsRune("/ \t\n'\");:|&", rune(command[j])) {
			continue
		}
		dir := workspace
		switch command[m[2]:m[3]] {
		case "nas":
			dir = nas
		case "tmp":
			dir = path.Join(workspace, nativeTmp)
		}
		b.WriteString(command[last:i])
		b.WriteString(dir)
		last = j
	}
	b.WriteString(command[last:])
	return b.String()
}
