package orchestrator

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/minbx/collegent/internal/config"
	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/prompts"
	"github.com/minbx/collegent/internal/provider"
	"github.com/minbx/collegent/internal/store"
	"github.com/minbx/collegent/internal/toolcfg"
	"github.com/minbx/collegent/internal/tools"
)

// ChatStore is the persistence the chat manager needs.
type ChatStore interface {
	GetConversation(ctx context.Context, id string) (core.Conversation, store.ConversationState, error)
	UpdateConversationMeta(ctx context.Context, id, title, endpoint, model string) (core.Conversation, error)
	SetConversationTitle(ctx context.Context, id, title, source string, turns int) error
	ListAttachments(ctx context.Context, ids []string) ([]store.AttachmentData, error)
	MarkAttachmentsSent(ctx context.Context, ids []string) error
	AddConversationCost(ctx context.Context, id string, u core.Usage, cost float64) error
	SetConversationStatus(ctx context.Context, id, status string) error
	SaveConversationState(ctx context.Context, id, status string, u core.Usage, cost float64, st store.ConversationState) error
	ListConversationEvents(ctx context.Context, convID string, afterID int64, limit int) ([]core.Event, error)
	ListTeams(ctx context.Context, project string) ([]core.Team, error)
	CreateTeam(ctx context.Context, project, name string, cfg core.TeamConfig) (core.Team, error)
	UpdateTeam(ctx context.Context, id, name string, cfg core.TeamConfig) (core.Team, error)
	DeleteTeam(ctx context.Context, id string) error
	ListRuns(ctx context.Context, project string, limit int) ([]core.Run, error)
	GetRun(ctx context.Context, id string) (core.Run, error)
	ListRunMilestones(ctx context.Context, runID string) ([]core.Milestone, error)
	ListRunSources(ctx context.Context, runID string) ([]core.Source, error)
	ListRunNotes(ctx context.Context, runID string) ([]core.Note, error)
	CreateMission(ctx context.Context, n store.NewMission) (core.Mission, error)
	SetMissionLabel(ctx context.Context, id, label string) error
	GetMission(ctx context.Context, id string) (core.Mission, error)
	ListMissionRuns(ctx context.Context, id string) ([]core.Run, error)
	ListUnlabeledMissions(ctx context.Context) ([]core.Mission, error)
	MarkMissionDispatched(ctx context.Context, id string) (bool, error)
}

var (
	ErrBusy     = errors.New("the assistant is still replying")
	ErrNotFound = errors.New("not found")
)

const (
	approvalTimeout = 30 * time.Minute
	maxMessageChars = 20000
)

// ChatManager runs conversations with the Commander. Each conversation keeps
// a live model session in memory; after a restart (or a model switch) the
// session is restored from the stored native transcript, or rebuilt from the
// event log.
type ChatManager struct {
	r  *Runner
	st ChatStore
	// model returns the Commander's model (an app-wide setting).
	model func(ctx context.Context) (core.CommanderModel, error)

	mu        sync.Mutex
	chats     map[string]*chatState
	approvals map[string]*pendingApproval
	// heard: missions whose results the Commander itself waited for and
	// received (mission ID → when), so their end is not announced again.
	heard sync.Map
	// drifts: when a run's milestone last raised a "course may be off" notice,
	// so one drifting team does not flood the conversation.
	drifts sync.Map

	// One mission-labeling pass at a time; labelAgain asks for another.
	labeling   sync.Mutex
	labelAgain atomic.Bool

	// isAdmin reports whether a user is an administrator (nil: nobody is),
	// for actions reserved to admins such as the all-projects prompts.
	isAdmin func(ctx context.Context, userID string) bool
}

// SetAdminCheck tells the manager how to recognise administrators.
func (m *ChatManager) SetAdminCheck(f func(ctx context.Context, userID string) bool) { m.isAdmin = f }

type chatState struct {
	mu     sync.Mutex
	rs     *runState
	agent  *agent
	key    string // endpoint|model the agent was built for (also the saved history's key)
	effort string // the effort it was built with
	prompt string // version of the system prompt it was built with
	setup  string // the tool settings it was built with, and whether it has a computer
	busy   bool
	cancel context.CancelCauseFunc
	userID string // whose behalf team runs are started on
	// project of the conversation: the Commander sees and dispatches only
	// its teams, and searches only its knowledge base.
	project string
	// queue holds messages people sent while the Commander was replying; each
	// is run as its own turn when the current one ends, in order.
	queue []queuedMsg
	// began is when the current reply started; told are the platform's notes
	// the reply has had about the user waiting (waitingNote).
	began               time.Time
	toldLong, toldQueue bool
}

// queuedMsg is a message that arrived while the Commander was replying. It is
// already prepared (attachments read), so running it later needs nothing more
// from the client.
type queuedMsg struct {
	id       string
	text     string
	username string
	userID   string
	notice   bool
	metas    []core.Attachment
	atts     []store.AttachmentData
	// delivered runs when the message enters the chat log (see sendWith).
	delivered func()
}

// Queued is one message waiting for the Commander's current reply to end.
type Queued struct {
	ID     string `json:"id"`
	Text   string `json:"text"`
	By     string `json:"by"`
	Notice bool   `json:"notice"`
}

// Queue lists the messages waiting for the conversation to be free, in the
// order they will run.
func (m *ChatManager) Queue(convID string) []Queued {
	cs := m.state(convID)
	cs.mu.Lock()
	defer cs.mu.Unlock()
	out := make([]Queued, 0, len(cs.queue))
	for _, q := range cs.queue {
		out = append(out, Queued{ID: q.id, Text: q.text, By: q.username, Notice: q.notice})
	}
	return out
}

// SetQueue replaces the waiting messages: the given order is the order they
// will run, texts can be edited, and IDs left out are dropped. Platform
// notices can be moved but not rewritten or removed.
func (m *ChatManager) SetQueue(convID string, items []Queued) []Queued {
	cs := m.state(convID)
	cs.mu.Lock()
	defer cs.mu.Unlock()
	byID := make(map[string]queuedMsg, len(cs.queue))
	for _, q := range cs.queue {
		byID[q.id] = q
	}
	out := make([]queuedMsg, 0, len(items))
	for _, it := range items {
		q, ok := byID[it.ID]
		if !ok {
			continue
		}
		if !q.notice {
			text := strings.TrimSpace(it.Text)
			if text == "" || len([]rune(text)) > maxMessageChars {
				continue // empty: the person removed it while editing
			}
			q.text = text
		}
		out = append(out, q)
	}
	// Notices are the platform's own messages: they are never dropped, just
	// possibly moved.
	for _, q := range cs.queue {
		if q.notice && !slices.ContainsFunc(out, func(x queuedMsg) bool { return x.id == q.id }) {
			out = append(out, q)
		}
	}
	cs.queue = out
	view := make([]Queued, 0, len(out))
	for _, q := range out {
		view = append(view, Queued{ID: q.id, Text: q.text, By: q.username, Notice: q.notice})
	}
	return view
}

type decision struct {
	approved bool
	comment  string
	by       string
}

type pendingApproval struct {
	conv string
	ch   chan decision
}

// ErrNoCommanderModel means neither the conversation nor the app-wide
// setting names a usable model.
var ErrNoCommanderModel = errors.New("the Commander's model is not configured")

// modelFor is the model a conversation runs on: the one chosen for it, or
// the app-wide default (new conversations start with the default; changing
// the default does not move existing conversations).
func (m *ChatManager) modelFor(ctx context.Context, conv core.Conversation) (core.CommanderModel, error) {
	if conv.Endpoint != "" && conv.Model != "" {
		if ep, ok := m.r.endpoints.Get(conv.Endpoint); ok && ep.Available() {
			return core.CommanderModel{Endpoint: conv.Endpoint, Model: conv.Model}, nil
		}
	}
	return m.model(ctx)
}

// seatFor is the Commander's seat for a conversation on model cm. The
// conversation's effort, when set, replaces the model's own; one the model's
// protocol does not take (the conversation fell back to the default model)
// is ignored.
func (m *ChatManager) seatFor(conv core.Conversation, cm core.CommanderModel) (seat, error) {
	s, err := m.r.resolve(core.AgentConfig{Name: "主智能体", Endpoint: cm.Endpoint, Model: cm.Model}, "commander", core.RoleCommander)
	if err != nil {
		return seat{}, err
	}
	if conv.Effort != "" && config.ValidEffort(s.ep.ProtocolOf(s.model.ID), conv.Effort) {
		s.model.Effort = conv.Effort
	}
	return s, nil
}

func NewChatManager(r *Runner, st ChatStore, model func(ctx context.Context) (core.CommanderModel, error)) *ChatManager {
	m := &ChatManager{r: r, st: st, model: model, chats: map[string]*chatState{}, approvals: map[string]*pendingApproval{}}
	r.missionDone = m.missionFinished
	r.onHeld = m.runHeld
	r.onAsk = m.askArrived
	r.onDrift = m.driftArrived
	return m
}

func (m *ChatManager) state(convID string) *chatState {
	m.mu.Lock()
	defer m.mu.Unlock()
	cs, ok := m.chats[convID]
	if !ok {
		cs = &chatState{}
		m.chats[convID] = cs
	}
	return cs
}

// Busy reports whether the conversation is producing a reply.
func (m *ChatManager) Busy(convID string) bool {
	cs := m.state(convID)
	cs.mu.Lock()
	defer cs.mu.Unlock()
	return cs.busy
}

// Send posts a user message and starts the Commander's reply in the
// background. Progress is visible through the conversation's events.
func (m *ChatManager) Send(ctx context.Context, convID, userID, username, text string, attachmentIDs ...string) error {
	return m.send(ctx, convID, userID, username, text, false, attachmentIDs)
}

// send posts a message from a person, or a platform notice (notice), and
// starts the Commander's reply. When the conversation is still replying the
// message is queued instead of rejected, and runs as soon as that turn ends.
func (m *ChatManager) send(ctx context.Context, convID, userID, username, text string, notice bool, attachmentIDs []string) error {
	return m.sendWith(ctx, convID, userID, username, text, notice, attachmentIDs, nil)
}

// sendWith is send with a hook that runs once the message is actually in the
// conversation's log (at once, or when its turn comes after a queue). A
// notice that must not be lost marks itself delivered there, not when queued:
// the queue lives in memory and a restart empties it.
func (m *ChatManager) sendWith(ctx context.Context, convID, userID, username, text string, notice bool, attachmentIDs []string, delivered func()) error {
	text = strings.TrimSpace(text)
	if text == "" && len(attachmentIDs) == 0 {
		return badRequest("The message is empty")
	}
	if len([]rune(text)) > maxMessageChars {
		return badRequest("The message is too long (limit %d characters)", maxMessageChars)
	}
	conv, saved, err := m.st.GetConversation(ctx, convID)
	if errors.Is(err, store.ErrNotFound) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	cm, err := m.modelFor(ctx, conv)
	if err != nil {
		return ErrNoCommanderModel
	}
	seat, err := m.seatFor(conv, cm)
	if err != nil {
		return err
	}
	if conv.Endpoint != cm.Endpoint || conv.Model != cm.Model {
		// Record which model continues the conversation.
		if c, err := m.st.UpdateConversationMeta(ctx, convID, conv.Title, cm.Endpoint, cm.Model); err == nil {
			conv = c
		}
	}

	// 附件在排队前就读出来：排队中的消息也要能立刻显示附件和图片。
	atts, err := m.loadAttachments(ctx, convID, attachmentIDs, true)
	if err != nil {
		return err
	}
	if err := m.st.MarkAttachmentsSent(ctx, attachmentIDs); err != nil {
		return err
	}
	if text == "" {
		text = "请看附件。"
	}
	metas := make([]core.Attachment, 0, len(atts))
	for _, x := range atts {
		metas = append(metas, x.Attachment)
	}
	key := seat.ep.ID + "|" + seat.model.ID
	return m.startTurn(ctx, convID, conv, saved, seat, key, text, username, userID, notice, metas, atts, true, delivered)
}

// startTurn runs one reply. A message that arrives while the conversation is
// already replying is queued (and shown right away when emit is set), and
// deliverNext starts it once the current reply is over.
func (m *ChatManager) startTurn(ctx context.Context, convID string, conv core.Conversation, saved store.ConversationState,
	seat seat, key, text, username, userID string, notice bool, metas []core.Attachment,
	atts []store.AttachmentData, emit bool, delivered func()) error {
	input, images := userInput(text, atts, seat.model.Vision)
	cs := m.state(convID)
	cs.mu.Lock()
	cs.project = conv.ProjectID
	if cs.busy {
		// 排队时不写聊天记录：轮到它才进去，否则删掉队列项会在对话里留下
		// 一条永远没有回复的消息。排队本身由「排队中」那条列表展示。
		cs.queue = append(cs.queue, queuedMsg{id: newID(), text: text, username: username, userID: userID,
			notice: notice, metas: metas, atts: atts, delivered: delivered})
		cs.mu.Unlock()
		return nil
	}
	// A changed system prompt rebuilds the session; the saved native
	// history (same model) is restored under the new prompt.
	promptV := m.r.pickIn(ctx, prompts.Commander, seat, cs.project, "").Version()
	kit, setup, computer := m.kitFor(ctx, convID)
	if cs.agent == nil || cs.key != key || cs.prompt != promptV || cs.effort != seat.model.Effort || cs.setup != setup {
		if err := m.build(ctx, cs, conv, saved, seat, key, kit, computer); err != nil {
			cs.mu.Unlock()
			return err
		}
	}
	turnCtx, cancel := context.WithCancelCause(m.r.baseCtx)
	cs.setup = setup
	cs.busy, cs.cancel, cs.userID = true, cancel, userID
	cs.began, cs.toldLong, cs.toldQueue = time.Now(), false, false
	a, rs := cs.agent, cs.rs
	cs.mu.Unlock()

	if delivered != nil {
		delivered()
	}
	if emit {
		rs.emit("", 0, core.EvChatUser, core.ChatUserPayload{Text: text, By: username, Attachments: metas, Notice: notice})
		if !notice && conv.Title == "" && conv.TitleSource != core.TitleUser {
			// A placeholder until the model writes a title after the reply.
			_ = m.st.SetConversationTitle(ctx, convID, titleFrom(text), core.TitleAuto, 0)
		}
	}
	_ = m.st.SetConversationStatus(ctx, convID, core.ConversationWorking)

	m.r.wg.Add(1)
	go func() {
		defer m.r.wg.Done()
		defer cancel(nil)
		a.setStatus(core.AgentWorking)
		input += m.r.placeChatFiles(turnCtx, rs, atts)
		out, err := a.runTaskWith(turnCtx, input, images)
		m.r.endReply(rs)
		fin := core.ChatTurnFinishedPayload{}
		switch {
		case err != nil && errors.Is(context.Cause(turnCtx), errCancelledByUser):
			fin.Error = "已停止"
		case err != nil && m.r.baseCtx.Err() != nil:
			fin.Error, fin.Interrupted = "服务正在关闭，回复被中断", true
		case err != nil:
			fin.Error = err.Error()
		case out.exhausted:
			fin.Error = "达到单次回复的轮次上限"
		case out.stop == core.StopRefusal:
			fin.Error = "模型拒绝回答：" + out.detail
		}
		a.setStatus(core.AgentIdle)

		usage, cost, _ := rs.totals()
		saveCtx, done := context.WithTimeout(context.Background(), 10*time.Second)
		defer done()
		if err := m.st.SaveConversationState(saveCtx, convID, core.ConversationIdle, usage, cost,
			store.ConversationState{NativeKey: key, NativeHistory: a.sess.History()}); err != nil {
			m.r.log.Error("save conversation", "conversation", convID, "err", err)
		}
		cs.mu.Lock()
		cs.busy, cs.cancel = false, nil
		cs.mu.Unlock()
		// Only now: a client that sends its next message on this event
		// must find the conversation saved and free.
		rs.emit("", 0, core.EvChatTurnFinished, fin)
		if m.r.baseCtx.Err() == nil {
			m.RetitleSoon(convID, false)
			if m.r.asks.hasUndelivered(convID) {
				m.askArrived(convID) // a request came in as the reply ended
			}
			m.deliverNext(convID) // a message the person sent while we replied
		}
	}()
	return nil
}

// deliverNext starts the next message that arrived while the Commander was
// replying. Messages run in the order they were sent, one turn at a time.
func (m *ChatManager) deliverNext(convID string) {
	cs := m.state(convID)
	cs.mu.Lock()
	if cs.busy || len(cs.queue) == 0 {
		cs.mu.Unlock()
		return
	}
	q := cs.queue[0]
	cs.queue = cs.queue[1:]
	cs.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	conv, saved, err := m.st.GetConversation(ctx, convID)
	if err != nil {
		m.r.log.Warn("queued message", "conversation", convID, "err", err)
		return
	}
	cm, err := m.modelFor(ctx, conv)
	if err != nil {
		m.r.log.Warn("queued message: no model", "conversation", convID, "err", err)
		return
	}
	seat, err := m.seatFor(conv, cm)
	if err != nil {
		m.r.log.Warn("queued message", "conversation", convID, "err", err)
		return
	}
	key := seat.ep.ID + "|" + seat.model.ID
	if err := m.startTurn(ctx, convID, conv, saved, seat, key, q.text, q.username, q.userID, q.notice, q.metas, q.atts, true, q.delivered); err != nil {
		m.r.log.Warn("queued message", "conversation", convID, "err", err)
	}
}

// kitFor is what a reply works with: the web tools and settings as they are
// now, and whether the Commander has a computer. setup changes when either
// does: a conversation goes on for weeks, and the agent is made again then.
func (m *ChatManager) kitFor(ctx context.Context, convID string) (kit toolcfg.Kit, setup string, computer bool) {
	kit, err := m.r.research()
	if err != nil {
		// The Commander still works without web access; runs report the problem.
		m.r.log.Warn("commander without research tools", "conversation", convID, "err", err)
		kit = toolcfg.Kit{}
	}
	computer = m.r.computersReady(ctx, kit.Snapshot)
	set, _ := json.Marshal(kit.Snapshot)
	return kit, fmt.Sprintf("%v %s", computer, set), computer
}

// longReply is how long a reply may look into something before the
// Commander is reminded that the user is waiting.
const longReply = 10 * time.Minute

// excuse leaves a wait for the user's decision out of the reply's time.
func (cs *chatState) excuse(d time.Duration) {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	cs.began = cs.began.Add(d)
}

// waitingNote tells the Commander, once each, that its reply has taken long
// and that the user has written meanwhile: messages wait until it is over.
func (cs *chatState) waitingNote(now time.Time) string {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	if !cs.busy {
		return ""
	}
	var b strings.Builder
	waiting := 0
	for _, q := range cs.queue {
		if !q.notice {
			waiting++
		}
	}
	if waiting > 0 && !cs.toldQueue {
		cs.toldQueue = true
		fmt.Fprintf(&b, "\n【平台提醒】用户又发来 %d 条消息，要等你这次回复结束才能看到。手上这一步做完就先回复。", waiting)
	}
	if took := now.Sub(cs.began); took >= longReply && !cs.toldLong {
		cs.toldLong = true
		fmt.Fprintf(&b, "\n【平台提醒】这次回复已经用了 %d 分钟，用户一直在等。先停下来告诉用户查到哪里、还差什么；要继续查就建议派单个智能体去做。", int(took.Minutes()))
	}
	return b.String()
}

// build creates the Commander agent for a conversation and loads its history.
func (m *ChatManager) build(ctx context.Context, cs *chatState, conv core.Conversation, saved store.ConversationState, s seat, key string, kit toolcfg.Kit, computer bool) error {
	research := kit.Tools
	rs := &runState{id: conv.ID, r: m.r, conv: true, usage: conv.Usage, cost: conv.CostUSD, research: research, kit: kit, sandboxOn: computer, project: cs.project}
	cseat := moduleSeat(rs, prompts.Commander, s)
	cseat.AgentID, cseat.Files, cseat.Gate = "commander", fileGate{rs, "commander"}, commanderGate{m: m, conv: conv.ID, cs: cs}
	reg := tools.NewRegistry(m.r.arrangeTools(ctx, cseat, map[string][]tools.Tool{
		"research": research, "commander": m.commanderTools(conv.ID, cs), "commander-teams": m.commanderTeamTools(conv.ID, cs), "commander-runs": m.commanderRunTools(conv.ID, cs), "commander-end": m.commanderEndTools(conv.ID, cs),
		"files": m.fileTools(cs), "prompts": m.promptTools(conv.ID, cs), "default-prompts": m.defaultPromptTools(conv.ID, cs),
	})...)
	a, err := m.r.newAgent(rs, s, m.r.system(ctx, rs, prompts.Commander, s, nil), reg)
	if err != nil {
		return err
	}
	// Leaders' requests reach a Commander in the middle of a reply here.
	a.mail = func() string { return formatAsks(m.r.asks.takeUndelivered(conv.ID)) + cs.waitingNote(time.Now()) }
	// Continue turn numbering so timeline keys stay unique.
	evs, err := m.allEvents(ctx, conv.ID)
	if err != nil {
		return err
	}
	for _, ev := range evs {
		if ev.Type == core.EvLLMCompleted && ev.AgentID == "commander" {
			var p core.LLMCompletedPayload
			if json.Unmarshal(ev.Payload, &p) == nil && p.Turn > a.turn {
				a.turn = p.Turn
			}
		}
	}
	// The native snapshot is written when a reply ends, so after a crash it
	// misses the interrupted turn; the event log has it, so rebuild instead.
	interrupted := false
	for i := len(evs) - 1; i >= 0; i-- {
		if evs[i].Type == core.EvChatTurnFinished {
			var p core.ChatTurnFinishedPayload
			interrupted = json.Unmarshal(evs[i].Payload, &p) == nil && p.Interrupted
			break
		}
	}
	restored := false
	if !interrupted && saved.NativeKey == key && len(saved.NativeHistory) > 0 && string(saved.NativeHistory) != "null" {
		if err := a.sess.Restore(saved.NativeHistory); err == nil {
			restored = true
		} else {
			m.r.log.Warn("restore conversation transcript failed; rebuilding from events", "conversation", conv.ID, "err", err)
		}
	}
	if !restored {
		rebuildTranscript(a.sess, evs, func(p core.ChatUserPayload) (string, []provider.Image) {
			if len(p.Attachments) == 0 {
				return p.Text, nil
			}
			ids := make([]string, 0, len(p.Attachments))
			for _, x := range p.Attachments {
				ids = append(ids, x.ID)
			}
			atts, err := m.st.ListAttachments(ctx, ids)
			if err != nil {
				return p.Text, nil
			}
			return userInput(p.Text, atts, s.model.Vision)
		})
	}
	cs.rs, cs.agent, cs.key, cs.prompt, cs.effort = rs, a, key, m.r.pickIn(ctx, prompts.Commander, s, cs.project, "").Version(), s.model.Effort
	return nil
}

func (m *ChatManager) allEvents(ctx context.Context, convID string) ([]core.Event, error) {
	var all []core.Event
	var after int64
	for {
		page, err := m.st.ListConversationEvents(ctx, convID, after, 5000)
		if err != nil {
			return nil, err
		}
		all = append(all, page...)
		if len(page) < 5000 {
			return all, nil
		}
		after = page[len(page)-1].ID
	}
}

// rebuildTranscript replays a conversation's events into a fresh session in
// provider-neutral form. Tool calls without results (an interrupted turn)
// are dropped so the transcript stays valid.
func rebuildTranscript(sess provider.Session, evs []core.Event, user func(core.ChatUserPayload) (string, []provider.Image)) {
	var pendingText string
	var pendingCalls []core.ToolCall
	results := map[string]core.ToolResultPayload{}
	flush := func() {
		if pendingCalls == nil {
			return
		}
		complete := true
		for _, c := range pendingCalls {
			if _, ok := results[c.ID]; !ok {
				complete = false
			}
		}
		if complete {
			sess.AddAssistant(pendingText, pendingCalls)
			var rs []provider.ToolResult
			for _, c := range pendingCalls {
				r := results[c.ID]
				rs = append(rs, provider.ToolResult{CallID: c.ID, Content: r.Content, IsError: r.IsError})
			}
			sess.AddToolResults(rs)
		} else if pendingText != "" {
			sess.AddAssistant(pendingText, nil)
		}
		pendingText, pendingCalls = "", nil
		results = map[string]core.ToolResultPayload{}
	}
	for _, ev := range evs {
		switch ev.Type {
		case core.EvChatUser:
			flush()
			var p core.ChatUserPayload
			if json.Unmarshal(ev.Payload, &p) == nil {
				if text, images := user(p); len(images) > 0 {
					sess.AddUserContent(text, images)
				} else {
					sess.AddUserText(text)
				}
			}
		case core.EvLLMCompleted:
			flush()
			var p core.LLMCompletedPayload
			if json.Unmarshal(ev.Payload, &p) != nil {
				continue
			}
			if len(p.ToolCalls) > 0 {
				pendingText, pendingCalls = p.Text, p.ToolCalls
			} else if p.Text != "" {
				sess.AddAssistant(p.Text, nil)
			}
		case core.EvToolResult:
			var p core.ToolResultPayload
			if json.Unmarshal(ev.Payload, &p) == nil {
				results[p.CallID] = p
			}
		}
	}
	flush()
}

// Cancel stops the reply in progress (and any approval it waits for).
func (m *ChatManager) Cancel(convID string) bool {
	cs := m.state(convID)
	cs.mu.Lock()
	defer cs.mu.Unlock()
	if !cs.busy || cs.cancel == nil {
		return false
	}
	cs.cancel(errCancelledByUser)
	return true
}

// Forget drops the cached session (after a model change or deletion).
func (m *ChatManager) Forget(convID string) {
	m.Cancel(convID)
	m.mu.Lock()
	delete(m.chats, convID)
	m.mu.Unlock()
}

// Resolve answers a pending approval.
func (m *ChatManager) Resolve(convID, approvalID string, approved bool, comment, by string) error {
	// Taking the approval out of the map under the lock makes the first
	// decision the only one.
	m.mu.Lock()
	ap, ok := m.approvals[approvalID]
	if ok && ap.conv == convID {
		delete(m.approvals, approvalID)
	}
	m.mu.Unlock()
	if !ok || ap.conv != convID {
		return ErrNotFound
	}
	ap.ch <- decision{approved: approved, comment: strings.TrimSpace(comment), by: by} // buffered; sole sender
	return nil
}

func titleFrom(text string) string {
	t := strings.Join(strings.Fields(text), " ")
	if r := []rune(t); len(r) > 40 {
		t = string(r[:40]) + "…"
	}
	return t
}

func newID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
