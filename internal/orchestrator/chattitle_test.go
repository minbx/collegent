package orchestrator

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/store"
)

func TestCleanTitle(t *testing.T) {
	for in, want := range map[string]string{
		"标题：组建综合分析组。\n其他解释":             "组建综合分析组",
		"「比较两款芯片的能效」":                   "比较两款芯片的能效",
		"  **Solid-state batteries**  ": "Solid-state batteries",
		"":                              "",
	} {
		if got := cleanTitle(in); got != want {
			t.Errorf("cleanTitle(%q) = %q, want %q", in, got, want)
		}
	}
	if got := cleanTitle(strings.Repeat("长", 40)); len([]rune(got)) != titleMaxRunes+1 {
		t.Errorf("long title not cut: %q", got)
	}
}

func TestNeedsTitle(t *testing.T) {
	cases := []struct {
		c     core.Conversation
		turns int
		want  bool
	}{
		{core.Conversation{TitleSource: core.TitleAuto}, 1, true},
		{core.Conversation{TitleSource: core.TitleNone}, 0, false},
		{core.Conversation{TitleSource: core.TitleUser}, 9, false},
		{core.Conversation{TitleSource: core.TitleModel, TitledTurns: 1}, 1, false},
		{core.Conversation{TitleSource: core.TitleModel, TitledTurns: 1}, 2, false},
		{core.Conversation{TitleSource: core.TitleModel, TitledTurns: 1}, 8, false},
	}
	for _, c := range cases {
		if got := needsTitle(c.c, c.turns); got != c.want {
			t.Errorf("needsTitle(%+v, %d) = %v", c.c, c.turns, got)
		}
	}
}

func TestTitleTranscriptKeepsStartAndEnd(t *testing.T) {
	var evs []core.Event
	add := func(typ core.EventType, agent string, p any) {
		raw, _ := json.Marshal(p)
		evs = append(evs, core.Event{Type: typ, AgentID: agent, Payload: raw})
	}
	add(core.EvChatUser, "", core.ChatUserPayload{Text: "第一件事：组建团队"})
	for range 60 {
		add(core.EvChatUser, "", core.ChatUserPayload{Text: strings.Repeat("中", 200)})
		add(core.EvLLMCompleted, "commander", core.LLMCompletedPayload{Text: strings.Repeat("答", 200), ToolCalls: []core.ToolCall{{Name: "list_teams"}}})
	}
	add(core.EvChatUser, "", core.ChatUserPayload{Text: "最后：派团队调研"})
	add(core.EvLLMCompleted, "worker", core.LLMCompletedPayload{Text: "not the commander"})
	got, turns := titleTranscript(evs)
	if turns != 62 {
		t.Errorf("turns = %d", turns)
	}
	if !strings.Contains(got, "第一件事") || !strings.Contains(got, "最后：派团队调研") || strings.Contains(got, "not the commander") {
		t.Errorf("transcript lost its start or end:\n%.200s", got)
	}
	if n := len([]rune(got)); n > titleTranscriptCap+400 {
		t.Errorf("transcript too long: %d", n)
	}
}

func TestConversationTitledByModel(t *testing.T) {
	cs, m := setupChat(t)
	cs.addConv("ct")
	ctx := context.Background()
	say(t, cs, m, "ct", "你好")
	waitFor(t, "first title", func() bool {
		c, _, _ := cs.GetConversation(ctx, "ct")
		return c.TitleSource == core.TitleModel && c.TitledTurns == 1
	})
	first, _, _ := cs.GetConversation(ctx, "ct")
	if first.CostUSD == 0 && first.Usage.InputTokens == 0 {
		t.Errorf("title usage not recorded: %+v", first)
	}

	// Later messages keep the first title.
	say(t, cs, m, "ct", "派红队调研固态电池")
	if err := m.Retitle(ctx, "ct", false); err != nil {
		t.Fatal(err)
	}
	if c, _, _ := cs.GetConversation(ctx, "ct"); c.Title != first.Title || c.TitledTurns != 1 {
		t.Fatalf("title rewritten after the first: %q → %q", first.Title, c.Title)
	}
	if n := len(cs.convEvents("ct", core.EvChatTitled)); n != 1 {
		t.Errorf("chat.titled events = %d", n)
	}

	// Clearing the title asks for a new one from the whole conversation.
	if err := m.Retitle(ctx, "ct", true); err != nil {
		t.Fatal(err)
	}
	if c, _, _ := cs.GetConversation(ctx, "ct"); !strings.Contains(c.Title, "固态电池") {
		t.Fatalf("a regenerated title should follow the conversation: %q", c.Title)
	}

	// A title set by hand stays.
	_ = cs.SetConversationTitle(ctx, "ct", "我的标题", core.TitleUser, 0)
	say(t, cs, m, "ct", "再派蓝队调研钠电池")
	say(t, cs, m, "ct", "比较两个团队")
	if err := m.Retitle(ctx, "ct", false); err != nil {
		t.Fatal(err)
	}
	if c, _, _ := cs.GetConversation(ctx, "ct"); c.Title != "我的标题" {
		t.Fatalf("manual title replaced: %q", c.Title)
	}
}

func TestMissionLabels(t *testing.T) {
	cs, m := setupChat(t)
	cs.addConv("cl")
	ctx := context.Background()
	say(t, cs, m, "cl", "派红队调研固态电池量产进展")
	first := mission(cs, "mission-1")
	if first.Label == "" || len([]rune(first.Label)) > titleMaxRunes+1 || strings.Contains(first.Label, "\n") {
		t.Fatalf("the Commander's title should label the mission: %+v", first)
	}

	// A mission without a label (API dispatch, or from before labels) gets
	// one from the Commander's model.
	ms, _ := cs.CreateMission(ctx, store.NewMission{Title: "【任务】对钠离子电池的商业化前景做一次全面调研。\n要求：……", Kind: "team"})
	m.LabelMissionsSoon()
	waitFor(t, "mission label", func() bool {
		return mission(cs, ms.ID).Label != ""
	})
	if got := mission(cs, ms.ID); strings.Contains(got.Label, "\n") || len([]rune(got.Label)) > titleMaxRunes+1 {
		t.Fatalf("label: %q", got.Label)
	}
}

func mission(cs *chatStore, id string) core.Mission {
	cs.memStore.mu.Lock()
	defer cs.memStore.mu.Unlock()
	if ms, ok := cs.memStore.missions[id]; ok {
		return *ms
	}
	return core.Mission{}
}
