package orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/tools"
)

// The backlog takes handing out work off the leader's turn. Every assignment
// used to pass through the leader's conversation, so the team stopped when
// the leader did: run 01a263e9…99d9 had five of six members idle for 40
// minutes with 25 workable challenges left while the leader waited on the
// last one; run 01a253bd…bd4d had half the members idle for the second half
// while the leader answered the user's questions. Now the leader lists the
// work once and the platform gives the next ready item to each member the
// moment it is free (work stealing: Blumofe & Leiserson 1999; pull with one
// item in progress per member: Hopp & Spearman 2004). The leader orders the
// list, unblocks items and reads one short result per attempt.

// maxItemAttempts: after this many attempts without a result an item is
// blocked for the leader to decide on (Magentic-One replans after repeated
// stalls) instead of going round again.
const maxItemAttempts = 2

// pullKind wakes an idle member to look at the backlog; it is never shown.
const pullKind core.MessageKind = "pull"

// Limits of an item result, so a handover stays a handover: reports asked
// for in 300 characters came back at 2 700-3 500 (runs 01a252be, 01a263e9).
const (
	itemResultRunes = 400
	itemTriedItems  = 6
	itemTriedRunes  = 200
	itemNextRunes   = 300
	itemFilesMax    = 10
)

type backlogAddInput struct {
	Items []backlogNewItem `json:"items" jsonschema:"required" jsonschema_description:"The work items to add, each one self-contained (one challenge, one question, one file to check)"`
}

type backlogNewItem struct {
	Title     string   `json:"title" jsonschema:"required" jsonschema_description:"Short name, e.g. the challenge's id and name"`
	Task      string   `json:"task" jsonschema:"required" jsonschema_description:"Self-contained instructions: the goal, where the material is, what counts as done, the rules that apply"`
	Category  string   `json:"category,omitempty" jsonschema_description:"Kind of work (e.g. crypto, OSINT): a member whose name or role mentions it is preferred"`
	Goal      string   `json:"goal,omitempty" jsonschema_description:"Items that attack the same target from different angles share a goal (a short name, e.g. \"入侵调查\"): a breakthrough on one is pushed to whoever works on the others"`
	Priority  int      `json:"priority,omitempty" jsonschema_description:"1-5, higher first (default 3)"`
	TimeLimit int      `json:"time_limit_minutes,omitempty" jsonschema_description:"Minutes one attempt is worth (at least 2); when it is up the member hands back where it got"`
	Prefer    []string `json:"prefer,omitempty" jsonschema_description:"Members best suited (names); the item goes to one of them when they are free, otherwise to whoever is free"`
}

type backlogUpdateInput struct {
	IDs      []string `json:"ids" jsonschema:"required" jsonschema_description:"Items to change, e.g. [\"b3\", \"b7\"]"`
	State    string   `json:"state,omitempty" jsonschema:"enum=ready,enum=blocked,enum=done,enum=dropped" jsonschema_description:"ready puts it back on the list (also after it was blocked), blocked or dropped takes it off with a reason, done closes it"`
	Priority int      `json:"priority,omitempty" jsonschema_description:"New priority 1-5"`
	Note     string   `json:"note,omitempty" jsonschema_description:"For the next attempt: a new lead, a correction, what to try instead; or the reason it is blocked or dropped"`
}

type backlogListInput struct {
	State string `json:"state,omitempty" jsonschema:"enum=ready,enum=active,enum=blocked,enum=done,enum=dropped" jsonschema_description:"Only items in this state (default: all)"`
}

type itemResultInput struct {
	Outcome string   `json:"outcome" jsonschema:"required,enum=done,enum=partial,enum=stuck,enum=blocked" jsonschema_description:"done: the goal is met; partial: real progress, more to do; stuck: no way forward found; blocked: cannot go on without something outside your reach (say what)"`
	Result  string   `json:"result" jsonschema:"required" jsonschema_description:"What you found or did and the outcome as checked (e.g. what was submitted and what the range said). At most 400 characters"`
	Tried   []string `json:"tried,omitempty" jsonschema_description:"Approaches that did not work, one per item (at most 6, 200 characters each), so the next attempt does not walk them again"`
	Next    string   `json:"next,omitempty" jsonschema_description:"The most promising next step for whoever goes on. At most 300 characters"`
	Files   []string `json:"files,omitempty" jsonschema_description:"Files with the work (/nas/…), at most 10"`
}

// backlogTools are the leader's tools for the backlog.
func (t *teamRun) backlogTools() []tools.Tool {
	return []tools.Tool{
		tools.NewFunc("backlog_add",
			"Put work items on the team's backlog. The platform gives the next ready item to each member as soon as it is free — "+
				"highest priority first, a matching member preferred, on a clean conversation with the item's time limit and the earlier attempts' results attached — "+
				"so nobody waits for you to assign. Use it for a list of independent pieces of work (e.g. every challenge after the first survey); "+
				"use assign_task for a one-off task meant for one member. Each attempt comes back to you as a short result.",
			func(_ context.Context, _ tools.Env, in backlogAddInput) (string, error) {
				return t.backlogAdd(in)
			}),
		tools.NewFunc("backlog_list",
			"Show the backlog: each item's state (ready, active with whom, blocked and why, done, dropped), priority and attempts.",
			func(_ context.Context, _ tools.Env, in backlogListInput) (string, error) {
				return t.backlogText(core.BacklogState(in.State)), nil
			}),
		tools.NewFunc("backlog_update",
			"Change backlog items: reorder them (priority), put a blocked one back (state=ready, with a note on what to try), block, drop or close them. "+
				"A note is shown to whoever takes the item next. An item a member is working on keeps going; only its priority and notes change.",
			func(_ context.Context, _ tools.Env, in backlogUpdateInput) (string, error) {
				return t.backlogUpdate(in)
			}),
	}
}

// itemResultTool is the member's way to hand an item back.
func (t *teamRun) itemResultTool(agentID string) tools.Tool {
	return tools.NewFunc("item_result",
		"Hand back the backlog item you are working on, in fixed fields: call it when the goal is met, when you are stuck or blocked, or when the time is up. "+
			"Put the details in files on the NAS, not here. Then end your turn with a sentence or two.",
		func(_ context.Context, _ tools.Env, in itemResultInput) (string, error) {
			return t.itemResult(agentID, in)
		})
}

func clampPriority(p int) int {
	switch {
	case p <= 0:
		return 3
	case p > 5:
		return 5
	}
	return p
}

func (t *teamRun) backlogAdd(in backlogAddInput) (string, error) {
	if t.needsOwnAcceptance() {
		return "", errors.New("这个任务没有验收标准：先用 set_acceptance 定下本队的完成标准，再登记待办")
	}
	if len(in.Items) == 0 {
		return "", errors.New("items is empty")
	}
	var added []string
	t.mu.Lock()
	for i, n := range in.Items {
		title, task := strings.TrimSpace(n.Title), strings.TrimSpace(n.Task)
		if title == "" || task == "" {
			t.mu.Unlock()
			return "", fmt.Errorf("item %d: title and task must not be empty", i+1)
		}
		if n.TimeLimit < 0 || n.TimeLimit == 1 {
			t.mu.Unlock()
			return "", fmt.Errorf("item %d: time_limit_minutes must be at least 2 (or omitted)", i+1)
		}
		var prefer []string
		for _, p := range n.Prefer {
			m := t.findMember(p)
			if m == nil {
				t.mu.Unlock()
				return "", fmt.Errorf("item %d: no member named %q; members are: %s", i+1, p, strings.Join(t.memberNames(), ", "))
			}
			prefer = append(prefer, m.id)
		}
		t.itemSeq++
		it := &core.BacklogItem{ID: fmt.Sprintf("b%d", t.itemSeq), Title: title, Task: task, Category: strings.TrimSpace(n.Category), Goal: strings.TrimSpace(n.Goal),
			Priority: clampPriority(n.Priority), TimeLimit: n.TimeLimit, Prefer: prefer, State: core.BacklogReady}
		t.backlog = append(t.backlog, it)
		t.emitItem(it)
		added = append(added, it.ID)
	}
	t.mu.Unlock()
	t.kickIdle()
	return fmt.Sprintf("已登记 %d 个待办：%s。空闲的队员会马上领走；每次尝试的结果会作为汇报发给你（wait_for_messages）。backlog_list 看全部。",
		len(added), strings.Join(added, "、")), nil
}

func (t *teamRun) item(id string) *core.BacklogItem {
	id = strings.TrimSpace(id)
	for _, it := range t.backlog {
		if it.ID == id {
			return it
		}
	}
	return nil
}

func (t *teamRun) backlogUpdate(in backlogUpdateInput) (string, error) {
	if len(in.IDs) == 0 {
		return "", errors.New("ids is empty; backlog_list shows the items")
	}
	if in.Priority < 0 || in.Priority > 5 {
		return "", errors.New("priority must be 1-5")
	}
	note := strings.TrimSpace(in.Note)
	state := core.BacklogState(in.State)
	if (state == core.BacklogBlocked || state == core.BacklogDropped) && note == "" {
		return "", errors.New("say why in note when blocking or dropping an item")
	}
	var b strings.Builder
	t.mu.Lock()
	for _, id := range in.IDs {
		it := t.item(id)
		if it == nil {
			fmt.Fprintf(&b, "%s：没有这个待办\n", id)
			continue
		}
		if in.Priority > 0 {
			it.Priority = in.Priority
		}
		if note != "" && state != core.BacklogBlocked && state != core.BacklogDropped {
			it.Notes = append(it.Notes, note)
		}
		switch {
		case state == "":
		case it.State == core.BacklogActive:
			fmt.Fprintf(&b, "%s：%s 正在做，状态不变（优先级和备注已更新）\n", it.ID, t.name(it.Holder))
			t.emitItem(it)
			continue
		default:
			it.State = state
			it.Reason = ""
			if state == core.BacklogBlocked || state == core.BacklogDropped {
				it.Reason = note
			}
		}
		t.emitItem(it)
		fmt.Fprintf(&b, "%s：%s，优先级 %d\n", it.ID, stateName(it.State), it.Priority)
	}
	t.mu.Unlock()
	if state == core.BacklogReady {
		t.kickIdle()
	}
	return strings.TrimSpace(b.String()), nil
}

func stateName(s core.BacklogState) string {
	switch s {
	case core.BacklogReady:
		return "待领"
	case core.BacklogActive:
		return "进行中"
	case core.BacklogBlocked:
		return "受阻"
	case core.BacklogDone:
		return "完成"
	case core.BacklogDropped:
		return "撤下"
	}
	return string(s)
}

func outcomeName(o string) string {
	switch o {
	case "done":
		return "完成"
	case "partial":
		return "有进展未完成"
	case "stuck":
		return "卡住"
	case "blocked":
		return "受阻"
	case "error":
		return "出错"
	}
	return o
}

// backlogText is what backlog_list shows.
func (t *teamRun) backlogText(only core.BacklogState) string {
	t.mu.Lock()
	defer t.mu.Unlock()
	if len(t.backlog) == 0 {
		return "待办清单是空的。用 backlog_add 登记。"
	}
	count := map[core.BacklogState]int{}
	var b strings.Builder
	for _, it := range t.backlog {
		count[it.State]++
		if only != "" && it.State != only {
			continue
		}
		fmt.Fprintf(&b, "%s [%s] P%d %s", it.ID, stateName(it.State), it.Priority, clipLine(it.Title, 60))
		if it.State == core.BacklogActive {
			b.WriteString("（" + t.name(it.Holder) + "）")
		}
		if n := len(it.Attempts); n > 0 {
			last := it.Attempts[n-1]
			fmt.Fprintf(&b, " · 已试 %d 次，上次 %s %s", n, t.name(last.Member), outcomeName(last.Outcome))
		}
		if it.Reason != "" {
			b.WriteString(" · " + clipLine(it.Reason, 80))
		}
		b.WriteString("\n")
	}
	fmt.Fprintf(&b, "合计：待领 %d，进行中 %d，受阻 %d，完成 %d，撤下 %d",
		count[core.BacklogReady], count[core.BacklogActive], count[core.BacklogBlocked], count[core.BacklogDone], count[core.BacklogDropped])
	return b.String()
}

// readyItems counts the items waiting for a member.
func (t *teamRun) readyItems() int {
	n := 0
	for _, it := range t.backlog {
		if it.State == core.BacklogReady {
			n++
		}
	}
	return n
}

// emitItem records the item as it now stands (under t.mu).
func (t *teamRun) emitItem(it *core.BacklogItem) {
	cp := *it
	cp.Prefer = slices.Clone(it.Prefer)
	cp.Notes = slices.Clone(it.Notes)
	cp.Attempts = slices.Clone(it.Attempts)
	t.rs.emit(t.leader.info.ID, 0, core.EvBacklogItem, cp)
}

// kickIdle wakes the idle members so they look at the backlog.
func (t *teamRun) kickIdle() {
	for _, m := range t.members {
		m.mu.Lock()
		idle := !m.busy && len(m.queue) == 0 && !m.pullQueued
		if idle {
			m.pullQueued = true
		}
		m.mu.Unlock()
		if !idle {
			continue
		}
		select {
		case m.inbox <- inboxMsg{Kind: pullKind}:
		default:
			m.mu.Lock()
			m.pullQueued = false
			m.mu.Unlock()
		}
	}
}

// matches says whether a member suits an item's category: the category is
// part of its name or role, or the other way round.
func matches(category, name string) bool {
	c, n := strings.ToLower(strings.TrimSpace(category)), strings.ToLower(name)
	if c == "" || n == "" {
		return false
	}
	return strings.Contains(n, c) || strings.Contains(c, strings.TrimSuffix(strings.TrimSuffix(n, "手"), "员"))
}

// pull gives an idle member the next ready item as a task; false when there
// is none, or when the leader has queued it a task of its own.
func (t *teamRun) pull(m *member) (inboxMsg, bool) {
	m.mu.Lock()
	ownWork := len(m.queue) > 0
	m.mu.Unlock()
	if ownWork {
		return inboxMsg{}, false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	var best *core.BacklogItem
	var bestKey [5]int
	for i, it := range t.backlog {
		if it.State != core.BacklogReady {
			continue
		}
		tried := 0
		for _, a := range it.Attempts {
			if a.Member == m.id {
				tried = 1 // fresh eyes first: Luchins 1942
			}
		}
		other := 0
		if len(it.Prefer) > 0 && !slices.Contains(it.Prefer, m.id) {
			other = 1
		}
		fit := 1
		if slices.Contains(it.Prefer, m.id) || matches(it.Category, m.name) {
			fit = 0
		}
		key := [5]int{tried, other, -it.Priority, fit, i}
		if best == nil || slices.Compare(key[:], bestKey[:]) < 0 {
			best, bestKey = it, key
		}
	}
	if best == nil {
		return inboxMsg{}, false
	}
	best.State, best.Holder = core.BacklogActive, m.id
	t.emitItem(best)
	t.pending++
	n := len(best.Attempts) + 1
	text := t.itemTask(best, n)
	t.rs.emit(t.leader.info.ID, 0, core.EvMessageSent, core.MessageSentPayload{
		From: "platform", To: m.id, Kind: core.MsgTask, Text: text,
	})
	return inboxMsg{From: t.leader.info.ID, FromName: t.leader.info.Name, Kind: core.MsgTask, Text: text,
		TimeLimit: best.TimeLimit, Fresh: true, TaskID: fmt.Sprintf("%s-%d", best.ID, n), ItemID: best.ID}, true
}

// itemTask is what a member gets for an item (under t.mu): the item, the
// leader's notes and the earlier attempts, failed paths marked as such.
func (t *teamRun) itemTask(it *core.BacklogItem, n int) string {
	var b strings.Builder
	fmt.Fprintf(&b, "【待办 %s：%s】第 %d 次尝试", it.ID, it.Title, n)
	if it.TimeLimit > 0 {
		fmt.Fprintf(&b, "，时限 %d 分钟", it.TimeLimit)
	}
	if it.Goal != "" {
		fmt.Fprintf(&b, "（目标：%s，队友在从别的角度攻同一个目标）", it.Goal)
	}
	b.WriteString("\n\n" + it.Task + "\n")
	if lines := t.breakthroughLines(it.Goal); lines != "" {
		b.WriteString("\n队友在这个目标上的突破（未核实的先当线索用，用上了用 note_check 确认或推翻）：\n" + lines)
	}
	if len(it.Notes) > 0 {
		b.WriteString("\n队长补充：\n")
		for _, note := range it.Notes {
			b.WriteString("- " + note + "\n")
		}
	}
	if len(it.Attempts) > 0 {
		b.WriteString("\n之前的尝试（试过且没成的路不要再走，除非你有新的理由）：\n")
		for i, a := range it.Attempts {
			fmt.Fprintf(&b, "- 第 %d 次，%s：%s。%s\n", i+1, t.name(a.Member), outcomeName(a.Outcome), a.Result)
			for _, tr := range a.Tried {
				b.WriteString("  试过没成：" + tr + "\n")
			}
			if a.Next != "" {
				b.WriteString("  建议下一步：" + a.Next + "\n")
			}
			if len(a.Files) > 0 {
				b.WriteString("  文件：" + strings.Join(a.Files, "、") + "\n")
			}
			if a.Report != "" {
				b.WriteString("  完整汇报：" + a.Report + "\n")
			}
		}
	}
	b.WriteString("\n做完、卡住、受阻或时限到时，先调用 item_result 用固定字段交回（结果、试过没成的路、下一步建议、文件），过程和细节写进 NAS；然后用一两句话结束。")
	return b.String()
}

func clipTo(s string, n int) string { return tools.ClipRunes(strings.TrimSpace(s), n) }

// itemResult records a member's result for its current item.
func (t *teamRun) itemResult(agentID string, in itemResultInput) (string, error) {
	m := t.memberByID(agentID)
	if m == nil {
		return "", errors.New("only members hand back backlog items")
	}
	m.mu.Lock()
	item := m.item
	m.mu.Unlock()
	if item == "" {
		return "", errors.New("you are not working on a backlog item; report in your final reply instead")
	}
	switch in.Outcome {
	case "done", "partial", "stuck", "blocked":
	default:
		return "", errors.New("outcome must be done, partial, stuck or blocked")
	}
	if strings.TrimSpace(in.Result) == "" {
		return "", errors.New("result must not be empty")
	}
	a := core.BacklogAttempt{Member: agentID, Outcome: in.Outcome, Result: clipTo(in.Result, itemResultRunes),
		Next: clipTo(in.Next, itemNextRunes), At: time.Now()}
	for _, s := range in.Tried {
		if s = clipTo(s, itemTriedRunes); s != "" && len(a.Tried) < itemTriedItems {
			a.Tried = append(a.Tried, s)
		}
	}
	for _, f := range in.Files {
		if f = strings.TrimSpace(f); f != "" && len(a.Files) < itemFilesMax {
			a.Files = append(a.Files, f)
		}
	}
	m.mu.Lock()
	m.itemResult = &a
	m.mu.Unlock()
	cut := ""
	if len([]rune(strings.TrimSpace(in.Result))) > itemResultRunes {
		cut = fmt.Sprintf("（结果超过 %d 字，只留了前面；细节放进 NAS 文件，在 files 里写路径）", itemResultRunes)
	}
	return "已记录" + cut + "。现在用一两句话结束这个任务。", nil
}

// finishItem closes a member's attempt at an item: records it, moves the
// item on and returns the short report the leader gets.
func (t *teamRun) finishItem(ctx context.Context, m *member, task inboxMsg, out outcome, err error, done *trail) string {
	m.mu.Lock()
	res := m.itemResult
	m.item, m.itemResult = "", nil
	m.mu.Unlock()
	var a core.BacklogAttempt
	switch {
	case res != nil:
		a = *res
	case err != nil:
		a = core.BacklogAttempt{Member: m.id, Outcome: "error", Result: clipTo(err.Error(), itemResultRunes), At: time.Now()}
	default:
		text := strings.TrimSpace(out.text)
		if out.exhausted {
			text = "达到单个任务的轮次上限，没有交回结果。"
		}
		a = core.BacklogAttempt{Member: m.id, Outcome: "stuck", Result: "（没有调用 item_result）" + clipTo(text, itemResultRunes), At: time.Now()}
	}
	if text := strings.TrimSpace(out.text); len([]rune(text)) > itemResultRunes {
		// The whole reply is kept for whoever wants it; the leader gets the fields.
		if filed := t.rs.r.fileReport(ctx, t.rs, m, task.TaskID, text); filed != text {
			a.Report = fmt.Sprintf("/nas/reports/%s-%s.md", task.TaskID, safeFileName(m.id, 0))
		}
	}
	t.mu.Lock()
	it := t.item(task.ItemID)
	if it == nil {
		t.mu.Unlock()
		return fmt.Sprintf("（%s 交回了不存在的待办 %s）", m.name, task.ItemID)
	}
	it.Attempts = append(it.Attempts, a)
	it.Holder = ""
	after := ""
	switch {
	case it.State != core.BacklogActive:
		// The leader closed or dropped it meanwhile.
	case a.Outcome == "done":
		it.State = core.BacklogDone
	case a.Outcome == "blocked":
		it.State, it.Reason = core.BacklogBlocked, a.Result
		after = "标为受阻，等你决定（backlog_update 改回 ready 并写备注，或撤下）"
	case len(it.Attempts) >= maxItemAttempts:
		it.State, it.Reason = core.BacklogBlocked, fmt.Sprintf("试了 %d 次没有结果", len(it.Attempts))
		after = fmt.Sprintf("已试 %d 次没有结果，标为受阻，等你决定（有新思路就 backlog_update 改回 ready 并写进备注，否则撤下）", len(it.Attempts))
	default:
		it.State = core.BacklogReady
		after = "放回清单，下次优先换人接手"
	}
	t.emitItem(it)
	var b strings.Builder
	fmt.Fprintf(&b, "【待办 %s「%s」· %s · 第 %d 次 · %s】", it.ID, clipLine(it.Title, 40), m.name, len(it.Attempts), outcomeName(a.Outcome))
	if after != "" {
		b.WriteString(" → " + after)
	}
	b.WriteString("\n结果：" + a.Result + "\n")
	if len(a.Tried) > 0 {
		b.WriteString("试过没成：" + strings.Join(a.Tried, "；") + "\n")
	}
	if a.Next != "" {
		b.WriteString("建议下一步：" + a.Next + "\n")
	}
	if len(a.Files) > 0 {
		b.WriteString("文件：" + strings.Join(a.Files, "、") + "\n")
	}
	if a.Report != "" {
		b.WriteString("完整汇报：" + a.Report + "\n")
	}
	left := t.readyItems()
	t.mu.Unlock()
	if done != nil {
		b.WriteString(done.brief())
	}
	fmt.Fprintf(&b, "（清单上还有 %d 个待领）", left)
	return b.String()
}

// backlogEvents reads a run's events; the store has it when it keeps events.
type backlogEvents interface {
	ListRunEvents(ctx context.Context, runID string, afterID int64, limit int) ([]core.Event, error)
}

// loadBacklog rebuilds a run's backlog from its events (the latest state of
// each item), for a resume.
func (r *Runner) loadBacklog(ctx context.Context, runID string) ([]core.BacklogItem, error) {
	st, ok := r.store.(backlogEvents)
	if !ok {
		return nil, nil
	}
	byID := map[string]int{}
	var items []core.BacklogItem
	var after int64
	for {
		evs, err := st.ListRunEvents(ctx, runID, after, 1000)
		if err != nil {
			return nil, err
		}
		for _, ev := range evs {
			after = ev.ID
			if ev.Type != core.EvBacklogItem {
				continue
			}
			var it core.BacklogItem
			if json.Unmarshal(ev.Payload, &it) != nil || it.ID == "" {
				continue
			}
			if i, ok := byID[it.ID]; ok {
				items[i] = it
			} else {
				byID[it.ID] = len(items)
				items = append(items, it)
			}
		}
		if len(evs) < 1000 {
			return items, nil
		}
	}
}

// restoreBacklog takes back a resumed run's backlog; an item that was being
// worked on when the run stopped is ready again (that attempt is lost).
func (t *teamRun) restoreBacklog(items []core.BacklogItem) {
	for _, it := range items {
		if it.State == core.BacklogActive {
			it.State, it.Holder = core.BacklogReady, ""
		}
		if k, err := strconv.Atoi(strings.TrimPrefix(it.ID, "b")); err == nil && k > t.itemSeq {
			t.itemSeq = k
		}
		t.backlog = append(t.backlog, &it)
	}
}

// brief is the receipt in one or two lines: how many commands ran and the
// plugin calls that changed something (a flag submitted and its verdict).
func (tr *trail) brief() string {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	failed := 0
	for _, c := range tr.cmds {
		if !c.OK() {
			failed++
		}
	}
	s := fmt.Sprintf("【平台回执】命令 %d 条（%d 条没成功）", len(tr.cmds), failed)
	if len(tr.plugins) == 0 {
		return s + "，没有会改变状态的插件调用。\n"
	}
	shown := tr.plugins
	if len(shown) > 5 {
		shown = shown[len(shown)-5:]
	}
	return s + "；插件调用：" + strings.Join(shown, "；") + "\n"
}
