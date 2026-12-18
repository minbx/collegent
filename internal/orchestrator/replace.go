package orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/minbx/collegent/internal/config"
	"github.com/minbx/collegent/internal/core"
)

// Replacing a member: a seat in a team run is given to another model, the
// way a team hands a job to a new person. The newcomer does not inherit its
// predecessor's model context (its habits come with it, and providers'
// histories do not carry over anyway); it gets a handover: the duty, what
// the predecessor reported and wrote, and why it was replaced. Whiteboard,
// milestones and files stay where they are.
//
// While the run is going, the member's current task is stopped and the new
// model starts it again; a finished run carries on with the new member.

var errReplaced = errors.New("the member was replaced")

// replaceStore is what replacing a member needs on top of resumeStore.
type replaceStore interface {
	SetRunTeam(ctx context.Context, runID string, cfg core.TeamConfig) error
	DeleteAgentHistory(ctx context.Context, runID, agentID string) error
	ListAgentEvents(ctx context.Context, runID, agentID string, typ core.EventType) ([]core.Event, error)
}

// teamConfigStore changes a team's own configuration.
type teamConfigStore interface {
	GetTeam(ctx context.Context, id string) (core.Team, error)
	UpdateTeam(ctx context.Context, id, name string, cfg core.TeamConfig) (core.Team, error)
}

// ReplaceRequest gives a member's seat in a team run to another model.
type ReplaceRequest struct {
	RunID    string
	Member   string // name (or agent ID, e.g. member-5)
	Endpoint string // optional when only one endpoint offers the model
	Model    string
	Reason   string // told to the newcomer and recorded
	Note     string // extra instructions when a finished run carries on
	AlsoTeam bool   // also change the team's configuration for later runs
	By       string // who asked: a username, or "主智能体"
	UserID   string
}

// ReplaceResult says what changed.
type ReplaceResult struct {
	Run         core.Run
	Member      string
	From, To    core.AgentModelChoice
	Live        bool // the run was going; the member's current task restarts
	TeamUpdated bool
}

// Replace gives a member's seat to another model and lets the run go on.
func (r *Runner) Replace(ctx context.Context, req ReplaceRequest) (ReplaceResult, error) {
	st, ok1 := r.store.(resumeStore)
	rst, ok2 := r.store.(replaceStore)
	if !ok1 || !ok2 {
		return ReplaceResult{}, errors.New("this store cannot replace members")
	}
	run, err := st.GetRun(ctx, req.RunID)
	if err != nil {
		return ReplaceResult{}, ErrNotFound
	}
	if run.Kind != core.RunTeam || run.Team == nil {
		return ReplaceResult{}, badRequest("Only team runs can replace a member")
	}
	cfg := *run.Team
	cfg.Members = slices.Clone(cfg.Members)
	idx := -1
	ref := strings.TrimSpace(req.Member)
	var names []string
	for i, m := range cfg.Members {
		names = append(names, m.Name)
		if strings.TrimSpace(m.Name) == ref || fmt.Sprintf("member-%d", i+1) == ref {
			idx = i
		}
	}
	if idx < 0 {
		if ref == strings.TrimSpace(cfg.Leader.Name) || ref == "leader" {
			return ReplaceResult{}, badRequest("The leader cannot be replaced for now, only members")
		}
		return ReplaceResult{}, badRequest("No member is named \"%s\"; the members are: %s", ref, strings.Join(names, ", "))
	}
	old := cfg.Members[idx]
	endpoint, err := r.endpointFor(req.Endpoint, req.Model)
	if err != nil {
		return ReplaceResult{}, err
	}
	agentID := fmt.Sprintf("member-%d", idx+1)
	nw := old
	nw.Endpoint, nw.Model = endpoint, strings.TrimSpace(req.Model)
	s, err := r.resolve(nw, agentID, core.RoleMember)
	if err != nil {
		return ReplaceResult{}, badRequest("%s", err.Error())
	}
	live := run.Status == core.RunRunning
	var tr *teamRun
	if live {
		if tr = r.liveTeam(run.ID); tr == nil {
			return ReplaceResult{}, badRequest("This run is starting or wrapping up; replace the member a little later")
		}
	} else if run.MissionID != "" {
		runs, err := st.ListMissionRuns(ctx, run.MissionID)
		if err != nil {
			return ReplaceResult{}, err
		}
		if len(runs) > 1 {
			return ReplaceResult{}, badRequest("A task several teams worked on cannot yet continue with a replaced member after it ends; dispatch it again")
		}
	}

	handover := r.handover(ctx, run.ID, agentID, old, nw, req.Reason)
	cfg.Members[idx] = nw
	if err := rst.SetRunTeam(ctx, run.ID, cfg); err != nil {
		return ReplaceResult{}, err
	}
	if err := rst.DeleteAgentHistory(ctx, run.ID, agentID); err != nil {
		r.log.Warn("forget replaced agent's context", "run", run.ID, "agent", agentID, "err", err)
	}
	res := ReplaceResult{Member: old.Name, From: core.AgentModelChoice{Endpoint: old.Endpoint, Model: old.Model},
		To: core.AgentModelChoice{Endpoint: nw.Endpoint, Model: nw.Model}, Live: live}
	if req.AlsoTeam {
		res.TeamUpdated = r.replaceInTeam(ctx, run.TeamID, old.Name, nw)
	}
	by := req.By
	if by == "" {
		by = "用户"
	}
	ev := core.AgentReplacedPayload{Agent: agentID, Name: old.Name, From: res.From, To: res.To, Reason: strings.TrimSpace(req.Reason), By: by, Live: live}

	if live {
		if err := tr.replaceLive(ctx, agentID, s, handover, ev); err != nil {
			return ReplaceResult{}, err
		}
		run.Team = &cfg
		res.Run = run
		return res, nil
	}
	resumed, err := r.Resume(ctx, ResumeRequest{RunID: run.ID, Note: req.Note, By: by, UserID: req.UserID,
		handovers: map[string]string{agentID: handover}, replaced: []core.AgentReplacedPayload{ev}})
	if err != nil {
		return ReplaceResult{}, err
	}
	res.Run = resumed
	return res, nil
}

// endpointFor picks the endpoint of a model: the one given, or the only
// endpoint that offers it.
func (r *Runner) endpointFor(endpoint, model string) (string, error) {
	endpoint, model = strings.TrimSpace(endpoint), strings.TrimSpace(model)
	if model == "" {
		return "", badRequest("Choose the new model")
	}
	if endpoint != "" {
		return endpoint, nil
	}
	l, ok := r.endpoints.(interface{ List() []config.Endpoint })
	if !ok {
		return "", badRequest("Also choose the endpoint")
	}
	var hits []string
	for _, ep := range l.List() {
		for _, m := range ep.Models {
			if m.ID == model {
				hits = append(hits, ep.ID)
			}
		}
	}
	switch len(hits) {
	case 0:
		return "", badRequest("No endpoint offers model %s", model)
	case 1:
		return hits[0], nil
	default:
		return "", badRequest("Model %s is on several endpoints (%s); choose the endpoint", model, strings.Join(hits, ", "))
	}
}

// replaceInTeam changes the member in the team's configuration too, so later
// runs use the new model.
func (r *Runner) replaceInTeam(ctx context.Context, teamID, name string, nw core.AgentConfig) bool {
	ts, ok := r.store.(teamConfigStore)
	if !ok || teamID == "" {
		return false
	}
	t, err := ts.GetTeam(ctx, teamID)
	if err != nil {
		return false
	}
	changed := false
	for i := range t.Config.Members {
		if t.Config.Members[i].Name == name {
			t.Config.Members[i].Endpoint, t.Config.Members[i].Model = nw.Endpoint, nw.Model
			changed = true
		}
	}
	if !changed {
		return false
	}
	if _, err := ts.UpdateTeam(ctx, t.ID, t.Name, t.Config); err != nil {
		r.log.Warn("update team after replacing a member", "team", teamID, "err", err)
		return false
	}
	return true
}

// handover is what the newcomer is told before its first task.
func (r *Runner) handover(ctx context.Context, runID, agentID string, old, nw core.AgentConfig, reason string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "【交接】你接替团队里「%s」的岗位，接着做这次任务。前任用的是另一个模型", old.Name)
	if reason = strings.TrimSpace(reason); reason != "" {
		b.WriteString("，被换下的原因：" + reason)
	}
	b.WriteString("。")
	if d := strings.TrimSpace(old.Duty); d != "" {
		b.WriteString("\n岗位职责：" + d)
	}
	if rst, ok := r.store.(replaceStore); ok {
		evs, err := rst.ListAgentEvents(ctx, runID, agentID, core.EvMessageSent)
		if err == nil {
			var reports []string
			for _, ev := range evs {
				var p core.MessageSentPayload
				if json.Unmarshal(ev.Payload, &p) != nil || strings.TrimSpace(p.Text) == "" {
					continue
				}
				// Only what this seat sent (older records filed another team's
				// messages under the sender's ID from that team).
				if p.From != agentID || (p.FromRun != "" && p.FromRun != runID) {
					continue
				}
				reports = append(reports, clipLine(p.Text, 500))
			}
			if n := len(reports); n > 0 {
				if n > 6 {
					reports = reports[n-6:]
				}
				b.WriteString("\n\n前任最近的汇报（从早到晚）：")
				for _, t := range reports {
					b.WriteString("\n- " + t)
				}
			}
		}
	}
	var files []string
	for p, o := range r.origins(ctx, runID) {
		if o.Agent == agentID {
			files = append(files, "/"+p+"（"+describeOrigin(o, map[string]string{agentID: "前任"})+"）")
		}
	}
	if len(files) > 0 {
		slices.Sort(files)
		if len(files) > 20 {
			files = files[:20]
		}
		b.WriteString("\n\n前任写过的共享文件：\n- " + strings.Join(files, "\n- "))
	}
	b.WriteString("\n\n白板、里程碑和共享目录里的文件都还在，可以自己查看。前任的汇报和文件没有经过核实，不要直接沿用：引用之前先核对原始证据（命令输出、日志、源码）。做不到、找不到或有疑问的，直接告诉队长。")
	return b.String()
}

// ---- live runs ----

func (r *Runner) setLiveTeam(runID string, t *teamRun) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.live == nil {
		r.live = map[string]*teamRun{}
	}
	if t == nil {
		delete(r.live, runID)
		return
	}
	r.live[runID] = t
}

func (r *Runner) liveTeam(runID string) *teamRun {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.live[runID]
}

// replaceLive gives a member's seat to a new agent while the run is going:
// the member's current task stops and the newcomer starts it again with
// the handover; the leader is told.
func (t *teamRun) replaceLive(ctx context.Context, agentID string, s seat, handover string, ev core.AgentReplacedPayload) error {
	m := t.memberByID(agentID)
	if m == nil || t.makeMember == nil {
		return badRequest("Member not found")
	}
	a, err := t.makeMember(ctx, s)
	if err != nil {
		return err
	}
	t.wire(a, m)
	t.rs.emit(agentID, 0, core.EvAgentReplaced, ev)
	m.mu.Lock()
	m.next, m.handover = a, handover
	busy, cancel := m.busy, m.cancelTask
	m.mu.Unlock()
	if busy && cancel != nil {
		cancel(errReplaced)
	}
	text := fmt.Sprintf("【平台】队员「%s」已换成新模型 %s", ev.Name, ev.To.Model)
	if ev.Reason != "" {
		text += "（原因：" + ev.Reason + "）"
	}
	if busy {
		text += "。它手上的任务由新模型从头再做一遍，做完照常汇报。"
	} else {
		text += "。新模型不记得之前的工作，给它派活时把背景说清楚。"
	}
	t.rs.emit("", 0, core.EvMessageSent, core.MessageSentPayload{From: "platform", To: t.leader.info.ID, Kind: core.MsgSystem, Text: text})
	select {
	case t.leaderInbox <- inboxMsg{From: "platform", FromName: "平台", Kind: core.MsgSystem, Text: text}:
	default:
	}
	return nil
}
