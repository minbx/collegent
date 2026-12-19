// Package remotemod joins the remote computers (internal/remote) to the
// platform: the tools a team uses on the computers it was authorized to use,
// keeping the team NAS in step with them, the Commander's authorizations, the
// note in members' and leaders' prompts and the admin page's routes.
//
// The host a native-mode sandbox runs on is also a remote computer; that use
// is the sandbox's and stays in the orchestrator.
package remotemod

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/module"
	"github.com/minbx/collegent/internal/prompts"
	"github.com/minbx/collegent/internal/remote"
	"github.com/minbx/collegent/internal/toolcfg"
	"github.com/minbx/collegent/internal/tools"
)

// Service is what the module uses of the remote computers (*remote.Manager).
type Service interface {
	Computers() []core.RemoteComputer
	Grants() map[string][]string
	ForTeam(teamID string) []core.RemoteComputer
	Grant(ctx context.Context, teamID, id string) error
	Revoke(ctx context.Context, teamID, id string) error
	Exec(ctx context.Context, w remote.Where, command string) (remote.Result, error)
	Read(ctx context.Context, w remote.Where, p string, maxBytes int) (remote.File, error)
	Write(ctx context.Context, w remote.Where, p string, data []byte) (string, error)
	ListFiles(ctx context.Context, w remote.Where, p string) (string, []remote.Entry, error)
	PullNAS(ctx context.Context, w remote.Where) (remote.NASPull, error)
	SeedNAS(ctx context.Context, w remote.Where, tgz []byte) (bool, error)
	// AddNAS unpacks files into the team directory, keeping the ones there.
	AddNAS(ctx context.Context, w remote.Where, tgz []byte) (bool, error)
	// Reap ends the processes a finished run left on a computer.
	Reap(ctx context.Context, computer, run string) (int, error)

	Save(ctx context.Context, in core.RemoteComputer, create bool) (core.RemoteComputer, error)
	Delete(ctx context.Context, id string) error
	ScanHostKey(ctx context.Context, id string) (string, error)
	ConfirmHostKey(ctx context.Context, id, fingerprint string) (core.RemoteComputer, error)
	Test(ctx context.Context, id string) (remote.Result, error)
}

// Teams names the teams that authorizations are for.
type Teams interface {
	ListTeams(ctx context.Context, projectID string) ([]core.Team, error)
}

type Module struct {
	svc   Service
	teams Teams
	log   *slog.Logger
	h     module.HTTP // set by Routes
}

func New(svc Service, teams Teams, log *slog.Logger) *Module {
	if log == nil {
		log = slog.Default()
	}
	return &Module{svc: svc, teams: teams, log: log}
}

func (m *Module) ID() string { return "remote" }

// runState is what the module keeps for a run.
type runState struct {
	computers []core.RemoteComputer // the team may use these in this run

	// mu: one pull of the team directories from the computers at a time,
	// and the seeds.
	mu sync.Mutex
	// seeded[computer]: the computer has had its first seed in this run.
	seeded map[string]bool
	// seededFiles[computer]: the NAS files (nas/…) the seed brought there.
	seededFiles map[string]map[string]bool
	// offered[computer]: the NAS files already sent there (or that came from there).
	offered map[string]map[string]bool
}

type stateKey struct{}

func state(r module.Run) *runState {
	st, _ := r.Value(stateKey{}).(*runState)
	return st
}

// LoadRun takes the computers the team is authorized to use as the run
// starts (or resumes); a grant made later counts from the next run.
func (m *Module) LoadRun(_ context.Context, r module.Run) {
	if r.TeamID() == "" {
		return
	}
	cs := withoutNative(m.svc.ForTeam(r.TeamID()), r.Tools(), r.Sandbox())
	if snap := r.Tools(); snap != nil {
		snap.Remote = remoteRefs(cs)
	}
	r.SetValue(stateKey{}, &runState{computers: cs})
}

func computers(r module.Run) []core.RemoteComputer {
	if st := state(r); st != nil {
		return st.computers
	}
	return nil
}

func (m *Module) Tools(_ context.Context, s module.Seat) []tools.Tool {
	switch s.Role {
	case prompts.Member, prompts.Leader:
		if cs := computers(s.Run); len(cs) > 0 {
			return m.teamTools(s, cs)
		}
	case prompts.Commander:
		return m.commanderTools(s)
	}
	return nil
}

func (m *Module) PromptLine(s module.Seat) string {
	switch s.Role {
	case prompts.Member:
		return remoteLine(computers(s.Run))
	case prompts.Leader:
		return leaderRemoteLine(computers(s.Run))
	}
	return ""
}

func (m *Module) PreviewLine(role module.Role) string {
	sample := []core.RemoteComputer{{ID: "gpu-box", Name: "（示例）实验室 GPU 机器", Description: "装有 CUDA 和内部数据集"}}
	switch role {
	case prompts.Member:
		return remoteLine(sample)
	case prompts.Leader:
		return leaderRemoteLine(sample)
	}
	return ""
}

func (m *Module) ToolTraits() []module.ToolTrait {
	return []module.ToolTrait{
		{Name: "remote_run", Group: "remote", Catalog: "在团队被授权的远程电脑上运行命令（不是隔离环境）。", Risky: true, Kind: module.KindCommand, Audit: "用了远程电脑"},
		{Name: "remote_read_file", Group: "remote", Catalog: "读远程电脑上的文件（队长也有，只读）。", ReadOnly: true, Kind: module.KindRead},
		{Name: "remote_write_file", Group: "remote", Catalog: "在远程电脑上写文件。", Risky: true, Kind: module.KindWrite},
		{Name: "remote_list_files", Group: "remote", Catalog: "列出远程电脑上的文件。", ReadOnly: true, Kind: module.KindList},
		{Name: "remote_download", Group: "remote", Catalog: "由平台下载文件放到远程电脑上，记为来源，计入调用次数。", Kind: module.KindDownload},
		{Name: "remote_copy_from_nas", Group: "remote", Catalog: "把团队 NAS 里的文件（如插件取回的附件）复制到远程电脑上，二进制文件也可以。"},
		{Name: "list_remote_computers", Group: "commander", Catalog: "列出远程电脑和被授权的团队。", ReadOnly: true},
		{Name: "grant_remote_computer", Group: "commander", Catalog: "授权团队使用远程电脑（总是先请你确认）。"},
		{Name: "revoke_remote_computer", Group: "commander", Catalog: "取消团队使用远程电脑的授权。"},
	}
}

// FinishRun ends what the finished run left running on the team's computers.
func (m *Module) FinishRun(ctx context.Context, r module.Run) {
	for _, c := range computers(r) {
		cctx, cancel := context.WithTimeout(ctx, 90*time.Second)
		n, err := m.svc.Reap(cctx, c.ID, r.ID())
		cancel()
		switch {
		case err != nil:
			m.log.Warn("end a finished run's processes", "run", r.ID(), "computer", c.ID, "err", err)
		case n > 0:
			m.log.Info("ended a finished run's processes", "run", r.ID(), "computer", c.ID, "count", n)
		}
	}
}

// withoutNative leaves out the host computer of a native-mode run: its
// members' commands already run there, in their sandbox directories. As a
// remote computer as well it had a second workspace and a second $NAS on
// the same machine (run 01a25085…adba: the leader's remote_run looked for the
// team's downloads in the remote $NAS and found nothing).
func withoutNative(cs []core.RemoteComputer, snap *core.ToolSnapshot, sandboxOn bool) []core.RemoteComputer {
	if !sandboxOn || snap == nil || snap.Settings.SandboxMode != toolcfg.SandboxModeNative {
		return cs
	}
	out := make([]core.RemoteComputer, 0, len(cs))
	for _, c := range cs {
		if c.ID != snap.Settings.NativeComputer {
			out = append(out, c)
		}
	}
	return out
}

func remoteRefs(cs []core.RemoteComputer) []core.RemoteRef {
	var out []core.RemoteRef
	for _, c := range cs {
		out = append(out, core.RemoteRef{ID: c.ID, Name: c.Name, Host: c.Host, Description: c.Description})
	}
	return out
}

// maxHashBytes: what the read-before-write check reads of a file over SSH,
// where large transfers are slow.
const maxHashBytes = 8 << 20

// probe hashes a file on a remote computer (for text files the bytes read
// back are the file's bytes).
func (m *Module) probe(w remote.Where) module.Probe {
	return func(ctx context.Context, p string) (module.FileState, error) {
		f, err := m.svc.Read(ctx, w, p, maxHashBytes)
		if err != nil {
			if errors.Is(err, remote.ErrNoSuchFile) {
				return module.FileState{}, nil
			}
			return module.FileState{}, err
		}
		if f.Path == "" {
			return module.FileState{}, nil // nothing read back: treat it as not there
		}
		st := module.FileState{Path: f.Path, Exists: true, Size: f.Size}
		if !f.Truncated && !f.Binary {
			sum := sha256.Sum256([]byte(f.Text))
			st.Hash = hex.EncodeToString(sum[:])
		}
		return st, nil
	}
}

// shellResult is a computer's result as tools.StreamDownload reads it.
func shellResult(res remote.Result, err error) (tools.ShellResult, error) {
	return tools.ShellResult{Stdout: res.Stdout, Stderr: res.Stderr, ExitCode: res.ExitCode, TimedOut: res.TimedOut}, err
}

var (
	_ module.ToolProvider    = (*Module)(nil)
	_ module.PromptProvider  = (*Module)(nil)
	_ module.PreviewProvider = (*Module)(nil)
	_ module.RunLoader       = (*Module)(nil)
	_ module.RunFinisher     = (*Module)(nil)
	_ module.TraitProvider   = (*Module)(nil)
	_ module.RouteProvider   = (*Module)(nil)
)
