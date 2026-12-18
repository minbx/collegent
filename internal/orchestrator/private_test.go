package orchestrator

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/eventbus"
)

// A brief for one member reaches that member's instructions and nobody
// else's, and is on the record for the user.
func TestPrivateBriefReachesOneMember(t *testing.T) {
	st, bus := newMemStore(), eventbus.New()
	team := testTeam(2)
	r := New(Options{Store: st, Bus: bus, Endpoints: testEndpoints})
	done := make(chan bool)
	go func() { done <- waitFinished(t, bus) }()
	time.Sleep(10 * time.Millisecond)
	name := team.Config.Members[0].Name
	if _, err := r.Start(context.Background(), StartRequest{Prompt: "q", Team: team, PrivateBriefs: map[string]string{name: "仓库钥匙在 3 号柜"}}); err != nil {
		t.Fatal(err)
	}
	<-done
	r.Shutdown(5 * time.Second)
	sys := map[string]string{}
	recorded := false
	for _, ev := range st.events {
		switch ev.Type {
		case core.EvAgentStarted:
			var p core.AgentStartedPayload
			_ = json.Unmarshal(ev.Payload, &p)
			sys[p.Agent.ID] = p.System
		case core.EvMessageSent:
			var p core.MessageSentPayload
			_ = json.Unmarshal(ev.Payload, &p)
			if p.To == "member-1" && strings.Contains(p.Text, "仓库钥匙在 3 号柜") {
				recorded = true
			}
		}
	}
	if !strings.Contains(sys["member-1"], "【只发给你的材料】") || !strings.Contains(sys["member-1"], "仓库钥匙在 3 号柜") {
		t.Fatalf("member-1 gets it: %q", sys["member-1"])
	}
	if strings.Contains(sys["member-2"], "仓库钥匙") || strings.Contains(sys["leader"], "仓库钥匙") {
		t.Fatal("nobody else gets it")
	}
	if !recorded {
		t.Fatal("on the record")
	}
}

func TestPrivateBriefsChecked(t *testing.T) {
	team := *testTeam(2)
	name := team.Config.Members[0].Name
	if _, err := privateBriefs([]privateBriefInput{{Member: "谁", Text: "x"}}, []core.Team{team}); err == nil || !strings.Contains(err.Error(), "is not a member") {
		t.Fatalf("unknown member: %v", err)
	}
	if _, err := privateBriefs([]privateBriefInput{{Member: name, Text: "x"}}, []core.Team{team, team}); err == nil {
		t.Fatal("one team only")
	}
	if _, err := privateBriefs([]privateBriefInput{{Member: name, Text: "a"}, {Member: name, Text: "b"}}, []core.Team{team}); err == nil {
		t.Fatal("twice")
	}
	got, err := privateBriefs([]privateBriefInput{{Member: " " + name + " ", Text: " 材料 "}}, []core.Team{team})
	if err != nil || got[name] != "材料" {
		t.Fatalf("ok: %v %v", got, err)
	}
	if d := briefsDetail([]privateBriefInput{{Member: name, Text: "材料"}}); !strings.Contains(d, "给 "+name+"：材料") {
		t.Fatalf("card: %q", d)
	}
}
