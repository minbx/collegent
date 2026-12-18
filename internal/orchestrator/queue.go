package orchestrator

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/minbx/collegent/internal/core"
)

// unfinishedWork stops the first final report sent while members still have
// tasks in progress or queued and the platform's time limit is not near: the
// report ends the run and their work with it. Run 01a250a5…ad4e: the leader
// ended a mission without a time limit with 29 tasks still out. Sent again,
// the report goes through.
func (t *teamRun) unfinishedWork() string {
	busy, queued := 0, 0
	for _, m := range t.members {
		cur, waiting := m.queued()
		if cur != "" {
			busy++
		}
		queued += len(waiting)
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	// Items still waiting on the backlog count too: run 01a263e9…99d9's
	// leader meant to end with 25 workable challenges never handed out.
	ready := t.readyItems()
	if busy+queued+ready == 0 || t.endWarned {
		return ""
	}
	rs := t.rs
	if rs.timeout > 0 && !rs.launched.IsZero() && time.Since(rs.launched) > rs.timeout-deadlineMargin(rs.timeout) {
		return "" // the platform's limit is close: hand in now
	}
	t.endWarned = true
	backlog := ""
	if ready > 0 {
		backlog = fmt.Sprintf("，待办清单上还有 %d 个没人做过或可以再试的条目（空闲的队员会自动领走；确实不做的用 backlog_update 撤下并写明原因）", ready)
	}
	return fmt.Sprintf("还没交：%d 个队员的任务正在进行，另有 %d 个任务在排队%s。提交报告会结束整个执行，这些任务的结果都会丢掉。"+
		"任务没有要求现在结束的话，先用 wait_for_messages 等它们交回，或者用 withdraw_tasks 撤回不再需要的排队任务（list_queue 看队列）。"+
		"确定现在就结束，再调用一次 submit_report。", busy, queued, backlog)
}

// allMet says every acceptance criterion was answered as met on evidence the
// platform checked. Then the report goes through with work still out: in the
// range comparison (m1, m7, m11) the answer was in hand and checked while the
// leader waited 1–2.5 minutes for a member to finish a task it no longer
// needed, since a leader cannot stop a task already started and the first
// report would have been sent back.
func allMet(cs []core.CriterionResult) bool {
	if len(cs) == 0 {
		return false
	}
	for _, c := range cs {
		if c.Status != core.CriterionMet {
			return false
		}
	}
	return true
}

// workOut describes, for the leader's receipt, the members' work the report
// stops: tasks in progress and queued. Empty when there is none.
func (t *teamRun) workOut() string {
	busy, queued := 0, 0
	for _, m := range t.members {
		cur, waiting := m.queued()
		if cur != "" {
			busy++
		}
		queued += len(waiting)
	}
	if busy+queued == 0 {
		return ""
	}
	return fmt.Sprintf("验收标准都已有核实过的证据，进行中的 %d 个任务和排队的 %d 个任务随报告一起结束。", busy, queued)
}

type withdrawInput struct {
	TaskIDs []string `json:"task_ids" jsonschema:"required" jsonschema_description:"Ids of queued tasks to take back, e.g. [\"t12\", \"t15\"]"`
}

// queueText is what list_queue shows the leader.
func (t *teamRun) queueText() string {
	var b strings.Builder
	for _, m := range t.members {
		cur, waiting := m.queued()
		fmt.Fprintf(&b, "%s：", m.name)
		if cur == "" {
			b.WriteString("空闲")
		} else {
			b.WriteString("进行中「" + clipLine(cur, 60) + "」")
		}
		fmt.Fprintf(&b, "，排队 %d 个\n", len(waiting))
		for _, q := range waiting {
			fmt.Fprintf(&b, "  %s %s\n", q.TaskID, clipLine(q.Text, 80))
		}
	}
	return strings.TrimRight(b.String(), "\n")
}

// withdrawTasks takes queued tasks back from their members and returns their
// text for the leader to assign again.
func (t *teamRun) withdrawTasks(ids []string) (string, error) {
	if len(ids) == 0 {
		return "", errors.New("task_ids is empty; list_queue shows the queued tasks")
	}
	var b strings.Builder
	var missing []string
	for _, id := range ids {
		id = strings.TrimSpace(id)
		found := false
		for _, m := range t.members {
			q, ok := m.withdraw(id)
			if !ok {
				continue
			}
			found = true
			t.mu.Lock()
			t.pending-- // it will never report back
			t.mu.Unlock()
			t.rs.emit(t.leader.info.ID, 0, core.EvMessageSent, core.MessageSentPayload{
				From: t.leader.info.ID, To: m.id, Kind: core.MsgSystem, Text: "（队长撤回了排队中的任务 " + id + "）",
			})
			fmt.Fprintf(&b, "已从 %s 撤回 %s，原文：\n%s\n\n", m.name, id, q.Text)
			break
		}
		if !found {
			missing = append(missing, id)
		}
	}
	if len(missing) > 0 {
		fmt.Fprintf(&b, "没有撤回（不在任何人的队列里：已经开始、已完成或编号不对）：%s", strings.Join(missing, "、"))
	}
	return strings.TrimSpace(b.String()), nil
}
