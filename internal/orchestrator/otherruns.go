package orchestrator

import (
	"regexp"
	"strings"

	"github.com/minbx/collegent/internal/runrec"
)

// On a remote computer every run has its own directory (…/runs/<run>/),
// and nothing stops an agent from reading the others: they are all under
// the same login. In run 01a1d34c (and again in 01a1d35e) members went
// through an earlier run's private workspaces for files that run had not
// put into its team NAS. Those files were never checked, may be half-done,
// and are not what the task was given. The platform does not block it (an
// agent may have a reason), but says so to the agent and in the receipt.

var (
	runDirRef = regexp.MustCompile(`runs/([0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12})`)
	// Remote computers keep runs under their base directory: collegent by
	// default, multiagent on those added before the rename.
	runsListed = regexp.MustCompile(`runs/?(?:$|[\s"';|&)*])`)
)

// otherRunDirs reports whether text (a command or path) reaches into the
// directory of a run other than runID, or lists the runs directory itself.
func otherRunDirs(runID, text string) bool {
	for _, m := range runDirRef.FindAllStringSubmatch(text, -1) {
		if m[1] != runID {
			return true
		}
	}
	return runsListed.MatchString(text) && (strings.Contains(text, "collegent/runs") || strings.Contains(text, "multiagent/runs"))
}

// otherRunWarning is added to a result that reached into another run.
const otherRunWarning = runrec.OtherRunWarning
