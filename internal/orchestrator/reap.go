package orchestrator

import (
	"context"
	"time"

	"github.com/minbx/collegent/internal/toolcfg"
)

// reapRun ends what a finished run left running on the computers its agents
// used: the host in native mode and the team's remote computers. Not for a
// run that is paused or cut off by a server shutdown: it carries on, and its
// background programs with it.
func (r *Runner) reapRun(rs *runState) {
	if r.remote == nil {
		return
	}
	var computers []string
	if s := rs.kit.Snapshot; s != nil && rs.sandboxOn && s.Settings.SandboxMode == toolcfg.SandboxModeNative && s.Settings.NativeComputer != "" {
		computers = append(computers, s.Settings.NativeComputer)
	}
	for _, c := range rs.remote {
		computers = append(computers, c.ID)
	}
	for _, c := range computers {
		ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		n, err := r.remote.Reap(ctx, c, rs.id)
		cancel()
		switch {
		case err != nil:
			r.log.Warn("end a finished run's processes", "run", rs.id, "computer", c, "err", err)
		case n > 0:
			r.log.Info("ended a finished run's processes", "run", rs.id, "computer", c, "count", n)
		}
	}
}
