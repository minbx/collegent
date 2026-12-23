package orchestrator

// The platform side of internal/module: how registered modules are asked
// for their tools, prompt lines, run state and tool traits, and where their
// contributions go among the platform's own.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/minbx/collegent/internal/config"
	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/module"
	"github.com/minbx/collegent/internal/prompts"
	"github.com/minbx/collegent/internal/provider"
	"github.com/minbx/collegent/internal/store"
	"github.com/minbx/collegent/internal/tools"
)

// toolLayout is the order an agent is given its tools in, by source: a
// built-in source of the platform or a module's ID. It is the order agents
// have always had (testdata/prompts); a module's tools take its ID's place,
// and a module missing from the layout comes after everything, in
// registration order. Caddy orders its HTTP handlers the same way.
var toolLayout = map[prompts.Role][]string{
	prompts.Researcher: {"research", "own", "kb", "skills", "sandbox", "image"},
	prompts.Member:     {"research", "team", "audit", "own", "kb", "skills", "sandbox", "image", "remote", "plugins", "mission", "vault"},
	prompts.Leader:     {"team", "ask", "audit", "research", "remote", "own", "kb", "skills", "sandbox", "image", "plugins", "mission", "vault"},
	prompts.Commander:  {"research", "commander", "dossier", "commander-teams", "kb", "commander-runs", "audit", "commander-end", "remote", "plugins", "vault", "files", "sandbox", "image", "prompts", "default-prompts", "skills"},
}

// lineLayout is the order of the notes in the {{tools}} part of the system
// prompt, by source, like toolLayout.
var lineLayout = map[prompts.Role][]string{
	prompts.Researcher: {"notes", "sandbox", "kb", "image", "skills"},
	prompts.Member:     {"notes", "sandbox", "remote", "kb", "image", "skills", "mission", "vault", "plugins", "breakthrough", "chat", "private"},
	prompts.Leader:     {"notes", "sandbox", "remote", "kb", "image", "skills", "mission", "vault", "ask", "plugins", "breakthrough"},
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

// computersOf is the module that gives agents computers; nil: none.
func computersOf(mods *module.Registry) module.Computers {
	for _, c := range module.Each[module.Computers](mods) {
		return c
	}
	return nil
}

// computersReady reports whether a run gets computers.
func (r *Runner) computersReady(ctx context.Context, snap *core.ToolSnapshot) bool {
	return r.computers != nil && r.computers.Ready(ctx, snap)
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

func (v runView) Tools() *core.ToolSnapshot { return v.rs.kit.Snapshot }

func (v runView) Sandbox() bool                 { return v.rs.sandboxOn }
func (v runView) Downloader() *tools.Downloader { return v.rs.kit.Downloader }
func (v runView) Budget() *tools.Budget         { return v.rs.kit.Budget }
func (v runView) KnowledgeBase() bool           { return v.rs.mission.UseKB }

func (v runView) Peers() ([]module.Peer, bool) {
	h := v.rs.hub
	if h == nil {
		return nil, false
	}
	var out []module.Peer
	for _, id := range h.boardsFor(v.rs.id) {
		out = append(out, module.Peer{Run: id, Name: h.boardName(id)})
	}
	return out, true
}

func (v runView) AskPerson(ctx context.Context, agent string, a module.Action) error {
	return v.rs.r.askPerson(ctx, v.rs, agent, a)
}

func (v runView) NAS() module.NAS {
	if !v.rs.sandboxOn || v.rs.r.computers == nil {
		return nil
	}
	return nasView{v.rs}
}

// nasView is the run's team NAS (the computers module's) for modules.
type nasView struct{ rs *runState }

func (n nasView) Tree(ctx context.Context) ([]module.NASFile, error) {
	if n.rs.r.files == nil {
		return nil, nil
	}
	es, err := n.rs.r.files.Tree(ctx, n.rs.id)
	out := make([]module.NASFile, 0, len(es))
	for _, e := range es {
		out = append(out, module.NASFile{Path: e.Path, Dir: e.Dir, Size: e.Size, Modified: e.Modified})
	}
	return out, err
}

func (n nasView) Raw(ctx context.Context, p string, max int64) ([]byte, error) {
	if n.rs.r.files == nil {
		return nil, errors.New("no run files")
	}
	resp, err := n.rs.r.files.Raw(ctx, n.rs.id, p)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("status %d", resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, max))
}

func (n nasView) Read(ctx context.Context, agent, p string, max int) (string, []byte, error) {
	return n.rs.r.computers.ReadShared(ctx, runView{n.rs}, agent, p, max)
}

func (n nasView) Write(ctx context.Context, agent, p string, data []byte) (string, error) {
	return n.rs.r.computers.WriteShared(ctx, runView{n.rs}, agent, p, data)
}

func (n nasView) Delete(ctx context.Context, agent, p string) error {
	return n.rs.r.computers.DeleteShared(ctx, runView{n.rs}, agent, p)
}

// fileGate is the platform's file account for one agent (module.Files):
// read-before-write (readbeforewrite.go) and file origins (origin.go).
type fileGate struct {
	rs    *runState
	agent string
}

func (g fileGate) Read(ctx context.Context, ns, p string, probe module.Probe) {
	g.rs.r.recordRead(ctx, g.rs, g.agent, ns, p, probe)
}

func (g fileGate) BeforeWrite(ctx context.Context, ns, p string, probe module.Probe) error {
	return g.rs.r.readBeforeWrite(ctx, g.rs, g.agent, ns, p, probe)
}

func (g fileGate) Written(ctx context.Context, ns, p string, probe module.Probe) {
	g.rs.r.recordWritten(ctx, g.rs, g.agent, ns, p, probe)
}

func (g fileGate) NASKey(p string, relative bool) (string, bool) { return nasKey(p, relative) }

func (g fileGate) GuardHandWrite(ctx context.Context, key string) error {
	return g.rs.r.guardCommandOutput(ctx, g.rs, key)
}

func (g fileGate) SetOrigin(key, how, computer string) {
	g.rs.r.setOrigin(g.rs, key, g.agent, how, computer)
}

func (g fileGate) Origins(ctx context.Context) map[string]core.FileOrigin {
	return g.rs.r.origins(ctx, g.rs.id)
}

func (g fileGate) CommandRan(ctx context.Context, since time.Time, how string) {
	g.rs.r.recordCommandOutput(ctx, g.rs, g.agent, since, how)
}

func (g fileGate) HowMade(command string) string { return howMade(command) }

func (g fileGate) OtherRuns(text string) string {
	if otherRunDirs(g.rs.id, text) {
		return otherRunWarning
	}
	return ""
}

// previewLines are arrangeLines with the modules' sample lines.
func (r *Runner) previewLines(role prompts.Role, own map[string]string) string {
	var b strings.Builder
	arrange(r.mods, role, lineLayout, own,
		func(l string) { b.WriteString(l) },
		func(m module.Module) {
			if p, ok := m.(module.PreviewProvider); ok {
				b.WriteString(p.PreviewLine(role))
			}
		})
	return b.String()
}

// runTrait is what a module says about a tool it gave this run whose name
// is not known in advance (a plugin's tool).
func (r *Runner) runTrait(rs *runState, name string) (module.ToolTrait, bool) {
	for _, p := range module.Each[module.RunTraitProvider](r.mods) {
		if t, ok := p.RunToolTrait(runView{rs}, name); ok {
			return t, true
		}
	}
	return module.ToolTrait{}, false
}

// describeTeams is what the modules add about each team to the
// Commander's list of teams, by team ID, in module order.
func (r *Runner) describeTeam(t core.Team) []teamFact {
	var out []teamFact
	for _, d := range module.Each[module.TeamDescriber](r.mods) {
		facts := d.DescribeTeam(t)
		keys := make([]string, 0, len(facts))
		for k := range facts {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			out = append(out, teamFact{k, facts[k]})
		}
	}
	return out
}

type teamFact struct {
	key   string
	value any
}

// withFacts is v's JSON object with the facts added after its own fields.
func withFacts(v any, facts []teamFact) (json.RawMessage, error) {
	b, err := json.Marshal(v)
	if err != nil || len(facts) == 0 {
		return b, err
	}
	var buf bytes.Buffer
	buf.Write(b[:len(b)-1])
	for _, f := range facts {
		k, _ := json.Marshal(f.key)
		val, err := json.Marshal(f.value)
		if err != nil {
			return nil, err
		}
		buf.WriteByte(',')
		buf.Write(k)
		buf.WriteByte(':')
		buf.Write(val)
	}
	buf.WriteByte('}')
	return buf.Bytes(), nil
}

// finishModules tells the modules a run has ended for good, so they end what
// it left running (on the host, on remote computers). Not for a run that is
// paused or cut off by a server shutdown: it carries on, and its background
// programs with it.
func (r *Runner) finishModules(rs *runState) {
	for _, f := range module.Each[module.RunFinisher](r.mods) {
		f.FinishRun(context.Background(), runView{rs})
	}
}

// endReply tells the modules a reply of the Commander is over.
func (r *Runner) endReply(rs *runState) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	for _, e := range module.Each[module.ReplyEnder](r.mods) {
		e.ReplyEnded(ctx, runView{rs})
	}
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
func moduleSeat(rs *runState, role prompts.Role, s seat) module.Seat {
	return module.Seat{Role: role, AgentID: s.info.ID, Run: runView{rs}, Files: fileGate{rs, s.info.ID}, Vision: s.model.Vision}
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

func (g commanderGate) Started(a module.Approval, runIDs ...string) {
	g.m.done(g.cs, gateResult{id: a.ID, decision: decision{approved: true, by: a.By, comment: a.Comment}}, runIDs, "")
}

func (g commanderGate) FindTeam(ctx context.Context, ref string) (core.Team, error) {
	return g.m.findTeam(ctx, g.cs, ref)
}

func (g commanderGate) User() string { return g.cs.userID }

// traitTable holds the traits modules declare for their tools; the
// platform's own tools keep theirs where they are used (pending.go,
// progress.go, catalog.go).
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

func (t traitTable) Kind(name string) module.ToolKind { return t.kind(name) }
func (t traitTable) ReadOnly(name string) bool        { return t.readOnly(name) }
func (t traitTable) Risky(name string) bool           { return t.risky(name) }
func (t traitTable) Audit(name string) string         { return t[name].Audit }

func (t traitTable) kind(name string) module.ToolKind { return t[name].Kind }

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

// groupOrder is the order of the groups on the admin tools page; a group
// not named here comes after them, in the order it first appears.
var groupOrder = []string{"research", "agent", "computer", "member", "leader", "mission", "commander"}

// byGroup puts the tools of a group (who can use them) together, tools in their own order within a group: a
// module's Commander tools join the Commander's.
func byGroup(ts []core.ToolInfo) []core.ToolInfo {
	rank := map[string]int{}
	for _, g := range groupOrder {
		rank[g] = len(rank)
	}
	for _, t := range ts {
		if _, ok := rank[t.Group]; !ok {
			rank[t.Group] = len(rank)
		}
	}
	out := slices.Clone(ts)
	slices.SortStableFunc(out, func(a, b core.ToolInfo) int { return rank[a.Group] - rank[b.Group] })
	return out
}

// hostView is the Host the platform lends modules.
type hostView struct{ r *Runner }

func (h hostView) Traits() module.Traits { return h.r.traits }

func (h hostView) Endpoint(id string) (config.Endpoint, bool) { return h.r.endpoints.Get(id) }

func (h hostView) Endpoints() []config.Endpoint {
	if l, ok := h.r.endpoints.(interface{ List() []config.Endpoint }); ok {
		return l.List()
	}
	return nil
}

func (h hostView) Background(fn func(ctx context.Context)) {
	h.r.wg.Add(1)
	go func() {
		defer h.r.wg.Done()
		fn(h.r.baseCtx)
	}()
}

// bindModules gives every Binder the Host; New calls it.
func (r *Runner) bindModules() {
	for _, b := range module.Each[module.Binder](r.mods) {
		b.Bind(hostView{r})
	}
}

// StartModules starts each Starter; the server calls it before it takes
// requests.
func (r *Runner) StartModules(ctx context.Context) {
	for _, s := range module.Each[module.Starter](r.mods) {
		s.Start(ctx)
	}
}

// missionEnded tells the MissionEnders that a mission has ended.
func (r *Runner) missionEnded(ctx context.Context, missionID string) {
	for _, m := range module.Each[module.MissionEnder](r.mods) {
		m.MissionEnded(ctx, missionID)
	}
}

func (h hostView) Ask(ctx context.Context, a module.Ask) (module.Answer, error) {
	r := h.r
	s, err := r.resolve(core.AgentConfig{Name: a.Name, Endpoint: a.Endpoint, Model: a.Model}, a.Purpose, core.RoleCommander)
	if err != nil {
		return module.Answer{}, err
	}
	model := s.model
	if a.MaxTokens > 0 {
		model.MaxTokens = int64(a.MaxTokens)
	}
	sess, err := r.newSess(s.ep, provider.SessionConfig{Model: model, System: a.System})
	if err != nil {
		return module.Answer{}, err
	}
	sess.AddUserText(a.Input)
	release, err := r.endpoints.Acquire(ctx, s.ep.ID)
	if err != nil {
		return module.Answer{}, err
	}
	turn, err := sess.Next(ctx, func(provider.Delta) {})
	release()
	if err != nil {
		return module.Answer{}, err
	}
	return module.Answer{Text: turn.Text, Usage: turn.Usage, CostUSD: provider.Cost(model.Price, turn.Usage)}, nil
}

func (h hostView) Emit(ctx context.Context, ev core.Event) error {
	if h.r.bus != nil {
		h.r.bus.Publish(ev)
	}
	return h.r.store.AppendEvent(ctx, &ev)
}

// runEnded tells the RunEnders that a run ended for good.
func (r *Runner) runEnded(rs *runState, status core.RunStatus) {
	e := module.RunEnd{RunID: rs.id, Team: rs.teamName != "", Status: status}
	for _, m := range module.Each[module.RunEnder](r.mods) {
		m.RunEnded(r.baseCtx, e)
	}
}

// SearchArchive searches the team NAS files of finished missions.
func (h hostView) SearchArchive(ctx context.Context, project, q string, limit int) ([]module.ArchivedFile, error) {
	r := h.r
	if r.computers == nil {
		return nil, nil
	}
	runs, err := r.store.ListArchivedTeamRuns(ctx, project)
	if err != nil || len(runs) == 0 {
		return nil, err
	}
	by := map[string]core.ArchivedRun{}
	ids := make([]string, 0, len(runs))
	for _, a := range runs {
		by[a.RunID] = a
		ids = append(ids, a.RunID)
	}
	out, err := r.computers.SearchShared(ctx, ids, q, limit)
	for i, f := range out {
		out[i].Mission, out[i].Team = by[f.Run].MissionTitle, by[f.Run].TeamName
	}
	return out, err
}

func (h hostView) RunFiles() module.RunFiles {
	if h.r.files == nil {
		return nil
	}
	return runFilesView{h.r}
}

// runFilesView is the run files as modules read them.
type runFilesView struct{ r *Runner }

func (v runFilesView) Tree(ctx context.Context, runID string) ([]module.NASFile, error) {
	es, err := v.r.files.Tree(ctx, runID)
	if err != nil {
		return nil, err
	}
	out := make([]module.NASFile, 0, len(es))
	for _, e := range es {
		out = append(out, module.NASFile{Path: e.Path, Dir: e.Dir, Size: e.Size, Modified: e.Modified})
	}
	return out, nil
}

func (v runFilesView) Read(ctx context.Context, runID, p string) ([]byte, error) {
	return v.r.rawFile(ctx, runID, p)
}

func (v runFilesView) Origins(ctx context.Context, runID string) map[string]core.FileOrigin {
	return v.r.origins(ctx, runID)
}

// StartAgentRun files the run under a task of its own, records it and
// launches its agent.
func (h hostView) StartAgentRun(ctx context.Context, a module.AgentRun) (core.Run, error) {
	r := h.r
	s, err := r.resolve(a.Agent, a.AgentID, a.Role)
	if err != nil {
		return core.Run{}, err
	}
	ms, err := r.store.CreateMission(ctx, store.NewMission{Title: a.Title, Label: cleanTitle(a.Label), Kind: string(a.Kind),
		CreatedBy: a.CreatedBy, Dispatched: true, ProjectID: a.ProjectID})
	if err != nil {
		return core.Run{}, err
	}
	run, err := r.store.CreateRun(ctx, store.NewRun{Kind: a.Kind, Prompt: a.Task, Endpoint: s.ep.ID, Model: s.model.ID, CreatedBy: a.CreatedBy,
		MissionID: ms.ID, Label: ms.Label, ProjectID: a.ProjectID})
	if err != nil {
		return core.Run{}, err
	}
	if a.Created != nil {
		if err := a.Created(ctx, run); err != nil {
			return core.Run{}, err
		}
	}
	rs := &runState{id: run.ID, r: r, mission: ms, project: ms.ProjectID}
	rs.emit("", 0, core.EvRunCreated, core.RunCreatedPayload{Kind: a.Kind, Endpoint: s.ep.ID, Model: s.model.ID, Prompt: a.Task, Agents: []core.TeamAgent{s.info}})
	r.launch(run.ID, func(runCtx context.Context) core.RunFinishedPayload {
		return r.runAgentRun(runCtx, rs, s, a)
	}, rs)
	return run, nil
}

// runAgentRun is the agent of an AgentRun at work.
func (r *Runner) runAgentRun(ctx context.Context, rs *runState, s seat, a module.AgentRun) core.RunFinishedPayload {
	ag, err := r.newAgent(rs, s, r.system(ctx, rs, a.Prompt, s, nil), tools.NewRegistry(a.Tools...))
	if err != nil {
		return core.RunFinishedPayload{Status: core.RunFailed, Error: err.Error()}
	}
	done := a.Done
	if done == nil {
		done = func() bool { return false }
	}
	ag.stopAfterTools = done
	ag.setStatus(core.AgentWorking)
	out, err := ag.runTask(ctx, a.Task)
	if err == nil && a.Nudge != "" && !done() && !out.exhausted && out.stop != core.StopRefusal {
		out, err = ag.runTask(ctx, a.Nudge)
	}
	ag.setStatus(core.AgentDone)
	return a.Finish(rs.id, module.AgentOutcome{Text: out.text, Err: err, Refused: out.stop == core.StopRefusal, Detail: out.detail})
}
