package orchestrator

import (
	"context"
	"encoding/json"
	"log/slog"
	"testing"

	"github.com/minbx/collegent/internal/core"
)

// memStore keeps progress snapshots in memory, the way the real store does, so
// the fakes exercise the runner's own decisions rather than a stub.

func (m *memStore) SetRunProgress(_ context.Context, id string, snap json.RawMessage) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.progress == nil {
		m.progress = map[string][]byte{}
	}
	m.progress[id] = append([]byte(nil), snap...)
	return nil
}

func (m *memStore) ClearRunProgress(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.progress, id)
	return nil
}

func (m *memStore) RunProgress(_ context.Context, id string) (*core.ProgressSnapshot, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	raw := m.progress[id]
	if len(raw) == 0 {
		return nil, nil
	}
	var p core.ProgressSnapshot
	if json.Unmarshal(raw, &p) != nil {
		return nil, nil
	}
	return &p, nil
}

// An ending that keeps no snapshot must clear the one an earlier attempt left.
// Before this, a resumed run that ended normally showed the old summary for
// ever: the old snapshot stayed, and a normal ending wrote none.
func TestProgressSnapshotClearedWhenRunEndsNormally(t *testing.T) {
	ms := newMemStore()
	r := &Runner{store: ms, log: slog.Default()}
	rs := &runState{id: "run-1"}
	ms.progress["run-1"] = []byte(`{"status":"paused","turns_used":3}`)

	r.saveProgress(rs, core.RunFinishedPayload{Status: core.RunSucceeded})
	if raw, ok := ms.progress["run-1"]; ok {
		t.Fatalf("a snapshot of an earlier attempt survived a normal ending: %s", raw)
	}

	// A run that is cut off still records one: the resume reads it back.
	r.saveProgress(rs, core.RunFinishedPayload{Status: core.RunPaused, Error: "paused: waiting for a decision"})
	if len(ms.progress["run-1"]) == 0 {
		t.Fatal("a paused run must keep a snapshot to carry on from")
	}
}

// A run that is resumed and then ends normally keeps nothing from before the
// resume: reopening drops the old snapshot, and the normal ending writes none.
func TestResumeLeavesNoStaleProgress(t *testing.T) {
	cs, m := setupChat(t)
	r := m.r
	ctx := context.Background()
	run, err := r.Start(ctx, StartRequest{Prompt: "固态电池进展", Team: testTeam(2)})
	if err != nil {
		t.Fatal(err)
	}
	finished := func() int {
		n := 0
		for _, ev := range cs.runEvents(run.ID) {
			if ev.Type == core.EvRunFinished {
				n++
			}
		}
		return n
	}
	waitFor(t, "the first run to end", func() bool { return finished() == 1 })

	// What the attempt that ended would have left behind (a paused run).
	cs.mu.Lock()
	cs.progress[run.ID] = []byte(`{"status":"paused","turns_used":7}`)
	cs.mu.Unlock()

	if _, err := r.Resume(ctx, ResumeRequest{RunID: run.ID, Note: "继续", By: "alice"}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the resumed run to end", func() bool { return finished() == 2 })

	cs.mu.Lock()
	defer cs.mu.Unlock()
	if raw, ok := cs.progress[run.ID]; ok {
		t.Fatalf("a stale snapshot survived the resume and a normal ending: %s", raw)
	}
	if cs.finished[run.ID].Status != core.RunSucceeded {
		t.Fatalf("the resumed run should end with a report: %+v", cs.finished[run.ID])
	}
}
