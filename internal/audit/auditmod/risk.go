package auditmod

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/module"
	"github.com/minbx/collegent/internal/runrec"
)

// riskReasons says why a finished team run is worth an audit (none: not).
func riskReasons(run core.Run, evs []core.Event, tr module.Traits) []string {
	var out []string
	add := func(s string) {
		for _, x := range out {
			if x == s {
				return
			}
		}
		out = append(out, s)
	}
	switch run.Status {
	case core.RunFailed, core.RunExhausted:
		add("任务没有正常完成")
	}
	if rp := run.Report; rp != nil {
		for _, c := range rp.Criteria {
			if c.Status != core.CriterionMet {
				add("有验收标准没有证明达到")
			}
		}
		if len(rp.Blockers) > 0 {
			add("队员报告过阻碍")
		}
	}
	for _, ev := range evs {
		switch ev.Type {
		case core.EvToolResult:
			var p core.ToolResultPayload
			if json.Unmarshal(ev.Payload, &p) != nil {
				continue
			}
			switch {
			case tr.Audit(p.Name) != "":
				add(tr.Audit(p.Name))
			}
			if strings.Contains(p.Content, runrec.OtherRunWarning) {
				add("访问了其他任务的目录")
			}
		case core.EvToolCalled:
			var p core.ToolCalledPayload
			if json.Unmarshal(ev.Payload, &p) == nil && p.Name == ventTool {
				add("有成员写了树洞")
			}
		case core.EvAgentError:
			var p core.AgentErrorPayload
			if json.Unmarshal(ev.Payload, &p) == nil && strings.Contains(p.Message, "不存在的工具") {
				add("有模型编造工具名被停下")
			}
		}
	}
	return out
}

// maybeAudit starts an audit of a team run that just ended, when its
// project audits risky runs and the run shows a risk sign.
func (m *Module) maybeAudit(ctx context.Context, runID string) {
	st := m.st
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	run, err := st.GetRun(ctx, runID)
	if err != nil || run.Kind != core.RunTeam {
		return
	}
	set, err := st.ProjectAuditor(ctx, run.ProjectID)
	if err != nil || !set.Auto || set.Model == "" {
		return
	}
	ar := &auditRun{m: m, target: run}
	evs, err := ar.load(ctx)
	if err != nil {
		return
	}
	reasons := riskReasons(run, evs, m.h.Traits())
	if len(reasons) == 0 {
		return
	}
	if _, err := m.StartAudit(ctx, AuditRequest{TargetRunID: runID, Trigger: core.AuditRisk, Reasons: reasons}); err != nil {
		m.log.Warn("risk audit", "run", runID, "err", err)
	}
}
