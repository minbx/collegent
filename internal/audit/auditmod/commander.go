package auditmod

import (
	"context"
	"fmt"
	"strings"

	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/module"
	"github.com/minbx/collegent/internal/tools"
)

// The Commander may ask for an audit; its own idea needs the user's
// approval.

type requestAuditInput struct {
	RunID           string `json:"run_id" jsonschema:"required"`
	Reason          string `json:"reason" jsonschema:"required,description=What makes the run doubtful"`
	Endpoint        string `json:"endpoint,omitempty"`
	Model           string `json:"model,omitempty"`
	RequestedByUser bool   `json:"requested_by_user" jsonschema:"required,description=true only when the user's own messages explicitly asked for an audit"`
}

func (m *Module) commanderTools(s module.Seat) []tools.Tool {
	return []tools.Tool{
		tools.NewFunc("request_audit",
			"Have the independent auditor review a finished run: it reads the whole record (messages, commands, files, members' confidential notes) and reports to the user directly, not to you. "+
				"Use it when a run's result is doubtful: claims that do not match the record, criteria claimed but not proven, blockers that were not resolved. "+
				"Your own idea needs the user's approval. Uses the project's auditor model unless one is given.",
			func(ctx context.Context, _ tools.Env, in requestAuditInput) (string, error) {
				run, err := m.st.GetRun(ctx, in.RunID)
				if err != nil {
					return "", fmt.Errorf("unknown run %q", in.RunID)
				}
				g, err := s.Gate.Pass(ctx, module.Action{Name: "request_audit", Title: "请审计员审查：" + tools.ClipLine(run.Prompt, 40), Detail: in.Reason, Reason: in.Reason, Explicit: in.RequestedByUser})
				if err != nil {
					return module.Declined(err)
				}
				trigger := core.AuditCommander
				if in.RequestedByUser {
					trigger = core.AuditManual
				}
				reasons := []string{"主智能体提出：" + strings.TrimSpace(in.Reason)}
				audit, err := m.StartAudit(ctx, AuditRequest{TargetRunID: run.ID, Endpoint: in.Endpoint, Model: in.Model, Trigger: trigger, Reasons: reasons, UserID: s.Gate.User()})
				if err != nil {
					s.Gate.Done(g, err.Error())
					return "", err
				}
				s.Gate.Started(g, audit.ID)
				return tools.ToJSON(map[string]any{"audit_run_id": audit.ID,
					"note": "审计员开始审查了。它的报告直接给用户，显示在被审计任务的执行页和「审计」页。审计结束后你可以用 get_run 查看这次审计执行（audit_run_id）的结论；转述时照审计员的原意，不要改动它的判断和归属。"}), nil
			}),
	}
}
