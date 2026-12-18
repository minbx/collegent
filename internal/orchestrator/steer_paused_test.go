package orchestrator

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/eventbus"
)

// steerRunStore is a memStore whose runs know their status, so SteerRun can
// tell a paused run from one that really ended.
type steerRunStore struct {
	*memStore
	runs map[string]core.Run
}

func (s *steerRunStore) GetRun(_ context.Context, id string) (core.Run, error) {
	if run, ok := s.runs[id]; ok {
		return run, nil
	}
	return core.Run{}, errors.New("run not found: " + id)
}

func newSteerRunner(status core.RunStatus) *Runner {
	st := &steerRunStore{memStore: newMemStore(), runs: map[string]core.Run{
		"run-1": {ID: "run-1", Status: status},
	}}
	return New(Options{Store: st, Bus: eventbus.New(), Endpoints: testEndpoints})
}

// TestSteerRunPausedWakesAndDelivers: a paused run is not over. A steer must
// reopen it through Resume (the same path as POST /api/runs/{id}/resume) and
// hand the text to the inbox the resumed run registers - after that
// registration, not before it (an early send would land in the dropped inbox).
func TestSteerRunPausedWakesAndDelivers(t *testing.T) {
	r := newSteerRunner(core.RunPaused)
	var mu sync.Mutex
	var reqs []ResumeRequest
	r.resumeForWake = func(_ context.Context, req ResumeRequest) (core.Run, error) {
		mu.Lock()
		reqs = append(reqs, req)
		mu.Unlock()
		// runSoloWith registers the inbox when the resumed run starts.
		r.registerSoloInbox(req.RunID, &runState{id: req.RunID, r: r}, "researcher")
		return core.Run{ID: req.RunID, Status: core.RunRunning}, nil
	}

	if err := r.SteerRun("run-1", "改查 BSC 上的池子"); err != nil {
		t.Fatalf("steer a paused run: %v", err)
	}
	mu.Lock()
	if len(reqs) != 1 || reqs[0].RunID != "run-1" || !strings.Contains(reqs[0].By, "主智能体") {
		mu.Unlock()
		t.Fatalf("resume requests = %+v, want one for run-1 by the Commander", reqs)
	}
	mu.Unlock()
	in := r.soloInboxFor("run-1")
	if in == nil {
		t.Fatal("the resumed run's inbox was not registered")
	}
	got := in.take()
	if !strings.Contains(got, "改查 BSC 上的池子") || !strings.Contains(got, "主智能体调整要求") {
		t.Fatalf("inbox got %q", got)
	}
}

// TestSteerRunPausedWakeFails: when Resume refuses, the steer says the wake
// failed instead of pretending the run was woken.
func TestSteerRunPausedWakeFails(t *testing.T) {
	r := newSteerRunner(core.RunPaused)
	r.resumeForWake = func(context.Context, ResumeRequest) (core.Run, error) {
		return core.Run{}, errors.New("这次执行的团队配置已经不在了")
	}
	err := r.SteerRun("run-1", "换个方向")
	if err == nil || !strings.Contains(err.Error(), "唤醒暂停的任务失败") {
		t.Fatalf("want the wake failure, got %v", err)
	}
	if in := r.soloInboxFor("run-1"); in != nil {
		t.Fatal("a failed wake must not leave an inbox behind")
	}
}

// TestSteerRunEndedStillRefused: runs that really ended keep the old message
// and are never resumed.
func TestSteerRunEndedStillRefused(t *testing.T) {
	for _, status := range []core.RunStatus{core.RunCancelled, core.RunFailed, core.RunSucceeded, core.RunExhausted} {
		t.Run(string(status), func(t *testing.T) {
			r := newSteerRunner(status)
			called := false
			r.resumeForWake = func(context.Context, ResumeRequest) (core.Run, error) {
				called = true
				return core.Run{}, nil
			}
			err := r.SteerRun("run-1", "再改一下")
			if err == nil || !strings.Contains(err.Error(), "这次执行已经结束") {
				t.Fatalf("want the ended message for %s, got %v", status, err)
			}
			if called {
				t.Fatalf("an ended run (%s) must not be resumed", status)
			}
		})
	}
}
