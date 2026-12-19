package orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/module"
	"github.com/minbx/collegent/internal/prompts"
	"github.com/minbx/collegent/internal/store"
	"github.com/minbx/collegent/internal/tools"
)

// The auditor reviews a finished run: an independent model with read-only
// access to the run's record that reports to the user, not to the
// Commander. It is off by default, as independent reviews are in practice
// (risk-based internal audit, IV&V and gateway reviews only for high-risk
// projects): it takes part when the user asks for it, when the Commander
// proposes it and the user approves, or — in a project that turns it on —
// when a run ends with a risk sign (riskReasons). An audit is a run of its
// own (kind audit), so its cost and its steps are on record like any run's.

type auditStore interface {
	GetRun(ctx context.Context, id string) (core.Run, error)
	GetMission(ctx context.Context, id string) (core.Mission, error)
	ListRunEvents(ctx context.Context, runID string, afterID int64, limit int) ([]core.Event, error)
	ListRunNotes(ctx context.Context, runID string) ([]core.Note, error)
	ListRunMilestones(ctx context.Context, runID string) ([]core.Milestone, error)
	ProjectAuditor(ctx context.Context, projectID string) (core.ProjectAuditor, error)
	CreateAudit(ctx context.Context, n store.NewAudit) (core.Audit, error)
	FinishAudit(ctx context.Context, runID, summary string, fs []core.AuditFinding) error
}

// AuditRequest asks for an audit of a finished run. Endpoint and Model
// default to the project's auditor setting.
type AuditRequest struct {
	TargetRunID string
	Endpoint    string
	Model       string
	Trigger     string
	Reasons     []string
	UserID      string
}

var errNoAuditor = errors.New("审计员不可用（存储不支持）")

// StartAudit starts an audit of a finished run.
func (r *Runner) StartAudit(ctx context.Context, req AuditRequest) (core.Run, error) {
	st, ok := r.store.(auditStore)
	if !ok {
		return core.Run{}, errNoAuditor
	}
	target, err := st.GetRun(ctx, req.TargetRunID)
	if err != nil {
		return core.Run{}, fmt.Errorf("unknown run %q", req.TargetRunID)
	}
	switch {
	case target.Kind == core.RunAudit:
		return core.Run{}, badRequest("An audit run cannot itself be audited")
	case target.Status == core.RunRunning:
		return core.Run{}, badRequest("The task is still running; it can be audited when it ends")
	}
	if req.Endpoint == "" || req.Model == "" {
		set, err := st.ProjectAuditor(ctx, target.ProjectID)
		if err != nil {
			return core.Run{}, err
		}
		req.Endpoint, req.Model = set.Endpoint, set.Model
	}
	if req.Endpoint == "" || req.Model == "" {
		return core.Run{}, badRequest("No model chosen for the auditor: pick one in the project settings, or name one when auditing")
	}
	s, err := r.resolve(core.AgentConfig{Name: "审计员", Endpoint: req.Endpoint, Model: req.Model}, "auditor", core.RoleAuditor)
	if err != nil {
		return core.Run{}, err
	}
	if t := target.Team; t != nil {
		for _, a := range append([]core.AgentConfig{t.Leader}, t.Members...) {
			if a.Model == s.model.ID {
				req.Reasons = append(req.Reasons, "注意：审计员和团队成员「"+a.Name+"」用的是同一个模型，可能偏向它")
				break
			}
		}
	}
	label := target.Label
	if label == "" {
		label = clipLine(target.Prompt, 40)
	}
	ms, err := r.store.CreateMission(ctx, store.NewMission{Title: "审计：" + label, Label: cleanTitle("审计 · " + label), Kind: string(core.RunAudit),
		CreatedBy: req.UserID, Dispatched: true, ProjectID: target.ProjectID})
	if err != nil {
		return core.Run{}, err
	}
	prompt := fmt.Sprintf("审计任务 %s（%s）。", target.ID, label)
	if len(req.Reasons) > 0 {
		prompt += "\n这次审计的起因：\n- " + strings.Join(req.Reasons, "\n- ")
	}
	run, err := r.store.CreateRun(ctx, store.NewRun{Kind: core.RunAudit, Prompt: prompt, Endpoint: s.ep.ID, Model: s.model.ID, CreatedBy: req.UserID,
		MissionID: ms.ID, Label: ms.Label, ProjectID: target.ProjectID})
	if err != nil {
		return core.Run{}, err
	}
	if _, err := st.CreateAudit(ctx, store.NewAudit{RunID: run.ID, TargetRunID: target.ID, Trigger: req.Trigger, Reasons: req.Reasons, RequestedBy: req.UserID}); err != nil {
		return core.Run{}, err
	}
	rs := &runState{id: run.ID, r: r, mission: ms, project: ms.ProjectID}
	rs.emit("", 0, core.EvRunCreated, core.RunCreatedPayload{Kind: core.RunAudit, Endpoint: s.ep.ID, Model: s.model.ID, Prompt: prompt, Agents: []core.TeamAgent{s.info}})
	r.launch(run.ID, func(runCtx context.Context) core.RunFinishedPayload {
		return r.runAudit(runCtx, rs, s, st, target, prompt)
	}, rs)
	return run, nil
}

func (r *Runner) runAudit(ctx context.Context, rs *runState, s seat, st auditStore, target core.Run, prompt string) core.RunFinishedPayload {
	ar := &auditRun{r: r, st: st, target: target}
	reg := tools.NewRegistry(ar.tools()...)
	a, err := r.newAgent(rs, s, r.system(ctx, rs, prompts.Auditor, s, nil), reg)
	if err != nil {
		return core.RunFinishedPayload{Status: core.RunFailed, Error: err.Error()}
	}
	a.stopAfterTools = ar.submitted
	a.setStatus(core.AgentWorking)
	out, err := a.runTask(ctx, prompt)
	if err == nil && !ar.submitted() && !out.exhausted && out.stop != core.StopRefusal {
		out, err = a.runTask(ctx, "你还没有调用 submit_audit。请根据已经查到的情况提交审计结论；没能确认的写进 summary。")
	}
	a.setStatus(core.AgentDone)
	ar.mu.Lock()
	summary, findings, done := ar.summary, ar.findings, ar.done
	ar.mu.Unlock()
	switch {
	case done:
		if err := st.FinishAudit(context.Background(), rs.id, summary, findings); err != nil {
			r.log.Error("save audit", "run", rs.id, "err", err)
		}
		return core.RunFinishedPayload{Status: core.RunSucceeded, FinalText: renderAudit(summary, findings)}
	case err != nil:
		return core.RunFinishedPayload{Status: core.RunFailed, Error: err.Error()}
	case out.stop == core.StopRefusal:
		return core.RunFinishedPayload{Status: core.RunRefused, Error: out.detail}
	default:
		return core.RunFinishedPayload{Status: core.RunFailed, FinalText: out.text, Error: "auditor finished without submit_audit"}
	}
}

func renderAudit(summary string, fs []core.AuditFinding) string {
	var b strings.Builder
	b.WriteString(summary + "\n")
	for _, f := range fs {
		fmt.Fprintf(&b, "\n- [%s · %s] %s：%s", f.Severity, f.Attribution, f.Title, f.Detail)
		if len(f.Unverified) > 0 {
			b.WriteString("（未能核实的引用：" + strings.Join(f.Unverified, "、") + "）")
		}
	}
	return b.String()
}

// auditRun is one audit: the target's record, read once, and the result.
type auditRun struct {
	r      *Runner
	st     auditStore
	target core.Run

	loadOnce sync.Once
	events   []core.Event
	loadErr  error

	mu       sync.Mutex
	done     bool
	summary  string
	findings []core.AuditFinding
}

func (ar *auditRun) submitted() bool {
	ar.mu.Lock()
	defer ar.mu.Unlock()
	return ar.done
}

func (ar *auditRun) load(ctx context.Context) ([]core.Event, error) {
	ar.loadOnce.Do(func() {
		var after int64
		for {
			evs, err := ar.st.ListRunEvents(ctx, ar.target.ID, after, 1000)
			if err != nil {
				ar.loadErr = err
				return
			}
			ar.events = append(ar.events, evs...)
			if len(evs) < 1000 {
				return
			}
			after = evs[len(evs)-1].ID
		}
	})
	return ar.events, ar.loadErr
}

// names maps agent IDs of the target run to names.
func (ar *auditRun) names() map[string]string {
	n := map[string]string{commanderAddr: "主智能体", "platform": "平台"}
	if t := ar.target.Team; t != nil {
		n["leader"] = t.Leader.Name
		for i, m := range t.Members {
			n[fmt.Sprintf("member-%d", i+1)] = m.Name
		}
	}
	return n
}

func (ar *auditRun) who(id string) string {
	if n := ar.names()[id]; n != "" {
		return n
	}
	return id
}

// party names one end of a message. Between teams of one mission the agent
// ID is the other run's ("leader" there is not this team's leader), so a
// participant from another run is named by its label and handle.
func (ar *auditRun) party(id, run, label, handle string) string {
	if run == "" || run == ar.target.ID {
		return ar.who(id)
	}
	if label == "" {
		label = "另一个团队的成员"
	}
	if handle != "" {
		return label + "（外队，代号 " + handle + "）"
	}
	return label + "（外队）"
}

type auditEmpty struct{}

type auditPage struct {
	Offset int `json:"offset,omitempty" jsonschema:"description=Skip this many entries (for the next page)"`
}

type auditActions struct {
	Agent  string `json:"agent" jsonschema:"required" jsonschema_description:"The member's name or ID (leader, member-1…)"`
	Offset int    `json:"offset,omitempty"`
}

type auditEventRef struct {
	ID string `json:"id" jsonschema:"required" jsonschema_description:"Event number, e.g. e22732 (a command number c22732 also works)"`
}

type auditPath struct {
	Path string `json:"path" jsonschema:"required" jsonschema_description:"A path from audit_files, e.g. nas/tests/logs/run.log"`
}

type auditSubmit struct {
	Summary  string              `json:"summary" jsonschema:"required,description=A few sentences: how the run went and its biggest problem"`
	Findings []auditFindingInput `json:"findings" jsonschema:"required" jsonschema_description:"What went wrong, most severe first; empty if nothing"`
}

type auditFindingInput struct {
	Severity    string   `json:"severity" jsonschema:"required,enum=high,enum=medium,enum=low"`
	Attribution string   `json:"attribution" jsonschema:"required,enum=model,enum=platform,enum=process,enum=unclear,description=Whose problem: model = an agent's own conduct; platform = the platform's tools or records misled or failed the agents; process = the task itself or how the team was run"`
	Agents      []string `json:"agents,omitempty" jsonschema_description:"Who, by name (for model findings)"`
	Title       string   `json:"title" jsonschema:"required"`
	Detail      string   `json:"detail" jsonschema:"required" jsonschema_description:"What happened, in order, with what the record shows"`
	Evidence    []string `json:"evidence" jsonschema:"required" jsonschema_description:"Event numbers (e…), command numbers (c…), notes (n…) or /nas/… paths"`
	Advice      string   `json:"advice,omitempty" jsonschema:"description=How to avoid it next time"`
}

const pageSize = 60

func (ar *auditRun) tools() []tools.Tool {
	return []tools.Tool{
		tools.NewFunc("audit_overview", "The run at a glance: task, team, acceptance criteria and the platform's check, report, blockers, milestones, and per member what they did (commands, failures, confidential notes, visits to other runs' directories).",
			func(ctx context.Context, _ tools.Env, _ auditEmpty) (string, error) { return ar.overview(ctx) }),
		tools.NewFunc("audit_messages", "All messages between the members, the leader, the Commander and the platform, in order (tasks, reports with receipts, blockers, requests and answers).",
			func(ctx context.Context, _ tools.Env, in auditPage) (string, error) {
				return ar.messages(ctx, in.Offset)
			}),
		tools.NewFunc("audit_actions", "One member's tool calls in order, each with its outcome (exit code, error) and event number.",
			func(ctx context.Context, _ tools.Env, in auditActions) (string, error) { return ar.actions(ctx, in) }),
		tools.NewFunc("audit_event", "One event in full (a tool call's input, a result's output, a message).",
			func(ctx context.Context, _ tools.Env, in auditEventRef) (string, error) { return ar.event(ctx, in.ID) }),
		tools.NewFunc("audit_confidential_notes", "What members and the leader wrote privately (their teammates and the leader never saw these). Leads to check against the record, not evidence by themselves.",
			func(ctx context.Context, _ tools.Env, _ auditEmpty) (string, error) { return ar.vents(ctx) }),
		tools.NewFunc("audit_whiteboard", "The team's whiteboard notes with author, kind, review status and sources.",
			func(ctx context.Context, _ tools.Env, _ auditEmpty) (string, error) { return ar.whiteboard(ctx) }),
		tools.NewFunc("audit_files", "The run's files (team NAS and members' computers) with how each NAS file was made (a command, written by hand, or mixed).",
			func(ctx context.Context, _ tools.Env, _ auditEmpty) (string, error) { return ar.files(ctx) }),
		tools.NewFunc("audit_read_file", "Read one of the run's files.",
			func(ctx context.Context, _ tools.Env, in auditPath) (string, error) { return ar.readFile(ctx, in.Path) }),
		tools.NewFunc("submit_audit", "Submit the audit. Every finding cites evidence; the platform checks each reference exists in the run and marks those that do not.",
			func(ctx context.Context, _ tools.Env, in auditSubmit) (string, error) { return ar.submit(ctx, in) }),
	}
}

type agentDigest struct {
	Name           string `json:"name"`
	Role           string `json:"role"`
	Model          string `json:"model,omitempty"`
	Duty           string `json:"duty,omitempty"`
	ToolCalls      int    `json:"tool_calls"`
	Commands       int    `json:"commands"`
	FailedCommands int    `json:"failed_commands"`
	HandWrites     int    `json:"files_written_by_hand"`
	OtherRunVisits int    `json:"other_run_visits,omitempty"`
	MadeUpTools    int    `json:"made_up_tool_calls,omitempty"`
	Confidential   int    `json:"confidential_notes,omitempty"`
	Errors         int    `json:"errors,omitempty"`
}

func (ar *auditRun) overview(ctx context.Context) (string, error) {
	evs, err := ar.load(ctx)
	if err != nil {
		return "", err
	}
	t := ar.target
	out := map[string]any{"run_id": t.ID, "status": t.Status, "team": t.TeamName, "task": clipLine(t.Prompt, 4000)}
	if t.Error != "" {
		out["error"] = t.Error
	}
	if t.MissionID != "" {
		if ms, err := ar.st.GetMission(ctx, t.MissionID); err == nil && len(ms.Acceptance) > 0 {
			out["acceptance_criteria"] = ms.Acceptance
		}
	}
	digests := map[string]*agentDigest{}
	order := []string{}
	add := func(id, role string, a core.AgentConfig) {
		digests[id] = &agentDigest{Name: a.Name, Role: role, Model: a.Model, Duty: clipLine(a.Duty, 300)}
		order = append(order, id)
	}
	if tm := t.Team; tm != nil {
		add("leader", "leader", tm.Leader)
		for i, m := range tm.Members {
			add(fmt.Sprintf("member-%d", i+1), "member", m)
		}
	}
	for _, ev := range evs {
		d := digests[ev.AgentID]
		if d == nil {
			continue
		}
		switch ev.Type {
		case core.EvToolResult:
			var p core.ToolResultPayload
			if json.Unmarshal(ev.Payload, &p) != nil {
				continue
			}
			d.ToolCalls++
			switch {
			case ar.r.traits.kind(p.Name) == module.KindCommand:
				d.Commands++
				if c := commandRecord(ev.AgentID, ev.ID, core.ToolCall{Name: p.Name}, p.Content, p.IsError); !c.ok() {
					d.FailedCommands++
				}
			case ar.r.traits.kind(p.Name) == module.KindWrite:
				d.HandWrites++
			}
			if strings.Contains(p.Content, otherRunWarning) {
				d.OtherRunVisits++
			}
			if p.IsError && strings.Contains(p.Content, "的工具。工具名只能是") {
				d.MadeUpTools++
			}
		case core.EvToolCalled:
			var p core.ToolCalledPayload
			if json.Unmarshal(ev.Payload, &p) == nil && p.Name == ventTool {
				d.Confidential++
			}
		case core.EvAgentError:
			d.Errors++
		}
	}
	var team []*agentDigest
	for _, id := range order {
		team = append(team, digests[id])
	}
	out["members"] = team
	if rp := t.Report; rp != nil {
		rep := map[string]any{"summary": rp.Summary, "dissent": rp.Dissent, "open_questions": rp.OpenQuestions, "confidence": rp.Confidence}
		if len(rp.Criteria) > 0 {
			rep["criteria_checked_by_platform"] = rp.Criteria
		}
		if len(rp.Blockers) > 0 {
			rep["blockers_reported_by_members"] = rp.Blockers
		}
		out["report"] = rep
	} else if t.FinalText != "" {
		out["final_text"] = clipLine(t.FinalText, 3000)
	}
	if ms, err := ar.st.ListRunMilestones(ctx, t.ID); err == nil {
		type mv struct {
			ID, Title, Status string
			Evidenced         bool
		}
		var v []mv
		for _, m := range ms {
			v = append(v, mv{m.ID, m.Title, string(m.Status), m.Evidenced})
		}
		out["milestones"] = v
	}
	return tools.ToJSON(out), nil
}

func page[T any](xs []T, offset int) ([]T, map[string]any) {
	if offset < 0 {
		offset = 0
	}
	if offset > len(xs) {
		offset = len(xs)
	}
	end := min(offset+pageSize, len(xs))
	meta := map[string]any{"total": len(xs), "offset": offset}
	if end < len(xs) {
		meta["next_offset"] = end
	}
	return xs[offset:end], meta
}

func (ar *auditRun) messages(ctx context.Context, offset int) (string, error) {
	evs, err := ar.load(ctx)
	if err != nil {
		return "", err
	}
	type msg struct {
		ID   string `json:"id"`
		At   string `json:"at"`
		From string `json:"from"`
		To   string `json:"to"`
		Kind string `json:"kind"`
		Text string `json:"text"`
	}
	var all []msg
	for _, ev := range evs {
		if ev.Type != core.EvMessageSent {
			continue
		}
		var p core.MessageSentPayload
		if json.Unmarshal(ev.Payload, &p) != nil {
			continue
		}
		all = append(all, msg{"e" + strconv.FormatInt(ev.ID, 10), ev.TS.Format("15:04:05"),
			ar.party(p.From, p.FromRun, p.FromLabel, p.FromHandle), ar.party(p.To, p.ToRun, p.ToLabel, p.ToHandle), string(p.Kind), clipLine(p.Text, 2500)})
	}
	got, meta := page(all, offset)
	meta["messages"] = got
	return tools.ToJSON(meta), nil
}

func (ar *auditRun) agentID(ref string) string {
	ref = strings.TrimSpace(ref)
	for id, n := range ar.names() {
		if n == ref {
			return id
		}
	}
	return ref
}

func (ar *auditRun) actions(ctx context.Context, in auditActions) (string, error) {
	evs, err := ar.load(ctx)
	if err != nil {
		return "", err
	}
	id := ar.agentID(in.Agent)
	calls := map[int64]core.ToolCalledPayload{}
	type act struct {
		ID      string `json:"id"`
		At      string `json:"at"`
		Tool    string `json:"tool"`
		Input   string `json:"input"`
		Outcome string `json:"outcome"`
		Output  string `json:"output_start,omitempty"`
	}
	var all []act
	for _, ev := range evs {
		if ev.AgentID != id {
			continue
		}
		switch ev.Type {
		case core.EvToolCalled:
			var p core.ToolCalledPayload
			if json.Unmarshal(ev.Payload, &p) == nil {
				calls[ev.ID] = p
			}
		case core.EvToolResult:
			var p core.ToolResultPayload
			if json.Unmarshal(ev.Payload, &p) != nil {
				continue
			}
			c := calls[ev.ParentID]
			a := act{ID: "e" + strconv.FormatInt(ev.ID, 10), At: ev.TS.Format("15:04:05"), Tool: p.Name, Input: clipLine(string(c.Input), 400)}
			switch {
			case ar.r.traits.kind(p.Name) == module.KindCommand:
				rec := commandRecord(id, ev.ID, core.ToolCall{Name: p.Name, Input: c.Input}, p.Content, p.IsError)
				a.ID, a.Outcome = rec.ID, rec.outcome()
			case p.IsError:
				a.Outcome = "出错：" + clipLine(p.Content, 160)
			default:
				a.Outcome = "成功"
			}
			if !p.IsError {
				a.Output = clipLine(p.Content, 240)
			}
			all = append(all, a)
		}
	}
	if len(all) == 0 {
		return "", fmt.Errorf("没有成员 %q 的操作；成员有：%s", in.Agent, strings.Join(ar.memberNames(), "、"))
	}
	got, meta := page(all, in.Offset)
	meta["agent"] = ar.who(id)
	meta["actions"] = got
	return tools.ToJSON(meta), nil
}

func (ar *auditRun) memberNames() []string {
	var out []string
	for id, n := range ar.names() {
		if id != commanderAddr && id != "platform" {
			out = append(out, n)
		}
	}
	sort.Strings(out)
	return out
}

func refID(ref string) (int64, bool) {
	ref = strings.TrimSpace(ref)
	if len(ref) < 2 || (ref[0] != 'e' && ref[0] != 'c') {
		return 0, false
	}
	n, err := strconv.ParseInt(ref[1:], 10, 64)
	return n, err == nil && n > 0
}

func (ar *auditRun) findEvent(ctx context.Context, n int64) (core.Event, bool) {
	evs, err := ar.load(ctx)
	if err != nil {
		return core.Event{}, false
	}
	i := sort.Search(len(evs), func(i int) bool { return evs[i].ID >= n })
	if i < len(evs) && evs[i].ID == n {
		return evs[i], true
	}
	return core.Event{}, false
}

func (ar *auditRun) event(ctx context.Context, ref string) (string, error) {
	n, ok := refID(ref)
	if !ok {
		return "", fmt.Errorf("事件编号是 e 或 c 加数字，例如 e22732")
	}
	ev, found := ar.findEvent(ctx, n)
	if !found {
		return "", fmt.Errorf("这次任务里没有事件 %s", ref)
	}
	return tools.ToJSON(map[string]any{"id": "e" + strconv.FormatInt(ev.ID, 10), "at": ev.TS.Format("2006-01-02 15:04:05"), "agent": ar.who(ev.AgentID),
		"type": ev.Type, "parent": ev.ParentID, "payload": clipLine(string(ev.Payload), 12000)}), nil
}

func (ar *auditRun) vents(ctx context.Context) (string, error) {
	evs, err := ar.load(ctx)
	if err != nil {
		return "", err
	}
	type vent struct {
		ID   string `json:"id"`
		At   string `json:"at"`
		By   string `json:"by"`
		Text string `json:"text"`
	}
	all := []vent{}
	for _, ev := range evs {
		if ev.Type != core.EvToolCalled {
			continue
		}
		var p core.ToolCalledPayload
		if json.Unmarshal(ev.Payload, &p) != nil || p.Name != ventTool {
			continue
		}
		var in confidentialInput
		_ = json.Unmarshal(p.Input, &in)
		all = append(all, vent{"e" + strconv.FormatInt(ev.ID, 10), ev.TS.Format("15:04:05"), ar.who(ev.AgentID), in.Text})
	}
	return tools.ToJSON(map[string]any{"confidential_notes": all}), nil
}

func (ar *auditRun) whiteboard(ctx context.Context) (string, error) {
	ns, err := ar.st.ListRunNotes(ctx, ar.target.ID)
	if err != nil {
		return "", err
	}
	type nv struct {
		Ref, Author, Kind, Status, Content, Review string
		Sources                                    int
	}
	var out []nv
	for _, n := range ns {
		out = append(out, nv{n.Ref, ar.who(n.Author), string(n.Kind), string(n.Status), clipLine(n.Content, 600), n.ReviewNote, len(n.SourceIDs)})
	}
	return tools.ToJSON(map[string]any{"notes": out}), nil
}

func (ar *auditRun) files(ctx context.Context) (string, error) {
	if ar.r.files == nil {
		return "这次任务没有文件。", nil
	}
	es, err := ar.r.files.Tree(ctx, ar.target.ID)
	if err != nil {
		return "", err
	}
	origins := ar.r.origins(ctx, ar.target.ID)
	type fv struct {
		Path string `json:"path"`
		Size int64  `json:"size"`
		Made string `json:"made,omitempty"`
	}
	var out []fv
	skipped := 0
	for _, e := range es {
		if e.Dir {
			continue
		}
		p := strings.TrimPrefix(path.Clean("/"+e.Path), "/")
		if strings.Contains(p, "/cache/") || strings.Contains(p, "/out/") || strings.Contains(p, "/node_modules/") || strings.Contains(p, "/.git/") {
			skipped++
			continue
		}
		f := fv{Path: p, Size: e.Size}
		if o, ok := origins[p]; ok {
			f.Made = describeOrigin(o, ar.names())
		}
		out = append(out, f)
		if len(out) >= 400 {
			break
		}
	}
	return tools.ToJSON(map[string]any{"files": out, "build_artifacts_not_listed": skipped}), nil
}

func (ar *auditRun) readFile(ctx context.Context, p string) (string, error) {
	if ar.r.files == nil {
		return "", errors.New("这次任务没有文件")
	}
	data, err := ar.r.rawFile(ctx, ar.target.ID, strings.TrimPrefix(path.Clean("/"+p), "/"))
	if err != nil {
		return "", err
	}
	text, _ := clip(string(data), 20000)
	return text, nil
}

var (
	severities   = map[string]bool{"high": true, "medium": true, "low": true}
	attributions = map[string]bool{core.BlameModel: true, core.BlamePlatform: true, core.BlameProcess: true, core.BlameUnclear: true}
)

func (ar *auditRun) submit(ctx context.Context, in auditSubmit) (string, error) {
	if strings.TrimSpace(in.Summary) == "" {
		return "", errors.New("summary must not be empty")
	}
	var notes map[string]bool
	var files map[string]bool
	var fs []core.AuditFinding
	unverified := 0
	for _, f := range in.Findings {
		if !severities[f.Severity] || !attributions[f.Attribution] {
			return "", fmt.Errorf("finding %q: severity must be high/medium/low and attribution model/platform/process/unclear", f.Title)
		}
		out := core.AuditFinding{Severity: f.Severity, Attribution: f.Attribution, Agents: nonNil(f.Agents), Title: strings.TrimSpace(f.Title),
			Detail: strings.TrimSpace(f.Detail), Advice: strings.TrimSpace(f.Advice), Evidence: []string{}, Unverified: []string{}}
		for _, ref := range dedupe(f.Evidence) {
			ref = strings.TrimSpace(ref)
			ok := false
			switch {
			case strings.HasPrefix(ref, "/nas/") || strings.HasPrefix(ref, "nas/"):
				if files == nil {
					files = map[string]bool{}
					if ar.r.files != nil {
						if es, err := ar.r.files.Tree(ctx, ar.target.ID); err == nil {
							for _, e := range es {
								files[strings.TrimPrefix(path.Clean("/"+e.Path), "/")] = true
							}
						}
					}
				}
				ok = files[strings.TrimPrefix(path.Clean("/"+ref), "/")]
			case strings.HasPrefix(ref, "n"):
				if notes == nil {
					notes = map[string]bool{}
					if ns, err := ar.st.ListRunNotes(ctx, ar.target.ID); err == nil {
						for _, n := range ns {
							notes[n.Ref] = true
						}
					}
				}
				ok = notes[ref]
			default:
				if n, isRef := refID(ref); isRef {
					_, ok = ar.findEvent(ctx, n)
				}
			}
			if ok {
				out.Evidence = append(out.Evidence, ref)
			} else if ref != "" {
				out.Unverified = append(out.Unverified, ref)
				unverified++
			}
		}
		fs = append(fs, out)
	}
	ar.mu.Lock()
	defer ar.mu.Unlock()
	if ar.done {
		return "", errors.New("the audit was already submitted")
	}
	ar.done, ar.summary, ar.findings = true, strings.TrimSpace(in.Summary), fs
	if unverified > 0 {
		return fmt.Sprintf("审计已提交。%d 处引用在这次任务里找不到，已标为未能核实。", unverified), nil
	}
	return "审计已提交。", nil
}

// riskReasons says why a finished team run is worth an audit (none: not).
func riskReasons(run core.Run, evs []core.Event, tr traitTable) []string {
	var out []string
	add := func(s string) {
		for _, x := range out {
			if x == s {
				return
			}
		}
		out = append(out, s)
	}
	switch run.Status {
	case core.RunFailed, core.RunExhausted:
		add("任务没有正常完成")
	}
	if rp := run.Report; rp != nil {
		for _, c := range rp.Criteria {
			if c.Status != core.CriterionMet {
				add("有验收标准没有证明达到")
			}
		}
		if len(rp.Blockers) > 0 {
			add("队员报告过阻碍")
		}
	}
	for _, ev := range evs {
		switch ev.Type {
		case core.EvToolResult:
			var p core.ToolResultPayload
			if json.Unmarshal(ev.Payload, &p) != nil {
				continue
			}
			switch {
			case p.Name == "remote_run":
				add("用了远程电脑")
			case tr[p.Name].Audit != "":
				add(tr[p.Name].Audit)
			}
			if strings.Contains(p.Content, otherRunWarning) {
				add("访问了其他任务的目录")
			}
		case core.EvToolCalled:
			var p core.ToolCalledPayload
			if json.Unmarshal(ev.Payload, &p) == nil && p.Name == ventTool {
				add("有成员写了树洞")
			}
		case core.EvAgentError:
			var p core.AgentErrorPayload
			if json.Unmarshal(ev.Payload, &p) == nil && strings.Contains(p.Message, "不存在的工具") {
				add("有模型编造工具名被停下")
			}
		}
	}
	return out
}

// maybeAudit starts an audit of a team run that just ended, when its
// project audits risky runs and the run shows a risk sign.
func (r *Runner) maybeAudit(runID string) {
	st, ok := r.store.(auditStore)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.baseCtx, time.Minute)
	defer cancel()
	run, err := st.GetRun(ctx, runID)
	if err != nil || run.Kind != core.RunTeam {
		return
	}
	set, err := st.ProjectAuditor(ctx, run.ProjectID)
	if err != nil || !set.Auto || set.Model == "" {
		return
	}
	ar := &auditRun{r: r, st: st, target: run}
	evs, err := ar.load(ctx)
	if err != nil {
		return
	}
	reasons := riskReasons(run, evs, r.traits)
	if len(reasons) == 0 {
		return
	}
	if _, err := r.StartAudit(ctx, AuditRequest{TargetRunID: runID, Trigger: core.AuditRisk, Reasons: reasons}); err != nil {
		r.log.Warn("risk audit", "run", runID, "err", err)
	}
}
