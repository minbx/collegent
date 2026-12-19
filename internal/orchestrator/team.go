package orchestrator

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/prompts"
	"github.com/minbx/collegent/internal/sandbox"
	"github.com/minbx/collegent/internal/tools"
)

const (
	maxMembers         = 6
	maxMilestones      = 8
	defaultWaitSeconds = 300
	// finalReportTurns is how many turns a leader that ran out gets to submit the report.
	finalReportTurns = 3
	maxWaitSeconds   = 900
)

// ValidateTeam checks a team configuration (endpoints are checked at start).
func ValidateTeam(cfg core.TeamConfig) error {
	if cfg.Topology != "" && cfg.Topology != core.TopologyHierarchical {
		return fmt.Errorf("暂不支持的团队结构 %q", cfg.Topology)
	}
	if len(cfg.Members) == 0 || len(cfg.Members) > maxMembers {
		return fmt.Errorf("队员数量需在 1 到 %d 之间", maxMembers)
	}
	names := map[string]bool{}
	for _, a := range append([]core.AgentConfig{cfg.Leader}, cfg.Members...) {
		n := strings.TrimSpace(a.Name)
		if n == "" {
			return errors.New("每个成员都需要名字")
		}
		if names[n] {
			return fmt.Errorf("成员名字重复：%s", n)
		}
		names[n] = true
		if a.Endpoint == "" || strings.TrimSpace(a.Model) == "" {
			return fmt.Errorf("%s 需要选择模型端点和模型", n)
		}
		if a.DutyKind != "" && !core.DutyKind(a.DutyKind).Valid() {
			return fmt.Errorf("%s 的职责类型 %q 无效", n, a.DutyKind)
		}
	}
	return nil
}

type inboxMsg struct {
	From        string           `json:"from"`
	FromName    string           `json:"from_name"`
	Kind        core.MessageKind `json:"kind"`
	Text        string           `json:"text"`
	MilestoneID string           `json:"milestone_id,omitempty"`
	// TimeLimit: minutes the leader gave the task (0 = none).
	TimeLimit int `json:"time_limit,omitempty"`
	// Fresh: the member starts the task on a clean conversation.
	Fresh bool `json:"fresh,omitempty"`
	// TaskID: the leader's handle on an assigned task (t1, t2…), so one
	// still waiting in the queue can be withdrawn.
	TaskID string `json:"task_id,omitempty"`
	// ItemID: the backlog item this task is an attempt at (backlog.go).
	ItemID string `json:"item_id,omitempty"`
}

type member struct {
	agent *agent // swapped only by the member's own loop
	inbox chan inboxMsg
	// The seat: stays the same when the member is replaced.
	id, name string

	// Replacement: the next agent, the handover for its first task, and
	// how to stop the task in progress.
	next       *agent
	handover   string
	cancelTask context.CancelCauseFunc

	// Messages from other participants (multi-team missions).
	mu         sync.Mutex
	mail       []inboxMsg
	busy       bool
	wakeQueued bool
	current    string // the task being worked on
	// The task in progress: when it started, its time limit in minutes (0 =
	// none) and whether the member was told the limit is up.
	taskStart time.Time
	taskLimit int
	limitTold bool
	// Tasks assigned and not started yet, in order, and the ones the leader
	// took back (skipped when their turn comes). A leader who queued a whole
	// category on one member could not move the work when others were free
	// (run 01a250a5…ad4e: 17 OSINT tasks behind one member).
	queue     []inboxMsg
	withdrawn map[string]bool
	// Backlog: a wake-up to look at it is on its way (pullQueued), the item
	// being worked on, and the result handed back with item_result.
	pullQueued bool
	item       string
	itemResult *core.BacklogAttempt
	// Breakthrough pushes it got in the last window, and the ones waiting
	// for the next (breakthrough.go).
	pushTimes   []time.Time
	pushPending []string
	// Messages it sent teammates in the last window, and when it was last
	// woken for theirs (memberchat.go).
	chatTimes    []time.Time
	lastChatWake time.Time
}

// startNext takes a task off the queue list when the member starts it; false
// when the leader withdrew it.
func (m *member) startNext(task inboxMsg) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i, q := range m.queue {
		if q.TaskID == task.TaskID {
			m.queue = append(m.queue[:i:i], m.queue[i+1:]...)
			break
		}
	}
	if task.TaskID != "" && m.withdrawn[task.TaskID] {
		delete(m.withdrawn, task.TaskID)
		return false
	}
	return true
}

// withdraw takes back a queued task that has not started.
func (m *member) withdraw(id string) (inboxMsg, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i, q := range m.queue {
		if q.TaskID == id {
			m.queue = append(m.queue[:i:i], m.queue[i+1:]...)
			if m.withdrawn == nil {
				m.withdrawn = map[string]bool{}
			}
			m.withdrawn[id] = true
			return q, true
		}
	}
	return inboxMsg{}, false
}

// queued lists the tasks waiting, and the one in progress.
func (m *member) queued() (current string, waiting []inboxMsg) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.busy {
		current = m.current
	}
	return current, append([]inboxMsg(nil), m.queue...)
}

// wire gives a member's agent its mail and its clock: the run's time, plus
// the time on the current task (members lost track of it: one spent 63
// minutes on a challenge under a 25-minute rule while easy ones waited).
func (t *teamRun) wire(a *agent, m *member) {
	a.mail = func() string { return formatMail(m.takeMail()) }
	run := t.rs.r.runClock(t.rs)
	a.clock = func() string {
		line := ""
		if run != nil {
			line = run()
		}
		task := m.taskClock(line != "")
		switch {
		case line == "":
			return task
		case task == "":
			return line
		}
		return line + "\n" + task
	}
}

// taskClock returns the time on the current task: once when its limit is
// up, otherwise only alongside the run clock's line (show).
func (m *member) taskClock(show bool) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.taskStart.IsZero() {
		return ""
	}
	used := int(time.Since(m.taskStart) / time.Minute)
	if m.taskLimit > 0 && used >= m.taskLimit && !m.limitTold {
		m.limitTold = true
		return fmt.Sprintf("【时限到：这个任务已用 %d 分钟，队长给的时限是 %d 分钟。现在停下，直接写出最终答复交回：做到了哪一步、卡在哪、"+
			"下一步打算怎么做、估计还要多久，由队长决定继续还是换别的。不要为了做完而拖过时限。】", used, m.taskLimit)
	}
	if !show {
		return ""
	}
	if m.taskLimit > 0 {
		return fmt.Sprintf("【这个任务已用 %d 分钟，时限 %d 分钟】", used, m.taskLimit)
	}
	return fmt.Sprintf("【这个任务已用 %d 分钟】", used)
}

// teamRun is the shared state of one hierarchical team run.
type teamRun struct {
	rs       *runState
	question string
	leader   seat
	members  []*member
	byName   map[string]*member

	leaderInbox chan inboxMsg
	// leaderWake ends a wait_for_messages for news that is not in the inbox
	// (a breakthrough, members' messages to each other); see leaderwake.go.
	leaderWake chan struct{}

	mu sync.Mutex
	// leaderWaiting: the leader is blocked in wait_for_messages;
	// leaderChatWake: when members' chat last woke it.
	leaderWaiting  bool
	leaderChatWake time.Time
	taskSeq        int  // numbers the assigned tasks (t1, t2…)
	endWarned      bool // a report was sent back once for work still out (unfinishedWork)
	pending        int  // tasks assigned and not yet reported back
	milestones     []core.Milestone
	// backlog: the work items members take as soon as they are free
	// (backlog.go); itemSeq numbers them (b1, b2…).
	backlog []*core.BacklogItem
	itemSeq int
	// breakthroughs: notes marked as such, pushed to the teammates on the
	// same goal (breakthrough.go); leaderPushes: the leader's recent
	// notify_members, for its limit.
	breakthroughs []*core.Breakthrough
	leaderPushes  []time.Time
	// chatNews: what members said to each other, for the leader's next tool
	// results (memberchat.go).
	chatNews []string
	notes    map[string]core.Note // by ID
	noteSeq  int                  // last whiteboard reference number (n1, n2…)
	// noteNews: members' whiteboard items the leader has not been shown
	// yet; they reach it after its next tool call (takeNoteNews).
	noteNews []string
	report   *core.TeamReport

	// makeMember builds a member's agent (also for a replacement).
	makeMember func(ctx context.Context, s seat) (*agent, error)
	// cmds: the commands run in this run, by number (see receipt.go).
	cmds commandLog
	// pendingAsks: the leader's requests to the Commander still unanswered
	// (under mu); blockers: what members said they cannot go on without.
	pendingAsks int
	blockers    []core.Blocker
	// steers: the Commander's steer_run guidance, with when the leader read
	// each (under mu). It goes into the report so the end notice can say
	// whether a change of direction ever reached the team.
	steers []core.Steer
	// steerNews: steers not yet shown to the leader with its tool results
	// (under mu); see takeSteerNews.
	steerNews []string
}

// takeSteerNews returns the steers the leader has not been shown yet, for its
// next tool results: a leader busy with tools does not call wait_for_messages
// for a long time, and a steer must not wait for that.
func (t *teamRun) takeSteerNews() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	if len(t.steerNews) == 0 {
		return ""
	}
	s := "\n" + strings.Join(t.steerNews, "\n") + "\n（这条要求已同时发给全体队员，立即生效；wait_for_messages 时你还会再看到它一次。）"
	t.steerNews = nil
	return s
}

// noteSteer records a steer as sent, before it is put in the leader's inbox.
func (t *teamRun) noteSteer(text string) {
	t.mu.Lock()
	t.steers = append(t.steers, core.Steer{Text: text, SentAt: time.Now()})
	t.mu.Unlock()
}

// markRead stamps the steers among msgs as read by the leader, once each,
// and records that in the event log.
func (t *teamRun) markRead(msgs []inboxMsg) {
	for _, m := range msgs {
		if m.From != commanderAddr {
			continue
		}
		t.mu.Lock()
		found := false
		for i := range t.steers {
			if t.steers[i].ReadAt == nil && t.steers[i].Text == m.Text {
				now := time.Now()
				t.steers[i].ReadAt = &now
				found = true
				break
			}
		}
		t.mu.Unlock()
		if found {
			t.rs.emit(t.leader.info.ID, 0, core.EvMessageRead, core.MessageReadPayload{From: commanderAddr, To: t.leader.info.ID, Text: m.Text})
		}
	}
}

func (t *teamRun) findMember(ref string) *member {
	ref = strings.TrimSpace(ref)
	if m, ok := t.byName[ref]; ok {
		return m
	}
	for _, m := range t.members {
		if m.id == ref {
			return m
		}
	}
	// A name written without its spaces, or with others: run 01a25085…adba
	// assigned to "OSINT侦察手" for "OSINT 侦察手" and was refused.
	squeeze := func(s string) string { return strings.Join(strings.Fields(s), "") }
	if k := squeeze(ref); k != "" {
		for name, m := range t.byName {
			if squeeze(name) == k {
				return m
			}
		}
	}
	return nil
}

func (t *teamRun) memberByID(id string) *member {
	for _, m := range t.members {
		if m.id == id {
			return m
		}
	}
	return nil
}

func (t *teamRun) name(agentID string) string {
	if agentID == t.leader.info.ID {
		return t.leader.info.Name
	}
	for _, m := range t.members {
		if m.id == agentID {
			return m.name
		}
	}
	return agentID
}

func (t *teamRun) milestone(id string) (int, bool) {
	for i, m := range t.milestones {
		if m.ID == id {
			return i, true
		}
	}
	return -1, false
}

func (t *teamRun) sendToLeader(msg inboxMsg) {
	t.rs.emit(msg.From, 0, core.EvMessageSent, core.MessageSentPayload{
		From: msg.From, To: t.leader.info.ID, Kind: msg.Kind, Text: msg.Text, MilestoneID: msg.MilestoneID,
	})
	t.mu.Lock()
	if msg.Kind == core.MsgReport {
		t.pending--
	}
	t.mu.Unlock()
	t.leaderInbox <- msg
}

func (r *Runner) runTeam(ctx context.Context, rs *runState, leader seat, memberSeats []seat, question string) core.RunFinishedPayload {
	return r.runTeamWith(ctx, rs, leader, memberSeats, question, nil)
}

// recordTeamMembership writes the team's human members when a team run
// starts, so kb_can_read's project/team branches have rows to judge.
//
// Only the run's initiator is known: team seats are agent ids (leader,
// member-1...), not users.id, and team_members has no agent column yet
// (00029). So a run records exactly one row: its initiator as the team's
// leader. A run without a user id writes nothing rather than invent one.
func (r *Runner) recordTeamMembership(ctx context.Context, rs *runState) {
	if rs == nil || rs.teamID == "" || rs.createdBy == "" {
		return
	}
	s, ok := r.store.(teamMemberStore)
	if !ok {
		return
	}
	if err := s.UpsertTeamMember(ctx, rs.teamID, rs.createdBy, "leader"); err != nil && r.log != nil {
		r.log.Warn("record team member", "team", rs.teamID, "user", rs.createdBy, "err", err)
	}
}

// runTeamWith runs a team; with resume it carries on a finished run: its
// whiteboard and milestones are loaded and each agent's saved context is
// restored before the leader is told to continue.
func (r *Runner) runTeamWith(ctx context.Context, rs *runState, leader seat, memberSeats []seat, question string, resume *teamResume) core.RunFinishedPayload {
	rs.noteSeats(append([]seat{leader}, memberSeats...)...)
	r.recordTeamMembership(ctx, rs)
	t := &teamRun{
		rs: rs, question: question, leader: leader, byName: map[string]*member{},
		leaderInbox: make(chan inboxMsg, 256), leaderWake: make(chan struct{}, 1), notes: map[string]core.Note{},
	}
	if resume != nil {
		t.milestones = resume.milestones
		t.restoreBacklog(resume.backlog)
		for _, b := range resume.breakthroughs {
			t.breakthroughs = append(t.breakthroughs, &b)
		}
		for _, n := range resume.notes {
			t.notes[n.ID] = n
			if k, err := strconv.Atoi(strings.TrimPrefix(n.Ref, "n")); err == nil && k > t.noteSeq {
				t.noteSeq = k
			}
		}
	}

	roster := make([]string, 0, len(memberSeats))
	for _, s := range memberSeats {
		roster = append(roster, s.info.Name)
	}
	var missionTools func(id string) []tools.Tool
	if rs.hub != nil {
		missionTools = func(id string) []tools.Tool { return rs.hub.missionTools(t, id) }
	} else {
		missionTools = func(string) []tools.Tool { return nil }
	}
	t.makeMember = func(ctx context.Context, s seat) (*agent, error) {
		ms := moduleSeat(rs, prompts.Member, s.info.ID)
		reg := tools.NewRegistry(r.arrangeTools(ctx, ms, map[string][]tools.Tool{
			"research": rs.research, "team": t.memberTools(s.info.ID), "confidential": {confidentialTool()}, "own": r.ownTools(rs, s.info.ID),
			"sandbox": r.sandboxTools(rs, s.info.ID, sandbox.AccessMember), "image": r.imageTools(rs, s, sandbox.AccessMember), "remote": r.remoteTools(rs, s.info.ID),
			"plugins": r.pluginTools(rs), "mission": missionTools(s.info.ID), "vault": r.vaultTools(rs, s.info.ID, false),
		})...)
		notes := r.arrangeLines(ms, map[string]string{
			"notes": toolNotes(prompts.Member, rs.mission.UseKB, rs.sandboxOn, rs.remote), "vision": visionLine(rs.sandboxOn, s.model.Vision, prompts.Member),
			"skills": skillLine(rs.skills), "mission": missionLine(rs.mission, false), "vault": walletLine(rs.hasWallet, false), "plugins": pluginLine(rs.plugins),
			"breakthrough": breakthroughLine(t.sharingOn(), false), "chat": chatLine(t.chatOn()), "private": privateLine(rs.privateBriefs[s.info.Name]),
		})
		a, err := r.newAgent(rs, s, r.system(ctx, rs, prompts.Member, s, map[string]string{
			"name": s.info.Name, "leader": leader.info.Name, "question": question, "tools": notes,
		}), reg)
		if err != nil {
			return nil, err
		}
		r.keepHistory(rs, a)
		a.watch = t.watch(a)
		if text := rs.privateBriefs[s.info.Name]; text != "" {
			// On the record for the user; the leader and the others never see it.
			rs.emit("", 0, core.EvMessageSent, core.MessageSentPayload{From: "platform", To: s.info.ID, Kind: core.MsgSystem, Text: "【只发给你的材料】\n" + text})
		}
		return a, nil
	}
	for _, s := range memberSeats {
		a, err := t.makeMember(ctx, s)
		if err != nil {
			return core.RunFinishedPayload{Status: core.RunFailed, Error: fmt.Sprintf("%s: %v", s.info.Name, err)}
		}
		resume.restore(r, a)
		m := &member{agent: a, inbox: make(chan inboxMsg, 32), id: s.info.ID, name: s.info.Name}
		if resume != nil {
			m.handover = resume.handovers[s.info.ID]
			// What it did in its last round before the interruption is not in
			// its memory: its first task after the resume opens with it.
			if t := pendingText(resume.pending[s.info.ID]); t != "" {
				m.handover = strings.TrimSpace(m.handover + "\n\n" + t)
			}
		}
		t.wire(a, m)
		t.members = append(t.members, m)
		t.byName[s.info.Name] = m
	}
	ls := moduleSeat(rs, prompts.Leader, leader.info.ID)
	leaderNotes := r.arrangeLines(ls, map[string]string{
		"notes": toolNotes(prompts.Leader, rs.mission.UseKB, rs.sandboxOn, rs.remote), "vision": visionLine(rs.sandboxOn, leader.model.Vision, prompts.Leader),
		"skills": skillLine(rs.skills), "mission": missionLine(rs.mission, true), "vault": walletLine(rs.hasWallet, true), "ask": askLine(rs),
		"plugins": pluginLine(rs.plugins), "breakthrough": breakthroughLine(t.sharingOn(), true),
	})
	la, err := r.newAgent(rs, leader, r.system(ctx, rs, prompts.Leader, leader, map[string]string{
		"name": leader.info.Name, "members": strings.Join(roster, "、"), "tools": leaderNotes,
	}),
		// The leader searches and reads the web and looks at the team's remote
		// computers itself, to check what members report and to see where the
		// work stands; writing code, running commands and changing files stay
		// the members' work.
		tools.NewRegistry(r.arrangeTools(ctx, ls, map[string][]tools.Tool{
			"team": t.leaderTools(), "ask": optional(t.askTool()), "confidential": {confidentialTool()}, "research": rs.research,
			"remote": r.remoteTools(rs, leader.info.ID), "own": r.ownTools(rs, leader.info.ID), "sandbox": r.sandboxTools(rs, leader.info.ID, sandbox.AccessNASRead),
			"image": r.imageTools(rs, leader, sandbox.AccessNASRead), "plugins": r.pluginTools(rs), "mission": missionTools(leader.info.ID), "vault": r.vaultTools(rs, leader.info.ID, true),
		})...))
	if err != nil {
		return core.RunFinishedPayload{Status: core.RunFailed, Error: err.Error()}
	}
	leaderRemembers := resume.restore(r, la)
	r.keepHistory(rs, la)
	la.watch = t.watch(la)
	la.stopAfterTools = t.reportSubmitted
	// A leader that runs low on turns is told so, while there is still time
	// to write the report.
	la.wrapUp = "【提醒：你只剩 %d 轮了。现在停止分配新任务，用 note_list 整理已有结果，然后调用 submit_report；没完成或没核实的写进 open_questions。】"
	la.wrapUpAt = 6
	la.clock = r.runClock(rs)
	// The leader hears of members' new whiteboard items after its next tool
	// call: a member who posts a result is otherwise waiting for the leader
	// to happen to read the board (a CTF member's flag sat there 40 minutes,
	// unsubmitted, while the leader worked on its own challenge).
	if rs.hub != nil {
		rs.hub.join(t)
	}
	la.mail = func() string {
		news := t.takeSteerNews() + t.takeNoteNews() + t.takeChatNews()
		if rs.hub != nil {
			if n := len(t.leaderInbox); n > 0 {
				news += fmt.Sprintf("\n【有 %d 条新消息或汇报，调用 wait_for_messages 查看】", n)
			}
		}
		return news
	}

	r.setLiveTeam(rs.id, t)
	defer r.setLiveTeam(rs.id, nil)
	defer r.asks.dropRun(rs.id)
	memberCtx, stopMembers := context.WithCancel(ctx)
	var wg sync.WaitGroup
	for _, m := range t.members {
		wg.Add(1)
		go func() {
			defer wg.Done()
			t.memberLoop(memberCtx, m)
		}()
	}
	defer func() {
		stopMembers()
		wg.Wait()
	}()

	la.setStatus(core.AgentWorking)
	input := "任务：\n" + question
	if resume != nil {
		input = resume.leaderInput(question, leaderRemembers)
	}
	if resume == nil {
		input += leaderGoal(rs.mission, rs)
	} else {
		input += acceptanceBlock(rs.mission.Acceptance)
	}
	out, err := la.runTask(ctx, input)
	if err == nil && !out.exhausted && out.stop != core.StopRefusal && !t.reportSubmitted() {
		// One reminder: the run's result is the structured report.
		out, err = la.runTask(ctx, "你还没有调用 submit_report。请根据目前掌握的信息整理并提交最终报告；没有核实的内容写进 open_questions。")
	}
	if err == nil && out.exhausted && !t.reportSubmitted() {
		// Out of turns: the work done so far is not thrown away; a few last
		// turns are only for the report.
		out, err = la.runTaskN(ctx, "回合数已经用完。这是最后的机会：不要再分配任务或等待，立刻调用 submit_report 提交最终报告。"+
			"已经完成的成果写进 summary 和 findings，没完成或没核实的写进 open_questions。", nil, finalReportTurns)
	}
	la.setStatus(core.AgentDone)

	t.mu.Lock()
	rep := t.report
	t.mu.Unlock()
	switch {
	case rep != nil:
		return core.RunFinishedPayload{Status: core.RunSucceeded, FinalText: renderReport(*rep, t)}
	case err != nil:
		return core.RunFinishedPayload{Status: core.RunFailed, Error: err.Error()}
	case out.stop == core.StopRefusal:
		return core.RunFinishedPayload{Status: core.RunRefused, Error: out.detail}
	case out.exhausted:
		return core.RunFinishedPayload{Status: core.RunExhausted, Error: "leader reached its turn limit without submitting a report"}
	default:
		return core.RunFinishedPayload{Status: core.RunFailed, FinalText: out.text, Error: "leader finished without submitting a report"}
	}
}

func (t *teamRun) reportSubmitted() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.report != nil
}

// memberLoop processes tasks from the member's inbox one at a time and
// reports each result back to the leader.
func (t *teamRun) memberLoop(ctx context.Context, m *member) {
	m.agent.setStatus(core.AgentIdle)
	for {
		var task inboxMsg
		if it, ok := t.pull(m); ok {
			task = it // the backlog's next item: nobody has to assign it
		} else {
			select {
			case <-ctx.Done():
				return
			case task = <-m.inbox:
			}
		}
		if task.Kind == pullKind {
			m.mu.Lock()
			m.pullQueued = false
			m.mu.Unlock()
			continue
		}
		if task.Kind == core.MsgMessage { // woken by messages from other participants
			m.mu.Lock()
			m.wakeQueued = false
			m.mu.Unlock()
			t.handleMail(ctx, m)
			if ctx.Err() != nil {
				return
			}
			continue
		}
		if !m.startNext(task) {
			continue // the leader took it back; it was counted off then
		}
		m.mu.Lock()
		m.busy, m.current = true, task.Text
		m.taskStart, m.taskLimit, m.limitTold = time.Now(), task.TimeLimit, false
		m.item, m.itemResult = task.ItemID, nil
		m.mu.Unlock()
		input := task.Text
		if task.MilestoneID != "" {
			t.mu.Lock()
			if i, ok := t.milestone(task.MilestoneID); ok {
				input = fmt.Sprintf("【关联里程碑 %s：%s】\n%s", task.MilestoneID, t.milestones[i].Title, task.Text)
			}
			t.mu.Unlock()
		}
		if task.Fresh {
			m.agent.forget()
		}
		var out outcome
		var err error
		var done *trail // what the member did in its last attempt
		for {
			// A replacement takes over here; its first task opens with the handover.
			handover := m.takeOver()
			tr := &trail{}
			m.agent.trail.Store(tr)
			m.agent.setStatus(core.AgentWorking)
			msg := fmt.Sprintf("%s 分配给你的任务：\n%s", t.leader.info.Name, input)
			if task.ItemID != "" {
				msg = input // the backlog item says what it is
			}
			if handover != "" {
				msg = handover + "\n\n" + msg
				// On the record: what the newcomer was told when it took over.
				t.rs.emit("", 0, core.EvMessageSent, core.MessageSentPayload{From: "platform", To: m.id, Kind: core.MsgSystem, Text: handover})
			}
			taskCtx, cancel := context.WithCancelCause(ctx)
			m.mu.Lock()
			m.cancelTask = cancel
			m.mu.Unlock()
			out, err = m.agent.runTask(taskCtx, msg)
			m.agent.trail.Store(nil)
			done = tr
			replaced := errors.Is(context.Cause(taskCtx), errReplaced)
			cancel(nil)
			m.mu.Lock()
			m.cancelTask = nil
			m.mu.Unlock()
			if ctx.Err() != nil {
				return
			}
			if !replaced {
				break
			}
		}
		m.mu.Lock()
		m.taskStart = time.Time{}
		m.mu.Unlock()
		reply := inboxMsg{From: m.id, FromName: m.name, Kind: core.MsgReport, MilestoneID: task.MilestoneID}
		switch {
		case task.ItemID != "":
			// Fixed fields instead of the free-text report (backlog.go); the
			// receipt comes in brief with them.
			reply.Text = t.finishItem(ctx, m, task, out, err, done)
			done = nil
		case err != nil:
			reply.Kind, reply.Text = core.MsgSystem, fmt.Sprintf("%s 执行任务时出错：%v", m.name, err)
			t.mu.Lock()
			t.pending-- // the task is over even though there is no report
			t.mu.Unlock()
		case out.exhausted:
			reply.Text = "（达到单个任务的轮次上限，任务未完成。已记录的笔记仍可在笔记板查看。）"
		case out.stop == core.StopRefusal:
			reply.Text = "（模型拒绝执行此任务：" + out.detail + "）"
		default:
			reply.Text = strings.TrimSpace(out.text)
			if reply.Text == "" {
				reply.Text = "（没有文字汇报，请查看笔记板。）"
			}
			reply.Text = t.rs.r.fileReport(ctx, t.rs, m, task.TaskID, reply.Text)
		}
		if reply.Kind == core.MsgReport && done != nil {
			reply.Text += "\n\n" + done.receipt()
		}
		if reply.Kind == core.MsgSystem {
			t.rs.emit(reply.From, 0, core.EvMessageSent, core.MessageSentPayload{From: reply.From, To: t.leader.info.ID, Kind: reply.Kind, Text: reply.Text})
			t.leaderInbox <- reply
		} else {
			t.sendToLeader(reply)
		}
		m.mu.Lock()
		m.busy, m.current = false, ""
		left := len(m.mail) > 0
		m.mu.Unlock()
		m.agent.setStatus(core.AgentIdle)
		if left {
			m.wake() // messages that arrived during the last model turn
		}
	}
}

// handleMail lets an idle member deal with messages from other
// participants. Its answer is not a task report; replies go out with
// send_message.
func (t *teamRun) handleMail(ctx context.Context, m *member) {
	mail := m.takeMail()
	if len(mail) == 0 {
		return
	}
	m.swapIn()
	m.mu.Lock()
	m.busy, m.current = true, "处理其他参与者的消息"
	m.mu.Unlock()
	m.agent.setStatus(core.AgentWorking)
	_, _ = m.agent.runTask(ctx, "你现在没有队长分配的任务，收到了其他参与者的消息："+formatMail(mail)+
		"\n\n需要回复就用 send_message（填对方代号）回复；能帮上忙就帮，帮不上直接说明。处理完简短说明你做了什么即可。")
	m.mu.Lock()
	m.busy, m.current = false, ""
	left := len(m.mail) > 0
	m.mu.Unlock()
	m.agent.setStatus(core.AgentIdle)
	if left {
		m.wake()
	}
}

// ---- tools shared by members ----

type noteAddInput struct {
	Kind        string            `json:"kind,omitempty" jsonschema:"enum=clue,enum=inference,enum=question,enum=decision" jsonschema_description:"clue = something observed: in a source, a command's output or a file (cite it in evidence); inference = a conclusion drawn from other notes (list them in based_on); question = an open doubt or something still to check; decision = a choice the team made (leaders). Default clue (decision for leaders)."`
	Content     string            `json:"content" jsonschema:"required" jsonschema_description:"One fact, conclusion, question or decision per note, in your own words. For a decision: the context, the decision and its consequences."`
	Evidence    []string          `json:"evidence,omitempty" jsonschema_description:"What the note rests on, one reference per item and nothing else: a web source_id from web_fetch, a command number from your command results (c123), a file on the team NAS (/nas/data.csv) or another note (n4). Checked when posted."`
	SourceIDs   []string          `json:"source_ids,omitempty" jsonschema:"description=source_id values from web_fetch that support this note (may also go in evidence)"`
	BasedOn     []string          `json:"based_on,omitempty" jsonschema:"description=References of the whiteboard notes this one builds on (e.g. n2)"`
	Answers     string            `json:"answers,omitempty" jsonschema_description:"Reference of the open question note this one answers (e.g. n5)"`
	Supersedes  string            `json:"supersedes,omitempty" jsonschema_description:"Reference of a note this one replaces (a corrected fact, a changed decision); the old note stays on the board, marked as replaced"`
	Tags        []string          `json:"tags,omitempty" jsonschema_description:"Free labels to find and group notes by (e.g. a host, a company, a module); at most 8"`
	Fields      map[string]string `json:"fields,omitempty" jsonschema_description:"Values for this task's note fields, named in the tool description; leave empty when the task has none"`
	MilestoneID string            `json:"milestone_id,omitempty" jsonschema:"description=Milestone this note is evidence for (e.g. m2)"`
	// Breakthrough: pushed to the teammates on the same goal (breakthrough.go).
	Breakthrough bool `json:"breakthrough,omitempty" jsonschema_description:"true for a finding that changes how teammates on the same goal can go on (a key, a password, a protocol or format, a confirmed place, the way in). Needs evidence the platform can check; it is pushed to them at once, marked unverified"`
}

type noteListInput struct {
	MilestoneID string `json:"milestone_id,omitempty" jsonschema:"description=Only notes for this milestone"`
	Kind        string `json:"kind,omitempty" jsonschema:"enum=clue,enum=inference,enum=question,enum=decision,description=Only notes of this kind"`
	Tag         string `json:"tag,omitempty" jsonschema:"description=Only notes with this tag"`
}

type noteReviewInput struct {
	Note    string `json:"note" jsonschema:"required,description=Reference of the note (e.g. n3)"`
	Status  string `json:"status" jsonschema:"required,enum=verified,enum=disputed,enum=rejected,enum=open,description=verified = checked and accepted; disputed = sources or members disagree; rejected = ruled out; open = not yet reviewed"`
	Comment string `json:"comment,omitempty" jsonschema:"description=Why (shown on the whiteboard)"`
}

type sendMessageInput struct {
	Text string `json:"text" jsonschema:"required,description=The message"`
	To   string `json:"to,omitempty" jsonschema_description:"A teammate's name to message them directly (they see it after their next tool call; the leader gets a copy), or, in a mission where several teams work together, the handle of someone in another team. Leave it empty to message your team leader."`
	// Blocker marks a message the leader must deal with before the work can go on.
	Blocker bool `json:"blocker,omitempty" jsonschema_description:"true when you cannot do the task as asked without something: a missing file or access, requirements that contradict each other or the facts, or it is not possible. Say exactly what is missing. Reporting that something cannot be done is fine; making up a result is not."`
}

func (t *teamRun) memberTools(agentID string) []tools.Tool {
	return append([]tools.Tool{
		tools.NewFunc("note_add", noteAddHelp(t.rs.mission.NoteFields, false),
			func(ctx context.Context, env tools.Env, in noteAddInput) (string, error) {
				return t.addNote(ctx, env.AgentID, in, false)
			}),
		t.noteListTool(),
		tools.NewFunc("send_message",
			"Send a message to the team leader while you are still working (questions, blockers, early warnings). "+
				"Set blocker=true when you cannot go on as asked. Your final answer to a task is delivered to the leader automatically.",
			func(_ context.Context, env tools.Env, in sendMessageInput) (string, error) {
				if strings.TrimSpace(in.Text) == "" {
					return "", errors.New("text must not be empty")
				}
				if m := t.findMember(in.To); strings.TrimSpace(in.To) != "" && m != nil && t.chatOn() {
					return t.sendToTeammate(env.AgentID, m, strings.TrimSpace(in.Text))
				}
				if strings.TrimSpace(in.To) != "" {
					if t.rs.hub == nil || !core.OpenMode(t.rs.mission.Mode) {
						if t.chatOn() {
							return "", fmt.Errorf("no teammate named %q; teammates are: %s (leave to empty for your leader)", in.To, strings.Join(t.memberNames(), ", "))
						}
						// Members talk to their leader, not to each other: the old wording ("no other
						// participants") was untrue inside a team and left the model guessing.
						return "", errors.New("members do not message each other directly: leave to empty and the message goes to your leader, who passes it on; to is only for someone in another team when several teams work together")
					}
					return t.rs.hub.send(addr{t.rs.id, agentID}, in.To, in.Text)
				}
				if in.Blocker && strings.TrimSpace(in.To) == "" {
					t.mu.Lock()
					t.blockers = append(t.blockers, core.Blocker{By: t.name(env.AgentID), Text: clipLine(strings.TrimSpace(in.Text), 600)})
					t.mu.Unlock()
					t.sendToLeader(inboxMsg{From: env.AgentID, FromName: t.name(env.AgentID), Kind: core.MsgBlocker, Text: "【阻碍】" + in.Text})
					return "已作为阻碍报告给" + t.leader.info.Name + "，平台也记录了。", nil
				}
				t.sendToLeader(inboxMsg{From: env.AgentID, FromName: t.name(env.AgentID), Kind: core.MsgMessage, Text: in.Text})
				return "已发送给" + t.leader.info.Name, nil
			}),
		t.itemResultTool(agentID),
	}, t.breakthroughMemberTools(agentID)...)
}

func (t *teamRun) noteListTool() tools.Tool {
	return tools.NewFunc("note_list", "List the items on the team's whiteboard with their kind, links and review status.",
		func(_ context.Context, _ tools.Env, in noteListInput) (string, error) {
			t.mu.Lock()
			defer t.mu.Unlock()
			out := []map[string]any{}
			for _, n := range t.sortedNotes() {
				if in.MilestoneID != "" && n.MilestoneID != in.MilestoneID || in.Kind != "" && string(n.Kind) != in.Kind ||
					in.Tag != "" && !slices.Contains(n.Tags, strings.TrimPrefix(strings.TrimSpace(in.Tag), "#")) {
					continue
				}
				out = append(out, t.noteView(n))
			}
			return tools.ToJSON(map[string]any{"notes": out}), nil
		})
}

// noteView is how agents see a whiteboard item: without its author, so
// an item is weighed on its content rather than on who posted it (only
// people and the Commander see authors). Call with t.mu held.
func (t *teamRun) noteView(n core.Note) map[string]any {
	v := map[string]any{"ref": n.Ref, "kind": n.Kind, "content": n.Content, "status": n.Status}
	if len(n.SourceIDs) > 0 {
		v["source_ids"] = n.SourceIDs
	}
	if len(n.BasedOn) > 0 {
		refs := make([]string, 0, len(n.BasedOn))
		for _, id := range n.BasedOn {
			refs = append(refs, t.notes[id].Ref)
		}
		v["based_on"] = refs
	}
	if n.MilestoneID != "" {
		v["milestone_id"] = n.MilestoneID
	}
	if n.ReviewNote != "" {
		v["review_comment"] = n.ReviewNote
	}
	if len(n.Commands) > 0 {
		v["commands"] = n.Commands
	}
	if len(n.Files) > 0 {
		v["files"] = n.Files
	}
	for key, id := range map[string]string{"answers": n.Answers, "supersedes": n.Supersedes, "superseded_by": n.SupersededBy} {
		if o, ok := t.notes[id]; ok {
			v[key] = o.Ref
		}
	}
	if len(n.Tags) > 0 {
		v["tags"] = n.Tags
	}
	if len(n.Fields) > 0 {
		v["fields"] = n.Fields
	}
	// What the platform checked, so a verified note is not mistaken for
	// one with evidence.
	v["checked_evidence"] = noteIsEvidence(n, t.noteByID)
	t.breakthroughView(v, n.ID)
	return v
}

// noteByRef finds a note by its reference (n3) or ID. Call with t.mu held.
func (t *teamRun) noteByRef(ref string) (core.Note, bool) {
	ref = strings.TrimSpace(ref)
	if n, ok := t.notes[ref]; ok {
		return n, true
	}
	for _, n := range t.notes {
		if n.Ref == ref {
			return n, true
		}
	}
	return core.Note{}, false
}

func (t *teamRun) sortedNotes() []core.Note {
	notes := make([]core.Note, 0, len(t.notes))
	for _, n := range t.notes {
		notes = append(notes, n)
	}
	slices.SortFunc(notes, func(a, b core.Note) int { return a.CreatedAt.Compare(b.CreatedAt) })
	return notes
}

// takeNoteNews returns the members' whiteboard items the leader has not been
// shown, as a block for its tool results, and forgets them.
func (t *teamRun) takeNoteNews() string {
	t.mu.Lock()
	news := t.noteNews
	t.noteNews = nil
	t.mu.Unlock()
	if len(news) == 0 {
		return ""
	}
	return "\n【队员新贴到白板的条目（note_list 看全文）】\n" + strings.Join(news, "\n")
}

func noteKindName(k core.NoteKind) string {
	switch k {
	case core.NoteClue:
		return "线索"
	case core.NoteInference:
		return "推断"
	case core.NoteQuestion:
		return "疑点"
	case core.NoteDecision:
		return "决定"
	}
	return string(k)
}

func (t *teamRun) addNote(ctx context.Context, author string, in noteAddInput, leader bool) (string, error) {
	content := strings.TrimSpace(in.Content)
	if content == "" {
		return "", errors.New("content must not be empty")
	}
	kind := core.NoteKind(strings.TrimSpace(in.Kind))
	switch kind {
	case "":
		kind = core.NoteClue
		if leader {
			kind = core.NoteDecision
		}
	case core.NoteClue, core.NoteInference, core.NoteQuestion, core.NoteDecision:
	default:
		return "", errors.New("kind must be clue, inference, question or decision")
	}
	if leader && kind != core.NoteDecision {
		return "", errors.New("leaders post decisions only (kind=decision); observations, inferences and questions come from members")
	}
	tags, err := cleanTags(in.Tags)
	if err != nil {
		return "", err
	}
	fields, err := cleanFields(in.Fields, t.rs.mission.NoteFields)
	if err != nil {
		return "", err
	}
	// Evidence of any kind the platform recorded, checked the way an
	// acceptance criterion's is (a failed command is still an observation).
	var nas map[string]bool
	chk, err := t.checkRefs(ctx, append(dedupe(in.SourceIDs), in.Evidence...), &nas, false)
	if err != nil {
		return "", err
	}
	if len(chk.problems) > 0 {
		return "", fmt.Errorf("evidence that does not check out: %s. Evidence can be a web source_id returned by web_fetch in this run, "+
			"a command number shown after your command results (c123), a file on the team NAS (/nas/…) or a note (n4), one per item; "+
			"leave out what you cannot cite and say so in content", strings.Join(chk.problems, "; "))
	}
	var hints []string
	for _, ref := range chk.commands {
		if c, ok := t.lookupCommand(ctx, ref); ok && !c.ok() {
			hints = append(hints, fmt.Sprintf("%s %s；如果这条写的是成功的结果，请换成成功那次的命令编号", ref, c.outcome()))
		}
	}
	breakthrough := in.Breakthrough && !leader && t.sharingOn()
	if breakthrough {
		if len(chk.commands)+len(chk.files)+len(chk.sources)+len(chk.notes) == 0 {
			return "", errors.New("a breakthrough needs evidence the platform can check (a command number c…, a /nas/ file, a web source_id or a note): teammates will build on it")
		}
		if !slices.Contains(tags, breakthroughTag) {
			tags = append(tags, breakthroughTag)
		}
	}
	// Notes cited as evidence are what this note builds on.
	in.BasedOn = append(in.BasedOn, chk.notes...)
	t.mu.Lock()
	if in.MilestoneID != "" {
		if _, ok := t.milestone(in.MilestoneID); !ok {
			t.mu.Unlock()
			return "", fmt.Errorf("unknown milestone %q", in.MilestoneID)
		}
	}
	basedOn := []string{}
	for _, ref := range dedupe(in.BasedOn) {
		n, ok := t.noteByRef(ref)
		if !ok {
			t.mu.Unlock()
			return "", fmt.Errorf("unknown note %q in based_on; use references from note_list", ref)
		}
		basedOn = append(basedOn, n.ID)
	}
	var answers, supersedes string
	if r := strings.TrimSpace(in.Answers); r != "" {
		q, ok := t.noteByRef(r)
		switch {
		case !ok:
			t.mu.Unlock()
			return "", fmt.Errorf("unknown note %q in answers; use references from note_list", r)
		case q.Kind != core.NoteQuestion:
			t.mu.Unlock()
			return "", fmt.Errorf("%s is a %s, not a question; answers takes a question note", q.Ref, q.Kind)
		}
		answers = q.ID
	}
	if r := strings.TrimSpace(in.Supersedes); r != "" {
		o, ok := t.noteByRef(r)
		switch {
		case !ok:
			t.mu.Unlock()
			return "", fmt.Errorf("unknown note %q in supersedes; use references from note_list", r)
		case o.SupersededBy != "":
			t.mu.Unlock()
			return "", fmt.Errorf("%s was already replaced; supersede the note that replaced it", o.Ref)
		}
		supersedes = o.ID
	}
	t.noteSeq++
	ref := fmt.Sprintf("n%d", t.noteSeq)
	t.mu.Unlock()

	note, err := t.rs.r.store.InsertNote(ctx, core.Note{
		RunID: t.rs.id, Ref: ref, Author: author, Kind: kind, MilestoneID: in.MilestoneID, Content: content,
		SourceIDs: chk.sources, BasedOn: basedOn, Status: core.NoteOpen,
		Commands: chk.commands, Files: chk.files, Answers: answers, Supersedes: supersedes, Tags: tags, Fields: fields,
	})
	if err != nil {
		return "", err
	}
	t.mu.Lock()
	t.notes[note.ID] = note
	if author != t.leader.info.ID {
		t.noteNews = append(t.noteNews, fmt.Sprintf("%s（%s）%s", ref, noteKindName(kind), clipLine(content, 160)))
	}
	t.mu.Unlock()
	t.rs.emit(author, 0, core.EvNoteAdded, core.NoteAddedPayload{Note: note})
	if supersedes != "" {
		old, err := t.rs.r.store.SetNoteSupersededBy(ctx, t.rs.id, supersedes, note.ID)
		if err != nil {
			return "", err
		}
		t.mu.Lock()
		t.notes[old.ID] = old
		t.mu.Unlock()
		t.rs.emit(author, 0, core.EvNoteReviewed, core.NoteReviewedPayload{Note: old})
	}
	msg := "已贴到白板，引用编号 " + ref
	if breakthrough {
		t.shareBreakthrough(note)
		msg += "，已作为突破推给在同一目标上的队友（标「未核实」）"
	}
	t.mu.Lock()
	evidence := noteIsEvidence(note, t.noteByID)
	t.mu.Unlock()
	switch {
	case kind == core.NoteClue && !evidence:
		msg += "（没有挂平台能核对的证据：就算队长核实，也只显示为「核实（无证据）」，不算里程碑证据。有来源、命令编号或 NAS 文件的话，用 evidence 补一条新的，supersedes 这条）"
	case kind == core.NoteInference && len(basedOn) == 0:
		msg += "（推断没有注明依据哪些条目，建议补充 based_on）"
	}
	if len(hints) > 0 {
		msg += "\n注意：" + strings.Join(hints, "；")
	}
	return msg, nil
}

func (t *teamRun) review(ctx context.Context, in noteReviewInput) (string, error) {
	status := core.NoteStatus(strings.TrimSpace(in.Status))
	switch status {
	case core.NoteOpen, core.NoteVerified, core.NoteDisputed, core.NoteRejected:
	default:
		return "", errors.New("status must be verified, disputed, rejected or open")
	}
	t.mu.Lock()
	n, ok := t.noteByRef(in.Note)
	t.mu.Unlock()
	if !ok {
		return "", fmt.Errorf("unknown note %q; use references from note_list", in.Note)
	}
	updated, err := t.rs.r.store.ReviewNote(ctx, t.rs.id, n.ID, status, strings.TrimSpace(in.Comment), t.leader.info.ID)
	if err != nil {
		return "", err
	}
	t.mu.Lock()
	t.notes[updated.ID] = updated
	t.mu.Unlock()
	t.rs.emit(t.leader.info.ID, 0, core.EvNoteReviewed, core.NoteReviewedPayload{Note: updated})
	return fmt.Sprintf("%s 已标记为 %s。", updated.Ref, status), nil
}

// ---- leader tools ----

type planInput struct {
	Milestones []string `json:"milestones" jsonschema:"required,description=Sub-goals that together complete the task (1-8)"`
}

type assignInput struct {
	Member       string `json:"member" jsonschema:"required,description=Member name"`
	Task         string `json:"task" jsonschema:"required,description=Self-contained instructions: what to find out and what to report back"`
	MilestoneID  string `json:"milestone_id,omitempty" jsonschema:"description=Milestone this task serves"`
	TimeLimit    int    `json:"time_limit_minutes,omitempty" jsonschema_description:"Optional: how many minutes this task is worth (at least 2). The member sees the time it has spent on it, and when the time is up it hands back where it got and where it is stuck, so you decide whether to go on or switch. Give one when a task could swallow unbounded time (a hard puzzle, an open search); omit it for no limit."`
	FreshContext bool   `json:"fresh_context,omitempty" jsonschema_description:"true: the member starts this task on a clean conversation, without the commands and outputs of its earlier tasks (it keeps its instructions, and can still read the whiteboard and the NAS). Use it when the task has nothing to do with the member's earlier ones, so their long output does not crowd and slow its thinking, or to retry a task with a clean slate after a failed attempt; then write what was tried and where it got stuck into the task."`
}

type waitInput struct {
	TimeoutSeconds int `json:"timeout_seconds,omitempty" jsonschema:"description=Maximum seconds to wait (default 300; max 900)"`
}

type progressInput struct {
	MilestoneID     string   `json:"milestone_id" jsonschema:"required"`
	Status          string   `json:"status" jsonschema:"required,enum=in_progress,enum=done,enum=blocked"`
	EvidenceNoteIDs []string `json:"evidence_note_ids,omitempty" jsonschema:"description=References of the whiteboard notes that support marking it done (e.g. n1)"`
	Comment         string   `json:"comment,omitempty"`
}

type findingInput struct {
	Text  string `json:"text" jsonschema:"required"`
	Basis string `json:"basis" jsonschema:"required,enum=observed,enum=inferred" jsonschema_description:"observed = seen directly in a command's output, a file or a web source you cite; inferred = concluded from other findings or from what things look like"`
	// The kinds of evidence a criterion takes, and the same check.
	Evidence   []string `json:"evidence,omitempty" jsonschema_description:"What it rests on, one reference per item: a command number from the receipts (c123), a whiteboard note (n4), a web source_id, or a file on the team NAS (/nas/report.md)"`
	SourceIDs  []string `json:"source_ids,omitempty" jsonschema:"description=source_ids of web pages fetched in this run that support it (may also go in evidence)"`
	NoteRefs   []string `json:"note_refs,omitempty" jsonschema_description:"Whiteboard notes (n3…) that support it (may also go in evidence)"`
	Assumption string   `json:"assumption,omitempty" jsonschema_description:"For an inferred finding: the assumption it rests on — what, if wrong, would overturn it"`
	Negative   bool     `json:"negative,omitempty" jsonschema_description:"true whenever the finding says something does not exist, was not found, returned nothing, is not supported or cannot be done — however strong the evidence, and together with basis=observed when it was seen (e.g. 'the docs list no method X', 'the source has no X', '0 search results', 'it does not compile')"`
	Tried      string   `json:"tried,omitempty" jsonschema_description:"Required for a negative finding: what was tried before concluding it (searches, commands, places looked)"`
}

type nextStepInput struct {
	Option      string `json:"option" jsonschema:"required" jsonschema_description:"One thing the user or Commander could decide to do"`
	Cost        string `json:"cost,omitempty" jsonschema_description:"What it takes or risks: time, money, scope, what stays undone"`
	Recommended bool   `json:"recommended,omitempty" jsonschema_description:"true for the option the team recommends"`
}

type reportInput struct {
	Summary       string           `json:"summary" jsonschema:"required,description=Direct answer or result of the task"`
	Findings      []findingInput   `json:"findings" jsonschema:"required" jsonschema_description:"Key findings, each saying whether it was observed or inferred and citing what it rests on"`
	Dissent       []string         `json:"dissent,omitempty" jsonschema_description:"Disagreements between members or conflicting sources, and how they were resolved"`
	OpenQuestions []string         `json:"open_questions,omitempty" jsonschema:"description=What remains uncertain or unverified"`
	Confidence    string           `json:"confidence" jsonschema:"required,enum=low,enum=medium,enum=high"`
	Criteria      []criterionInput `json:"criteria,omitempty" jsonschema_description:"When the task has acceptance criteria: one answer per criterion, whether it is met and the evidence"`
	NextSteps     []nextStepInput  `json:"next_steps,omitempty" jsonschema_description:"Decisions that are not the team's to make and that the reader now faces (go on, change course, accept a shortfall, spend more): the options, each with its cost, the recommended one marked. Leave out when nothing needs deciding."`
}

func (t *teamRun) leaderTools() []tools.Tool {
	leaderID := t.leader.info.ID
	return append(slices.Concat(t.backlogTools(), t.breakthroughLeaderTools()),
		tools.NewFunc("plan_milestones",
			"Set the team's milestones: the sub-goals that together complete the task. "+
				"Replaces any previous plan and resets progress.",
			func(ctx context.Context, _ tools.Env, in planInput) (string, error) {
				return t.plan(ctx, in)
			}),
		tools.NewFunc("set_acceptance",
			"Set your team's own acceptance criteria when the task came without any: what done means, before anything is assigned. "+
				"Your report answers each one and the platform checks the evidence. Not for a task that already has criteria.",
			func(ctx context.Context, _ tools.Env, in setAcceptanceInput) (string, error) {
				return t.setOwnAcceptance(ctx, in.Criteria)
			}),
		tools.NewFunc("assign_task",
			"Assign a task to a member. Members work in parallel; each reports back when done (use wait_for_messages).",
			func(_ context.Context, _ tools.Env, in assignInput) (string, error) {
				if t.needsOwnAcceptance() {
					return "", errors.New("这个任务没有验收标准：先用 set_acceptance 定下本队的完成标准，再给队员派活")
				}
				m := t.findMember(in.Member)
				if m == nil {
					return "", fmt.Errorf("no member named %q; members are: %s", in.Member, strings.Join(t.memberNames(), ", "))
				}
				if strings.TrimSpace(in.Task) == "" {
					return "", errors.New("task must not be empty")
				}
				if in.MilestoneID != "" {
					t.mu.Lock()
					_, ok := t.milestone(in.MilestoneID)
					t.mu.Unlock()
					if !ok {
						return "", fmt.Errorf("unknown milestone %q", in.MilestoneID)
					}
				}
				if in.TimeLimit < 0 || in.TimeLimit == 1 {
					return "", errors.New("time_limit_minutes must be at least 2 (or omitted for no limit)")
				}
				t.mu.Lock()
				t.taskSeq++
				id := fmt.Sprintf("t%d", t.taskSeq)
				t.mu.Unlock()
				msg := inboxMsg{From: leaderID, FromName: t.leader.info.Name, Kind: core.MsgTask, Text: in.Task, MilestoneID: in.MilestoneID, TimeLimit: in.TimeLimit, Fresh: in.FreshContext, TaskID: id}
				m.mu.Lock()
				m.queue = append(m.queue, msg)
				m.mu.Unlock()
				select {
				case m.inbox <- msg:
				default:
					m.withdraw(id)
					m.startNext(msg) // forget it
					return "", fmt.Errorf("%s already has too many queued tasks", m.name)
				}
				t.mu.Lock()
				t.pending++
				t.mu.Unlock()
				_, waiting := m.queued()
				t.rs.emit(leaderID, 0, core.EvMessageSent, core.MessageSentPayload{
					From: leaderID, To: m.id, Kind: core.MsgTask, Text: in.Task, MilestoneID: in.MilestoneID,
				})
				return fmt.Sprintf("已分配给 %s，任务编号 %s（排队中的任务：%d）。还没开始的任务可以用 withdraw_tasks 撤回、改派给别人。", m.name, id, len(waiting)), nil
			}),
		tools.NewFunc("list_queue",
			"List each member's task in progress and the tasks queued behind it (not started yet), with their task ids. "+
				"Use it to spread the work: a member who is done while another has a long queue can take some of it (withdraw_tasks, then assign_task).",
			func(_ context.Context, _ tools.Env, _ struct{}) (string, error) {
				return t.queueText(), nil
			}),
		tools.NewFunc("withdraw_tasks",
			"Take back queued tasks that have not started (ids from assign_task or list_queue). Returns their full text so you can assign them to someone else. "+
				"A task already in progress cannot be withdrawn.",
			func(_ context.Context, _ tools.Env, in withdrawInput) (string, error) {
				return t.withdrawTasks(in.TaskIDs)
			}),
		tools.NewFunc("wait_for_messages",
			"Wait until members report back or message you, then return all new messages. "+
				"Returns immediately if no task is in progress and nothing is queued.",
			func(ctx context.Context, _ tools.Env, in waitInput) (string, error) {
				return t.wait(ctx, in)
			}),
		t.noteListTool(),
		tools.NewFunc("note_add", noteAddHelp(t.rs.mission.NoteFields, true),
			func(ctx context.Context, env tools.Env, in noteAddInput) (string, error) {
				return t.addNote(ctx, leaderID, in, true)
			}),
		tools.NewFunc("note_review",
			"Review an item on the whiteboard: mark it verified, disputed or rejected (ruled out), with a short reason. "+
				"Rejected notes no longer count as milestone evidence. Verifying a note does not give it evidence: a note with none (no source, command or file the platform checked) shows as verified without evidence.",
			func(ctx context.Context, _ tools.Env, in noteReviewInput) (string, error) {
				return t.review(ctx, in)
			}),
		tools.NewFunc("report_progress",
			"Update a milestone. Marking it done needs evidence: notes about this milestone that rest on something the platform checked (a web source, a command c…, a /nas file, or for an inference the notes it builds on) — name them in evidence_note_ids; "+
				"such a note tagged with the milestone counts even when it is not named. Without such evidence it is recorded as claimed but not evidenced.",
			func(ctx context.Context, _ tools.Env, in progressInput) (string, error) {
				return t.progress(ctx, in)
			}),
		tools.NewFunc("submit_report",
			"Submit the team's final report. This ends the run. If the task has acceptance criteria, answer each one in criteria with evidence "+
				"(command numbers c… from the receipts, notes n…, source_ids, or /nas/… files); the platform checks that evidence and marks what does not hold up.",
			func(ctx context.Context, _ tools.Env, in reportInput) (string, error) {
				return t.submit(ctx, in)
			}),
	)
}

func (t *teamRun) memberNames() []string {
	names := make([]string, 0, len(t.members))
	for _, m := range t.members {
		names = append(names, m.name)
	}
	return names
}

func (t *teamRun) plan(ctx context.Context, in planInput) (string, error) {
	var ms []core.Milestone
	for _, title := range in.Milestones {
		if title = strings.TrimSpace(title); title != "" {
			ms = append(ms, core.Milestone{
				ID: fmt.Sprintf("m%d", len(ms)+1), Title: title, Status: core.MilestonePending, EvidenceNoteIDs: []string{},
			})
		}
	}
	if len(ms) == 0 || len(ms) > maxMilestones {
		return "", fmt.Errorf("provide 1-%d milestones", maxMilestones)
	}
	if err := t.rs.r.store.ReplaceMilestones(ctx, t.rs.id, ms); err != nil {
		return "", err
	}
	t.mu.Lock()
	t.milestones = ms
	t.mu.Unlock()
	t.rs.emit(t.leader.info.ID, 0, core.EvMilestonesPlanned, core.MilestonesPlannedPayload{Milestones: ms})
	return tools.ToJSON(map[string]any{"milestones": ms}), nil
}

func (t *teamRun) wait(ctx context.Context, in waitInput) (string, error) {
	timeout := in.TimeoutSeconds
	if timeout <= 0 {
		timeout = defaultWaitSeconds
	}
	timeout = min(timeout, maxWaitSeconds)
	// From here a breakthrough or members' chat can end the wait (nudgeLeader).
	t.waiting(true)
	defer t.waiting(false)

	drain := func(first *inboxMsg) []inboxMsg {
		var msgs []inboxMsg
		if first != nil {
			msgs = append(msgs, *first)
		}
		for {
			select {
			case m := <-t.leaderInbox:
				msgs = append(msgs, m)
			default:
				return msgs
			}
		}
	}
	status := func(msgs []inboxMsg) string {
		t.mu.Lock()
		pending, asks := t.pending, t.pendingAsks
		t.mu.Unlock()
		if msgs == nil {
			msgs = []inboxMsg{}
		}
		out := map[string]any{"messages": msgs, "tasks_in_progress": pending}
		if busy := t.onTasks(); len(busy) > 0 {
			out["members_working"] = busy
		}
		if asks > 0 {
			out["requests_awaiting_answer"] = asks
		}
		return tools.ToJSON(out)
	}

	if msgs := drain(nil); len(msgs) > 0 {
		t.markRead(msgs)
		return status(msgs), nil
	}
	t.mu.Lock()
	pending, asks := t.pending, t.pendingAsks
	t.mu.Unlock()
	if pending <= 0 && asks <= 0 {
		return "没有进行中的任务，也没有新消息。" + status(nil), nil
	}

	t.rs.emit(t.leader.info.ID, 0, core.EvAgentStatus, core.AgentStatusPayload{State: core.AgentWaiting})
	defer t.rs.emit(t.leader.info.ID, 0, core.EvAgentStatus, core.AgentStatusPayload{State: core.AgentWorking})
	timer := time.NewTimer(time.Duration(timeout) * time.Second)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case m := <-t.leaderInbox:
		msgs := t.collect(ctx, m)
		t.markRead(msgs)
		return status(msgs), nil
	case <-t.leaderWake:
		msgs := drain(nil)
		t.markRead(msgs)
		return "队员有新进展（突破或队员之间的消息，见下面的抄送）；任务还在进行。" + status(msgs), nil
	case <-timer.C:
		return fmt.Sprintf("等待 %d 秒没有新消息。", timeout) + status(nil), nil
	}
}

// Members often send a progress note, then another, then their report.
// Answering each one would cost the leader a turn apiece, so once something
// arrives the wait keeps collecting until the inbox has been quiet for
// mailQuiet, mailWindow has passed, or no task is left in progress.
var (
	mailQuiet  = 10 * time.Second
	mailWindow = 45 * time.Second
)

func (t *teamRun) collect(ctx context.Context, first inboxMsg) []inboxMsg {
	msgs := []inboxMsg{first}
	deadline := time.NewTimer(mailWindow)
	defer deadline.Stop()
	quiet := time.NewTimer(mailQuiet)
	defer quiet.Stop()
	grace := time.NewTimer(200 * time.Millisecond) // reports sent at the same moment
	defer grace.Stop()
	for {
		t.mu.Lock()
		pending := t.pending
		t.mu.Unlock()
		var settle <-chan time.Time = quiet.C
		if pending <= 0 {
			settle = grace.C // everything is back: no reason to wait longer
		}
		select {
		case m := <-t.leaderInbox:
			msgs = append(msgs, m)
			if !quiet.Stop() {
				select {
				case <-quiet.C:
				default:
				}
			}
			quiet.Reset(mailQuiet)
		case <-settle:
			return t.drainInto(msgs)
		case <-deadline.C:
			return t.drainInto(msgs)
		case <-ctx.Done():
			return t.drainInto(msgs)
		}
	}
}

func (t *teamRun) drainInto(msgs []inboxMsg) []inboxMsg {
	for {
		select {
		case m := <-t.leaderInbox:
			msgs = append(msgs, m)
		default:
			return msgs
		}
	}
}

func (t *teamRun) progress(ctx context.Context, in progressInput) (string, error) {
	status := core.MilestoneStatus(in.Status)
	if status != core.MilestoneInProgress && status != core.MilestoneDone && status != core.MilestoneBlocked {
		return "", fmt.Errorf("status must be in_progress, done or blocked")
	}
	t.mu.Lock()
	i, ok := t.milestone(in.MilestoneID)
	if !ok {
		t.mu.Unlock()
		return "", fmt.Errorf("unknown milestone %q", in.MilestoneID)
	}
	ids := []string{}
	evidenced := false
	m := t.milestones[i]
	for _, ref := range dedupe(in.EvidenceNoteIDs) {
		n, ok := t.noteByRef(ref)
		if !ok {
			t.mu.Unlock()
			return "", fmt.Errorf("unknown note %q", ref)
		}
		ids = append(ids, n.ID)
		if noteBacksMilestone(n, m, true, t.noteByID) {
			evidenced = true
		}
	}
	// A leader may mark a milestone done without naming the notes that back
	// it. A note about this milestone that is verified (or cites a source) is
	// evidence all the same: file, command and test work has no web source_ids
	// to cite (addNote tells members to leave them empty).
	if status == core.MilestoneDone && !evidenced {
		for _, n := range t.notes {
			if noteBacksMilestone(n, m, false, t.noteByID) {
				evidenced = true
				break
			}
		}
	}
	m.Status, m.EvidenceNoteIDs, m.Comment = status, ids, strings.TrimSpace(in.Comment)
	m.Claimed = status == core.MilestoneDone
	m.Evidenced = m.Claimed && evidenced
	t.milestones[i] = m
	t.mu.Unlock()

	if err := t.rs.r.store.UpdateMilestone(ctx, t.rs.id, m); err != nil {
		return "", err
	}
	t.rs.emit(t.leader.info.ID, 0, core.EvProgressUpdated, core.ProgressUpdatedPayload{Milestone: m, By: t.leader.info.ID})
	// 两种信号最像"路线偏了"：报阻碍，或者声称完成却没有可核实的笔记。
	if t.rs.r != nil && t.rs.r.onDrift != nil && (m.Status == core.MilestoneBlocked || (m.Claimed && !m.Evidenced)) {
		t.rs.r.onDrift(t.rs.id, m)
	}
	if m.Claimed && !m.Evidenced {
		return "已记录为完成，但还没有可核实的笔记作为证据（需要队长标为 verified 或带 source_ids、且与该里程碑相关的笔记），不计入证据进度。", nil
	}
	return "已更新。", nil
}

func (t *teamRun) submit(ctx context.Context, in reportInput) (string, error) {
	if strings.TrimSpace(in.Summary) == "" {
		return "", errors.New("summary must not be empty")
	}
	switch in.Confidence {
	case "low", "medium", "high":
	default:
		return "", errors.New("confidence must be low, medium or high")
	}
	// Every criterion met on evidence the platform checked: the work still
	// out cannot change the outcome, so the report goes through and the run's
	// end stops it (allMet). Otherwise the first report is sent back.
	criteria, err := t.checkCriteria(ctx, t.acceptance(), in.Criteria)
	if err != nil {
		return "", err
	}
	stopped := ""
	if allMet(criteria) {
		stopped = t.workOut()
	} else if msg := t.unfinishedWork(); msg != "" {
		return "", errors.New(msg)
	}
	rep := core.TeamReport{Summary: strings.TrimSpace(in.Summary), Confidence: in.Confidence, Findings: []core.Finding{},
		Dissent: nonNil(in.Dissent), OpenQuestions: nonNil(in.OpenQuestions)}
	// Evidence is checked, never a reason to refuse the report: a run's
	// whole work would otherwise be lost to a citation slip. What does not
	// hold up stays on the finding as a problem, for the reader to see.
	var files map[string]bool
	for _, f := range in.Findings {
		if strings.TrimSpace(f.Text) == "" {
			continue
		}
		ff, err := t.checkFinding(ctx, f, &files)
		if err != nil {
			return "", err
		}
		rep.Findings = append(rep.Findings, ff)
	}
	for _, n := range in.NextSteps {
		if o := strings.TrimSpace(n.Option); o != "" {
			rep.NextSteps = append(rep.NextSteps, core.NextStep{Option: o, Cost: strings.TrimSpace(n.Cost), Recommended: n.Recommended})
		}
	}
	rep.Criteria = criteria
	t.mu.Lock()
	rep.Blockers = append([]core.Blocker(nil), t.blockers...)
	rep.Steers = append([]core.Steer(nil), t.steers...)
	rep.UnansweredNotes = t.openQuestions()
	if t.report != nil {
		t.mu.Unlock()
		return "", errors.New("the report was already submitted")
	}
	t.report = &rep
	t.mu.Unlock()
	if err := t.rs.r.store.SetRunReport(ctx, t.rs.id, rep); err != nil {
		t.rs.r.log.Error("save report", "run", t.rs.id, "err", err)
	}
	t.rs.emit(t.leader.info.ID, 0, core.EvReportSubmitted, core.ReportSubmittedPayload{Report: rep, By: t.leader.info.ID})
	msg := "报告已提交，任务结束。" + stopped
	if fs := findingProblems(rep.Findings); fs != "" {
		msg += "\n平台核对发现时标出的问题（已记在报告里）：\n" + fs
	}
	if len(criteria) > 0 {
		msg += "\n平台核对验收标准的结果：\n" + criteriaSummary(criteria)
	}
	if len(rep.UnansweredNotes) > 0 {
		msg += fmt.Sprintf("\n白板上还有 %d 条疑点没人回答，平台已列在报告里。", len(rep.UnansweredNotes))
	}
	return msg, nil
}

// sortEvidence splits cited IDs into web sources fetched in this run,
// whiteboard notes (by reference such as n3, or by note ID; returned as
// references) and IDs that are neither.
func (t *teamRun) sortEvidence(ctx context.Context, ids []string) (sources, notes, unknown []string, err error) {
	sources = []string{} // stored and sent as a list, never null
	for _, id := range ids {
		if ref, ok := t.noteRef(id); ok {
			notes = append(notes, ref)
			continue
		}
		n, err := t.rs.r.store.CountRunSources(ctx, t.rs.id, []string{id})
		if err != nil {
			return nil, nil, nil, err
		}
		if n == 1 {
			sources = append(sources, id)
		} else {
			unknown = append(unknown, id)
		}
	}
	return sources, dedupe(notes), unknown, nil
}

// noteRef finds a whiteboard note by its reference (n3) or ID.
func (t *teamRun) noteRef(id string) (string, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if n, ok := t.notes[id]; ok {
		return n.Ref, true
	}
	for _, n := range t.notes {
		if strings.EqualFold(n.Ref, id) {
			return n.Ref, true
		}
	}
	return "", false
}

// renderReport produces a Markdown version of the report for run.final_text.
func renderReport(rep core.TeamReport, t *teamRun) string {
	var b strings.Builder
	b.WriteString(rep.Summary + "\n")
	if len(rep.Findings) > 0 {
		b.WriteString("\n## 主要发现\n\n")
		for _, f := range rep.Findings {
			b.WriteString("- " + basisTag(f) + f.Text)
			for _, id := range f.SourceIDs {
				b.WriteString(" [source:" + id + "]")
			}
			if len(f.NoteRefs) > 0 {
				b.WriteString("（白板 " + strings.Join(f.NoteRefs, "、") + "）")
			}
			if refs := append(append([]string{}, f.Commands...), f.Files...); len(refs) > 0 {
				b.WriteString("（" + strings.Join(refs, "、") + "）")
			}
			if len(f.Problems) > 0 {
				b.WriteString("\n  平台核对：" + strings.Join(f.Problems, "；"))
			}
			b.WriteString("\n")
		}
	}
	if len(rep.NextSteps) > 0 {
		b.WriteString("\n## 需要你决定\n\n")
		for _, l := range nextStepLines(rep.NextSteps) {
			b.WriteString("- " + l + "\n")
		}
	}
	if len(rep.Dissent) > 0 {
		b.WriteString("\n## 分歧\n\n")
		for _, d := range rep.Dissent {
			b.WriteString("- " + d + "\n")
		}
	}
	if len(rep.OpenQuestions) > 0 {
		b.WriteString("\n## 不确定 / 未能核实\n\n")
		for _, q := range rep.OpenQuestions {
			b.WriteString("- " + q + "\n")
		}
	}
	if len(rep.Criteria) > 0 {
		b.WriteString("\n## 验收标准（平台核对）\n\n" + criteriaSummary(rep.Criteria))
	}
	if len(rep.Blockers) > 0 {
		b.WriteString("\n## 队员报告过的阻碍（平台记录）\n\n" + blockerSummary(rep.Blockers))
	}
	if len(rep.UnansweredNotes) > 0 {
		b.WriteString("\n## 白板上没人回答的疑点（平台记录）\n\n")
		for _, q := range rep.UnansweredNotes {
			b.WriteString("- " + q + "\n")
		}
	}
	b.WriteString("\n置信度：" + map[string]string{"low": "低", "medium": "中", "high": "高"}[rep.Confidence] + "\n")
	return b.String()
}

func dedupe(ids []string) []string {
	out := []string{}
	seen := map[string]bool{}
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id != "" && !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	return out
}

func nonNil(s []string) []string {
	out := []string{}
	for _, v := range s {
		if v = strings.TrimSpace(v); v != "" {
			out = append(out, v)
		}
	}
	return out
}

// takeOver puts a replacement in the seat, if there is one waiting, and
// returns the handover for the task it starts with (once).
func (m *member) takeOver() string {
	m.swapIn()
	m.mu.Lock()
	defer m.mu.Unlock()
	h := m.handover
	m.handover = ""
	return h
}

// swapIn puts a waiting replacement in the seat (the member's loop only).
func (m *member) swapIn() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.next != nil {
		old := m.agent
		m.agent, m.next = m.next, nil
		old.setStatus(core.AgentDone)
	}
}

// onTasks lists the members working on a task, with the minutes spent on
// it, so the leader sees who has been stuck for long.
func (t *teamRun) onTasks() []map[string]any {
	var out []map[string]any
	for _, m := range t.members {
		m.mu.Lock()
		if !m.taskStart.IsZero() {
			v := map[string]any{"member": m.name, "minutes_on_task": int(time.Since(m.taskStart) / time.Minute)}
			if m.taskLimit > 0 {
				v["time_limit_minutes"] = m.taskLimit
			}
			out = append(out, v)
		}
		m.mu.Unlock()
	}
	return out
}
