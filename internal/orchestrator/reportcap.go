package orchestrator

import (
	"context"
	"fmt"
	"time"

	"github.com/minbx/collegent/internal/sandbox"
)

// A member's report goes into the leader's conversation and stays there. Run
// 01a250a5…ad4e: 47 reports of 3 700 characters on average (5 900 at most)
// took the leader to 300 thousand tokens, and it ended the run early for
// fear of running out. A longer report is saved whole in the team NAS and
// the leader gets its start and where the rest is.
const (
	maxReportRunes  = 1500
	reportHeadRunes = 1200
)

func (r *Runner) fileReport(ctx context.Context, rs *runState, m *member, taskID, text string) string {
	runes := []rune(text)
	if len(runes) <= maxReportRunes || !rs.sandboxOn || r.sandbox == nil {
		return text
	}
	if taskID == "" {
		taskID = time.Now().Format("150405")
	}
	p := fmt.Sprintf("/nas/reports/%s-%s.md", taskID, safeFileName(m.id, 0))
	who := sandbox.Who{Run: rs.id, Agent: m.id, Access: sandbox.AccessMember}
	saved, err := r.sandbox.Write(ctx, sandbox.WriteRequest{Who: who, Limits: limitsOf(rs.kit.Snapshot.Settings), Path: p, Data: []byte(text)})
	if err != nil {
		r.log.Warn("save a long report", "run", rs.id, "member", m.id, "err", err)
		return text
	}
	return string(runes[:reportHeadRunes]) + fmt.Sprintf("\n\n……（汇报共 %d 字，超过 %d 字，后面没有显示。全文在 %s，需要时用 nas_read 看。）", len(runes), maxReportRunes, saved)
}
