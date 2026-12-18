package orchestrator

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/tools"
)

// ---- Commander: plugins ----
//
// The commander sees which plugins exist and which teams may use them, and
// grants or revokes them (always confirmed by the user). It does not call
// plugin tools itself: teams do the work.

type pluginGrantInput struct {
	Team   string `json:"team" jsonschema:"required"`
	Plugin string `json:"plugin" jsonschema:"required,description=Plugin ID or name"`
	Reason string `json:"reason,omitempty"`
}

type pluginRevokeInput struct {
	Team            string `json:"team" jsonschema:"required"`
	Plugin          string `json:"plugin" jsonschema:"required,description=Plugin ID or name"`
	RequestedByUser bool   `json:"requested_by_user" jsonschema:"required,description=true only when the user's own messages explicitly asked for this"`
	Reason          string `json:"reason,omitempty"`
}

func (m *ChatManager) findPlugin(ref string) (core.Plugin, error) {
	ref = strings.TrimSpace(ref)
	var names []string
	for _, p := range m.r.plugins.Plugins() {
		if p.ID == ref || p.Name == ref {
			return p, nil
		}
		names = append(names, p.ID+"（"+p.Name+"）")
	}
	if len(names) == 0 {
		return core.Plugin{}, errors.New("no plugins are configured; an admin adds them under 工具 › 插件")
	}
	return core.Plugin{}, fmt.Errorf("unknown plugin %q; available: %s", ref, strings.Join(names, ", "))
}

// teamPlugins maps team ID -> names of the plugins granted to it.
func (m *ChatManager) teamPlugins() map[string][]string {
	if m.r.plugins == nil {
		return nil
	}
	names := map[string]string{}
	for _, p := range m.r.plugins.Plugins() {
		names[p.ID] = p.Name
	}
	out := map[string][]string{}
	for team, ids := range m.r.plugins.Grants() {
		for _, id := range ids {
			if n, ok := names[id]; ok {
				out[team] = append(out[team], n)
			}
		}
	}
	return out
}

func (m *ChatManager) pluginTools(convID string, cs *chatState) []tools.Tool {
	if m.r.plugins == nil {
		return nil
	}
	return []tools.Tool{
		tools.NewFunc("list_plugins",
			"List the plugins (external MCP services an admin added, e.g. a CTFd competition account): their tools with each tool's policy, and which teams in this project may use them. Teams call plugin tools; you do not.",
			func(ctx context.Context, _ tools.Env, _ struct{}) (string, error) {
				teams, err := m.st.ListTeams(ctx, cs.project)
				if err != nil {
					return "", err
				}
				grants := m.r.plugins.Grants()
				byPlugin := map[string][]string{}
				for _, t := range teams {
					for _, id := range grants[t.ID] {
						byPlugin[id] = append(byPlugin[id], t.Name)
					}
				}
				type toolView struct {
					Name        string `json:"name"`
					Policy      string `json:"policy"`
					Description string `json:"description,omitempty"`
				}
				out := []map[string]any{}
				for _, p := range m.r.plugins.Plugins() {
					tv := []toolView{}
					for _, t := range p.Tools {
						tv = append(tv, toolView{pluginToolName(p.ID, t.Name), string(t.Policy), clipLine(t.Description, 200)})
					}
					v := map[string]any{"id": p.ID, "name": p.Name, "description": p.Description, "ready": p.Ready(),
						"tools": tv, "authorized_teams": byPlugin[p.ID]}
					if p.CheckError != "" {
						v["check_error"] = p.CheckError
					}
					out = append(out, v)
				}
				return tools.ToJSON(map[string]any{
					"plugins": out,
					"note": "policy auto runs right away, approve waits for a person on the run page, off is not offered. " +
						"Credentials (e.g. competition accounts) are stored in the plugin; never ask the user for them.",
				}), nil
			}),
		tools.NewFunc("grant_plugin",
			"Authorize a team to use a plugin in its future runs. Always asks the user to confirm.",
			func(ctx context.Context, _ tools.Env, in pluginGrantInput) (string, error) {
				t, err := m.findTeam(ctx, cs, in.Team)
				if err != nil {
					return "", err
				}
				p, err := m.findPlugin(in.Plugin)
				if err != nil {
					return "", err
				}
				var auto, approve []string
				for _, tl := range p.Tools {
					switch tl.Policy {
					case core.PolicyAuto:
						auto = append(auto, tl.Name)
					case core.PolicyApprove:
						approve = append(approve, tl.Name)
					}
				}
				detail := fmt.Sprintf("队长和队员能用这个插件的工具。直接执行：%s；每次要人批准：%s。",
					joinOrNone(auto), joinOrNone(approve))
				g, err := m.pass(ctx, convID, cs, gate{action: "grant_plugin",
					title:  fmt.Sprintf("允许团队「%s」使用插件「%s」", t.Name, p.Name),
					detail: detail, reason: in.Reason, explicit: true, always: true})
				if err != nil {
					return declined(err)
				}
				if err := m.r.plugins.Grant(ctx, t.ID, p.ID); err != nil {
					m.done(cs, g, nil, err.Error())
					return "", err
				}
				m.done(cs, g, nil, "")
				msg := fmt.Sprintf("已允许团队「%s」使用插件「%s」，从它之后开始的任务生效。", t.Name, p.Name)
				if !p.Ready() {
					msg += "注意：这个插件目前未启用或连接检查没通过，管理员在「工具 › 插件」处理后才能用。"
				}
				return msg, nil
			}),
		tools.NewFunc("revoke_plugin", "Stop a team from using a plugin (from its next run on).",
			func(ctx context.Context, _ tools.Env, in pluginRevokeInput) (string, error) {
				t, err := m.findTeam(ctx, cs, in.Team)
				if err != nil {
					return "", err
				}
				p, err := m.findPlugin(in.Plugin)
				if err != nil {
					return "", err
				}
				g, err := m.pass(ctx, convID, cs, gate{action: "revoke_plugin",
					title: fmt.Sprintf("取消团队「%s」使用插件「%s」的授权", t.Name, p.Name), reason: in.Reason, explicit: in.RequestedByUser})
				if err != nil {
					return declined(err)
				}
				if err := m.r.plugins.Revoke(ctx, t.ID, p.ID); err != nil {
					m.done(cs, g, nil, err.Error())
					return "", err
				}
				m.done(cs, g, nil, "")
				return fmt.Sprintf("已取消团队「%s」使用插件「%s」的授权。", t.Name, p.Name), nil
			}),
	}
}

func joinOrNone(xs []string) string {
	if len(xs) == 0 {
		return "无"
	}
	return strings.Join(xs, "、")
}
