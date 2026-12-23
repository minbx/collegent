package orchestrator

// How far a mission is to go, beside what it is to do (00038).
//
//   - Every dispatch says what "done" means. US federal service contracts
//     must carry measurable performance standards (quality, timeliness,
//     quantity) and how performance is assessed (FAR 37.601); here the
//     acceptance criteria are the standards and the platform's evidence check
//     is the assessment. Of the first 65 missions on the live platform, 12
//     had any.
//   - Timeliness is a budget, not a deadline estimate: the team is told how
//     much time the work is worth and reminded to wrap up when it is spent,
//     cutting scope rather than running over (Shape Up's appetite: fixed
//     time, variable scope).
//   - Open-ended work gets learning goals and a stop condition, not invented
//     results: on complex tasks a specific learning goal outperformed both a
//     specific performance goal and a vague one (Seijts, Latham, Tasa &
//     Latham 2004).
//   - Criteria the Commander drafts come with a reason and are confirmed by
//     the user before the team starts, the way a contractor's proposed
//     standards are accepted into the contract (FAR 37.602), an Amazon PR/FAQ
//     is approved before money is spent, and a subordinate's confirmation
//     brief catches a misread intent before the operation. An assigned goal
//     with its rationale works as well as one set together (Latham, Erez &
//     Locke 1988).
//   - A mission that still arrives without them is not worked on blind: the
//     leader sets the team's own before assigning anything (Scrum Guide 2020:
//     with no organisational Definition of Done, the team must create one).

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/minbx/collegent/internal/core"
)

const (
	minBudgetMinutes = 5
	// budgetNoticeFloor: a reminder is never sent sooner than this after a
	// run (re)starts, so its inbox exists to receive it.
	budgetNoticeFloor = 30 * time.Second
)

// cleanBudget keeps a budget within 0 (= the platform's limit) or
// minBudgetMinutes..limit. A budget past the platform's limit is refused, not
// cut: the run would stop at the limit, and the user, told the larger figure,
// would find the work ended early without knowing why.
func cleanBudget(minutes int, limit time.Duration) (int, error) {
	if minutes <= 0 {
		return 0, nil
	}
	if minutes < minBudgetMinutes {
		return 0, fmt.Errorf("budget_minutes must be at least %d", minBudgetMinutes)
	}
	lim := int(limit.Minutes())
	if lim > 0 && minutes > lim {
		return 0, fmt.Errorf("budget_minutes %d is more than the platform's limit of %d minutes per run: the run would be stopped at %d. "+
			"Tell the user the work gets at most %d minutes and dispatch with a budget within it (or none, which means the limit), "+
			"or have an admin raise 单次任务的超时分钟数 in the settings first", minutes, lim, lim, lim)
	}
	if lim > 0 && minutes == lim {
		return 0, nil // the platform's own limit is the budget then
	}
	return minutes, nil
}

// budgetLine tells the team how much the work is worth.
func budgetLine(m core.Mission, rs *runState, leader bool) string {
	turns := rs.maxTurns
	if leader && rs.leaderMaxTurns > 0 {
		turns = rs.leaderMaxTurns
	}
	limit := int(rs.timeout.Minutes())
	// Turns are only mentioned when they are limited: an unlimited run is
	// bounded by time alone, and a turn count invites rationing commands.
	upper := fmt.Sprintf("%d 分钟、你 %d 轮", limit, turns)
	if unlimitedTurns(turns) {
		upper = fmt.Sprintf("%d 分钟", limit)
	}
	if m.BudgetMinutes > 0 {
		return fmt.Sprintf("\n\n投入上限：这件事值得花约 %d 分钟（平台的硬上限是 %s）。时间到了平台会提醒你收尾："+
			"那时砍范围、不拖延，用已有的结果交付，没做完的如实写明。", m.BudgetMinutes, upper)
	}
	return fmt.Sprintf("\n\n投入上限：这次执行最多 %s（平台的上限）。按这个量安排，不要把时间花在验收标准以外的事上。", upper)
}

// closingLine tells the leader when to stop. Once the answer was in hand,
// leaders kept sending rounds of "confirm it again" tasks: in the range
// comparison (nl1–nl6, 01a2834a… onward) the time from a member first
// seeing the answer to the report ran from 2.2 to 7.0 minutes, as long as
// the search itself, and varied with how many rounds the leader added.
// submit_report checks the evidence anyway, so a re-check adds nothing
// unless the evidence is missing or in conflict.
const closingLine = "\n\n收尾：验收标准每一条都已有平台能核对的证据（命令回执 c…、白板条目 n…、/nas 上的文件）时，直接调用 submit_report，" +
	"不要为了「再确认一遍」另派核实任务——交报告时平台会逐条核对证据，站不住的会标出来。" +
	"也不用等其他队员交回手上的任务：每一条都核实成立时，报告直接通过，没做完的任务随之结束。" +
	"只有某条没有回执、只有队员的一句话，或者两份证据互相矛盾时，才派一次只针对那一条的核实；拿不准的可以自己用 note_list、sandbox_read_file 看原始输出，或者自己把命令重跑一遍。"

// leaderGoal is what the leader is told beside the task: the acceptance
// criteria (or that the team must set its own) and the budget.
func leaderGoal(m core.Mission, rs *runState) string {
	var b strings.Builder
	if len(m.Acceptance) > 0 {
		b.WriteString(acceptanceBlock(m.Acceptance))
	} else {
		b.WriteString("\n\n这个任务没有给出验收标准，团队不知道做到什么程度算完成。开工第一步，先用 set_acceptance 定下本队的完成标准（1–8 条），定好之前不能给队员派活：" +
			"每条都能拿具体的东西核对（一条命令跑通、一个文件存在、一个说法有来源）；探索类的工作写要摸清什么、做到哪一步停，不要编造结论性的指标。交报告时要逐条回答它们，平台会核对证据。")
	}
	b.WriteString(closingLine)
	b.WriteString(budgetLine(m, rs, true))
	return b.String()
}

// soloGoal is the same for a single agent, which answers in text: it is
// asked to answer each criterion, and nothing checks the evidence.
func soloGoal(m core.Mission, rs *runState) string {
	var b strings.Builder
	if len(m.Acceptance) > 0 {
		b.WriteString("\n\n验收标准（全部达到才算完成）：" + numbered(m.Acceptance) +
			"\n最终回答的末尾逐条说明是否达到、依据是什么（命令和它的输出、文件路径、来源链接）；没达到就如实写没达到和原因。")
	} else {
		b.WriteString("\n\n这个任务没有给出验收标准。动手前先写下你自己的完成标准（1–8 条，每条都能拿具体的东西核对；探索类的工作写要摸清什么、做到哪一步停），" +
			"最终回答的开头列出这些标准，末尾逐条说明是否达到。")
	}
	b.WriteString(budgetLine(m, rs, false))
	return b.String()
}

// startBudgetTimer reminds the run to wrap up when its budget is spent,
// counted from when the run was created (a resumed run does not get a new
// budget). The returned func stops it.
func (r *Runner) startBudgetTimer(runID string, rs *runState) func() {
	b := rs.mission.BudgetMinutes
	if b <= 0 || time.Duration(b)*time.Minute >= rs.timeout {
		return func() {}
	}
	start := time.Now()
	if run, ok := r.getRun(runID); ok && !run.CreatedAt.IsZero() {
		start = run.CreatedAt
	}
	wait := max(time.Until(start.Add(time.Duration(b)*time.Minute)), budgetNoticeFloor)
	t := time.AfterFunc(wait, func() { r.budgetSpent(runID, b) })
	return func() { t.Stop() }
}

// budgetSpent tells the leader (or the single agent) that the budget is used.
func (r *Runner) budgetSpent(runID string, minutes int) {
	r.remindToWrapUp(runID, fmt.Sprintf("【平台提醒：这项任务的投入上限 %d 分钟已经用完】现在停止开新的工作，用已有的结果收尾交付："+
		"没做完的砍掉，如实写进报告（未完成或未核实的部分）；不要为了做完而拖延。", minutes))
}

// runClock returns a clock for one agent of a run: after a tool round it
// gives the minutes used against the platform's limit (and the budget), at
// most once a minute. Models have no clock of their own: a leader 18 minutes
// into a 30-minute run reckoned it had used about 29 and handed in early.
func (r *Runner) runClock(rs *runState) func() string {
	if rs.launched.IsZero() || rs.timeout <= 0 {
		return nil
	}
	var created time.Time
	if run, ok := r.getRun(rs.id); ok {
		created = run.CreatedAt
	}
	last := -1
	return func() string {
		used := int(time.Since(rs.launched) / time.Minute)
		if used == last {
			return ""
		}
		last = used
		limit := int(rs.timeout / time.Minute)
		line := fmt.Sprintf("【时间：这次执行已用 %d 分钟，平台上限 %d 分钟，还剩约 %d 分钟", used, limit, max(limit-used, 0))
		if b := rs.mission.BudgetMinutes; b > 0 && !created.IsZero() {
			line += fmt.Sprintf("；投入上限 %d 分钟，从任务开始已用 %d 分钟", b, int(time.Since(created)/time.Minute))
		}
		return line + "】"
	}
}

// deadlineMargin is how long before the platform's own time limit the run
// is told to hand in: a sixth of the limit, 2 to 8 minutes (5 of 30).
func deadlineMargin(limit time.Duration) time.Duration {
	return min(max(limit/6, 2*time.Minute), 8*time.Minute)
}

// startDeadlineTimer warns the run before its time limit. At the limit the
// run is stopped where it is, and a team that has not handed in its report
// leaves none: on the test copy (11-19) five teams on a slowed endpoint ran
// into the 30 minutes that way, one with eleven notes on its whiteboard and
// no report. Counted from this launch, as the limit is. The returned func
// stops it.
func (r *Runner) startDeadlineTimer(runID string, rs *runState) func() {
	margin := deadlineMargin(rs.timeout)
	if rs.timeout <= 2*margin {
		return func() {}
	}
	left := int(margin.Round(time.Minute) / time.Minute)
	t := time.AfterFunc(rs.timeout-margin, func() {
		r.remindToWrapUp(runID, fmt.Sprintf("【平台提醒：离平台的时间上限（%d 分钟）只剩约 %d 分钟】到点时执行会被直接停下，没交的报告就没有了。"+
			"现在停止开新的工作和新的等待，用已有的结果交付：没做完、没核实的如实写进报告。", int(rs.timeout/time.Minute), left))
	})
	return func() { t.Stop() }
}

// remindToWrapUp puts a platform reminder in the leader's inbox (or the
// single agent's), telling it to hand in what it has.
func (r *Runner) remindToWrapUp(runID, text string) {
	if t := r.liveTeam(runID); t != nil {
		text += "让还在干活的队员尽快交回手上的结果，然后调用 submit_report。"
		t.rs.emit("", 0, core.EvMessageSent, core.MessageSentPayload{From: "platform", To: t.leader.info.ID, Kind: core.MsgSystem, Text: text})
		select {
		case t.leaderInbox <- inboxMsg{From: "platform", FromName: "平台", Kind: core.MsgSystem, Text: text}:
		default:
			go func() {
				t.leaderInbox <- inboxMsg{From: "platform", FromName: "平台", Kind: core.MsgSystem, Text: text}
			}()
		}
		return
	}
	if in := r.soloInboxFor(runID); in != nil {
		text += "直接写出最终答案。"
		select {
		case in.ch <- text:
			in.rs.emit("", 0, core.EvMessageSent, core.MessageSentPayload{From: "platform", To: in.to, Kind: core.MsgSystem, Text: text})
		default:
		}
	}
}

// missionAcceptanceSetter records the team's own criteria on the mission.
type missionAcceptanceSetter interface {
	SetTeamAcceptance(ctx context.Context, missionID string, criteria []string) error
}

// acceptance is the run's criteria: the mission's, or the team's own.
func (t *teamRun) acceptance() []string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.rs.mission.Acceptance
}

// needsOwnAcceptance: the task came without criteria and the team has not
// set its own yet. Reviewers of a review mission judge others' work and are
// not asked for their own.
func (t *teamRun) needsOwnAcceptance() bool {
	return len(t.acceptance()) == 0 && t.rs.stage != core.StageReview
}

// setOwnAcceptance records the team's own criteria for this run, and on the
// mission when it has none yet (the first team of a contest sets it there).
func (t *teamRun) setOwnAcceptance(ctx context.Context, raw []string) (string, error) {
	criteria, err := cleanAcceptance(raw)
	if err != nil {
		return "", err
	}
	if len(criteria) == 0 {
		return "", fmt.Errorf("write 1-%d criteria", maxCriteria)
	}
	t.mu.Lock()
	if len(t.rs.mission.Acceptance) > 0 {
		t.mu.Unlock()
		return "", fmt.Errorf("this task already has acceptance criteria:%s", numbered(t.rs.mission.Acceptance))
	}
	t.rs.mission.Acceptance, t.rs.mission.AcceptanceBy = criteria, "team"
	t.mu.Unlock()
	if s, ok := t.rs.r.store.(missionAcceptanceSetter); ok && t.rs.mission.ID != "" {
		if err := s.SetTeamAcceptance(ctx, t.rs.mission.ID, criteria); err != nil && t.rs.r.log != nil {
			t.rs.r.log.Warn("save the team's acceptance", "mission", t.rs.mission.ID, "err", err)
		}
	}
	text := "本队定下的完成标准：" + numbered(criteria)
	t.rs.emit(t.leader.info.ID, 0, core.EvMessageSent, core.MessageSentPayload{From: t.leader.info.ID, To: "platform", Kind: core.MsgSystem, Text: text})
	return "已定下本队的完成标准。交报告时在 submit_report 的 criteria 里逐条回答，并给出证据（命令编号 c…、白板笔记 n…、来源编号或 /nas 路径）；平台会核对。现在可以给队员派活了，派活时把相关的标准告诉他们。", nil
}

// missionGoal is how far a dispatch is to go: its criteria, who wrote them,
// why (when drafted), and its budget.
type missionGoal struct {
	acceptance []string
	by         string
	why        string
	budget     int
	// noteFields: the whiteboard fields the Commander set for this kind of
	// work; like drafted criteria they are put to the user first (a Wikidata
	// property is approved before it is used).
	noteFields []string
}

// goalOf checks a dispatch's goal: criteria are required; drafted ones need
// a reason.
func (m *ChatManager) goalOf(raw []string, fromUser bool, why string, budget int) (missionGoal, error) {
	acceptance, err := cleanAcceptance(raw)
	if err != nil {
		return missionGoal{}, err
	}
	if len(acceptance) == 0 {
		return missionGoal{}, errors.New("acceptance is required: write 1-8 checkable conditions for done (for open-ended work, what must be found out and where to stop). " +
			"If the user did not say how far to go, draft them yourself with acceptance_from_user=false and acceptance_why; the user confirms them before the work starts")
	}
	g := missionGoal{acceptance: acceptance, by: "user", why: strings.TrimSpace(why)}
	if !fromUser {
		g.by = "commander"
		if g.why == "" {
			return missionGoal{}, errors.New("acceptance_why is required when you drafted the criteria: say why they fit what the user asked")
		}
	}
	_, _, limit := m.r.runLimits()
	if g.budget, err = cleanBudget(budget, limit); err != nil {
		return missionGoal{}, err
	}
	return g, nil
}

// gate adds the goal to an approval card. Drafted criteria are always put to
// the user before the work starts, even when the user asked for the dispatch:
// a misread of how far to go wastes the whole run.
func (g missionGoal) gate(base gate) gate {
	base.detail = strings.TrimSpace(base.detail)
	if g.by == "commander" {
		base.title = "请确认验收标准：" + base.title
		base.detail += "\n\n验收标准（主智能体起草）：" + numbered(g.acceptance) + "\n为什么这样定：" + g.why
		base.always = true
	} else {
		base.detail += "\n\n验收标准：" + numbered(g.acceptance)
	}
	if g.budget > 0 {
		base.detail += fmt.Sprintf("\n投入上限：约 %d 分钟", g.budget)
	}
	if len(g.noteFields) > 0 {
		base.detail += "\n白板字段（主智能体按这类工作起草，队员贴条目时填）：" + strings.Join(g.noteFields, "、")
		base.always = true
	}
	return base
}

type setAcceptanceInput struct {
	Criteria []string `json:"criteria" jsonschema:"required" jsonschema_description:"1-8 conditions that together mean the task is done, each checkable by looking at something concrete (a command that must succeed, a file that must exist, a claim that must be sourced). For open-ended work: what must be found out, and where to stop."`
}
