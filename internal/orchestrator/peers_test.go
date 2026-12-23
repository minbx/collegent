package orchestrator

import (
	"testing"

	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/eventbus"
)

// What a run may see of the others in its mission, as modules are told.
func TestPeers(t *testing.T) {
	r := newTestRunner(newMemStore(), eventbus.New())
	for _, c := range []struct {
		mode     string
		allow    bool
		together bool
		peers    int
	}{{core.ModeContest, false, false, 0}, {core.ModeCollab, false, true, 1}, {core.ModeSplit, false, true, 1},
		{core.ModeReview, false, true, 0}, {core.ModeReview, true, true, 1}} {
		h := r.hubFor(core.Mission{ID: "m-" + c.mode, Mode: c.mode})
		if h != nil {
			h.track("a")
			h.track("b")
			if c.allow {
				h.allow("a", "b")
			}
		}
		peers, together := runView{&runState{id: "a", r: r, hub: h}}.Peers()
		if together != c.together || len(peers) != c.peers || (c.peers == 1 && (peers[0].Run != "b" || peers[0].Name != "板2")) {
			t.Errorf("%s: %+v %v", c.mode, peers, together)
		}
	}
}
