package orchestrator

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/minbx/collegent/internal/core"
)

// When a mission dispatched from a conversation ends, the conversation is
// told: a platform notice goes in and the Commander answers it, so a person
// learns that a team finished, or why it failed, without having to ask.

// noticeDelay lets a Commander that was waiting for the runs take their
// results first.
var noticeDelay = 3 * time.Second

// runOutcome names how a run ended. Succeeded only means the leader handed in
// its report: whether the work holds up is what the acceptance check says, so
// the notice puts that check right after it (see outcomeLine).
var runOutcome = map[core.RunStatus]string{
	core.RunSucceeded: "交了报告",
	core.RunFailed:    "失败",
	core.RunExhausted: "没有完成（用完了回合或时间）",
	core.RunRefused:   "模型拒绝执行",
	core.RunCancelled: "已停止",
}

func (m *ChatManager) missionFinished(missionID string) {
	m.r.wg.Add(1)
	go func() {
		defer m.r.wg.Done()
		// Long enough to wait for a conversation that is mid-reply: the notice
		// must not be lost just because the Commander was answering someone.
		ctx, cancel := context.WithTimeout(m.r.baseCtx, 12*time.Minute)
		defer cancel()
		if err := m.notifyMission(ctx, missionID); err != nil && m.r.baseCtx.Err() == nil {
			m.r.log.Warn("mission notice", "mission", missionID, "err", err)
		}
	}()
}

// missionNotices is the part of the store that keeps a mission's end notice
// from being lost: delivery is recorded when the notice enters the chat log,
// and startup sends the ones still owed. A store without it (test doubles)
// only loses the restart safety.
type missionNotices interface {
	MarkMissionNotified(ctx context.Context, id string) error
	ListUnnotifiedMissions(ctx context.Context) ([]string, error)
}

// markNotified records that a mission needs no further end notice.
func (m *ChatManager) markNotified(missionID string) {
	mn, ok := m.st.(missionNotices)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := mn.MarkMissionNotified(ctx, missionID); err != nil {
		m.r.log.Warn("mission notice: record delivery", "mission", missionID, "err", err)
	}
}

// RecoverMissionNotices sends the end notices a restart swallowed: missions
// that finished in the last day whose notice never reached the conversation.
func (m *ChatManager) RecoverMissionNotices(ctx context.Context) {
	mn, ok := m.st.(missionNotices)
	if !ok {
		return
	}
	ids, err := mn.ListUnnotifiedMissions(ctx)
	if err != nil {
		m.r.log.Warn("mission notices still owed", "err", err)
		return
	}
	if len(ids) > 0 {
		m.r.log.Info("sending mission notices a restart left undelivered", "count", len(ids))
	}
	for _, id := range ids {
		m.missionFinished(id)
	}
}

// runHeld tells a run's conversation that a start held it for a person
// instead of resuming it. A plain notice: no Commander reply, no cost; the
// person decides.
func (m *ChatManager) runHeld(run core.Run, reason string) {
	if run.MissionID == "" {
		return // started from the runs page: the run page shows the reason
	}
	m.r.wg.Add(1)
	go func() {
		defer m.r.wg.Done()
		ctx, cancel := context.WithTimeout(m.r.baseCtx, 30*time.Second)
		defer cancel()
		ms, err := m.st.GetMission(ctx, run.MissionID)
		if err != nil || ms.ConversationID == "" {
			return
		}
		who := run.TeamName
		if who == "" {
			who = "单个智能体"
		}
		text := fmt.Sprintf("【平台通知】服务重启时，「%s」在做的任务「%s」被中断了，现在已暂停，等你确认后再继续（run_id %s）。\n原因：%s\n要继续，在任务页点「接着做」，或者跟主智能体说一声。",
			who, taskTitle(ms), run.ID, strings.TrimPrefix(reason, restartHoldPrefix+"："))
		if err := m.PostNotice(ctx, ms.ConversationID, text); err != nil {
			m.r.log.Warn("held-run notice", "run", run.ID, "err", err)
		}
	}()
}

// outcomeLine is how a run ended, followed by what the platform's acceptance
// check found, so "handed in a report" is never read as "done well".
func outcomeLine(r core.Run) string {
	line := runOutcome[r.Status]
	rp := r.Report
	if rp == nil {
		return line
	}
	if len(rp.Criteria) == 0 {
		return line + "（没有设验收标准，平台无从核对）"
	}
	n := map[string]int{}
	for _, c := range rp.Criteria {
		n[c.Status]++
	}
	// Short labels of their own: the per-criterion lines below use
	// criterionLabel, and the chat counts those lines.
	short := []struct{ status, label string }{
		{core.CriterionMet, "达到"}, {core.CriterionClaimed, "只是声称"},
		{core.CriterionUnmet, "没达到"}, {core.CriterionUnanswered, "报告没回应"},
	}
	var parts []string
	for _, s := range short {
		if n[s.status] > 0 {
			parts = append(parts, fmt.Sprintf("%s %d", s.label, n[s.status]))
		}
	}
	return fmt.Sprintf("%s（平台核对验收 %d 条：%s）", line, len(rp.Criteria), strings.Join(parts, "，"))
}

// steerLines says whether each steer_run guidance reached the leader.
func steerLines(ss []core.Steer) []string {
	if len(ss) == 0 {
		return nil
	}
	read := 0
	for _, s := range ss {
		if s.ReadAt != nil {
			read++
		}
	}
	out := []string{fmt.Sprintf("主智能体中途的调整要求 %d 条，队长收到 %d 条（平台记录；收到不等于照做，要对照报告和验收）：", len(ss), read)}
	for _, s := range ss {
		state := "队长没收到（任务结束前一直没取消息）"
		if s.ReadAt != nil {
			state = "队长 " + s.ReadAt.Local().Format("15:04") + " 收到"
		}
		out = append(out, fmt.Sprintf("  %s：%s", state, clipLine(strings.TrimPrefix(s.Text, "【主智能体调整要求】"), 160)))
	}
	return out
}

// heardEnd notes that the Commander has the results of a mission whose runs
// have all ended.
func (m *ChatManager) heardEnd(ctx context.Context, missionID string) {
	runs, err := m.st.ListMissionRuns(ctx, missionID)
	if err != nil {
		return
	}
	for _, r := range runs {
		if r.Status == core.RunRunning {
			return
		}
	}
	m.heard.Store(missionID, time.Now())
}

// driftQuiet is how long one run must stay quiet after a course check: a team
// that keeps marking things blocked must not flood the conversation.
const driftQuiet = 8 * time.Minute

// driftArrived tells the conversation that a run's milestone looks like a
// problem, so the Commander can look for a drifting course and steer early.
func (m *ChatManager) driftArrived(runID string, ms core.Milestone) {
	if v, ok := m.drifts.Load(runID); ok && time.Since(v.(time.Time)) < driftQuiet {
		return
	}
	m.drifts.Store(runID, time.Now())
	m.r.wg.Add(1)
	go func() {
		defer m.r.wg.Done()
		ctx, cancel := context.WithTimeout(m.r.baseCtx, 8*time.Minute)
		defer cancel()
		if err := m.notifyDrift(ctx, runID, ms); err != nil && m.r.baseCtx.Err() == nil {
			m.r.log.Warn("drift notice", "run", runID, "err", err)
		}
	}()
}

func (m *ChatManager) notifyDrift(ctx context.Context, runID string, ms core.Milestone) error {
	run, err := m.st.GetRun(ctx, runID)
	if err != nil || run.Status != core.RunRunning {
		return err
	}
	msn, err := m.st.GetMission(ctx, run.MissionID)
	if err != nil || msn.ConversationID == "" {
		return err
	}
	who := run.TeamName
	if who == "" {
		who = "单个智能体"
	}
	title := strings.TrimSpace(ms.Title)
	title = strings.TrimPrefix(title, ms.ID+"：")
	title = strings.TrimPrefix(title, ms.ID+":")
	var line string
	if ms.Status == core.MilestoneBlocked {
		line = fmt.Sprintf("里程碑 %s「%s」报告受阻", ms.ID, clipLine(title, 60))
		if c := strings.TrimSpace(ms.Comment); c != "" {
			line += "：" + clipLine(c, 200)
		}
	} else {
		line = fmt.Sprintf("里程碑 %s「%s」标为完成，但没有可核实的笔记作为证据", ms.ID, clipLine(title, 60))
	}
	var b strings.Builder
	fmt.Fprintf(&b, "【平台通知】任务「%s」里，「%s」的进度有个信号，看一眼是不是路线偏了：\n- %s\n",
		taskTitle(msn), who, line)
	b.WriteString("\n要看清楚可以用 get_whiteboard（白板条目和队长的审核）或 get_run（里程碑、证据进度）。")
	b.WriteString("确实偏了就用 steer_run 把方向讲清楚：它会先请用户确认，除非用户已经要求过。")
	b.WriteString("没有值得纠的就别打扰用户，一句话说在跟进即可；不要长篇复述白板内容。")

	// The Commander may be answering the user right now: send queues the
	// signal behind that reply instead of dropping it.
	conv, _, err := m.st.GetConversation(ctx, msn.ConversationID)
	if err != nil {
		return err
	}
	return m.send(ctx, msn.ConversationID, conv.CreatedBy, "", b.String(), true, nil)
}

func (m *ChatManager) notifyMission(ctx context.Context, missionID string) error {
	// The Commander waited for these results itself and already has them.
	if at, ok := m.heard.LoadAndDelete(missionID); ok && time.Since(at.(time.Time)) < 2*time.Minute {
		m.markNotified(missionID)
		return nil
	}
	ms, err := m.st.GetMission(ctx, missionID)
	if err != nil {
		return err
	}
	if ms.ConversationID == "" {
		m.markNotified(missionID) // dispatched from no conversation: nobody to tell
		return nil
	}
	runs, err := m.st.ListMissionRuns(ctx, missionID)
	if err != nil {
		return err
	}
	if len(runs) == 0 {
		m.markNotified(missionID)
		return nil
	}
	stopped := 0
	var b strings.Builder
	fmt.Fprintf(&b, "【平台通知】你派出的任务「%s」已经结束：\n", taskTitle(ms))
	for _, r := range runs {
		who := r.TeamName
		if who == "" {
			who = "单个智能体"
		}
		if r.Stage != "" {
			who += "（" + r.Stage + "）"
		}
		line := fmt.Sprintf("- %s：%s", who, outcomeLine(r))
		if r.Status == core.RunCancelled {
			stopped++
		}
		if r.Status != core.RunSucceeded && r.Error != "" {
			line += "。原因：" + clipLine(r.Error, 200)
		}
		fmt.Fprintf(&b, "%s（run_id %s）\n", line, r.ID)
		if rp := r.Report; rp != nil {
			if rp.Summary != "" {
				fmt.Fprintf(&b, "  报告摘要：%s\n", clipLine(rp.Summary, 600))
			}
			// How the findings are known, as the platform checked them:
			// a reader must not take an inference for something seen.
			if l := findingTally(rp.Findings); l != "" {
				fmt.Fprintf(&b, "  %s（平台核对）\n", l)
			}
			if n := len(rp.NextSteps); n > 0 {
				fmt.Fprintf(&b, "  需要你决定 %d 件事：\n", n)
				for _, l := range nextStepLines(rp.NextSteps) {
					b.WriteString("  - " + clipLine(l, 240) + "\n")
				}
			}
			if len(rp.Blockers) > 0 {
				b.WriteString("  队员报告过的阻碍（平台记录）：\n")
				for _, l := range strings.Split(strings.TrimSpace(blockerSummary(rp.Blockers)), "\n") {
					b.WriteString("  " + l + "\n")
				}
			}
			if len(rp.Criteria) > 0 {
				b.WriteString("  验收标准（平台核对）：\n")
				for _, l := range strings.Split(strings.TrimSpace(criteriaSummary(rp.Criteria)), "\n") {
					b.WriteString("  " + l + "\n")
				}
			}
			for _, l := range steerLines(rp.Steers) {
				b.WriteString("  " + l + "\n")
			}
			for i, q := range rp.OpenQuestions {
				if i == 6 {
					fmt.Fprintf(&b, "  ……还有 %d 条没核实或没完成的事项\n", len(rp.OpenQuestions)-i)
					break
				}
				fmt.Fprintf(&b, "  没核实 / 没完成：%s\n", clipLine(q, 240))
			}
		}
	}
	if stopped == len(runs) {
		m.markNotified(missionID) // everything was stopped on purpose: nothing to report
		return nil
	}
	b.WriteString("\n请用一两句话告诉用户结果。有失败的，说明原因和你建议的下一步；除非用户之前明确要求过，不要自己重新派发。需要细节可以用 get_run 或 list_run_files。" +
		"报告里列出的没核实、没完成的事项要如实告诉用户；程序、网页、游戏这类成果，报告没说实际运行检查过的，不要说已经修好，要说改了但还没验证。" +
		"推断的发现要说是推断，不要说成已经确认；报告列了需要决定的事，把选项和代价原样告诉用户，由用户选，不要替用户选。")
	conv, _, err := m.st.GetConversation(ctx, ms.ConversationID)
	if err != nil {
		return err
	}
	// The run ends just before the Commander's own wait returns: give that a
	// moment, then look again.
	time.Sleep(noticeDelay)
	if at, ok := m.heard.LoadAndDelete(missionID); ok && time.Since(at.(time.Time)) < 2*time.Minute {
		m.markNotified(missionID)
		return nil
	}
	// A Commander in the middle of a reply is answering something else: send
	// queues this notice behind that reply. It counts as delivered only when
	// it enters the chat log; until then a restart sends it again.
	err = m.sendWith(ctx, conv.ID, conv.CreatedBy, "", b.String(), true, nil, func() { m.markNotified(missionID) })
	if err == ErrNoCommanderModel {
		// Not silent: the notice stays owed and is sent again at the next start.
		m.r.log.Warn("mission notice not sent: the conversation has no Commander model", "mission", missionID, "conversation", conv.ID)
		return nil
	}
	return err
}
