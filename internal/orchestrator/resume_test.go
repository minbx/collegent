package orchestrator

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/minbx/collegent/internal/core"
)

func TestResumeCarriesOnARun(t *testing.T) {
	cs, m := setupChat(t)
	r := m.r
	ctx := context.Background()
	run, err := r.Start(ctx, StartRequest{Prompt: "固态电池进展", Team: testTeam(2)})
	if err != nil {
		t.Fatal(err)
	}
	finishedCount := func() int {
		n := 0
		for _, ev := range cs.runEvents(run.ID) {
			if ev.Type == core.EvRunFinished {
				n++
			}
		}
		return n
	}
	waitFor(t, "the first run to end", func() bool { return finishedCount() == 1 })

	// Every agent's context was kept as it went.
	saved, _ := cs.ListAgentHistories(ctx, run.ID)
	if len(saved) != 3 {
		t.Fatalf("contexts saved: %d", len(saved))
	}

	if _, err := r.Resume(ctx, ResumeRequest{RunID: run.ID, Note: "把结论写得更短", By: "alice"}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the resumed run to end", func() bool { return finishedCount() == 2 })
	if cs.reopens != 1 {
		t.Fatalf("reopens = %d", cs.reopens)
	}
	var resumed core.RunResumedPayload
	var leaderInput string
	for _, ev := range cs.runEvents(run.ID) {
		if ev.Type == core.EvRunResumed {
			_ = json.Unmarshal(ev.Payload, &resumed)
		}
	}
	if resumed.By != "alice" || resumed.After != core.RunSucceeded || resumed.Note != "把结论写得更短" {
		t.Fatalf("run.resumed: %+v", resumed)
	}
	if res := cs.finished[run.ID]; res.Status != core.RunSucceeded {
		t.Fatalf("the resumed run should end with a report: %+v", res)
	}
	// The leader was told to carry on, with what it already knew restored.
	h := cs.hist[run.ID+"/leader"]
	leaderInput = string(h.History)
	if !strings.Contains(leaderInput, "【继续】") || !strings.Contains(leaderInput, "记得之前做过的事") || !strings.Contains(leaderInput, "把结论写得更短") {
		t.Fatalf("leader's context after resuming: %.400s", leaderInput)
	}

	// Carrying on is not starting over: the plan stays.
	for _, ms := range cs.milestones {
		if strings.Contains(ms.Title, "【继续】") {
			t.Fatalf("the leader should not replan from the resume notice: %+v", ms)
		}
	}

	// A run still in progress cannot be resumed; a finished single agent's
	// run can, and carries on from what it already knew.
	solo, _ := r.Start(ctx, StartRequest{Prompt: "x", Endpoint: "mock", Model: "mock-researcher"})
	if _, err := r.Resume(ctx, ResumeRequest{RunID: solo.ID}); err == nil {
		t.Error("a run still in progress should not resume")
	}
	soloFinishes := func() int {
		n := 0
		for _, ev := range cs.runEvents(solo.ID) {
			if ev.Type == core.EvRunFinished {
				n++
			}
		}
		return n
	}
	waitFor(t, "the solo run to end", func() bool { return soloFinishes() == 1 })
	if _, err := r.Resume(ctx, ResumeRequest{RunID: solo.ID, By: "alice"}); err != nil {
		t.Fatalf("a single agent's run should resume: %v", err)
	}
	waitFor(t, "the resumed solo run to end", func() bool { return soloFinishes() == 2 })
	if h := cs.hist[solo.ID+"/researcher"]; !strings.Contains(string(h.History), "【继续】") || !strings.Contains(string(h.History), "不要从头开始") {
		t.Fatalf("the single agent's context after resuming: %.400s", h.History)
	}
}

func (c *chatStore) runEvents(id string) []core.Event {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []core.Event
	for _, ev := range c.events {
		if ev.RunID == id {
			out = append(out, ev)
		}
	}
	return out
}
