package orchestrator

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/tools"
)

// A leader can stop and ask the Commander that dispatched its mission —
// without ending the run. Until now its only way up was submit_report, so
// a leader stuck on a contradiction or a missing resource could only push
// on (or push its members on) or hand in. Like the andon cord on a
// production line: stopping to ask is part of the work, not a failure.
//
// The request goes to the Commander's conversation however the Commander
// is busy: as a notice when it is idle, through its mail when it is in the
// middle of a reply, and by ending a wait_for_runs early. The Commander
// answers with answer_team; the leader gets the answer with
// wait_for_messages. Unanswered requests expire, and the leader is told to
// go on with its own judgement.

// askTimeout is how long a leader's request waits for an answer.
var askTimeout = 15 * time.Minute

const (
	maxOpenAsks = 2  // per run at a time
	maxRunAsks  = 10 // per run in all
)

type ask struct {
	ID       string // q + the ID of the message event
	RunID    string
	ConvID   string
	Team     string
	Leader   string
	Task     string
	Question string
	Options  []string
	Context  string
	At       time.Time

	delivered bool // the Commander has been shown it
	closed    bool // answered or expired
}

// askBoard holds the open requests of all runs.
type askBoard struct {
	mu    sync.Mutex
	byID  map[string]*ask
	wakes map[string]chan struct{} // conversation → wakes a waiting Commander
}

func (b *askBoard) add(a *ask) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.byID == nil {
		b.byID = map[string]*ask{}
	}
	b.byID[a.ID] = a
}

// close marks a request answered or expired; false if it already was.
func (b *askBoard) close(id string) (*ask, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	a, ok := b.byID[id]
	if !ok || a.closed {
		return a, false
	}
	a.closed = true
	return a, true
}

func (b *askBoard) get(id string) (*ask, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	a, ok := b.byID[id]
	return a, ok
}

// open counts a run's open requests and all it has made.
func (b *askBoard) counts(runID string) (open, all int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, a := range b.byID {
		if a.RunID == runID {
			all++
			if !a.closed {
				open++
			}
		}
	}
	return
}

// takeUndelivered returns the open requests of a conversation the
// Commander has not been shown yet, and marks them shown.
func (b *askBoard) takeUndelivered(convID string) []ask {
	b.mu.Lock()
	defer b.mu.Unlock()
	var out []ask
	for _, a := range b.byID {
		if a.ConvID == convID && !a.closed && !a.delivered {
			a.delivered = true
			out = append(out, *a)
		}
	}
	sortAsks(out)
	return out
}

func (b *askBoard) hasUndelivered(convID string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, a := range b.byID {
		if a.ConvID == convID && !a.closed && !a.delivered {
			return true
		}
	}
	return false
}

// dropRun forgets the requests of a run that ended.
func (b *askBoard) dropRun(runID string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for id, a := range b.byID {
		if a.RunID == runID {
			delete(b.byID, id)
		}
	}
}

// wake returns the channel that wakes a Commander waiting in a conversation.
func (b *askBoard) wake(convID string) chan struct{} {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.wakes == nil {
		b.wakes = map[string]chan struct{}{}
	}
	ch, ok := b.wakes[convID]
	if !ok {
		ch = make(chan struct{}, 1)
		b.wakes[convID] = ch
	}
	return ch
}

func (b *askBoard) ring(convID string) {
	select {
	case b.wake(convID) <- struct{}{}:
	default:
	}
}

func sortAsks(as []ask) {
	for i := 1; i < len(as); i++ {
		for j := i; j > 0 && as[j].At.Before(as[j-1].At); j-- {
			as[j], as[j-1] = as[j-1], as[j]
		}
	}
}

// formatAsks is how requests read to the Commander.
func formatAsks(as []ask) string {
	if len(as) == 0 {
		return ""
	}
	var b strings.Builder
	for _, a := range as {
		fmt.Fprintf(&b, "【请示 %s】团队「%s」的队长「%s」在做任务「%s」时停下来请示你（run_id %s）：\n问题：%s\n",
			a.ID, a.Team, a.Leader, clipLine(a.Task, 60), a.RunID, a.Question)
		for i, o := range a.Options {
			fmt.Fprintf(&b, "可选方案 %d：%s\n", i+1, o)
		}
		if a.Context != "" {
			b.WriteString("背景：" + a.Context + "\n")
		}
	}
	b.WriteString("用 answer_team 答复（填请示编号），队长在等。只按用户已经交代过的要求答复；超出用户授权的决定（换人、删除、花钱、改变任务范围或验收标准）先问用户，用户答复后再 answer_team。" +
		"答不了也要用 answer_team 说明，让队长按自己的判断继续，并在报告里写明。\n")
	return b.String()
}

type askInput struct {
	Question string   `json:"question" jsonschema:"required" jsonschema_description:"What you need decided or answered, in one or two sentences"`
	Options  []string `json:"options,omitempty" jsonschema_description:"The choices you see, if any, each with its trade-off"`
	Context  string   `json:"context,omitempty" jsonschema_description:"What you found that led to the question (facts, command numbers, notes)"`
}

// askTool is the leader's way to stop and ask; nil when the mission was
// not dispatched from a conversation (no Commander to ask).
func (t *teamRun) askTool() tools.Tool {
	r := t.rs.r
	if t.rs.mission.ConversationID == "" || r.onAsk == nil {
		return nil
	}
	return tools.NewFunc("ask_commander",
		"Stop and ask the Commander who dispatched this task, without ending it: when the task's requirements contradict each other or what you found, "+
			"a resource the task depends on is missing, the scope would have to change, or a member reports a blocker you cannot resolve. "+
			"The answer arrives with wait_for_messages; meanwhile you may go on with work the question does not affect. "+
			"If no answer comes in time, you are told to go on with your own judgement.",
		func(ctx context.Context, _ tools.Env, in askInput) (string, error) {
			return t.ask(ctx, in)
		})
}

func (t *teamRun) ask(_ context.Context, in askInput) (string, error) {
	r := t.rs.r
	q := strings.TrimSpace(in.Question)
	if q == "" {
		return "", errors.New("question must not be empty")
	}
	open, all := r.asks.counts(t.rs.id)
	if open >= maxOpenAsks {
		return "", fmt.Errorf("已经有 %d 个请示在等答复；先用 wait_for_messages 等答复", open)
	}
	if all >= maxRunAsks {
		return "", errors.New("这次任务的请示次数已经用完；按你的判断继续，把拿不准的写进 open_questions")
	}
	var opts []string
	for _, o := range in.Options {
		if o = strings.TrimSpace(o); o != "" {
			opts = append(opts, clipLine(o, 300))
		}
	}
	text := "请示：" + q
	for i, o := range opts {
		text += fmt.Sprintf("\n方案 %d：%s", i+1, o)
	}
	if c := strings.TrimSpace(in.Context); c != "" {
		text += "\n背景：" + c
	}
	leader := t.leader.info.ID
	id := t.rs.emit(leader, 0, core.EvMessageSent, core.MessageSentPayload{From: leader, To: commanderAddr, Kind: core.MsgAsk, Text: text})
	if id == 0 {
		return "", errors.New("请示没能记录下来，请稍后再试")
	}
	a := &ask{ID: "q" + strconv.FormatInt(id, 10), RunID: t.rs.id, ConvID: t.rs.mission.ConversationID, Team: t.rs.teamName,
		Leader: t.leader.info.Name, Task: taskTitle(t.rs.mission), Question: q, Options: opts, Context: clipLine(strings.TrimSpace(in.Context), 1500), At: time.Now()}
	r.asks.add(a)
	t.mu.Lock()
	t.pendingAsks++
	t.mu.Unlock()
	time.AfterFunc(askTimeout, func() {
		if r.liveTeam(a.RunID) != t {
			return // the run ended meanwhile
		}
		if _, ok := r.asks.close(a.ID); ok {
			t.answer(inboxMsg{From: "platform", FromName: "平台", Kind: core.MsgSystem,
				Text: fmt.Sprintf("请示 %s 在 %d 分钟内没有得到答复。按你的判断继续，并在报告的 open_questions 里写明这个决定是你自己做的。", a.ID, int(askTimeout.Minutes()))})
		}
	})
	r.onAsk(a.ConvID)
	return fmt.Sprintf("已发给主智能体（请示编号 %s）。用 wait_for_messages 等答复；等待期间可以继续安排不受这个问题影响的工作。", a.ID), nil
}

// askLine tells a leader it can stop and ask (when it can).
func askLine(rs *runState) string {
	if rs.mission.ConversationID == "" || rs.r.onAsk == nil {
		return ""
	}
	return "\n遇到拿不准、又不该由你自己定的事（任务要求互相矛盾或和事实不符、任务依赖的资源缺失、需要改变范围、队员的阻碍你解决不了），用 ask_commander 停下来请示派活的主智能体，不用结束任务。"
}

func optional(t tools.Tool) []tools.Tool {
	if t == nil {
		return nil
	}
	return []tools.Tool{t}
}

func blockerSummary(bs []core.Blocker) string {
	var b strings.Builder
	for _, x := range bs {
		fmt.Fprintf(&b, "- %s：%s\n", x.By, clipLine(x.Text, 240))
	}
	return b.String()
}

// commanderAddr is the Commander in a run's messages (it has no lane).
const commanderAddr = "commander"

// answer hands the leader the answer to a request and closes it on the team's side.
func (t *teamRun) answer(msg inboxMsg) {
	t.mu.Lock()
	t.pendingAsks--
	t.mu.Unlock()
	t.rs.emit(msg.From, 0, core.EvMessageSent, core.MessageSentPayload{From: msg.From, To: t.leader.info.ID, Kind: msg.Kind, Text: msg.Text})
	select {
	case t.leaderInbox <- msg:
	default:
		go func() { t.leaderInbox <- msg }()
	}
}

// AnswerAsk delivers the Commander's answer to a leader's request.
func (r *Runner) AnswerAsk(id, text string) error {
	text = strings.TrimSpace(text)
	if text == "" {
		return errors.New("answer must not be empty")
	}
	a, ok := r.asks.get(id)
	if !ok {
		return fmt.Errorf("没有编号为 %s 的请示（可能任务已经结束）", id)
	}
	t := r.liveTeam(a.RunID)
	if t == nil {
		return fmt.Errorf("请示 %s 所在的任务已经结束，答复送不到了", id)
	}
	if _, ok := r.asks.close(id); !ok {
		return fmt.Errorf("请示 %s 已经答复过或已过期", id)
	}
	t.answer(inboxMsg{From: commanderAddr, FromName: "主智能体", Kind: core.MsgAnswer, Text: "【主智能体答复请示 " + id + "】" + text})
	return nil
}

// SteerRun hands a running team's leader a changed instruction from the
// Commander. Unlike AnswerAsk it is not tied to a request: the leader gets it
// at its next wait_for_messages and the run carries on.
//
// A solo run has no leader waiting for messages: its steer messages wait in
// the run's soloInbox and are shown to the agent as the user's next message.
// A run that is still going but has no such channel is reported as still
// running (not as ended), which is what the caller needs to know.
//
// Paused is not ended: a steer wakes the run (the same Runner.Resume that
// POST /api/runs/{id}/resume uses) and becomes its next instruction. Only a
// run that really ended - cancelled, failed, succeeded or exhausted - is
// refused with the old "this run has ended" message.
func (r *Runner) SteerRun(runID, text string) error {
	text = strings.TrimSpace(text)
	if text == "" {
		return errors.New("guidance must not be empty")
	}
	msg := inboxMsg{From: commanderAddr, FromName: "主智能体", Kind: core.MsgMessage, Text: "【主智能体调整要求】" + text}

	if t := r.liveTeam(runID); t != nil {
		r.sendToTeam(t, msg)
		return nil
	}
	if in := r.soloInboxFor(runID); in != nil {
		return r.sendToSolo(in, msg)
	}
	// Nothing is live in this process. Before calling the run over, read its
	// row: paused means the user stopped it on purpose, and a steer is a
	// reason to carry on. Anything else that is still running has no channel
	// to steer through.
	if run, ok := r.getRun(runID); ok && run.Status == core.RunPaused {
		return r.wakePaused(runID, msg)
	}
	if r.runActive(runID) {
		return errors.New("这次执行还在运行，但当前不支持改方向")
	}
	return errors.New("这次执行已经结束，通知不到队长了")
}

// sendToTeam hands a steer to a live team: the leader's inbox (read at
// wait_for_messages, which records the receipt), the leader's next tool
// results, and every member's mail, which a busy member sees after its next
// tool call and an idle one with its next task. Only the leader's inbox held
// it before; in run 01a24e86…5649 a member fetched 22 challenges' answers
// from the events' repositories while the leader had not yet read the steer
// forbidding exactly that. A full inbox is drained at the leader's next
// wait_for_messages, so waiting in a goroutine is fine.
func (r *Runner) sendToTeam(t *teamRun, msg inboxMsg) {
	t.noteSteer(msg.Text)
	t.rs.emit(commanderAddr, 0, core.EvMessageSent, core.MessageSentPayload{
		From: commanderAddr, To: t.leader.info.ID, Kind: core.MsgMessage, Text: msg.Text,
	})
	t.mu.Lock()
	t.steerNews = append(t.steerNews, msg.Text)
	t.mu.Unlock()
	for _, m := range t.members {
		m.deliver(inboxMsg{From: commanderAddr, FromName: "主智能体", Kind: core.MsgMessage, Text: msg.Text}, func() bool { return false })
		t.rs.emit(commanderAddr, 0, core.EvMessageSent, core.MessageSentPayload{
			From: commanderAddr, To: m.id, Kind: core.MsgMessage, Text: msg.Text,
		})
	}
	select {
	case t.leaderInbox <- msg:
	default:
		go func() { t.leaderInbox <- msg }()
	}
}

// sendToSolo hands a message to a live solo run's inbox; a full inbox is
// refused instead of blocking the caller.
func (r *Runner) sendToSolo(in *soloInbox, msg inboxMsg) error {
	select {
	case in.ch <- msg.Text:
		in.rs.emit(commanderAddr, 0, core.EvMessageSent, core.MessageSentPayload{
			From: commanderAddr, To: in.to, Kind: core.MsgMessage, Text: msg.Text,
		})
		return nil
	default:
		return fmt.Errorf("这次执行的消息箱已满（%d 条），消息没有送到，请等它处理后再发", soloInboxSize)
	}
}

// wakeTimeout is how long a steer to a paused run waits for that run to come
// back with an inbox. Resume returns as soon as the run is launched; the
// inbox (soloInbox / leaderInbox) is registered a moment later inside
// runSoloWith / runTeamWith. A message sent before that registration would go
// to the old inbox, which the pause already dropped - so we wait.
var wakeTimeout = 10 * time.Second

// wakePaused reopens a paused run and hands it the steer as its next
// instruction. It uses the same Runner.Resume as POST /api/runs/{id}/resume,
// so the reopened status, the run.resumed event and the rebuilt team are the
// same; only the delivery waits for the rebuilt inbox.
func (r *Runner) wakePaused(runID string, msg inboxMsg) error {
	resume := r.Resume
	if r.resumeForWake != nil {
		resume = r.resumeForWake
	}
	if _, err := resume(context.Background(), ResumeRequest{RunID: runID, By: "主智能体（唤醒暂停的任务）"}); err != nil {
		return fmt.Errorf("唤醒暂停的任务失败：%w", err)
	}
	// Deliver only once the resumed run has registered its inbox; retry with
	// a short wait instead of a fixed sleep, so a fast start is not delayed
	// and a slow one is not lost.
	deadline := time.Now().Add(wakeTimeout)
	for {
		if t := r.liveTeam(runID); t != nil {
			r.sendToTeam(t, msg)
			return nil
		}
		if in := r.soloInboxFor(runID); in != nil {
			return r.sendToSolo(in, msg)
		}
		if time.Now().After(deadline) {
			return errors.New("任务已经唤醒，但它的消息箱一直没有就绪，指令没有送到；请稍后重新发送")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// runGetter reads a run's current state; the real store implements it.
type runGetter interface {
	GetRun(ctx context.Context, id string) (core.Run, error)
}

// getRun reads a run's row, when the store can.
func (r *Runner) getRun(runID string) (core.Run, bool) {
	st, ok := r.store.(runGetter)
	if !ok || st == nil {
		return core.Run{}, false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	run, err := st.GetRun(ctx, runID)
	if err != nil {
		return core.Run{}, false
	}
	return run, true
}

// runActive reports whether a run is still going even when it has no live
// team or solo inbox here. launch registers every run this process started
// (runner.go); a run started by someone else is asked from the store.
func (r *Runner) runActive(runID string) bool {
	r.mu.Lock()
	_, ok := r.cancels[runID]
	r.mu.Unlock()
	if ok {
		return true
	}
	run, ok := r.getRun(runID)
	return ok && run.Status == core.RunRunning
}

// askArrived gets a leader's request to its Commander: a Commander waiting
// for runs wakes up, one in the middle of a reply sees it with its next
// tool results, and an idle one gets it as a notice.
func (m *ChatManager) askArrived(convID string) {
	m.r.asks.ring(convID)
	m.r.wg.Add(1)
	go func() {
		defer m.r.wg.Done()
		if m.Busy(convID) {
			return // the mail, the wake-up or the end of the reply delivers it
		}
		ctx, cancel := context.WithTimeout(m.r.baseCtx, 30*time.Second)
		defer cancel()
		conv, _, err := m.st.GetConversation(ctx, convID)
		if err != nil {
			m.r.log.Warn("leader request: conversation", "conversation", convID, "err", err)
			return
		}
		as := m.r.asks.takeUndelivered(convID)
		if len(as) == 0 {
			return
		}
		if err := m.send(ctx, convID, conv.CreatedBy, "", "【平台通知】"+formatAsks(as), true, nil); err != nil {
			m.r.asks.undeliver(as)
			if !errors.Is(err, ErrBusy) {
				m.r.log.Warn("leader request: notice", "conversation", convID, "err", err)
			}
		}
	}()
}

// undeliver puts requests back as not yet shown (their notice failed).
func (b *askBoard) undeliver(as []ask) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, x := range as {
		if a, ok := b.byID[x.ID]; ok {
			a.delivered = false
		}
	}
}
