// Package auditmod is the auditor: an independent model with read-only
// access to a finished run's record that reports to the user, not to the
// Commander; and the vent (confidential_note) only the auditor and the user
// read.
package auditmod

import (
	"context"
	"log/slog"

	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/module"
	"github.com/minbx/collegent/internal/prompts"
	"github.com/minbx/collegent/internal/store"
	"github.com/minbx/collegent/internal/tools"
)

// Store is what audits read and keep.
type Store interface {
	GetRun(ctx context.Context, id string) (core.Run, error)
	GetMission(ctx context.Context, id string) (core.Mission, error)
	ListRunEvents(ctx context.Context, runID string, afterID int64, limit int) ([]core.Event, error)
	ListRunNotes(ctx context.Context, runID string) ([]core.Note, error)
	ListRunMilestones(ctx context.Context, runID string) ([]core.Milestone, error)
	ProjectAuditor(ctx context.Context, projectID string) (core.ProjectAuditor, error)
	CreateAudit(ctx context.Context, n store.NewAudit) (core.Audit, error)
	FinishAudit(ctx context.Context, runID, summary string, fs []core.AuditFinding) error
	ListTargetAudits(ctx context.Context, targetRunID string) ([]core.Audit, error)
	ListAudits(ctx context.Context, project string, limit int) ([]core.Audit, error)
	SetProjectAuditor(ctx context.Context, projectID string, a core.ProjectAuditor) error
}

// Module is the auditor.
type Module struct {
	st   Store
	log  *slog.Logger
	h    module.Host
	http module.HTTP
}

// New is the auditor over st.
func New(st Store, log *slog.Logger) *Module {
	if log == nil {
		log = slog.Default()
	}
	return &Module{st: st, log: log}
}

func (m *Module) ID() string { return "audit" }

func (m *Module) Bind(h module.Host) { m.h = h }

// Tools: members and the leader have the vent; the Commander may ask for
// an audit. The auditor's own tools are its run's (StartAudit).
func (m *Module) Tools(_ context.Context, s module.Seat) []tools.Tool {
	switch s.Role {
	case prompts.Member, prompts.Leader:
		return []tools.Tool{confidentialTool()}
	case prompts.Commander:
		return m.commanderTools(s)
	}
	return nil
}

func (m *Module) ToolTraits() []module.ToolTrait {
	out := []module.ToolTrait{
		{Name: ventTool, Group: "member", Progress: "私下记了一笔",
			Catalog: "私下记一笔（树洞）：队友和队长都看不到，审计员和用户能看（引用了它的审计报告，主智能体也能读到）；队员和队长都有。"},
		{Name: "request_audit", Group: "commander",
			Catalog: "请独立审计员审查一次已结束的任务；不是用户要求的要先经用户批准。报告直接给用户，结束后主智能体也能用 get_run 读到。"},
	}
	for _, t := range (&auditRun{}).tools() {
		out = append(out, module.ToolTrait{Name: t.Spec().Name})
	}
	return out
}

// RunEnded audits a team run that ended with a risk sign, in a project that
// audits those.
func (m *Module) RunEnded(_ context.Context, e module.RunEnd) {
	if !e.Team {
		return
	}
	m.h.Background(func(ctx context.Context) {
		if ctx.Err() != nil {
			return
		}
		m.maybeAudit(ctx, e.RunID)
	})
}

// endpointOK reports whether an endpoint is configured and has its key.
func (m *Module) endpointOK(id string) bool {
	ep, ok := m.h.Endpoint(id)
	return ok && ep.Available()
}
