package store

import (
	"testing"
	"time"

	"github.com/minbx/collegent/internal/core"
)

func TestActiveSpan(t *testing.T) {
	t0 := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	m := func(n int) time.Time { return t0.Add(time.Duration(n) * time.Minute) }

	// worked 5, paused 60, worked 3
	d, since := activeSpan([]core.EventType{core.EvRunCreated, core.EvRunFinished, core.EvRunResumed, core.EvRunFinished},
		[]time.Time{m(0), m(5), m(65), m(68)})
	if d != 8*time.Minute || since != nil {
		t.Fatalf("paused run: %v %v", d, since)
	}
	// worked 4, the service went down for 10, worked 2 and is still going
	d, since = activeSpan([]core.EventType{core.EvRunCreated, core.EvRunInterrupted, core.EvRunFinished, core.EvRunResumed},
		[]time.Time{m(0), m(4), m(14), m(14)})
	if d != 4*time.Minute || since == nil || !since.Equal(m(14)) {
		t.Fatalf("restarted run: %v %v", d, since)
	}
}
