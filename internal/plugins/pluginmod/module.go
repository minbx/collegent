// Package pluginmod makes the plugins (MCP servers an admin added and
// granted to a team) a module: their tools for the team, the Commander's
// grant tools and the plugins page.
//
// A plugin's tools are offered to the team's members and leader under the
// policy set per tool: auto runs right away, approve waits for a person on
// the run page, off is not offered. The platform does not know what a
// plugin's tool does.
package pluginmod

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/module"
	"github.com/minbx/collegent/internal/plugins"
	"github.com/minbx/collegent/internal/prompts"
	"github.com/minbx/collegent/internal/tools"
)

// Service is the plugins' manager (plugins.Manager).
type Service interface {
	ForTeam(teamID string) []core.Plugin
	Plugins() []core.Plugin
	Grants() map[string][]string // team ID -> plugin IDs
	Grant(ctx context.Context, teamID, id string) error
	Revoke(ctx context.Context, teamID, id string) error
	Call(ctx context.Context, id, tool string, args json.RawMessage) (core.PluginResult, error)

	Save(ctx context.Context, in core.Plugin, headers plugins.HeaderChange, create bool) (core.Plugin, error)
	Delete(ctx context.Context, id string) error
	Check(ctx context.Context, id string) (core.Plugin, error)
	SetPolicy(ctx context.Context, id, tool string, p core.PluginPolicy) (core.Plugin, error)
}

// Teams are the teams that grants are for.
type Teams interface {
	ListTeams(ctx context.Context, projectID string) ([]core.Team, error)
	GetTeam(ctx context.Context, id string) (core.Team, error)
}

type Module struct {
	svc   Service
	teams Teams
	h     module.HTTP // set by Routes
}

func New(svc Service, teams Teams) *Module {
	return &Module{svc: svc, teams: teams}
}

func (m *Module) ID() string { return "plugins" }

type stateKey struct{}

// granted are the plugins the run's team may use, as they were when the
// run started.
func granted(r module.Run) []core.Plugin {
	ps, _ := r.Value(stateKey{}).([]core.Plugin)
	return ps
}

func (m *Module) LoadRun(_ context.Context, r module.Run) {
	if r.TeamID() == "" {
		return
	}
	if ps := m.svc.ForTeam(r.TeamID()); len(ps) > 0 {
		r.SetValue(stateKey{}, ps)
	}
}

func (m *Module) Tools(_ context.Context, s module.Seat) []tools.Tool {
	switch s.Role {
	case prompts.Member, prompts.Leader:
		return m.pluginTools(s.Run)
	case prompts.Commander:
		return m.commanderTools(s)
	}
	return nil
}

func (m *Module) PromptLine(s module.Seat) string {
	if s.Role != prompts.Member && s.Role != prompts.Leader {
		return ""
	}
	return pluginLine(granted(s.Run))
}

func (m *Module) ToolTraits() []module.ToolTrait {
	return []module.ToolTrait{
		{Name: "list_plugins", Group: "commander", Catalog: "列出插件、它们的工具和放行规则，以及被授权的团队。", ReadOnly: true},
		{Name: "grant_plugin", Group: "commander", Catalog: "授权团队使用插件（总是先请你确认）。"},
		{Name: "revoke_plugin", Group: "commander", Catalog: "取消团队使用插件的授权。"},
	}
}

// RunToolTrait: a plugin's tool calls a service outside the platform.
func (m *Module) RunToolTrait(r module.Run, name string) (module.ToolTrait, bool) {
	if !strings.Contains(name, "__") {
		return module.ToolTrait{}, false
	}
	for _, pl := range granted(r) {
		for _, t := range pl.Tools {
			if pluginToolName(pl.ID, t.Name) == name {
				return module.ToolTrait{Name: name, ReadOnly: t.ReadOnly, Kind: module.KindExternal}, true
			}
		}
	}
	return module.ToolTrait{}, false
}

// DescribeTeam names the plugins the team may use.
func (m *Module) DescribeTeam(t core.Team) map[string]any {
	names := map[string]string{}
	for _, p := range m.svc.Plugins() {
		names[p.ID] = p.Name
	}
	var out []string
	for _, id := range m.svc.Grants()[t.ID] {
		if n, ok := names[id]; ok {
			out = append(out, n)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return map[string]any{"plugins": out}
}
