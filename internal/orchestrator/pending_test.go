package orchestrator

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/minbx/collegent/internal/core"
)

func toolEv(agent string, typ core.EventType, p any) core.Event {
	raw, _ := json.Marshal(p)
	return core.Event{AgentID: agent, Type: typ, Payload: raw}
}

// The last round's calls are gone from a resumed agent's memory: the log
// tells which happened (a result), which may have (no result), and which are
// only reads.
func TestPendingOpsTellWhatHappenedInTheLostRound(t *testing.T) {
	evs := []core.Event{
		toolEv("member-1", core.EvToolCalled, core.ToolCalledPayload{CallID: "a", Name: "remote_run", Input: json.RawMessage(`{"command":"systemctl restart app"}`)}),
		toolEv("member-1", core.EvToolResult, core.ToolResultPayload{CallID: "a", Name: "remote_run", Content: "exit=0"}),
		toolEv("member-1", core.EvToolCalled, core.ToolCalledPayload{CallID: "b", Name: "wallet_transfer", Input: json.RawMessage(`{"to":"0xabc","amount":"5"}`)}),
		toolEv("member-1", core.EvToolCalled, core.ToolCalledPayload{CallID: "c", Name: "web_search", Input: json.RawMessage(`{"query":"x"}`)}),
		toolEv("member-2", core.EvToolCalled, core.ToolCalledPayload{CallID: "d", Name: "sandbox_run", Input: json.RawMessage(`{}`)}),
	}
	// wallet_transfer's traits come from its module.
	ops := pendingFrom(evs, "member-1", traitTable{"wallet_transfer": {Name: "wallet_transfer", Risky: true}})
	if len(ops) != 3 {
		t.Fatalf("member-1 made 3 calls in the lost round, got %+v", ops)
	}
	if !ops[0].Done || ops[0].Result != "exit=0" || ops[1].Done || ops[2].Done {
		t.Fatalf("results paired by call ID: %+v", ops)
	}

	text := pendingText(ops)
	for _, want := range []string{
		"【平台记录：",
		"已执行，不要再做一遍：remote_run",
		"不确定是否执行（中断时还没有结果）：wallet_transfer",
		"先核对",
		"没有返回结果（只读，可以放心重做）：web_search",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing %q in:\n%s", want, text)
		}
	}

	risky := riskyUnsure(map[string][]pendingOp{"member-1": ops})
	if len(risky) != 1 || !strings.Contains(risky[0], "wallet_transfer") {
		t.Fatalf("only the transfer with no result is unsure and risky: %v", risky)
	}
	if got := riskyUnsure(map[string][]pendingOp{"member-1": ops[:1]}); len(got) != 0 {
		t.Fatalf("a remote command with a result is known, not unsure: %v", got)
	}
}

// What the platform says about a restart is labelled as the platform's, not
// as the user's request.
func TestRestartNoteIsThePlatformsNotTheUsers(t *testing.T) {
	tr := &teamResume{after: core.RunFailed, platformNote: "服务重启前这次执行还在进行。"}
	in := tr.leaderInput("任务", true)
	if !strings.Contains(in, "平台说明：服务重启前") || strings.Contains(in, "用户补充要求") {
		t.Fatalf("leader input: %s", in)
	}
	tr.note = "把结论写短"
	if in := tr.leaderInput("任务", true); !strings.Contains(in, "用户补充要求：把结论写短") {
		t.Fatalf("a person's note keeps its label: %s", in)
	}
	sr := &soloResume{after: core.RunFailed, platformNote: "服务重启前这次执行还在进行。"}
	if in := sr.input("任务", true); !strings.Contains(in, "平台说明：") || strings.Contains(in, "用户补充要求") {
		t.Fatalf("solo input: %s", in)
	}
}
