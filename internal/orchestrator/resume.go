package orchestrator

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/provider"
	"github.com/minbx/collegent/internal/store"
)

// Resuming: a run that ended (out of turns, out of time, interrupted by a
// restart, stopped, or even finished) can be reopened. It keeps its run ID,
// so its NAS and computers' files are where they were; a team's whiteboard
// and milestones are loaded and every agent's model context is restored; a
// single agent's own context (or, failing that, its event log) is restored.
// Either way the agent gets a fresh budget of turns to carry on.

// historyStore keeps team agents' model contexts (the real store does).
type historyStore interface {
	SaveAgentHistory(ctx context.Context, runID string, h store.AgentHistory) error
	ListAgentHistories(ctx context.Context, runID string) ([]store.AgentHistory, error)
}

// resumeStore is what reopening a run needs on top of Store.
type resumeStore interface {
	historyStore
	GetRun(ctx context.Context, id string) (core.Run, error)
	GetMission(ctx context.Context, id string) (core.Mission, error)
	ListMissionRuns(ctx context.Context, id string) ([]core.Run, error)
	ListRunMilestones(ctx context.Context, runID string) ([]core.Milestone, error)
	ReopenRun(ctx context.Context, runID, missionID string) (bool, error)
}

// The database store can resume runs and records file origins.
var (
	_ resumeStore     = (*store.Store)(nil)
	_ originStore     = (*store.Store)(nil)
	_ replaceStore    = (*store.Store)(nil)
	_ teamConfigStore = (*store.Store)(nil)
)

// keepHistory saves the agent's context after each round.
func (r *Runner) keepHistory(rs *runState, a *agent) {
	hs, ok := r.store.(historyStore)
	if !ok {
		return
	}
	a.persist = func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		h := store.AgentHistory{AgentID: a.id(), Endpoint: a.seat.ep.ID, Model: a.seat.model.ID, History: a.sess.History()}
		if err := hs.SaveAgentHistory(ctx, rs.id, h); err != nil {
			r.log.Warn("save agent context", "run", rs.id, "agent", a.id(), "err", err)
		}
	}
}

type teamResume struct {
	// handovers for members replaced before carrying on, by agent ID
	handovers map[string]string
	replaced  []core.AgentReplacedPayload
	after     core.RunStatus
	reason    string
	note      string // the person's own words (用户补充要求)
	// platformNote: what the platform itself says about the resume (a
	// restart), never shown as the user's words.
	platformNote string
	past         *core.ProgressSnapshot // where the run stopped, for the leader
	// pending: per agent, the tool calls it does not remember (pending.go).
	pending    map[string][]pendingOp
	notes      []core.Note
	milestones []core.Milestone
	backlog    []core.BacklogItem
	// breakthroughs: the run's shared breakthroughs (breakthrough.go).
	breakthroughs []core.Breakthrough
	histories     map[string]store.AgentHistory
}

// restore gives the agent its saved context, when there is one for the same
// model; it reports whether it did.
func (tr *teamResume) restore(r *Runner, a *agent) bool {
	if tr == nil {
		return false
	}
	h, ok := tr.histories[a.id()]
	if !ok || h.Endpoint != a.seat.ep.ID || h.Model != a.seat.model.ID || len(h.History) == 0 {
		return false
	}
	if err := a.sess.Restore(json.RawMessage(h.History)); err != nil {
		r.log.Warn("restore agent context", "agent", a.id(), "err", err)
		return false
	}
	return true
}

func (tr *teamResume) leaderInput(question string, remembers bool) string {
	var b strings.Builder
	why := map[core.RunStatus]string{
		core.RunExhausted: "回合数或时间用完了", core.RunFailed: "中途出错或服务重启了", core.RunCancelled: "被停止了", core.RunPaused: "已暂停",
		core.RunRefused: "模型拒绝了", core.RunSucceeded: "已经交过报告",
	}[tr.after]
	if why == "" {
		why = string(tr.after)
	}
	fmt.Fprintf(&b, "【继续】这次任务之前结束了（%s", why)
	if tr.reason != "" {
		b.WriteString("：" + clipLine(tr.reason, 160))
	}
	b.WriteString("）。现在接着做：白板、里程碑和 /nas 上的文件都还在")
	if remembers {
		b.WriteString("，你和队员也都记得之前做过的事")
	}
	b.WriteString("。先用 note_list 和 nas_list 核对一下进度，再把剩下的做完，最后调用 submit_report。")
	// Where the last attempt actually stopped: the platform assembled this
	// when the run was cut off, so the leader need not work it out again.
	b.WriteString(progressHint(tr.past))
	if t := pendingText(tr.pending["leader"]); t != "" {
		b.WriteString("\n\n" + t)
	}
	for id, ops := range tr.pending {
		if id != "leader" && len(ops) > 0 {
			fmt.Fprintf(&b, "\n队员 %s 中断前也有 %d 个操作没存进记忆，平台会在你派给它的下一个任务里告诉它。", id, len(ops))
		}
	}
	for _, rp := range tr.replaced {
		fmt.Fprintf(&b, "\n队员「%s」换成了新模型 %s", rp.Name, rp.To.Model)
		if rp.Reason != "" {
			b.WriteString("（原因：" + rp.Reason + "）")
		}
		b.WriteString("，它不记得之前的工作；给它派活时把背景和要求说清楚，并核对它交来的东西。")
	}
	if !remembers {
		b.WriteString("\n\n任务：\n" + question)
	}
	if tr.platformNote != "" {
		b.WriteString("\n\n平台说明：" + tr.platformNote)
	}
	if tr.note != "" {
		b.WriteString("\n\n用户补充要求：" + tr.note)
	}
	return b.String()
}

// ResumeRequest reopens a finished team run.
type ResumeRequest struct {
	RunID  string
	Note   string // extra instructions for the leader
	By     string // who asked, for the timeline
	UserID string
	// restart marks an automatic recovery after the server restarted: the run
	// was interrupted, and every run of the mission is recovered together, so
	// the "one team only" rule does not apply.
	restart bool

	// set by Replace
	handovers map[string]string
	replaced  []core.AgentReplacedPayload

	// pending: the calls each agent does not remember, when the caller has
	// already read them (the restart policy does); nil means read them here.
	pending map[string][]pendingOp
}

// RecoverAfterRestart puts runs that a restart interrupted back on their feet:
// the same team, files, whiteboard and milestones carry on where they stopped.
// Runs are restarted one at a time so a recovered batch does not hit the
// machine (and the model endpoints) all at once.
func (r *Runner) RecoverAfterRestart(ctx context.Context, runIDs []string) {
	if len(runIDs) == 0 {
		return
	}
	r.log.Warn("recovering runs interrupted by the restart", "count", len(runIDs))
	for i, id := range runIDs {
		if ctx.Err() != nil {
			return
		}
		// Its finish never ran (the process died), so the snapshot has to be
		// built here, before the run is put back to work.
		r.snapshotAfterRestart(ctx, id)
		if i > 0 {
			select {
			case <-ctx.Done():
				return
			case <-time.After(recoverGap):
			}
		}
		pending := r.pendingOps(ctx, id, r.savedHistories(ctx, id))
		if hold := r.holdReason(ctx, id, pending); hold != "" {
			if hold == restartOff {
				r.log.Info("run left failed after the restart (recovery is off)", "run", id)
				continue
			}
			r.holdAfterRestart(ctx, id, hold)
			continue
		}
		run, err := r.Resume(ctx, ResumeRequest{
			RunID:   id,
			Note:    "服务重启前这次执行还在进行。接着完成原来的任务，不要从头开始，也不要把已经做完的部分再做一遍。",
			By:      "平台（服务重启）",
			restart: true,
			pending: pending,
		})
		if err != nil {
			r.log.Warn("cannot recover run after restart", "run", id, "err", err)
			continue
		}
		r.log.Info("run recovered after restart", "run", run.ID, "team", run.TeamName, "stage", run.Stage)
	}
}

// recoverGap spaces out recovered runs so they do not all start at once.
const recoverGap = 3 * time.Second

// restartHoldPrefix starts the pause reason of a run a start held for a
// person; such a run resumes like a recovered one (see Resume).
const restartHoldPrefix = "服务重启中断，等你确认后继续"

// restartOff is holdReason's answer when recovery is switched off.
const restartOff = "off"

func (r *Runner) savedHistories(ctx context.Context, runID string) map[string]store.AgentHistory {
	hs, ok := r.store.(historyStore)
	if !ok {
		return nil
	}
	list, err := hs.ListAgentHistories(ctx, runID)
	if err != nil {
		return nil
	}
	out := make(map[string]store.AgentHistory, len(list))
	for _, h := range list {
		out[h.AgentID] = h
	}
	return out
}

// holdReason decides what a start does with one interrupted run: "" resumes
// it, restartOff leaves it failed, anything else holds it for a person and
// says why. Like a washing machine or a 3D printer after a power cut, it does
// not carry on by itself when it was told not to, when the outage was long,
// or when something with outside consequences may be half done.
func (r *Runner) holdReason(ctx context.Context, runID string, pending map[string][]pendingOp) string {
	mode, within := "auto", time.Hour
	if r.restartPolicy != nil {
		mode, within = r.restartPolicy()
	}
	if mode == "off" {
		return restartOff
	}
	if risky := riskyUnsure(pending); len(risky) > 0 {
		return "中断时这些有实际后果的操作还没有结果，不知道做没做：" + strings.Join(risky, "；")
	}
	if mode == "ask" {
		return "设置为重启后先问你"
	}
	if stopped := r.lastActivity(ctx, runID); !stopped.IsZero() && time.Since(stopped) > within {
		return fmt.Sprintf("中断了约 %s，超过自动续跑的时限（%s）", spanText(time.Since(stopped)), spanText(within))
	}
	return ""
}

// spanText writes a duration the way people say it: 75 分钟, 2 小时 5 分钟.
func spanText(d time.Duration) string {
	m := int(d.Round(time.Minute) / time.Minute)
	if m < 1 {
		m = 1
	}
	switch {
	case m < 60:
		return fmt.Sprintf("%d 分钟", m)
	case m%60 == 0:
		return fmt.Sprintf("%d 小时", m/60)
	default:
		return fmt.Sprintf("%d 小时 %d 分钟", m/60, m%60)
	}
}

// lastActivity is when the run last did anything before the interruption:
// the newest event other than the run.finished the start itself wrote.
func (r *Runner) lastActivity(ctx context.Context, runID string) time.Time {
	src, ok := r.store.(recentEventStore)
	if !ok {
		return time.Time{}
	}
	evs, err := src.RecentRunEvents(ctx, runID, 10)
	if err != nil {
		return time.Time{}
	}
	for i := len(evs) - 1; i >= 0; i-- {
		if evs[i].Type != core.EvRunFinished {
			return evs[i].TS
		}
	}
	return time.Time{}
}

// holdStore is what holding a run for a person needs.
type holdStore interface {
	GetRun(ctx context.Context, id string) (core.Run, error)
	FinishRun(ctx context.Context, id string, p core.RunFinishedPayload) error
	SetRunPauseReason(ctx context.Context, id, reason string) error
	ReopenMission(ctx context.Context, missionID string) error
}

// holdAfterRestart pauses an interrupted run with the reason, keeps its
// mission open (it has not ended), and lets the conversation know.
func (r *Runner) holdAfterRestart(ctx context.Context, runID, why string) {
	st, ok := r.store.(holdStore)
	if !ok {
		return
	}
	run, err := st.GetRun(ctx, runID)
	if err != nil {
		r.log.Warn("hold a run after the restart", "run", runID, "err", err)
		return
	}
	reason := restartHoldPrefix + "：" + why
	p := core.RunFinishedPayload{Status: core.RunPaused, Error: "paused: " + reason, Usage: run.Usage, CostUSD: run.CostUSD}
	if err := st.FinishRun(ctx, runID, p); err != nil {
		r.log.Warn("hold a run after the restart", "run", runID, "err", err)
		return
	}
	_ = st.SetRunPauseReason(ctx, runID, reason)
	if run.MissionID != "" {
		// The start finished the missions whose runs were all marked failed;
		// a held run has not ended, so neither has its mission.
		_ = st.ReopenMission(ctx, run.MissionID)
	}
	raw, _ := json.Marshal(p)
	ev := core.Event{RunID: runID, Type: core.EvRunFinished, Payload: raw}
	if err := r.store.AppendEvent(ctx, &ev); err == nil {
		r.bus.Publish(ev)
	}
	r.log.Info("run held after the restart for a person to resume", "run", runID, "why", why)
	run.Status, run.PauseReason = core.RunPaused, reason
	if r.onHeld != nil {
		r.onHeld(run, reason)
	}
}

// Resume reopens a finished run (a team's, or a single agent's) and carries on.
func (r *Runner) Resume(ctx context.Context, req ResumeRequest) (core.Run, error) {
	st, ok := r.store.(resumeStore)
	if !ok {
		return core.Run{}, errors.New("this store cannot resume runs")
	}
	run, err := st.GetRun(ctx, req.RunID)
	if err != nil {
		return core.Run{}, ErrNotFound
	}
	switch {
	case run.Kind == core.RunAudit:
		return core.Run{}, badRequest("An audit run cannot be continued")
	case run.Kind == core.RunTeam && run.Team == nil:
		return core.Run{}, badRequest("The team set-up of this run no longer exists, so it cannot be continued")
	case run.Kind != core.RunTeam && run.Kind != core.RunSolo:
		return core.Run{}, badRequest("Only solo and team runs can be continued")
	case run.Status == core.RunRunning:
		return core.Run{}, badRequest("This run is still going")
	}
	var mission core.Mission
	if run.MissionID != "" {
		if mission, err = st.GetMission(ctx, run.MissionID); err != nil {
			return core.Run{}, err
		}
		runs, err := st.ListMissionRuns(ctx, run.MissionID)
		if err != nil {
			return core.Run{}, err
		}
		// A run a start held for a person carries on like a recovered one:
		// the mission's other teams are recovered the same way.
		held := run.Status == core.RunPaused && strings.HasPrefix(run.PauseReason, restartHoldPrefix)
		if len(runs) > 1 && !req.restart && !held && run.Kind == core.RunTeam {
			return core.Run{}, badRequest("A task several teams worked on cannot be continued on its own yet; dispatch it again")
		}
	}
	// A single agent's run keeps no team snapshot: its one seat is the run's
	// own endpoint and model, under the agent ID solo runs are started with.
	var seats []seat
	if run.Kind == core.RunSolo {
		one, err := r.resolve(core.AgentConfig{Name: "单智能体", Endpoint: run.Endpoint, Model: run.Model}, "researcher", core.RoleSolo)
		if err != nil {
			return core.Run{}, err
		}
		seats = []seat{one}
	} else {
		cfg := *run.Team
		leader, err := r.resolve(cfg.Leader, "leader", core.RoleLeader)
		if err != nil {
			return core.Run{}, err
		}
		seats = []seat{leader}
		for i, m := range cfg.Members {
			s, err := r.resolve(m, fmt.Sprintf("member-%d", i+1), core.RoleMember)
			if err != nil {
				return core.Run{}, err
			}
			seats = append(seats, s)
		}
	}
	kit, err := r.research()
	if err != nil {
		return core.Run{}, badRequest("%s", err.Error())
	}
	// Where the run stopped, recorded when it was cut off: the agent that
	// carries on is told, instead of having to rediscover it.
	var past *core.ProgressSnapshot
	if pr, ok := r.store.(progressReader); ok {
		if p, err := pr.RunProgress(ctx, run.ID); err == nil {
			past = p
		}
	}
	resume := &teamResume{after: run.Status, reason: run.Error, note: strings.TrimSpace(req.Note), histories: map[string]store.AgentHistory{},
		handovers: req.handovers, replaced: req.replaced, past: past}
	if req.restart {
		// The platform's words, not the user's.
		resume.platformNote, resume.note = resume.note, ""
	}
	if resume.notes, err = r.store.ListRunNotes(ctx, run.ID); err != nil {
		return core.Run{}, err
	}
	if resume.milestones, err = st.ListRunMilestones(ctx, run.ID); err != nil {
		return core.Run{}, err
	}
	if resume.backlog, err = r.loadBacklog(ctx, run.ID); err != nil {
		return core.Run{}, err
	}
	if resume.breakthroughs, err = r.loadBreakthroughs(ctx, run.ID); err != nil {
		return core.Run{}, err
	}
	hs, err := st.ListAgentHistories(ctx, run.ID)
	if err != nil {
		return core.Run{}, err
	}
	for _, h := range hs {
		resume.histories[h.AgentID] = h
	}
	resume.pending = req.pending
	if resume.pending == nil {
		resume.pending = r.pendingOps(ctx, run.ID, resume.histories)
	}
	reopened, err := st.ReopenRun(ctx, run.ID, run.MissionID)
	if err != nil {
		return core.Run{}, err
	}
	if !reopened {
		return core.Run{}, badRequest("This run is already going")
	}
	run.Status, run.Error, run.FinishedAt = core.RunRunning, "", nil
	run.PauseReason = "" // ReopenRun clears the column; the resume event keeps the history

	sandboxOn := r.sandboxReady(ctx, kit.Snapshot)
	var remotes []core.RemoteComputer
	if r.remote != nil && run.TeamID != "" {
		remotes = withoutNative(r.remote.ForTeam(run.TeamID), kit.Snapshot, sandboxOn)
	}
	var plugins []core.Plugin
	if r.plugins != nil && run.TeamID != "" {
		plugins = r.plugins.ForTeam(run.TeamID)
	}
	rs := &runState{id: run.ID, r: r, research: kit.Tools, kit: kit, sandboxOn: sandboxOn, remote: remotes, plugins: plugins, mission: mission,
		teamName: run.TeamName, teamID: run.TeamID, stage: run.Stage, project: run.ProjectID, usage: run.Usage, cost: run.CostUSD}
	if r.vault != nil && rs.teamID != "" {
		ws, err := r.vault.List(ctx, rs.project, rs.teamID)
		rs.hasWallet = err == nil && len(ws) > 0
	}
	rs.skills = r.loadSkills(ctx, rs.project)
	r.loadModules(ctx, rs)
	rs.pastTurns = r.lastTurns(ctx, run.ID)
	by := req.By
	if by == "" {
		by = "用户"
	}
	for _, rp := range req.replaced {
		rs.emit(rp.Agent, 0, core.EvAgentReplaced, rp)
	}
	rs.emit("", 0, core.EvRunResumed, core.RunResumedPayload{By: by, After: resume.after, Note: cmp.Or(resume.note, resume.platformNote)})
	if run.Kind == core.RunSolo {
		solo := &soloResume{after: resume.after, reason: resume.reason, note: resume.note, platformNote: resume.platformNote, past: past,
			pending: resume.pending[seats[0].info.ID]}
		if h, ok := resume.histories[seats[0].info.ID]; ok {
			solo.history = &h
		}
		r.launch(run.ID, func(runCtx context.Context) core.RunFinishedPayload {
			return r.runSoloWith(runCtx, rs, seats[0], run.Prompt, solo)
		}, rs)
		return run, nil
	}
	r.launch(run.ID, func(runCtx context.Context) core.RunFinishedPayload {
		return r.runTeamWith(runCtx, rs, seats[0], seats[1:], run.Prompt, resume)
	}, rs)
	return run, nil
}

// soloResume reopens a single agent's run: its one seat is the run's own
// endpoint and model, and it carries on from its saved model context (or,
// for runs that ended before contexts were kept, from its event log).
type soloResume struct {
	after        core.RunStatus
	reason       string
	note         string                 // the person's words
	platformNote string                 // the platform's words (a restart)
	past         *core.ProgressSnapshot // where the run stopped
	history      *store.AgentHistory
	pending      []pendingOp // calls the agent does not remember
}

// restore gives the agent its saved context, when there is one for the same
// model; it reports whether it did.
func (sr *soloResume) restore(r *Runner, a *agent) bool {
	h := sr.history
	if h == nil || h.Endpoint != a.seat.ep.ID || h.Model != a.seat.model.ID || len(h.History) == 0 {
		return false
	}
	if err := a.sess.Restore(json.RawMessage(h.History)); err != nil {
		r.log.Warn("restore the agent's context", "agent", a.id(), "err", err)
		return false
	}
	return true
}

// input is what the agent is told when it carries on: the same run, not a
// new task, so the original question is only repeated when nothing of the
// earlier work could be restored.
func (sr *soloResume) input(question string, remembers bool) string {
	var b strings.Builder
	why := map[core.RunStatus]string{
		core.RunExhausted: "回合数或时间用完了", core.RunFailed: "中途出错或服务重启了", core.RunCancelled: "被停止了", core.RunPaused: "已暂停",
		core.RunRefused: "模型拒绝了", core.RunSucceeded: "已经交过结果",
	}[sr.after]
	if why == "" {
		why = string(sr.after)
	}
	fmt.Fprintf(&b, "【继续】这次任务之前结束了（%s", why)
	if sr.reason != "" {
		b.WriteString("：" + clipLine(sr.reason, 160))
	}
	b.WriteString("）。现在接着做，不要从头开始，也不要把已经做完的部分再做一遍")
	if remembers {
		b.WriteString("：你还是原来的会话，之前每一轮对话和工具返回的结果都还在；先看一遍已有的中间结果（文件、搜索结果、笔记），从断掉的地方继续。")
	} else {
		b.WriteString("：之前保存的对话上下文没有留下来，只能凭任务说明和已有的文件继续；先看看已经做出来的东西，别重复劳动。")
		b.WriteString("\n\n任务：\n" + question)
	}
	b.WriteString(progressHint(sr.past))
	if t := pendingText(sr.pending); t != "" {
		b.WriteString("\n\n" + t)
	}
	if sr.platformNote != "" {
		b.WriteString("\n\n平台说明：" + sr.platformNote)
	}
	if sr.note != "" {
		b.WriteString("\n\n用户补充要求：" + sr.note)
	}
	return b.String()
}

// eventStore reads a run's event log.
type eventStore interface {
	ListRunEvents(ctx context.Context, runID string, afterID int64, limit int) ([]core.Event, error)
}

// replayHistory rebuilds the agent's model context from the run's event log:
// every assistant turn (text and tool calls) and every tool result it holds.
// It is the fallback for runs that ended before their context was kept (or
// that were interrupted in their very first turn). The saved, provider-native
// history is preferred: a replay loses provider-specific blocks (e.g. thinking
// signatures) and images a tool returned.
func (r *Runner) replayHistory(ctx context.Context, a *agent, runID string) (int, error) {
	st, ok := r.store.(eventStore)
	if !ok {
		return 0, nil
	}
	var after int64
	turns := 0
	pending := map[string]provider.ToolResult{}
	var want []string // tool call IDs of the turn being replayed, in order
	flush := func() {
		if len(want) == 0 {
			return
		}
		out := make([]provider.ToolResult, 0, len(want))
		for _, id := range want {
			if res, ok := pending[id]; ok {
				out = append(out, res)
			} else {
				out = append(out, provider.ToolResult{CallID: id, Content: "（这次工具调用没有留下结果：服务在它返回之前中断了）", IsError: true})
			}
		}
		a.sess.AddToolResults(out)
		pending, want = map[string]provider.ToolResult{}, nil
	}
	for {
		evs, err := st.ListRunEvents(ctx, runID, after, 1000)
		if err != nil {
			return turns, err
		}
		for _, ev := range evs {
			after = ev.ID
			if ev.AgentID != a.id() {
				continue
			}
			switch ev.Type {
			case core.EvLLMCompleted:
				var p core.LLMCompletedPayload
				if json.Unmarshal(ev.Payload, &p) != nil {
					continue
				}
				flush()
				a.sess.AddAssistant(p.Text, p.ToolCalls)
				turns++
				for _, c := range p.ToolCalls {
					want = append(want, c.ID)
				}
			case core.EvToolResult:
				var p core.ToolResultPayload
				if json.Unmarshal(ev.Payload, &p) != nil {
					continue
				}
				pending[p.CallID] = provider.ToolResult{CallID: p.CallID, Content: p.Content, IsError: p.IsError}
			}
		}
		if len(evs) < 1000 {
			break
		}
	}
	flush()
	return turns, nil
}

// lastTurns reads, per agent, the highest turn number in the run's events.
func (r *Runner) lastTurns(ctx context.Context, runID string) map[string]int {
	st, ok := r.store.(eventStore)
	if !ok {
		return nil
	}
	out := map[string]int{}
	var after int64
	for {
		evs, err := st.ListRunEvents(ctx, runID, after, 1000)
		if err != nil {
			r.log.Warn("read turn numbers of a resumed run", "run", runID, "err", err)
			return out
		}
		for _, ev := range evs {
			after = ev.ID
			if ev.Type != core.EvLLMRequested {
				continue
			}
			var p core.LLMRequestedPayload
			if json.Unmarshal(ev.Payload, &p) == nil && p.Turn > out[ev.AgentID] {
				out[ev.AgentID] = p.Turn
			}
		}
		if len(evs) < 1000 {
			return out
		}
	}
}
