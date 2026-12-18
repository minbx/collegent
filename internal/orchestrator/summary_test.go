package orchestrator

import (
	"context"
	"strings"
	"testing"

	"github.com/minbx/collegent/internal/core"
)

// Run 01a1d374: a member reported a blocker, but the Commander, waiting
// with wait_for_runs, never saw it: the run summary left out the
// platform's own records.
func TestRunSummaryCarriesCheckedCriteriaAndBlockers(t *testing.T) {
	cs, m := setupChat(t)
	cs.mu.Lock()
	cs.finished["run-z"] = core.RunFinishedPayload{Status: core.RunSucceeded}
	cs.report = &core.TeamReport{Summary: "完成", Confidence: "high",
		Criteria: []core.CriterionResult{{Text: "forge test 全部通过", Status: core.CriterionClaimed, Problems: []string{"没有给出证据"}}},
		Blockers: []core.Blocker{{By: "静态分析", Text: "这条指令我做不到，已第二次实测证伪"}}}
	cs.mu.Unlock()
	got, err := m.runSummary(context.Background(), "run-z")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"criteria_checked_by_platform", "声称达到，未证实", "blockers_reported_by_members", "第二次实测证伪"} {
		if !strings.Contains(got, want) {
			t.Errorf("the summary lacks %q:\n%s", want, got)
		}
	}
}
