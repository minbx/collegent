package orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/minbx/collegent/internal/config"
	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/eventbus"
	"github.com/minbx/collegent/internal/prompts"
	"github.com/minbx/collegent/internal/provider"
	"github.com/minbx/collegent/internal/store"
)

// chatStore adds conversations, teams and run reads on top of memStore.
type chatStore struct {
	*memStore
	cmu     sync.Mutex
	convs   map[string]core.Conversation
	saved   map[string]store.ConversationState
	teams   []core.Team
	created map[string]store.NewRun // run ID -> how it was started
	atts    map[string]store.AttachmentData
	hist    map[string]store.AgentHistory // run/agent -> saved context
	reopens int
	// notified: missions whose end notice was recorded as delivered, and how
	// many times; owed: what ListUnnotifiedMissions returns.
	notified map[string]int
	owed     []string
}

func (c *chatStore) MarkMissionNotified(_ context.Context, id string) error {
	c.cmu.Lock()
	defer c.cmu.Unlock()
	if c.notified == nil {
		c.notified = map[string]int{}
	}
	c.notified[id]++
	return nil
}

func (c *chatStore) ListUnnotifiedMissions(context.Context) ([]string, error) {
	c.cmu.Lock()
	defer c.cmu.Unlock()
	return append([]string(nil), c.owed...), nil
}

func (c *chatStore) notifiedCount(id string) int {
	c.cmu.Lock()
	defer c.cmu.Unlock()
	return c.notified[id]
}

func (c *chatStore) SaveAgentHistory(_ context.Context, runID string, h store.AgentHistory) error {
	c.cmu.Lock()
	defer c.cmu.Unlock()
	if c.hist == nil {
		c.hist = map[string]store.AgentHistory{}
	}
	c.hist[runID+"/"+h.AgentID] = h
	return nil
}

func (c *chatStore) ListAgentHistories(_ context.Context, runID string) ([]store.AgentHistory, error) {
	c.cmu.Lock()
	defer c.cmu.Unlock()
	var out []store.AgentHistory
	for k, h := range c.hist {
		if strings.HasPrefix(k, runID+"/") {
			out = append(out, h)
		}
	}
	return out, nil
}

func (c *chatStore) ReopenRun(_ context.Context, runID, _ string) (bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, done := c.finished[runID]; !done {
		return false, nil
	}
	delete(c.finished, runID)
	// Like the real ReopenRun: the snapshot of the attempt that ended is gone,
	// so a run that carries on is not shown as still where it stopped.
	delete(c.progress, runID)
	c.reopens++
	return true, nil
}

func newChatStore(teams ...core.Team) *chatStore {
	return &chatStore{memStore: newMemStore(), convs: map[string]core.Conversation{}, saved: map[string]store.ConversationState{},
		teams: teams, created: map[string]store.NewRun{}, atts: map[string]store.AttachmentData{}}
}

func (c *chatStore) CreateRun(ctx context.Context, n store.NewRun) (core.Run, error) {
	run, err := c.memStore.CreateRun(ctx, n)
	c.cmu.Lock()
	c.created[run.ID] = n
	c.cmu.Unlock()
	return run, err
}

func (c *chatStore) addConv(id string) {
	c.cmu.Lock()
	defer c.cmu.Unlock()
	c.convs[id] = core.Conversation{ID: id, Endpoint: "mock", Model: "mock-researcher", Status: core.ConversationIdle}
}

func (c *chatStore) GetConversation(_ context.Context, id string) (core.Conversation, store.ConversationState, error) {
	c.cmu.Lock()
	defer c.cmu.Unlock()
	conv, ok := c.convs[id]
	if !ok {
		return core.Conversation{}, store.ConversationState{}, store.ErrNotFound
	}
	return conv, c.saved[id], nil
}

func (c *chatStore) UpdateConversationMeta(_ context.Context, id, title, endpoint, model string) (core.Conversation, error) {
	c.cmu.Lock()
	defer c.cmu.Unlock()
	conv := c.convs[id]
	conv.Title, conv.Endpoint, conv.Model = title, endpoint, model
	c.convs[id] = conv
	return conv, nil
}

func (c *chatStore) SetConversationTitle(_ context.Context, id, title, source string, turns int) error {
	c.cmu.Lock()
	defer c.cmu.Unlock()
	cv, ok := c.convs[id]
	if !ok {
		return store.ErrNotFound
	}
	cv.Title, cv.TitleSource, cv.TitledTurns = title, source, turns
	c.convs[id] = cv
	return nil
}

func (c *chatStore) ListAttachments(_ context.Context, ids []string) ([]store.AttachmentData, error) {
	c.cmu.Lock()
	defer c.cmu.Unlock()
	var out []store.AttachmentData
	for _, id := range ids {
		if a, ok := c.atts[id]; ok {
			out = append(out, a)
		}
	}
	return out, nil
}

func (c *chatStore) MarkAttachmentsSent(_ context.Context, ids []string) error {
	c.cmu.Lock()
	defer c.cmu.Unlock()
	for _, id := range ids {
		a := c.atts[id]
		a.Sent = true
		c.atts[id] = a
	}
	return nil
}

func (c *chatStore) AddConversationCost(_ context.Context, id string, u core.Usage, cost float64) error {
	c.cmu.Lock()
	defer c.cmu.Unlock()
	cv, ok := c.convs[id]
	if !ok {
		return store.ErrNotFound
	}
	cv.Usage.Add(u)
	cv.CostUSD += cost
	c.convs[id] = cv
	return nil
}

func (c *chatStore) SetConversationStatus(_ context.Context, id, status string) error {
	c.cmu.Lock()
	defer c.cmu.Unlock()
	conv := c.convs[id]
	conv.Status = status
	c.convs[id] = conv
	return nil
}

func (c *chatStore) SaveConversationState(_ context.Context, id, status string, u core.Usage, cost float64, st store.ConversationState) error {
	c.cmu.Lock()
	defer c.cmu.Unlock()
	conv := c.convs[id]
	conv.Status, conv.Usage, conv.CostUSD = status, u, cost
	c.convs[id] = conv
	c.saved[id] = st
	return nil
}

func (c *chatStore) ListConversationEvents(_ context.Context, convID string, after int64, limit int) ([]core.Event, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []core.Event
	for _, ev := range c.events {
		if ev.ConversationID == convID && ev.ID > after && len(out) < limit {
			out = append(out, ev)
		}
	}
	return out, nil
}

func (c *chatStore) ListTeams(context.Context, string) ([]core.Team, error) {
	c.cmu.Lock()
	defer c.cmu.Unlock()
	return append([]core.Team(nil), c.teams...), nil
}

func (c *chatStore) CreateTeam(_ context.Context, _ string, name string, cfg core.TeamConfig) (core.Team, error) {
	c.cmu.Lock()
	defer c.cmu.Unlock()
	t := core.Team{ID: fmt.Sprintf("team-%d", len(c.teams)+1), Name: name, Config: cfg}
	c.teams = append(c.teams, t)
	return t, nil
}

func (c *chatStore) UpdateTeam(_ context.Context, id, name string, cfg core.TeamConfig) (core.Team, error) {
	c.cmu.Lock()
	defer c.cmu.Unlock()
	for i, t := range c.teams {
		if t.ID == id {
			c.teams[i].Name, c.teams[i].Config = name, cfg
			return c.teams[i], nil
		}
	}
	return core.Team{}, store.ErrNotFound
}

func (c *chatStore) DeleteTeam(_ context.Context, id string) error {
	c.cmu.Lock()
	defer c.cmu.Unlock()
	for i, t := range c.teams {
		if t.ID == id {
			c.teams = append(c.teams[:i], c.teams[i+1:]...)
			return nil
		}
	}
	return store.ErrNotFound
}

func (c *chatStore) GetRun(_ context.Context, id string) (core.Run, error) {
	c.cmu.Lock()
	n := c.created[id]
	c.cmu.Unlock()
	c.mu.Lock()
	defer c.mu.Unlock()
	run := core.Run{ID: id, Kind: n.Kind, Status: core.RunRunning, Endpoint: n.Endpoint, Model: n.Model, TeamName: n.TeamName, TeamID: n.TeamID, Team: n.Team, ContestID: n.ContestID, Prompt: n.Prompt, MissionID: n.MissionID, Stage: n.Stage}
	if f, ok := c.finished[id]; ok {
		run.Status, run.Error, run.FinalText = f.Status, f.Error, f.FinalText
		run.Report = c.report
	}
	return run, nil
}

func (c *chatStore) ListRuns(ctx context.Context, _ string, limit int) ([]core.Run, error) {
	c.cmu.Lock()
	var ids []string
	for id := range c.created {
		ids = append(ids, id)
	}
	c.cmu.Unlock()
	var out []core.Run
	for _, id := range ids {
		r, _ := c.GetRun(ctx, id)
		out = append(out, r)
	}
	return out, nil
}

func (c *chatStore) GetMission(_ context.Context, id string) (core.Mission, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	ms, ok := c.missions[id]
	if !ok {
		return core.Mission{}, store.ErrNotFound
	}
	return *ms, nil
}

func (c *chatStore) ListMissionRuns(ctx context.Context, id string) ([]core.Run, error) {
	runs, _ := c.ListRuns(ctx, "", 100)
	var out []core.Run
	for _, r := range runs {
		if r.MissionID == id {
			out = append(out, r)
		}
	}
	slices.SortFunc(out, func(a, b core.Run) int { return strings.Compare(a.ID, b.ID) })
	return out, nil
}

func (c *chatStore) ListRunMilestones(context.Context, string) ([]core.Milestone, error) {
	return nil, nil
}
func (c *chatStore) ListRunSources(context.Context, string) ([]core.Source, error) { return nil, nil }

func (c *chatStore) convEvents(id string, typ core.EventType) []core.Event {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []core.Event
	for _, ev := range c.events {
		if ev.ConversationID == id && (typ == "" || ev.Type == typ) {
			out = append(out, ev)
		}
	}
	return out
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

var mockCommander = func(context.Context) (core.CommanderModel, error) {
	return core.CommanderModel{Endpoint: "mock", Model: "mock-researcher"}, nil
}

func setupChat(t *testing.T, teams ...core.Team) (*chatStore, *ChatManager) {
	t.Helper()
	if teams == nil {
		teams = []core.Team{*testTeam(2)}
	}
	cs := newChatStore(teams...)
	r := New(Options{Store: cs, Bus: eventbus.New(), Endpoints: testEndpoints, BaseTools: webTools(cs.memStore), RunTimeout: time.Minute})
	t.Cleanup(func() { r.Shutdown(5 * time.Second) })
	return cs, NewChatManager(r, cs, mockCommander)
}

func say(t *testing.T, cs *chatStore, m *ChatManager, conv, text string) {
	t.Helper()
	n := len(cs.convEvents(conv, core.EvChatTurnFinished))
	if err := m.Send(context.Background(), conv, "u1", "alice", text); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "reply to "+text, func() bool { return len(cs.convEvents(conv, core.EvChatTurnFinished)) > n })
}

func lastReply(cs *chatStore, conv string) string {
	evs := cs.convEvents(conv, core.EvLLMCompleted)
	var p core.LLMCompletedPayload
	_ = json.Unmarshal(evs[len(evs)-1].Payload, &p)
	return p.Text
}

// sayAndAwaitResult sends a message and waits for the dispatch reply plus the
// platform notice that arrives when the runs end. The Commander no longer
// waits for runs, so the outcome comes in that second turn.
func sayAndAwaitResult(t *testing.T, cs *chatStore, m *ChatManager, conv, text string) {
	t.Helper()
	n := len(cs.convEvents(conv, core.EvChatTurnFinished))
	if err := m.Send(context.Background(), conv, "u1", "alice", text); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "reply to "+text, func() bool { return len(cs.convEvents(conv, core.EvChatTurnFinished)) > n })
	waitFor(t, "the end notice for "+text, func() bool { return len(cs.convEvents(conv, core.EvChatTurnFinished)) > n+1 })
}

// A message a person sends while the Commander is still replying is accepted
// and queued, then run as the next turn (and only then does it enter the
// transcript, so removing it from the queue leaves nothing behind).
func TestMessageWhileReplyingIsQueued(t *testing.T) {
	cs, m := setupChat(t)
	cs.addConv("q")
	say(t, cs, m, "q", "你好") // builds the Commander; the conversation is idle after this

	st := m.state("q")
	st.mu.Lock()
	st.busy = true // pretend a reply is running
	st.mu.Unlock()

	before := len(cs.convEvents("q", core.EvChatUser))
	if err := m.Send(context.Background(), "q", "u1", "alice", "顺便问一句"); err != nil {
		t.Fatalf("a message sent while replying must be accepted: %v", err)
	}
	if got := len(cs.convEvents("q", core.EvChatUser)); got != before {
		t.Fatalf("a queued message must not enter the transcript yet: %d → %d", before, got)
	}
	st.mu.Lock()
	queued := len(st.queue)
	st.busy = false
	st.mu.Unlock()
	if queued != 1 {
		t.Fatalf("the message must be queued: %d", queued)
	}

	turns := len(cs.convEvents("q", core.EvChatTurnFinished))
	m.deliverNext("q")
	waitFor(t, "the queued message to be answered", func() bool {
		return len(cs.convEvents("q", core.EvChatTurnFinished)) > turns
	})
	if got := len(cs.convEvents("q", core.EvChatUser)); got != before+1 {
		t.Fatalf("the queued message must enter the transcript when it runs: %d → %d", before, got)
	}
	if st := m.state("q"); func() bool { st.mu.Lock(); defer st.mu.Unlock(); return len(st.queue) == 0 }() == false {
		t.Fatal("the queue must be empty after it ran")
	}
}

// The waiting messages can be reordered (that is the priority), edited, and
// removed by leaving them out or clearing the text.
func TestQueueCanBeEditedReorderedAndRemoved(t *testing.T) {
	cs, m := setupChat(t)
	cs.addConv("eq")
	say(t, cs, m, "eq", "你好")

	st := m.state("eq")
	st.mu.Lock()
	st.busy = true
	st.mu.Unlock()
	defer func() { st.mu.Lock(); st.busy = false; st.mu.Unlock() }()

	for _, s := range []string{"第一条", "第二条", "第三条"} {
		if err := m.Send(context.Background(), "eq", "u1", "alice", s); err != nil {
			t.Fatal(err)
		}
	}
	q := m.Queue("eq")
	if len(q) != 3 {
		t.Fatalf("queue: %+v", q)
	}
	// 第三优先，改文字，丢掉第二条。
	got := m.SetQueue("eq", []Queued{{ID: q[2].ID, Text: "第三条（改）"}, {ID: q[0].ID, Text: "第一条"}})
	if len(got) != 2 || got[0].ID != q[2].ID || got[0].Text != "第三条（改）" || got[1].ID != q[0].ID {
		t.Fatalf("applied: %+v", got)
	}
	// 清空文字等于删除。
	got = m.SetQueue("eq", []Queued{{ID: got[0].ID, Text: "   "}})
	if len(got) != 0 {
		t.Fatalf("empty text must remove the message: %+v", got)
	}
}

func approvalID(t *testing.T, cs *chatStore, conv string, n int) (string, core.ApprovalRequestedPayload) {
	t.Helper()
	var p core.ApprovalRequestedPayload
	waitFor(t, "approval request", func() bool {
		evs := cs.convEvents(conv, core.EvApprovalRequested)
		if len(evs) < n {
			return false
		}
		_ = json.Unmarshal(evs[n-1].Payload, &p)
		return true
	})
	return p.ApprovalID, p
}

func TestExplicitCommandRunsWithoutApproval(t *testing.T) {
	cs, m := setupChat(t)
	cs.addConv("c1")
	sayAndAwaitResult(t, cs, m, "c1", "派红队调研固态电池")
	if n := len(cs.convEvents("c1", core.EvApprovalRequested)); n != 0 {
		t.Fatalf("explicit command must not ask for approval (%d requests)", n)
	}
	if cs.runs != 1 || !strings.Contains(lastReply(cs, "c1"), "报告摘要") {
		t.Fatalf("runs=%d reply=%q", cs.runs, lastReply(cs, "c1"))
	}
	// The state is saved just after the turn's last event.
	waitFor(t, "the conversation to be saved idle", func() bool {
		c, _, _ := cs.GetConversation(context.Background(), "c1")
		return c.Status == core.ConversationIdle
	})
	conv, saved, _ := cs.GetConversation(context.Background(), "c1")
	if conv.Status != core.ConversationIdle || conv.Title == "" || saved.NativeKey != "mock|mock-researcher" || len(saved.NativeHistory) == 0 {
		t.Fatalf("conversation state: %+v %+v", conv, saved)
	}
}

// Criteria the Commander drafted are put to the user before the team starts,
// even when the user asked for the dispatch.
func TestDraftedCriteriaNeedConfirmation(t *testing.T) {
	cs, m := setupChat(t)
	cs.addConv("c9")
	ctx := context.Background()
	if err := m.Send(ctx, "c9", "u1", "alice", "派红队调研固态电池，你来定标准"); err != nil {
		t.Fatal(err)
	}
	id, req := approvalID(t, cs, "c9", 1)
	if req.Initiative || req.Action != "start_run" || !strings.HasPrefix(req.Title, "请确认验收标准：") ||
		!strings.Contains(req.Detail, "验收标准（主智能体起草）") || !strings.Contains(req.Detail, "为什么这样定：用户没说做到什么程度") {
		t.Fatalf("approval: %+v", req)
	}
	if err := m.Resolve("c9", id, false, "标准再具体些", "alice"); err != nil {
		t.Fatal(err)
	}
}

func TestInitiativeNeedsApproval(t *testing.T) {
	cs, m := setupChat(t)
	cs.addConv("c2")
	ctx := context.Background()
	if err := m.Send(ctx, "c2", "u1", "alice", "帮我研究一下钠电池"); err != nil {
		t.Fatal(err)
	}
	id, req := approvalID(t, cs, "c2", 1)
	if !req.Initiative || req.Action != "start_run" || !strings.Contains(req.Title, "派出团队") {
		t.Fatalf("approval request: %+v", req)
	}
	// A message that arrives while the Commander is replying is queued for the
	// next turn instead of being rejected.
	if err := m.Send(ctx, "c2", "u1", "alice", "再问一句"); err != nil {
		t.Fatalf("message while replying must be queued: %v", err)
	}
	if err := m.Resolve("other", id, true, "", "alice"); err == nil {
		t.Fatal("approval must be scoped to its conversation")
	}
	if err := m.Resolve("c2", id, true, "重点看成本", "alice"); err != nil {
		t.Fatal(err)
	}
	if err := m.Resolve("c2", id, true, "", "alice"); err == nil {
		t.Fatal("an approval can only be decided once")
	}
	waitFor(t, "reply", func() bool { return len(cs.convEvents("c2", core.EvChatTurnFinished)) >= 1 })
	var res core.ApprovalResolvedPayload
	evs := cs.convEvents("c2", core.EvApprovalResolved)
	_ = json.Unmarshal(evs[len(evs)-1].Payload, &res)
	if !res.Approved || res.RunID == "" {
		t.Fatalf("resolution: %+v", res)
	}
	if p := cs.created[res.RunID].Prompt; !strings.Contains(p, "用户补充要求：重点看成本") {
		t.Fatalf("approval comment not in task: %q", p)
	}
}

func TestContestRunsAllTeams(t *testing.T) {
	blue := *testTeam(1)
	blue.ID, blue.Name = "team-2", "蓝队"
	cs, m := setupChat(t, *testTeam(1), blue)
	cs.addConv("c3")
	sayAndAwaitResult(t, cs, m, "c3", "派团队比赛调研 WebAssembly")
	if cs.runs != 2 {
		t.Fatalf("expected 2 runs, got %d", cs.runs)
	}
	contests := map[string]bool{}
	for _, n := range cs.created {
		contests[n.ContestID] = true
	}
	if len(contests) != 1 || contests[""] {
		t.Fatalf("runs must share one contest id: %v", contests)
	}
	missions := map[string]bool{}
	for _, n := range cs.created {
		missions[n.MissionID] = true
	}
	if len(missions) != 1 || missions[""] {
		t.Fatalf("a contest is one mission: %v", missions)
	}
	for id := range missions {
		ms := cs.mission(id)
		if ms.Kind != "contest" || !ms.Dispatched || !ms.UseKB {
			t.Fatalf("contest mission: %+v", ms)
		}
		for id := range contests {
			if id != ms.ID {
				t.Errorf("contest id should be the mission id: %s vs %s", id, ms.ID)
			}
		}
	}
	if r := lastReply(cs, "c3"); !strings.Contains(r, "红队") || !strings.Contains(r, "蓝队") {
		t.Fatalf("reply should cover both teams: %q", r)
	}
}

func TestCreateTeamByCommand(t *testing.T) {
	cs, m := setupChat(t)
	cs.addConv("c4")
	say(t, cs, m, "c4", "建一个三人团队")
	teams, _ := cs.ListTeams(context.Background(), "")
	if len(teams) != 2 || teams[1].Name != "测试队" || teams[1].Config.Leader.Endpoint != "mock" || len(teams[1].Config.Members) != 2 {
		t.Fatalf("teams: %+v", teams)
	}
}

func TestDeleteAlwaysConfirmed(t *testing.T) {
	cs, m := setupChat(t)
	cs.addConv("c5")
	ctx := context.Background()
	if err := m.Send(ctx, "c5", "u1", "alice", "删除团队"); err != nil {
		t.Fatal(err)
	}
	id, req := approvalID(t, cs, "c5", 1)
	if req.Initiative || req.Action != "delete_team" {
		t.Fatalf("request: %+v", req)
	}
	_ = m.Resolve("c5", id, false, "先留着", "alice")
	waitFor(t, "reply", func() bool { return len(cs.convEvents("c5", core.EvChatTurnFinished)) == 1 })
	if teams, _ := cs.ListTeams(ctx, ""); len(teams) != 1 {
		t.Fatal("team must not be deleted without confirmation")
	}
	if r := lastReply(cs, "c5"); !strings.Contains(r, "先留着") {
		t.Fatalf("reply: %q", r)
	}

	if err := m.Send(ctx, "c5", "u1", "alice", "删除团队"); err != nil {
		t.Fatal(err)
	}
	id, _ = approvalID(t, cs, "c5", 2)
	_ = m.Resolve("c5", id, true, "", "alice")
	waitFor(t, "reply", func() bool { return len(cs.convEvents("c5", core.EvChatTurnFinished)) == 2 })
	if teams, _ := cs.ListTeams(ctx, ""); len(teams) != 0 {
		t.Fatal("team should be deleted after confirmation")
	}
}

func TestCancelDuringApproval(t *testing.T) {
	cs, m := setupChat(t)
	cs.addConv("c6")
	if err := m.Send(context.Background(), "c6", "u1", "alice", "研究一下"); err != nil {
		t.Fatal(err)
	}
	approvalID(t, cs, "c6", 1)
	if !m.Cancel("c6") {
		t.Fatal("cancel returned false")
	}
	waitFor(t, "reply", func() bool { return len(cs.convEvents("c6", core.EvChatTurnFinished)) == 1 })
	var fin core.ChatTurnFinishedPayload
	_ = json.Unmarshal(cs.convEvents("c6", core.EvChatTurnFinished)[0].Payload, &fin)
	var res core.ApprovalResolvedPayload
	_ = json.Unmarshal(cs.convEvents("c6", core.EvApprovalResolved)[0].Payload, &res)
	if fin.Error != "已停止" || !res.Expired || cs.runs != 0 {
		t.Fatalf("finished=%+v resolved=%+v runs=%d", fin, res, cs.runs)
	}
}

func TestNoCommanderModel(t *testing.T) {
	cs := newChatStore()
	r := New(Options{Store: cs, Bus: eventbus.New(), Endpoints: testEndpoints})
	m := NewChatManager(r, cs, func(context.Context) (core.CommanderModel, error) { return core.CommanderModel{}, store.ErrNotFound })
	cs.addConv("c7")
	cs.convs["c7"] = core.Conversation{ID: "c7", Status: core.ConversationIdle} // no model of its own
	if err := m.Send(context.Background(), "c7", "u1", "alice", "hi"); !errors.Is(err, ErrNoCommanderModel) {
		t.Fatalf("err = %v", err)
	}
	// A conversation with its own model works without the app-wide default.
	cs.addConv("c8")
	if err := m.Send(context.Background(), "c8", "u1", "alice", "hi"); err != nil {
		t.Fatalf("a conversation's own model should be used: %v", err)
	}
	waitFor(t, "reply", func() bool { return len(cs.convEvents("c8", core.EvChatTurnFinished)) > 0 })
}

// rebuildTranscript turns the event log back into a valid transcript and
// drops tool calls whose results never arrived.
func TestRebuildTranscript(t *testing.T) {
	ev := func(typ core.EventType, p any) core.Event {
		raw, _ := json.Marshal(p)
		return core.Event{Type: typ, Payload: raw}
	}
	evs := []core.Event{
		ev(core.EvChatUser, core.ChatUserPayload{Text: "hi"}),
		ev(core.EvLLMCompleted, core.LLMCompletedPayload{Text: "searching", ToolCalls: []core.ToolCall{{ID: "a", Name: "web_search", Input: json.RawMessage(`{"query":"x"}`)}}}),
		ev(core.EvToolResult, core.ToolResultPayload{CallID: "a", Content: "results"}),
		ev(core.EvLLMCompleted, core.LLMCompletedPayload{Text: "answer"}),
		ev(core.EvChatUser, core.ChatUserPayload{Text: "more"}),
		ev(core.EvLLMCompleted, core.LLMCompletedPayload{Text: "half", ToolCalls: []core.ToolCall{{ID: "b", Name: "web_fetch", Input: json.RawMessage(`{}`)}}}),
	}
	sess, _ := provider.New(config.Endpoint{Protocol: config.ProtoOpenAIChat, APIKey: "k", BaseURL: "http://x"},
		provider.SessionConfig{Model: config.Model{ID: "m"}, System: "sys"})
	rebuildTranscript(sess, evs, func(p core.ChatUserPayload) (string, []provider.Image) { return p.Text, nil })
	var msgs []map[string]any
	_ = json.Unmarshal(sess.History(), &msgs)
	var roles []string
	for _, m := range msgs {
		roles = append(roles, m["role"].(string))
	}
	if got := strings.Join(roles, ","); got != "system,user,assistant,tool,assistant,user,assistant" {
		t.Fatalf("roles: %s\n%s", got, sess.History())
	}
	if last := msgs[len(msgs)-1]; last["tool_calls"] != nil || last["content"] != "half" {
		t.Fatalf("dangling tool call must be dropped: %v", last)
	}
}

type switchablePrompts struct {
	mu   sync.Mutex
	text string
}

func (s *switchablePrompts) Pick(prompts.Role, string, string) prompts.Picked {
	s.mu.Lock()
	defer s.mu.Unlock()
	return prompts.Picked{Template: s.text, Variant: "default"}
}

func TestCommanderPicksUpPromptChanges(t *testing.T) {
	cs, m := setupChat(t, *testTeam(1))
	src := &switchablePrompts{text: "第一版提示词 {{date}}"}
	m.r.prompts = src
	cs.addConv("cp")
	say(t, cs, m, "cp", "你好")
	src.mu.Lock()
	src.text = "第二版提示词"
	src.mu.Unlock()
	say(t, cs, m, "cp", "谢谢")

	var systems []string
	for _, ev := range cs.convEvents("cp", core.EvAgentStarted) {
		var p core.AgentStartedPayload
		_ = json.Unmarshal(ev.Payload, &p)
		systems = append(systems, p.System)
	}
	if len(systems) != 2 || !strings.HasPrefix(systems[0], "第一版") || systems[1] != "第二版提示词" {
		t.Fatalf("the session must be rebuilt with the new prompt: %q", systems)
	}
	if _, saved, _ := cs.GetConversation(context.Background(), "cp"); saved.NativeKey != "mock|mock-researcher" {
		t.Fatalf("saved history key must not depend on the prompt: %q", saved.NativeKey)
	}
}

func ev(id int64, agent string, typ core.EventType, p any) core.Event {
	b, _ := json.Marshal(p)
	return core.Event{ID: id, AgentID: agent, Type: typ, Payload: b}
}
