package orchestrator

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/eventbus"
)

// usageMemStore records the running totals written for runs.
type usageMemStore struct {
	*memStore
	umu    sync.Mutex
	writes []float64
	usage  core.Usage
}

func (s *usageMemStore) SetRunUsage(_ context.Context, _ string, u core.Usage, cost float64) error {
	s.umu.Lock()
	defer s.umu.Unlock()
	s.writes = append(s.writes, cost)
	s.usage = u
	return nil
}

func (s *usageMemStore) snapshot() ([]float64, core.Usage) {
	s.umu.Lock()
	defer s.umu.Unlock()
	return append([]float64(nil), s.writes...), s.usage
}

func TestRunningUsageReachesTheRunRow(t *testing.T) {
	old := usageFlushEvery
	usageFlushEvery = 20 * time.Millisecond
	defer func() { usageFlushEvery = old }()

	st := &usageMemStore{memStore: newMemStore()}
	r := New(Options{Store: st, Bus: eventbus.New(), Endpoints: testEndpoints, RunTimeout: time.Minute})
	rs := &runState{id: "run-u", r: r}
	for range 5 {
		rs.add(core.Usage{InputTokens: 100, OutputTokens: 10}, 0.01)
	}
	time.Sleep(100 * time.Millisecond)
	writes, u := st.snapshot()
	if len(writes) != 1 {
		t.Fatalf("five calls in one window must be written once, got %v", writes)
	}
	if u.InputTokens != 500 || writes[0] < 0.0499 {
		t.Fatalf("running total not written: %+v %v", u, writes)
	}

	rs.add(core.Usage{InputTokens: 1}, 0)
	time.Sleep(100 * time.Millisecond)
	if writes, u = st.snapshot(); len(writes) != 2 || u.InputTokens != 501 {
		t.Fatalf("a later call must be written too: %v %+v", writes, u)
	}

	conv := &runState{id: "conv-u", r: r, conv: true}
	conv.add(core.Usage{InputTokens: 1}, 0)
	time.Sleep(60 * time.Millisecond)
	if writes, _ = st.snapshot(); len(writes) != 2 {
		t.Fatal("conversations keep their own totals")
	}
}
