package remotemod

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/module"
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

func (m *Module) commanderTools(s module.Seat) []tools.Tool {
	return []tools.Tool{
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
