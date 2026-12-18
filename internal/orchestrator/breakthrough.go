package orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/tools"
)

// Breakthroughs: when members attack one goal from several angles, one
// member's finding (a key, a protocol, a place) can open the others' way.
// The whiteboard alone did not carry it: its news went to the leader only,
// and in run 01a264cc…5119 members posted 291 notes but looked at the board
// 53 times in 142 tasks. A note marked as a breakthrough is now pushed at
// once to the teammates on the same goal, marked unverified — the members
// who use it are the ones able to check it (fresh eyes, their own tools) —
// and a refutation is pushed back to everyone who got it. The leader does
// not vet it first: that would make it the bottleneck again; it decides on
// changes of course and can push a finding itself (notify_members).
// Shared like MetaGPT's message pool, by subscription (here: the goal), not
// to everyone, so as not to flood contexts.

const (
	pushWindow            = 10 * time.Minute
	pushPerWindow         = 3 // per member and window; the rest waits for the next one, merged
	leaderNotifyPerWindow = 10
	breakthroughRunes     = 120
	notifyRunes           = 300
	breakthroughTag       = "突破"
)

// sharingOn says whether breakthroughs are shared in this run.
func (t *teamRun) sharingOn() bool {
	s := t.rs.kit.Snapshot
	return s == nil || !s.Settings.NoBreakthroughPush
}

type noteCheckInput struct {
	Note     string   `json:"note" jsonschema:"required" jsonschema_description:"Reference of the breakthrough note (e.g. n12)"`
	Result   string   `json:"result" jsonschema:"required,enum=confirmed,enum=refuted" jsonschema_description:"confirmed: you used it and it held; refuted: it does not hold"`
	Reason   string   `json:"reason" jsonschema:"required" jsonschema_description:"What you did with it and what happened, in one or two sentences"`
	Evidence []string `json:"evidence,omitempty" jsonschema_description:"A command number (c123), /nas/ file or note that shows it, one per item"`
}

type notifyInput struct {
	Members []string `json:"members" jsonschema:"required" jsonschema_description:"Member names to tell"`
	Text    string   `json:"text" jsonschema:"required" jsonschema_description:"What they should know now, at most 300 characters (cite the note, e.g. n12)"`
}

func (t *teamRun) breakthroughMemberTools(agentID string) []tools.Tool {
	if !t.sharingOn() {
		return nil
	}
	return []tools.Tool{tools.NewFunc("note_check",
		"Say whether a teammate's breakthrough held when you used it (confirmed) or does not hold (refuted, with what shows it). "+
			"A refutation is sent to everyone who got the breakthrough, so they stop building on it.",
		func(ctx context.Context, _ tools.Env, in noteCheckInput) (string, error) {
			return t.checkBreakthrough(ctx, agentID, in)
		})}
}

func (t *teamRun) breakthroughLeaderTools() []tools.Tool {
	if !t.sharingOn() {
		return nil
	}
	return []tools.Tool{tools.NewFunc("notify_members",
		"Tell members something now, while they work (it reaches them after their next tool call): a finding that changes their approach, a correction. "+
			"Breakthroughs members mark are pushed by the platform already; use this for what they did not mark, or to bring one to someone on another goal.",
		func(_ context.Context, _ tools.Env, in notifyInput) (string, error) {
			return t.notifyMembers(in)
		})}
}

// goalLocked is the goal of the item an agent is working on (under t.mu).
func (t *teamRun) goalLocked(agentID string) string {
	m := t.memberByID(agentID)
	if m == nil {
		return ""
	}
	m.mu.Lock()
	id := m.item
	m.mu.Unlock()
	if it := t.item(id); it != nil {
		return it.Goal
	}
	return ""
}

// recipientsLocked: the members working on the same goal now; without a goal,
// every member at work (under t.mu).
func (t *teamRun) recipientsLocked(author, goal string) []*member {
	var out []*member
	for _, m := range t.members {
		if m.id == author {
			continue
		}
		m.mu.Lock()
		busy, item := m.busy, m.item
		m.mu.Unlock()
		if !busy {
			continue
		}
		if goal != "" {
			it := t.item(item)
			if it == nil || it.Goal != goal {
				continue
			}
		}
		out = append(out, m)
	}
	return out
}

// push hands a member a line now, within its share of pushes; over it, the
// line waits and goes with the next one. limit=false always sends.
func (t *teamRun) push(m *member, text string, limit bool) {
	now := time.Now()
	m.mu.Lock()
	keep := m.pushTimes[:0]
	for _, at := range m.pushTimes {
		if now.Sub(at) < pushWindow {
			keep = append(keep, at)
		}
	}
	m.pushTimes = keep
	if limit && len(m.pushTimes) >= pushPerWindow {
		m.pushPending = append(m.pushPending, clipLine(text, breakthroughRunes+40))
		m.mu.Unlock()
		return
	}
	m.pushTimes = append(m.pushTimes, now)
	if len(m.pushPending) > 0 {
		text += "\n（之前没来得及送的：" + strings.Join(m.pushPending, "；") + "）"
		m.pushPending = nil
	}
	m.mu.Unlock()
	t.rs.emit("", 0, core.EvMessageSent, core.MessageSentPayload{From: "platform", To: m.id, Kind: core.MsgSystem, Text: text})
	m.deliver(inboxMsg{From: "platform", FromName: "平台", Kind: core.MsgMessage, Text: text}, func() bool { return false })
}

// shareBreakthrough records a breakthrough note and pushes it to the
// teammates on the same goal.
func (t *teamRun) shareBreakthrough(note core.Note) {
	t.mu.Lock()
	goal := t.goalLocked(note.Author)
	b := &core.Breakthrough{NoteID: note.ID, Ref: note.Ref, Author: note.Author, Goal: goal,
		Summary: clipLine(note.Content, breakthroughRunes), Status: "unverified", At: time.Now()}
	t.breakthroughs = append(t.breakthroughs, b)
	recips := t.recipientsLocked(note.Author, goal)
	t.mu.Unlock()
	basis := strings.Join(slices.Concat(note.Commands, note.Files, note.SourceIDs), "、")
	text := fmt.Sprintf("【队友突破·未核实】%s（%s）：%s。依据：%s。先当线索用；用上了用 note_check 确认或推翻，note_list 看全文。",
		note.Ref, t.name(note.Author), b.Summary, basis)
	var to []string
	for _, m := range recips {
		t.push(m, text, true)
		to = append(to, m.id)
	}
	t.mu.Lock()
	b.Recipients = to
	t.noteNews = append(t.noteNews, fmt.Sprintf("%s 标为突破，已推给 %d 名同目标的队员", note.Ref, len(to)))
	t.emitBreakthrough(b)
	t.mu.Unlock()
	t.nudgeLeader(false)
}

func (t *teamRun) breakthroughByRef(ref string) *core.Breakthrough {
	ref = strings.TrimSpace(ref)
	for _, b := range t.breakthroughs {
		if b.Ref == ref {
			return b
		}
	}
	return nil
}

func (t *teamRun) emitBreakthrough(b *core.Breakthrough) {
	cp := *b
	cp.Recipients = slices.Clone(b.Recipients)
	cp.Checks = slices.Clone(b.Checks)
	t.rs.emit(b.Author, 0, core.EvBreakthrough, cp)
}

func (t *teamRun) checkBreakthrough(ctx context.Context, agentID string, in noteCheckInput) (string, error) {
	reason := clipLine(in.Reason, 300)
	if reason == "" {
		return "", errors.New("reason must not be empty")
	}
	if in.Result != "confirmed" && in.Result != "refuted" {
		return "", errors.New("result must be confirmed or refuted")
	}
	t.mu.Lock()
	b := t.breakthroughByRef(in.Note)
	t.mu.Unlock()
	if b == nil {
		return "", fmt.Errorf("%s is not a breakthrough; note_check is for notes marked as one", in.Note)
	}
	if b.Author == agentID {
		return "", errors.New("you posted this breakthrough; a teammate who uses it checks it")
	}
	var nas map[string]bool
	chk, err := t.checkRefs(ctx, in.Evidence, &nas, false)
	if err != nil {
		return "", err
	}
	if len(chk.problems) > 0 {
		return "", fmt.Errorf("evidence that does not check out: %s", strings.Join(chk.problems, "; "))
	}
	evidence := slices.Concat(chk.commands, chk.files, chk.sources, chk.notes)
	t.mu.Lock()
	b.Checks = append(b.Checks, core.BreakthroughCheck{By: agentID, Result: in.Result, Reason: reason, Evidence: evidence, At: time.Now()})
	was := b.Status
	switch {
	case in.Result == "refuted":
		b.Status = "refuted"
	case b.Status == "unverified":
		b.Status = "confirmed"
	}
	recips := slices.Clone(b.Recipients)
	t.emitBreakthrough(b)
	if in.Result == "refuted" {
		t.noteNews = append(t.noteNews, fmt.Sprintf("突破 %s 被 %s 推翻：%s", b.Ref, t.name(agentID), reason))
	} else if was == "unverified" {
		t.noteNews = append(t.noteNews, fmt.Sprintf("突破 %s 被 %s 用上并确认", b.Ref, t.name(agentID)))
	}
	t.mu.Unlock()
	if in.Result != "refuted" {
		return "已记录：确认。", nil
	}
	// On the board too, so nobody reading it later takes it as fact.
	if n, err := t.rs.r.store.ReviewNote(ctx, t.rs.id, b.NoteID, core.NoteDisputed, fmt.Sprintf("%s 推翻：%s", t.name(agentID), reason), agentID); err == nil {
		t.mu.Lock()
		t.notes[n.ID] = n
		t.mu.Unlock()
		t.rs.emit(agentID, 0, core.EvNoteReviewed, core.NoteReviewedPayload{Note: n})
	}
	if was == "refuted" {
		return "已记录：推翻（它之前已经被推翻过，撤回通知已发过）。", nil
	}
	text := fmt.Sprintf("【撤回】突破 %s 被 %s 推翻：%s。别再按它做。", b.Ref, t.name(agentID), reason)
	n := 0
	for _, id := range append(recips, b.Author) {
		if id == agentID {
			continue
		}
		if m := t.memberByID(id); m != nil {
			t.push(m, text, false)
			n++
		}
	}
	return fmt.Sprintf("已记录：推翻，撤回通知已发给收到过它的 %d 人。", n), nil
}

func (t *teamRun) notifyMembers(in notifyInput) (string, error) {
	text := strings.TrimSpace(in.Text)
	if text == "" {
		return "", errors.New("text must not be empty")
	}
	if len([]rune(text)) > notifyRunes {
		return "", fmt.Errorf("text is longer than %d characters; put details on the whiteboard and cite the note", notifyRunes)
	}
	var to []*member
	for _, name := range in.Members {
		m := t.findMember(name)
		if m == nil {
			return "", fmt.Errorf("no member named %q; members are: %s", name, strings.Join(t.memberNames(), ", "))
		}
		to = append(to, m)
	}
	if len(to) == 0 {
		return "", errors.New("members is empty")
	}
	now := time.Now()
	t.mu.Lock()
	keep := t.leaderPushes[:0]
	for _, at := range t.leaderPushes {
		if now.Sub(at) < pushWindow {
			keep = append(keep, at)
		}
	}
	t.leaderPushes = keep
	if len(t.leaderPushes)+len(to) > leaderNotifyPerWindow {
		t.mu.Unlock()
		return "", fmt.Errorf("at most %d notices per %d minutes; members also see the whiteboard and the backlog's handovers", leaderNotifyPerWindow, int(pushWindow.Minutes()))
	}
	for range to {
		t.leaderPushes = append(t.leaderPushes, now)
	}
	t.mu.Unlock()
	for _, m := range to {
		t.push(m, "【"+t.leader.info.Name+"】"+text, false)
	}
	return fmt.Sprintf("已发给 %d 人，他们下一次调用工具后就会看到。", len(to)), nil
}

// breakthroughLines lists a goal's breakthroughs for an item's handover
// (under t.mu).
func (t *teamRun) breakthroughLines(goal string) string {
	if goal == "" {
		return ""
	}
	var b strings.Builder
	for _, x := range t.breakthroughs {
		if x.Goal != goal {
			continue
		}
		switch x.Status {
		case "refuted":
			fmt.Fprintf(&b, "- %s 已被推翻，别用：%s\n", x.Ref, x.Summary)
		case "confirmed":
			fmt.Fprintf(&b, "- %s（%s，已被队友用上并确认）：%s\n", x.Ref, t.name(x.Author), x.Summary)
		default:
			fmt.Fprintf(&b, "- %s（%s，未核实）：%s\n", x.Ref, t.name(x.Author), x.Summary)
		}
	}
	return b.String()
}

// breakthroughView adds a note's breakthrough state to note_list (under t.mu).
func (t *teamRun) breakthroughView(v map[string]any, noteID string) {
	for _, x := range t.breakthroughs {
		if x.NoteID != noteID {
			continue
		}
		bt := map[string]any{"status": x.Status, "pushed_to": len(x.Recipients)}
		if len(x.Checks) > 0 {
			var cs []string
			for _, c := range x.Checks {
				cs = append(cs, fmt.Sprintf("%s %s：%s", t.name(c.By), c.Result, c.Reason))
			}
			bt["checks"] = cs
		}
		v["breakthrough"] = bt
		return
	}
}

// loadBreakthroughs rebuilds a run's breakthroughs from its events, for a resume.
func (r *Runner) loadBreakthroughs(ctx context.Context, runID string) ([]core.Breakthrough, error) {
	st, ok := r.store.(backlogEvents)
	if !ok {
		return nil, nil
	}
	byID := map[string]int{}
	var out []core.Breakthrough
	var after int64
	for {
		evs, err := st.ListRunEvents(ctx, runID, after, 1000)
		if err != nil {
			return nil, err
		}
		for _, ev := range evs {
			after = ev.ID
			if ev.Type != core.EvBreakthrough {
				continue
			}
			var b core.Breakthrough
			if json.Unmarshal(ev.Payload, &b) != nil || b.NoteID == "" {
				continue
			}
			if i, ok := byID[b.NoteID]; ok {
				out[i] = b
			} else {
				byID[b.NoteID] = len(out)
				out = append(out, b)
			}
		}
		if len(evs) < 1000 {
			return out, nil
		}
	}
}

// breakthroughLine tells members (and the leader) how sharing works, when it is on.
func breakthroughLine(on, leader bool) string {
	switch {
	case !on:
		return ""
	case leader:
		return "\n- 队员标为突破（breakthrough）的白板条目，平台会立刻推给做同一目标（待办的 goal）的队员，标「未核实」，由用上的人确认或推翻；你不用先审。需要改方向时调整待办；要把一条发现告诉没收到的人，用 notify_members。登记从几个角度攻同一目标的待办时，给它们同一个 goal。"
	}
	return "\n- 发现能改变队友做法的东西（密钥、密码、协议或格式、确定的地点、关键入口），用 note_add 贴出并设 breakthrough=true，必须附平台能核对的证据：平台会立刻推给在同一目标上的队友。收到队友的突破先当线索用；用上之后用 note_check 说它成立还是不成立。"
}
