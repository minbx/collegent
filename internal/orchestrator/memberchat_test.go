package orchestrator

import (
	"strings"
	"testing"
	"time"
)

// A member writes to a teammate by name: the teammate gets it (and how to
// answer), the leader gets a copy, the message is on the record; within a
// limit; switched off it is refused as before.
func TestMemberChat(t *testing.T) {
	tr, ms := goalTeam(t, true)
	mt := tr.memberTools(ms[1].id)
	out, err := callAs(t, mt, "send_message", ms[1].id, map[string]any{"to": "流量手", "text": "你那边 23:41 有会话吗？"})
	if err != nil || !strings.Contains(out, "已发给流量手") {
		t.Fatalf("send: %s %v", out, err)
	}
	got := ms[2].takeMail()
	if len(got) != 1 || got[0].FromName != "密码手" || !strings.Contains(got[0].Text, "23:41") || !strings.Contains(got[0].Text, "to 填「密码手」") {
		t.Fatalf("delivered: %+v", got)
	}
	if news := tr.takeChatNews(); !strings.Contains(news, "密码手 → 流量手：你那边 23:41 有会话吗？") {
		t.Fatalf("leader copy: %q", news)
	}
	if tr.takeChatNews() != "" {
		t.Fatal("the copy goes once")
	}
	if _, err := callAs(t, mt, "send_message", ms[1].id, map[string]any{"to": "谁", "text": "x"}); err == nil || !strings.Contains(err.Error(), "teammates are") {
		t.Fatalf("unknown teammate: %v", err)
	}
	for i := 0; i < chatPerWindow-1; i++ {
		if _, err := callAs(t, mt, "send_message", ms[1].id, map[string]any{"to": "杂项手", "text": "x"}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := callAs(t, mt, "send_message", ms[1].id, map[string]any{"to": "杂项手", "text": "x"}); err == nil {
		t.Fatal("limit")
	}
	// An idle teammate is woken, but not again within a minute.
	tr2, ms2 := goalTeam(t, true)
	ms2[2].busy = false
	mt2 := tr2.memberTools(ms2[1].id)
	_, _ = callAs(t, mt2, "send_message", ms2[1].id, map[string]any{"to": "流量手", "text": "a"})
	if len(ms2[2].inbox) != 1 {
		t.Fatal("woken")
	}
	<-ms2[2].inbox
	ms2[2].wakeQueued = false
	_, _ = callAs(t, mt2, "send_message", ms2[1].id, map[string]any{"to": "流量手", "text": "b"})
	if len(ms2[2].inbox) != 0 {
		t.Fatal("not woken again so soon")
	}
	ms2[2].lastChatWake = time.Now().Add(-2 * time.Minute)
	_, _ = callAs(t, mt2, "send_message", ms2[1].id, map[string]any{"to": "流量手", "text": "c"})
	if len(ms2[2].inbox) != 1 {
		t.Fatal("woken after the gap")
	}
}

func TestMemberChatOff(t *testing.T) {
	tr, ms := goalTeam(t, true)
	tr.rs.kit.Snapshot.Settings.NoMemberChat = true
	if _, err := callAs(t, tr.memberTools(ms[1].id), "send_message", ms[1].id, map[string]any{"to": "流量手", "text": "x"}); err == nil ||
		!strings.Contains(err.Error(), "do not message each other directly") {
		t.Fatalf("off: %v", err)
	}
	if len(ms[2].takeMail()) != 0 || chatLine(false) != "" {
		t.Fatal("nothing sent, no prompt line")
	}
}
