package orchestrator

// The platform side of internal/module: how registered modules are asked
// for their tools, prompt lines, run state and tool traits, and where their
// contributions go among the platform's own.

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/module"
	"github.com/minbx/collegent/internal/prompts"
	"github.com/minbx/collegent/internal/tools"
)

// toolLayout is the order an agent is given its tools in, by source: a
// built-in source of the platform or a module's ID. It is the order agents
// have always had (testdata/prompts); a module's tools take its ID's place,
// and a module missing from the layout comes after everything, in
// registration order. Caddy orders its HTTP handlers the same way.
var toolLayout = map[prompts.Role][]string{
	prompts.Researcher: {"research", "own", "sandbox", "image"},
	prompts.Member:     {"research", "team", "confidential", "own", "sandbox", "image", "remote", "plugins", "mission", "vault"},
	prompts.Leader:     {"team", "ask", "confidential", "research", "remote", "own", "sandbox", "image", "plugins", "mission", "vault"},
	prompts.Commander:  {"research", "commander", "remote", "plugins", "vault", "files", "prompts", "default-prompts", "skills"},
}

// lineLayout is the order of the notes in the {{tools}} part of the system
// prompt, by source, like toolLayout.
var lineLayout = map[prompts.Role][]string{
	prompts.Researcher: {"notes", "vision", "skills"},
	prompts.Member:     {"notes", "vision", "skills", "mission", "vault", "plugins", "breakthrough", "chat", "private"},
	prompts.Leader:     {"notes", "vision", "skills", "mission", "vault", "ask", "plugins", "breakthrough"},
}

// arrangeTools puts the platform's own tools (by source) and the modules'
// tools in layout order.
func (r *Runner) arrangeTools(ctx context.Context, s module.Seat, own map[string][]tools.Tool) []tools.Tool {
	var out []tools.Tool
	arrange(r.mods, s.Role, toolLayout, own,
		func(ts []tools.Tool) { out = append(out, ts...) },
		func(m module.Module) {
			if p, ok := m.(module.ToolProvider); ok {
				out = append(out, p.Tools(ctx, s)...)
			}
		})
	return out
}

// arrangeLines does the same for the {{tools}} notes.
func (r *Runner) arrangeLines(s module.Seat, own map[string]string) string {
	var b strings.Builder
	arrange(r.mods, s.Role, lineLayout, own,
		func(line string) { b.WriteString(line) },
		func(m module.Module) {
			if p, ok := m.(module.PromptProvider); ok {
				b.WriteString(p.PromptLine(s))
			}
		})
	return b.String()
}

// arrange walks a role's layout: the platform's own part for an ID, else
// the module with that ID; then the modules the layout does not name.
func arrange[T any](mods *module.Registry, role prompts.Role, layouts map[prompts.Role][]string, own map[string]T, builtin func(T), mod func(module.Module)) {
	placed := map[string]bool{}
	for _, id := range layouts[role] {
		placed[id] = true
		if v, ok := own[id]; ok {
			builtin(v)
		} else if m, ok := mods.Get(id); ok {
			mod(m)
		}
	}
	for _, m := range mods.All() {
		if !placed[m.ID()] {
			mod(m)
		}
	}
}

// runView is a run, or a Commander conversation, as modules see it.
type runView struct{ rs *runState }

func (v runView) ID() string        { return v.rs.id }
func (v runView) ProjectID() string { return v.rs.project }
func (v runView) TeamID() string    { return v.rs.teamID }

func (v runView) Value(key any) any {
	v.rs.modMu.Lock()
	defer v.rs.modMu.Unlock()
	return v.rs.modValues[key]
}

func (v runView) SetValue(key, val any) {
	v.rs.modMu.Lock()
	defer v.rs.modMu.Unlock()
	if v.rs.modValues == nil {
		v.rs.modValues = map[any]any{}
	}
	v.rs.modValues[key] = val
}

// Participant finds who a mission handle belongs to.
func (v runView) Participant(_ context.Context, handle string) (module.Participant, error) {
	h := v.rs.hub
	if h == nil {
		return module.Participant{}, module.ErrNoMission
	}
	handle = strings.ToUpper(strings.TrimPrefix(strings.TrimSpace(handle), "@"))
	h.mu.Lock()
	a, ok := h.who[handle]
	t := h.teams[a.run]
	h.mu.Unlock()
	if !ok {
		return module.Participant{}, fmt.Errorf("没有代号 %s；用 mission_directory 查看参与者", handle)
	}
	if t == nil || t.rs.teamID == "" {
		return module.Participant{}, fmt.Errorf("%s 的团队已经结束工作", handle)
	}
	return module.Participant{ProjectID: t.rs.project, TeamID: t.rs.teamID}, nil
}

// modState is the part of runState that modules keep.
type modState struct {
	modMu     sync.Mutex
	modValues map[any]any
}

// loadModules lets every RunLoader load what it needs for the run; called
// when a run starts and when it is resumed.
func (r *Runner) loadModules(ctx context.Context, rs *runState) {
	for _, l := range module.Each[module.RunLoader](r.mods) {
		l.LoadRun(ctx, runView{rs})
	}
}

// moduleSeat is an agent of a run as modules see it.
func moduleSeat(rs *runState, role prompts.Role, agentID string) module.Seat {
	return module.Seat{Role: role, AgentID: agentID, Run: runView{rs}}
}

// commanderGate lends the Commander's approvals to modules.
type commanderGate struct {
	m    *ChatManager
	conv string
	cs   *chatState
}

func (g commanderGate) Pass(ctx context.Context, a module.Action) (module.Approval, error) {
	res, err := g.m.pass(ctx, g.conv, g.cs, gate{action: a.Name, title: a.Title, detail: a.Detail, reason: a.Reason, explicit: a.Explicit, always: a.Always})
	if err != nil {
		var na errNotApproved
		if errors.As(err, &na) {
			return module.Approval{}, module.NotApproved{Msg: na.msg}
		}
		return module.Approval{}, err
	}
	return module.Approval{ID: res.id, By: res.decision.by, Comment: res.decision.comment}, nil
}

func (g commanderGate) Done(a module.Approval, failure string) {
	g.m.done(g.cs, gateResult{id: a.ID, decision: decision{approved: true, by: a.By, comment: a.Comment}}, nil, failure)
}

func (g commanderGate) FindTeam(ctx context.Context, ref string) (core.Team, error) {
	return g.m.findTeam(ctx, g.cs, ref)
}

// traitTable holds the traits modules declare for their tools; the
// platform's own tools keep theirs where they are used (pending.go,
// progress.go, audit.go, catalog.go).
type traitTable map[string]module.ToolTrait

func newTraitTable(reg *module.Registry) traitTable {
	t := traitTable{}
	for _, p := range module.Each[module.TraitProvider](reg) {
		for _, tr := range p.ToolTraits() {
			t[tr.Name] = tr
		}
	}
	return t
}

// builtinKinds: the platform's own tools that work on computers.
var builtinKinds = map[string]module.ToolKind{
	"sandbox_run": module.KindCommand, "remote_run": module.KindCommand,
	"sandbox_write_file": module.KindWrite, "remote_write_file": module.KindWrite,
	"sandbox_read_file": module.KindRead, "remote_read_file": module.KindRead, "nas_read": module.KindRead,
	"sandbox_list_files": module.KindList, "remote_list_files": module.KindList, "nas_list": module.KindList,
	"sandbox_download": module.KindDownload, "remote_download": module.KindDownload,
}

func (t traitTable) kind(name string) module.ToolKind {
	if k, ok := builtinKinds[name]; ok {
		return k
	}
	return t[name].Kind
}

func (t traitTable) readOnly(name string) bool { return readOnlyTools[name] || t[name].ReadOnly }
func (t traitTable) risky(name string) bool    { return riskyTools[name] || t[name].Risky }

// Catalog is every tool agents can be given, the platform's and the
// modules', for the admin tools page.
func (r *Runner) Catalog() []core.ToolInfo {
	out := Catalog()
	if r == nil {
		return out
	}
	for _, p := range module.Each[module.TraitProvider](r.mods) {
		for _, tr := range p.ToolTraits() {
			if tr.Catalog != "" {
				out = append(out, core.ToolInfo{Name: tr.Name, Group: tr.Group, Description: tr.Catalog})
			}
		}
	}
	return byGroup(out)
}

// byGroup puts the tools of a group (who can use them) together, groups in
// the order they first appear, tools in their own order within a group: a
// module's Commander tools join the Commander's.
func byGroup(ts []core.ToolInfo) []core.ToolInfo {
	rank := map[string]int{}
	for _, t := range ts {
		if _, ok := rank[t.Group]; !ok {
			rank[t.Group] = len(rank)
		}
	}
	out := slices.Clone(ts)
	slices.SortStableFunc(out, func(a, b core.ToolInfo) int { return rank[a.Group] - rank[b.Group] })
	return out
}
