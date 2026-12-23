package remotemod

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/module"
	"github.com/minbx/collegent/internal/remote"
	"github.com/minbx/collegent/internal/tools"
)

// ---- Commander: authorizations ----

type grantInput struct {
	Team     string `json:"team" jsonschema:"required"`
	Computer string `json:"computer" jsonschema:"required,description=Remote computer ID or name"`
	Reason   string `json:"reason,omitempty"`
}

type revokeInput struct {
	Team            string `json:"team" jsonschema:"required"`
	Computer        string `json:"computer" jsonschema:"required"`
	RequestedByUser bool   `json:"requested_by_user" jsonschema:"required,description=true only when the user's own messages explicitly asked for this"`
	Reason          string `json:"reason,omitempty"`
}

func (m *Module) findComputer(ref string) (core.RemoteComputer, error) {
	ref = strings.TrimSpace(ref)
	var names []string
	for _, c := range m.svc.Computers() {
		if c.ID == ref || c.Name == ref {
			return c, nil
		}
		names = append(names, c.ID+"（"+c.Name+"）")
	}
	if len(names) == 0 {
		return core.RemoteComputer{}, errors.New("no remote computers are configured; an admin adds them under 工具 › 远程电脑")
	}
	return core.RemoteComputer{}, fmt.Errorf("unknown remote computer %q; available: %s", ref, strings.Join(names, ", "))
}

type commanderRunInput struct {
	Computer string `json:"computer" jsonschema:"required,description=Remote computer ID or name (list_remote_computers)"`
	Command  string `json:"command" jsonschema:"required" jsonschema_description:"Shell command. The user sees it exactly as written and decides; put what belongs together in one command"`
	Why      string `json:"why" jsonschema:"required" jsonschema_description:"One or two sentences for the user: what you want to find out, and whether the command changes anything"`
}

// commanderUsed are the computers the current reply ran commands on.
type commanderUsed struct {
	mu  sync.Mutex
	ids map[string]bool
}

type usedKey struct{}

// commanderRun lets the Commander look into something on a remote computer.
// Whether a command only looks cannot be told from its text, so the user
// decides on each one (12-23), also when they asked for the look themselves.
func (m *Module) commanderRun(s module.Seat) tools.Tool {
	used := &commanderUsed{ids: map[string]bool{}}
	s.Run.SetValue(usedKey{}, used)
	return tools.NewFunc("remote_run", "Run a command on a remote computer (SSH, not sandboxed) to look into something that can only be seen there: logs, a service's state, a configuration. "+
		"Every command is shown to the user, who allows or refuses it. Look, do not change things: changes are a team's work, for which the team is authorized with grant_remote_computer.",
		func(ctx context.Context, _ tools.Env, in commanderRunInput) (string, error) {
			c, err := m.findComputer(in.Computer)
			if err != nil {
				return "", err
			}
			if len(withoutNative([]core.RemoteComputer{c}, s.Run.Tools(), s.Run.Sandbox())) == 0 {
				return "", fmt.Errorf("%s is the machine your own computer runs on: use sandbox_run", c.ID)
			}
			if !c.Ready() {
				return "", fmt.Errorf("%s is not ready: an admin enables it and confirms its host key under 工具 › 远程电脑", c.ID)
			}
			if strings.TrimSpace(in.Command) == "" {
				return "", errors.New("command must not be empty")
			}
			g, err := s.Gate.Pass(ctx, module.Action{Name: "remote_run", Title: fmt.Sprintf("在远程电脑「%s」上运行命令", c.Name),
				Detail: in.Command, Reason: fmt.Sprintf("%s（以 %s@%s 的身份直接执行，不是隔离环境）", strings.TrimSpace(in.Why), c.User, c.Host), Explicit: true, Always: true})
			if err != nil {
				return module.Declined(err)
			}
			used.mu.Lock()
			used.ids[c.ID] = true
			used.mu.Unlock()
			tools.Annotate(ctx, "computer", c.ID)
			res, err := m.svc.Exec(ctx, remote.Where{Computer: c.ID, Run: s.Run.ID(), Agent: s.AgentID}, in.Command)
			if err != nil {
				s.Gate.Done(g, err.Error())
				return "", err
			}
			s.Gate.Done(g, "")
			out := map[string]any{"computer": c.ID, "exit_code": res.ExitCode, "duration_ms": res.DurationMS}
			var c1, c2 bool
			out["stdout"], c1 = tools.Clip(res.Stdout, 12000)
			out["stderr"], c2 = tools.Clip(res.Stderr, 4000)
			if g.Comment != "" {
				out["user_note"] = g.Comment // said when allowing it
			}
			if res.TimedOut {
				out["timed_out"] = true
			}
			if res.Truncated || c1 || c2 {
				out["truncated"] = true
			}
			return tools.ToJSON(out), nil
		})
}

// ReplyEnded ends what the Commander's commands left running.
func (m *Module) ReplyEnded(ctx context.Context, r module.Run) {
	used, _ := r.Value(usedKey{}).(*commanderUsed)
	if used == nil {
		return
	}
	used.mu.Lock()
	ids := used.ids
	used.ids = map[string]bool{}
	used.mu.Unlock()
	for id := range ids {
		if n, err := m.svc.Reap(ctx, id, r.ID()); err != nil {
			m.log.Warn("end what the commander left running", "conversation", r.ID(), "computer", id, "err", err)
		} else if n > 0 {
			m.log.Info("ended what the commander left running", "conversation", r.ID(), "computer", id, "count", n)
		}
	}
}

func (m *Module) commanderTools(s module.Seat) []tools.Tool {
	return []tools.Tool{
		m.commanderRun(s),
		tools.NewFunc("list_remote_computers", "List the remote computers (SSH machines with special environments) and which teams may use them.",
			func(ctx context.Context, _ tools.Env, _ struct{}) (string, error) {
				teams, err := m.teams.ListTeams(ctx, s.Run.ProjectID())
				if err != nil {
					return "", err
				}
				byComputer := map[string][]string{}
				for _, t := range teams {
					for _, id := range m.svc.Grants()[t.ID] {
						byComputer[id] = append(byComputer[id], t.Name)
					}
				}
				var out []map[string]any
				for _, c := range m.svc.Computers() {
					out = append(out, map[string]any{"id": c.ID, "name": c.Name, "description": c.Description, "ready": c.Ready(),
						"authorized_teams": byComputer[c.ID]})
				}
				return tools.ToJSON(map[string]any{"computers": out}), nil
			}),
		tools.NewFunc("grant_remote_computer",
			"Authorize a team to use a remote computer in its future runs. Always asks the user to confirm: the computer is not sandboxed.",
			func(ctx context.Context, _ tools.Env, in grantInput) (string, error) {
				t, err := s.Gate.FindTeam(ctx, in.Team)
				if err != nil {
					return "", err
				}
				c, err := m.findComputer(in.Computer)
				if err != nil {
					return "", err
				}
				g, err := s.Gate.Pass(ctx, module.Action{Name: "grant_remote_computer",
					Title:  fmt.Sprintf("允许团队「%s」使用远程电脑「%s」", t.Name, c.Name),
					Detail: fmt.Sprintf("%s@%s。远程电脑不是隔离环境：队员的命令会以这个账号直接在那台机器上执行，有它的全部权限和网络。", c.User, c.Host),
					Reason: in.Reason, Explicit: true, Always: true})
				if err != nil {
					return module.Declined(err)
				}
				if err := m.svc.Grant(ctx, t.ID, c.ID); err != nil {
					s.Gate.Done(g, err.Error())
					return "", err
				}
				s.Gate.Done(g, "")
				msg := fmt.Sprintf("已允许团队「%s」使用远程电脑「%s」，从它之后开始的任务生效。", t.Name, c.Name)
				if !c.Ready() {
					msg += "注意：这台电脑目前未启用或主机指纹还没确认，管理员在「工具 › 远程电脑」处理后才能用。"
				}
				return msg, nil
			}),
		tools.NewFunc("revoke_remote_computer", "Stop a team from using a remote computer (from its next run on).",
			func(ctx context.Context, _ tools.Env, in revokeInput) (string, error) {
				t, err := s.Gate.FindTeam(ctx, in.Team)
				if err != nil {
					return "", err
				}
				c, err := m.findComputer(in.Computer)
				if err != nil {
					return "", err
				}
				g, err := s.Gate.Pass(ctx, module.Action{Name: "revoke_remote_computer",
					Title: fmt.Sprintf("取消团队「%s」使用远程电脑「%s」的授权", t.Name, c.Name), Reason: in.Reason, Explicit: in.RequestedByUser})
				if err != nil {
					return module.Declined(err)
				}
				if err := m.svc.Revoke(ctx, t.ID, c.ID); err != nil {
					s.Gate.Done(g, err.Error())
					return "", err
				}
				s.Gate.Done(g, "")
				return fmt.Sprintf("已取消团队「%s」使用远程电脑「%s」的授权。", t.Name, c.Name), nil
			}),
	}
}
