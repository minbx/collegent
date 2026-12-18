package orchestrator

import (
	"context"
	"encoding/json"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/eventbus"
	"github.com/minbx/collegent/internal/store"
	"github.com/minbx/collegent/internal/tools"
)

// askTeam is a live team whose mission came from conversation conv-1.
func askTeam(t *testing.T) (*Runner, *teamRun, *atomic.Int32) {
	t.Helper()
	r := New(Options{Store: newMemStore(), Bus: eventbus.New(), Endpoints: testEndpoints})
	var rang atomic.Int32
	r.onAsk = func(string) { rang.Add(1) }
	rs := &runState{id: "run-q", r: r, teamName: "链上审计组", mission: core.Mission{ID: "ms-1", ConversationID: "conv-1", Title: "补 swap 边界测试"}}
	tr := &teamRun{rs: rs, leader: seat{info: core.TeamAgent{ID: "leader", Name: "老陈"}}, leaderInbox: make(chan inboxMsg, 8),
		notes: map[string]core.Note{}, byName: map[string]*member{}}
	r.setLiveTeam(rs.id, tr)
	t.Cleanup(func() { r.setLiveTeam(rs.id, nil) })
	return r, tr, &rang
}

func askID(t *testing.T, out string) string {
	t.Helper()
	i := strings.Index(out, "请示编号 ")
	if i < 0 {
		t.Fatalf("no request number in %q", out)
	}
	rest := out[i+len("请示编号 "):]
	return rest[:strings.IndexAny(rest, "）)")]
}

func TestLeaderAsksAndTheRunGoesOn(t *testing.T) {
	r, tr, rang := askTeam(t)
	ctx := context.Background()
	out, err := tr.ask(ctx, askInput{Question: "forge-std 不支持 0.5.16，测试能不能用 0.8 写？", Options: []string{"0.8 测试 + deployCode 真实字节码", "0.5.16 不用 forge-std"}})
	if err != nil {
		t.Fatal(err)
	}
	id := askID(t, out)
	if rang.Load() != 1 {
		t.Fatal("the conversation must be told")
	}
	if !r.asks.hasUndelivered("conv-1") {
		t.Fatal("the request waits for the Commander")
	}
	shown := formatAsks(r.asks.takeUndelivered("conv-1"))
	for _, want := range []string{id, "链上审计组", "老陈", "run_id run-q", "可选方案 2", "answer_team"} {
		if !strings.Contains(shown, want) {
			t.Errorf("the Commander's view lacks %q:\n%s", want, shown)
		}
	}

	// With no task out, the leader's wait still waits: an answer is due.
	done := make(chan string, 1)
	go func() {
		s, _ := tr.wait(ctx, waitInput{TimeoutSeconds: 5})
		done <- s
	}()
	time.Sleep(50 * time.Millisecond)
	if err := r.AnswerAsk(id, "用 0.8 测试部署真实字节码。"); err != nil {
		t.Fatal(err)
	}
	select {
	case s := <-done:
		if !strings.Contains(s, "主智能体答复请示 "+id) || !strings.Contains(s, "deployCode") && !strings.Contains(s, "真实字节码") {
			t.Fatalf("the leader must get the answer: %s", s)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the leader's wait did not return with the answer")
	}
	if tr.pendingAsks != 0 {
		t.Fatalf("pending requests: %d", tr.pendingAsks)
	}
	if err := r.AnswerAsk(id, "again"); err == nil {
		t.Fatal("a request is answered once")
	}
}

func TestAskLimitsAndEndedRuns(t *testing.T) {
	r, tr, _ := askTeam(t)
	ctx := context.Background()
	for i := 0; i < maxOpenAsks; i++ {
		if _, err := tr.ask(ctx, askInput{Question: "q"}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := tr.ask(ctx, askInput{Question: "one too many"}); err == nil {
		t.Fatal("open requests are limited")
	}
	as := r.asks.takeUndelivered("conv-1")
	r.setLiveTeam("run-q", nil) // the run ended
	if err := r.AnswerAsk(as[0].ID, "late"); err == nil || !strings.Contains(err.Error(), "已经结束") {
		t.Fatalf("an answer to an ended run must say so: %v", err)
	}
}

func TestUnansweredAskExpires(t *testing.T) {
	old := askTimeout
	askTimeout = 30 * time.Millisecond
	defer func() { askTimeout = old }()
	_, tr, _ := askTeam(t)
	if _, err := tr.ask(context.Background(), askInput{Question: "要不要改范围？"}); err != nil {
		t.Fatal(err)
	}
	select {
	case m := <-tr.leaderInbox:
		if m.Kind != core.MsgSystem || !strings.Contains(m.Text, "按你的判断继续") {
			t.Fatalf("expiry notice: %+v", m)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("an unanswered request must expire")
	}
}

func TestNoAskWithoutACommander(t *testing.T) {
	_, tr, _ := askTeam(t)
	tr.rs.mission.ConversationID = "" // started from the web UI
	if tr.askTool() != nil || askLine(tr.rs) != "" {
		t.Fatal("no one to ask: no tool and no hint")
	}
}

func TestIdleCommanderGetsTheRequestAsANotice(t *testing.T) {
	cs, m := setupChat(t)
	cs.addConv("c1")
	m.r.asks.add(&ask{ID: "q7", RunID: "run-x", ConvID: "c1", Team: "链上审计组", Leader: "老陈", Question: "能用 0.8 写测试吗？", At: time.Now()})
	m.askArrived("c1")
	// (The mock Commander then waits on the run it read about; only the notice matters here.)
	waitFor(t, "the notice", func() bool { return len(cs.convEvents("c1", core.EvChatUser)) > 0 })
	var p core.ChatUserPayload
	evs := cs.convEvents("c1", core.EvChatUser)
	_ = json.Unmarshal(evs[len(evs)-1].Payload, &p)
	if !p.Notice || !strings.Contains(p.Text, "【请示 q7】") {
		t.Fatalf("the Commander must be told: %+v", p)
	}
	if m.r.asks.hasUndelivered("c1") {
		t.Fatal("a delivered request is not delivered again")
	}
}

// A Commander that looks at a running task must get an answer at once and be
// told the platform will announce the end — it must never sit waiting.
func TestLookAtRunsReturnsAtOnce(t *testing.T) {
	cs, m := setupChat(t)
	cs.addConv("c2")
	say(t, cs, m, "c2", "你好") // builds the Commander
	cs.cmu.Lock()
	cs.created["run-w"] = store.NewRun{Kind: core.RunTeam, TeamName: "链上审计组"}
	cs.cmu.Unlock()
	done := make(chan string, 1)
	start := time.Now()
	go func() {
		s, _ := m.waitForRuns(context.Background(), m.state("c2"), waitRunsInput{RunIDs: []string{"run-w"}})
		done <- s
	}()
	select {
	case s := <-done:
		if time.Since(start) > 2*time.Second {
			t.Fatalf("looking at runs must not wait: %v", time.Since(start))
		}
		if !strings.Contains(s, "还在跑") || !strings.Contains(s, "平台会通知") {
			t.Fatalf("the Commander must be told the end will be announced: %s", s)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("wait_for_runs blocked")
	}
}

func TestBlockersAreRecordedAsSaid(t *testing.T) {
	st := newMemStore()
	r := New(Options{Store: st, Bus: eventbus.New(), Endpoints: testEndpoints})
	rs := &runState{id: "run-b", r: r}
	tr := &teamRun{rs: rs, leader: seat{info: core.TeamAgent{ID: "leader", Name: "老陈"}}, leaderInbox: make(chan inboxMsg, 4),
		notes: map[string]core.Note{}, byName: map[string]*member{"报告撰写": {id: "member-5", name: "报告撰写"}}}
	tr.members = []*member{tr.byName["报告撰写"]}
	var send func(context.Context, json.RawMessage) (string, error)
	for _, tl := range tr.memberTools("member-5") {
		if tl.Spec().Name == "send_message" {
			send = func(ctx context.Context, in json.RawMessage) (string, error) {
				return tl.Call(ctx, tools.Env{RunID: "run-b", AgentID: "member-5"}, in)
			}
		}
	}
	ctx := context.Background()
	if _, err := send(ctx, json.RawMessage(`{"text":"tests/logs 下没有测试日志，NAS 是空的","blocker":true}`)); err != nil {
		t.Fatal(err)
	}
	m := <-tr.leaderInbox
	if m.Kind != core.MsgBlocker || !strings.HasPrefix(m.Text, "【阻碍】") {
		t.Fatalf("the leader must see a blocker: %+v", m)
	}
	if _, err := tr.submit(ctx, reportInput{Summary: "已确认，直接出报告", Confidence: "high"}); err != nil {
		t.Fatal(err)
	}
	if len(tr.report.Blockers) != 1 || tr.report.Blockers[0].By != "报告撰写" || !strings.Contains(renderReport(*tr.report, tr), "NAS 是空的") {
		t.Fatalf("the report must carry the blocker as the member said it: %+v", tr.report.Blockers)
	}
}
