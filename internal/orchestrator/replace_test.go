package orchestrator

import (
	"context"
	"encoding/json"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/minbx/collegent/internal/config"
	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/provider"
)

func (c *chatStore) SetRunTeam(_ context.Context, runID string, cfg core.TeamConfig) error {
	c.cmu.Lock()
	defer c.cmu.Unlock()
	n := c.created[runID]
	n.Team = &cfg
	c.created[runID] = n
	return nil
}

func (c *chatStore) DeleteAgentHistory(_ context.Context, runID, agentID string) error {
	c.cmu.Lock()
	defer c.cmu.Unlock()
	delete(c.hist, runID+"/"+agentID)
	return nil
}

func (c *chatStore) ListAgentEvents(_ context.Context, runID, agentID string, typ core.EventType) ([]core.Event, error) {
	var out []core.Event
	for _, ev := range c.runEvents(runID) {
		if ev.AgentID == agentID && ev.Type == typ {
			out = append(out, ev)
		}
	}
	return out, nil
}

// stuckSession never answers: a member busy with its task.
type stuckSession struct{ provider.Session }

func (s *stuckSession) Next(ctx context.Context, _ func(provider.Delta)) (*provider.Turn, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

func replacedEvents(cs *chatStore, runID string) []core.AgentReplacedPayload {
	var out []core.AgentReplacedPayload
	for _, ev := range cs.runEvents(runID) {
		if ev.Type == core.EvAgentReplaced {
			var p core.AgentReplacedPayload
			_ = json.Unmarshal(ev.Payload, &p)
			out = append(out, p)
		}
	}
	return out
}

// A member that is stuck on its task is replaced while the run goes on: the
// newcomer takes the same task with a handover and the run finishes.
func TestReplaceMemberWhileWorking(t *testing.T) {
	cs, m := setupChat(t)
	r := m.r
	var made atomic.Int32
	r.newSess = func(ep config.Endpoint, cfg provider.SessionConfig) (provider.Session, error) {
		s, err := provider.New(ep, cfg)
		if strings.HasSuffix(cfg.SessionID, "/member-1") && made.Add(1) == 1 {
			return &stuckSession{Session: s}, err
		}
		return s, err
	}
	ctx := context.Background()
	run, err := r.Start(ctx, StartRequest{Prompt: "固态电池进展", Team: testTeam(2)})
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "member-1 to start on its task", func() bool {
		for _, ev := range cs.runEvents(run.ID) {
			if ev.AgentID == "member-1" && ev.Type == core.EvLLMRequested {
				return true
			}
		}
		return false
	})
	res, err := r.Replace(ctx, ReplaceRequest{RunID: run.ID, Member: "研究员A", Endpoint: "mock", Model: "mock", Reason: "一直卡住不返回", By: "alice"})
	if err != nil || !res.Live || res.Member != "研究员A" {
		t.Fatalf("replace: %+v %v", res, err)
	}
	waitFor(t, "the run to end", func() bool {
		_, done := cs.finished[run.ID]
		return done
	})
	if fin := cs.finished[run.ID]; fin.Status != core.RunSucceeded {
		t.Fatalf("the run should still end with a report: %+v", fin)
	}
	if rp := replacedEvents(cs, run.ID); len(rp) != 1 || !rp[0].Live || rp[0].By != "alice" || rp[0].Reason != "一直卡住不返回" {
		t.Fatalf("agent.replaced: %+v", rp)
	}
	// The newcomer started the same task with the handover.
	if h := string(cs.hist[run.ID+"/member-1"].History); !strings.Contains(h, "【交接】") || !strings.Contains(h, "一直卡住不返回") || !strings.Contains(h, "分配给你的任务") {
		t.Fatalf("newcomer's context: %.600s", h)
	}
	// The leader was told.
	told := false
	for _, ev := range cs.runEvents(run.ID) {
		var p core.MessageSentPayload
		if ev.Type == core.EvMessageSent && json.Unmarshal(ev.Payload, &p) == nil && p.From == "platform" && strings.Contains(p.Text, "研究员A") {
			told = true
		}
	}
	if !told {
		t.Error("the leader should hear about the replacement")
	}
	handed := false
	for _, ev := range cs.runEvents(run.ID) {
		var p core.MessageSentPayload
		if ev.Type == core.EvMessageSent && json.Unmarshal(ev.Payload, &p) == nil && p.From == "platform" && p.To == "member-1" && strings.HasPrefix(p.Text, "【交接】") {
			handed = true
		}
	}
	if !handed {
		t.Error("the handover should be on the record")
	}
	if made.Load() != 2 {
		t.Errorf("member-1 sessions: %d", made.Load())
	}
}

// Replacing a member of a finished run carries the run on with the
// newcomer, which starts from the handover rather than its predecessor's
// context.
func TestReplaceMemberOfFinishedRun(t *testing.T) {
	cs, m := setupChat(t)
	r := m.r
	ctx := context.Background()
	run, err := r.Start(ctx, StartRequest{Prompt: "固态电池进展", Team: testTeam(2)})
	if err != nil {
		t.Fatal(err)
	}
	ended := func(n int) func() bool {
		return func() bool {
			c := 0
			for _, ev := range cs.runEvents(run.ID) {
				if ev.Type == core.EvRunFinished {
					c++
				}
			}
			return c == n
		}
	}
	waitFor(t, "the first run to end", ended(1))

	if _, err := r.Replace(ctx, ReplaceRequest{RunID: run.ID, Member: "无名氏", Model: "mock"}); err == nil {
		t.Fatal("an unknown member should be refused")
	}
	if _, err := r.Replace(ctx, ReplaceRequest{RunID: run.ID, Member: "队长", Model: "mock"}); err == nil {
		t.Fatal("the leader cannot be replaced (yet)")
	}
	res, err := r.Replace(ctx, ReplaceRequest{RunID: run.ID, Member: "member-2", Model: "mock-researcher", Reason: "编造测试结果", Note: "重新核对结论", By: "主智能体"})
	if err != nil || res.Live || res.Member != "研究员B" || res.To.Endpoint != "mock" {
		t.Fatalf("replace: %+v %v", res, err)
	}
	waitFor(t, "the run to carry on and end", ended(2))
	if rp := replacedEvents(cs, run.ID); len(rp) != 1 || rp[0].Live || rp[0].Agent != "member-2" {
		t.Fatalf("agent.replaced: %+v", rp)
	}
	// The predecessor's context is gone; when the newcomer gets a task, it
	// starts from the handover (delivery itself: TestReplaceMemberWhileWorking).
	if h, ok := cs.hist[run.ID+"/member-2"]; ok {
		if s := string(h.History); !strings.Contains(s, "【交接】") || !strings.Contains(s, "编造测试结果") || strings.Count(s, "【交接】") != 1 {
			t.Fatalf("newcomer's context: %.600s", s)
		}
	}
	if lead := string(cs.hist[run.ID+"/leader"].History); !strings.Contains(lead, "研究员B") || !strings.Contains(lead, "换成了新模型") {
		t.Fatalf("the leader should be told about the newcomer: %.400s", lead)
	}
}
