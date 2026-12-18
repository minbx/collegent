package orchestrator

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/eventbus"
	"github.com/minbx/collegent/internal/store"
)

func TestMissionEndIsAnnouncedInItsConversation(t *testing.T) {
	cs, m := setupChat(t)
	cs.addConv("cn")
	ctx := context.Background()
	mission := func(status core.RunStatus, reason string) string {
		ms, _ := cs.CreateMission(ctx, store.NewMission{Title: "做一个网页小游戏", Label: "网页小游戏", Kind: "team"})
		cs.mu.Lock()
		cs.missions[ms.ID].ConversationID = "cn"
		cs.mu.Unlock()
		run, _ := cs.CreateRun(ctx, store.NewRun{Kind: core.RunTeam, TeamName: "开发组", MissionID: ms.ID})
		_ = cs.FinishRun(ctx, run.ID, core.RunFinishedPayload{Status: status, Error: reason})
		return ms.ID
	}
	notices := func() []core.ChatUserPayload {
		var out []core.ChatUserPayload
		for _, ev := range cs.convEvents("cn", core.EvChatUser) {
			var p core.ChatUserPayload
			_ = json.Unmarshal(ev.Payload, &p)
			if p.Notice {
				out = append(out, p)
			}
		}
		return out
	}

	// A failed mission: the conversation hears about it, with the reason,
	// and the Commander answers.
	if err := m.notifyMission(ctx, mission(core.RunExhausted, "leader reached its turn limit without submitting a report")); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the Commander's answer to the notice", func() bool { return len(cs.convEvents("cn", core.EvChatTurnFinished)) == 1 })
	ns := notices()
	if len(ns) != 1 || !strings.Contains(ns[0].Text, "网页小游戏") || !strings.Contains(ns[0].Text, "turn limit") || ns[0].By != "" {
		t.Fatalf("notice: %+v", ns)
	}

	// A finished mission: what the report left unverified comes with it.
	cs.mu.Lock()
	cs.report = &core.TeamReport{Summary: "已修改排序", OpenQuestions: []string{"没有浏览器，未实际运行检查画面"}}
	cs.mu.Unlock()
	if err := m.notifyMission(ctx, mission(core.RunSucceeded, "")); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the second notice", func() bool { return len(notices()) == 2 })
	if n := notices()[1].Text; !strings.Contains(n, "已修改排序") || !strings.Contains(n, "没有浏览器，未实际运行检查画面") || !strings.Contains(n, "还没验证") {
		t.Fatalf("the notice should carry the report's unverified items: %s", n)
	}
	waitFor(t, "the Commander's answer to the second notice", func() bool { return len(cs.convEvents("cn", core.EvChatTurnFinished)) == 2 })

	// Everything stopped on purpose: nothing to announce.
	if err := m.notifyMission(ctx, mission(core.RunCancelled, "cancelled")); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	if len(notices()) != 2 {
		t.Fatalf("a stopped mission should not be announced: %+v", notices())
	}
}

// A Commander busy with another reply used to make the end notice wait up to
// ten minutes and then vanish without a trace. Now it queues behind the reply,
// and counts as delivered only when it enters the chat log. The notice says
// what the platform checked, not just "done", and whether each steer reached
// the leader.
func TestMissionNoticeQueuesBehindABusyReplyAndSaysWhatWasChecked(t *testing.T) {
	cs, m := setupChat(t)
	cs.addConv("cn")
	ctx := context.Background()
	ms, _ := cs.CreateMission(ctx, store.NewMission{Title: "修跳跃小游戏", Label: "跳跃小游戏", Kind: "team"})
	cs.mu.Lock()
	cs.missions[ms.ID].ConversationID = "cn"
	read := time.Now()
	cs.report = &core.TeamReport{Summary: "5 个问题全部修好了",
		Findings: []core.Finding{{Text: "蓄力正常", Basis: core.BasisObserved, Commands: []string{"c3"}},
			{Text: "多半是排序问题", Basis: core.BasisInferred, Problems: []string{"推断没写依据的假设"}}},
		NextSteps: []core.NextStep{{Option: "再修一轮裁切", Cost: "约 15 分钟", Recommended: true}, {Option: "先这样交付"}},
		Criteria:  []core.CriterionResult{{Text: "空格键能蓄力", Status: core.CriterionMet}, {Text: "角色站在平台上", Status: core.CriterionClaimed}},
		Steers:    []core.Steer{{Text: "【主智能体调整要求】先修空格键", SentAt: read, ReadAt: &read}, {Text: "【主智能体调整要求】再截图", SentAt: read}}}
	cs.mu.Unlock()
	run, _ := cs.CreateRun(ctx, store.NewRun{Kind: core.RunTeam, TeamName: "萤火组", MissionID: ms.ID})
	_ = cs.FinishRun(ctx, run.ID, core.RunFinishedPayload{Status: core.RunSucceeded})

	conv := m.state("cn")
	conv.mu.Lock()
	conv.busy = true // answering the user about something else
	conv.mu.Unlock()

	start := time.Now()
	if err := m.notifyMission(ctx, ms.ID); err != nil {
		t.Fatal(err)
	}
	if took := time.Since(start); took > 3*time.Second {
		t.Fatalf("the notice should be queued, not wait for the reply: took %s", took)
	}
	if q := m.Queue("cn"); len(q) != 1 || !q[0].Notice {
		t.Fatalf("the notice should wait in the queue: %+v", q)
	}
	if n := cs.notifiedCount(ms.ID); n != 0 {
		t.Fatalf("queued is not delivered: marked %d times", n)
	}

	conv.mu.Lock()
	conv.busy = false
	conv.mu.Unlock()
	m.deliverNext("cn")
	waitFor(t, "the notice in the chat log", func() bool { return len(cs.convEvents("cn", core.EvChatUser)) == 1 })
	if n := cs.notifiedCount(ms.ID); n != 1 {
		t.Fatalf("delivered should be recorded once, got %d", n)
	}
	var p core.ChatUserPayload
	_ = json.Unmarshal(cs.convEvents("cn", core.EvChatUser)[0].Payload, &p)
	for _, want := range []string{
		"交了报告（平台核对验收 2 条：达到 1，只是声称 1）",
		"调整要求 2 条，队长收到 1 条",
		"队长没收到（任务结束前一直没取消息）：再截图",
		"发现 2 条：看到的 1，推断的 1；1 条核对出问题（平台核对）",
		"需要你决定 2 件事：",
		"- （推荐）再修一轮裁切——代价：约 15 分钟",
	} {
		if !strings.Contains(p.Text, want) {
			t.Fatalf("notice lacks %q:\n%s", want, p.Text)
		}
	}
	waitFor(t, "the Commander's answer", func() bool { return len(cs.convEvents("cn", core.EvChatTurnFinished)) == 1 })
}

// A notice owed when the previous process went down is sent at the next
// start; a mission everyone stopped on purpose owes none, and says so.
func TestOwedMissionNoticesAreSentAtStartup(t *testing.T) {
	cs, m := setupChat(t)
	cs.addConv("cn")
	ctx := context.Background()
	mission := func(status core.RunStatus) string {
		ms, _ := cs.CreateMission(ctx, store.NewMission{Title: "查资料", Label: "查资料", Kind: "team"})
		cs.mu.Lock()
		cs.missions[ms.ID].ConversationID = "cn"
		cs.mu.Unlock()
		run, _ := cs.CreateRun(ctx, store.NewRun{Kind: core.RunTeam, TeamName: "研究组", MissionID: ms.ID})
		_ = cs.FinishRun(ctx, run.ID, core.RunFinishedPayload{Status: status})
		return ms.ID
	}
	owed, stopped := mission(core.RunFailed), mission(core.RunCancelled)
	cs.cmu.Lock()
	cs.owed = []string{owed, stopped}
	cs.cmu.Unlock()

	m.RecoverMissionNotices(ctx)
	waitFor(t, "the owed notice", func() bool { return cs.notifiedCount(owed) == 1 })
	waitFor(t, "the stopped mission settled", func() bool { return cs.notifiedCount(stopped) == 1 })
	if n := len(cs.convEvents("cn", core.EvChatUser)); n != 1 {
		t.Fatalf("only the failed mission should be announced, got %d notices", n)
	}
	waitFor(t, "the Commander's answer", func() bool { return len(cs.convEvents("cn", core.EvChatTurnFinished)) == 1 })
}

// A steer is recorded when sent and stamped when the leader takes it out of
// its inbox; one still in the inbox when the run ends stays unread.
func TestSteerIsStampedWhenTheLeaderReadsIt(t *testing.T) {
	r := newTestRunner(newMemStore(), eventbus.New())
	tr := &teamRun{rs: &runState{id: "run-s", r: r}, leader: seat{info: core.TeamAgent{ID: "leader", Name: "队长"}}, leaderInbox: make(chan inboxMsg, 16)}
	r.sendToTeam(tr, inboxMsg{From: commanderAddr, FromName: "主智能体", Kind: core.MsgMessage, Text: "【主智能体调整要求】先修空格键"})
	if tr.steers[0].ReadAt != nil {
		t.Fatal("sent is not read")
	}
	if _, err := tr.wait(context.Background(), waitInput{TimeoutSeconds: 1}); err != nil {
		t.Fatal(err)
	}
	if tr.steers[0].ReadAt == nil {
		t.Fatal("the leader took the steer out of its inbox: it should be stamped read")
	}
	r.sendToTeam(tr, inboxMsg{From: commanderAddr, FromName: "主智能体", Kind: core.MsgMessage, Text: "【主智能体调整要求】再截图"})
	if len(tr.steers) != 2 || tr.steers[1].ReadAt != nil {
		t.Fatalf("a steer never taken out stays unread: %+v", tr.steers)
	}
}

func TestLeaderWaitCollectsABurstOfMessages(t *testing.T) {
	r := newTestRunner(newMemStore(), eventbus.New())
	tr := &teamRun{rs: &runState{id: "run-w", r: r}, leader: seat{info: core.TeamAgent{ID: "leader", Name: "队长"}}, leaderInbox: make(chan inboxMsg, 16)}
	tr.pending = 2
	go func() {
		for _, s := range []string{"进度一", "进度二", "进度三"} {
			tr.leaderInbox <- inboxMsg{From: "member-1", Kind: core.MsgMessage, Text: s}
			time.Sleep(mailQuiet / 3)
		}
	}()
	out, err := tr.wait(context.Background(), waitInput{TimeoutSeconds: 5})
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"进度一", "进度二", "进度三"} {
		if !strings.Contains(out, s) {
			t.Fatalf("one wait should return the whole burst, missing %s: %s", s, out)
		}
	}
}
