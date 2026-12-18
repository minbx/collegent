package store

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/jackc/pgx/v5"

	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/store/dbgen"
)

// ProjectAuditor returns a project's auditor setting (zero: off).
func (s *Store) ProjectAuditor(ctx context.Context, projectID string) (core.ProjectAuditor, error) {
	var a core.ProjectAuditor
	if projectID == "" {
		p, err := s.q.DefaultProject(ctx)
		if err != nil {
			return a, err
		}
		_ = json.Unmarshal(p.Auditor, &a)
		return a, nil
	}
	p, err := s.q.GetProject(ctx, projectID)
	if errors.Is(err, pgx.ErrNoRows) || isInvalidInput(err) {
		return a, ErrNotFound
	}
	if err != nil {
		return a, err
	}
	_ = json.Unmarshal(p.Auditor, &a)
	return a, nil
}

func (s *Store) SetProjectAuditor(ctx context.Context, projectID string, a core.ProjectAuditor) error {
	b, _ := json.Marshal(a)
	return s.q.SetProjectAuditor(ctx, dbgen.SetProjectAuditorParams{ID: projectID, Auditor: b})
}

type NewAudit struct {
	RunID, TargetRunID, Trigger, RequestedBy string
	Reasons                                  []string
}

func (s *Store) CreateAudit(ctx context.Context, n NewAudit) (core.Audit, error) {
	if n.Reasons == nil {
		n.Reasons = []string{}
	}
	rs, _ := json.Marshal(n.Reasons)
	a, err := s.q.CreateAudit(ctx, dbgen.CreateAuditParams{RunID: n.RunID, TargetRunID: n.TargetRunID, Trigger: n.Trigger, Reasons: rs, RequestedBy: n.RequestedBy})
	if err != nil {
		return core.Audit{}, err
	}
	return toAudit(a.ID, a.RunID, a.TargetRunID, a.Trigger, a.Reasons, a.RequestedBy, a.Summary, a.Findings, a), nil
}

func (s *Store) FinishAudit(ctx context.Context, runID, summary string, fs []core.AuditFinding) error {
	if fs == nil {
		fs = []core.AuditFinding{}
	}
	b, _ := json.Marshal(fs)
	return s.q.FinishAudit(ctx, dbgen.FinishAuditParams{RunID: runID, Summary: summary, Findings: b})
}

func (s *Store) GetAuditByRun(ctx context.Context, runID string) (core.Audit, error) {
	a, err := s.q.GetAuditByRun(ctx, runID)
	if errors.Is(err, pgx.ErrNoRows) || isInvalidInput(err) {
		return core.Audit{}, ErrNotFound
	}
	if err != nil {
		return core.Audit{}, err
	}
	return toAudit(a.ID, a.RunID, a.TargetRunID, a.Trigger, a.Reasons, a.RequestedBy, a.Summary, a.Findings, a), nil
}

// ListTargetAudits lists the audits of a run, newest first.
func (s *Store) ListTargetAudits(ctx context.Context, targetRunID string) ([]core.Audit, error) {
	rows, err := s.q.ListTargetAudits(ctx, targetRunID)
	if err != nil {
		if isInvalidInput(err) {
			return []core.Audit{}, nil
		}
		return nil, err
	}
	out := make([]core.Audit, 0, len(rows))
	for _, r := range rows {
		a := toAudit(r.ID, r.RunID, r.TargetRunID, r.Trigger, r.Reasons, r.RequestedBy, r.Summary, r.Findings,
			dbgen.Audit{CreatedAt: r.CreatedAt, FinishedAt: r.FinishedAt})
		a.Status, a.ProjectID = core.RunStatus(r.RunStatus), r.ProjectID
		out = append(out, a)
	}
	return out, nil
}

// ListAudits lists recent audits of a project ("" = all), newest first.
func (s *Store) ListAudits(ctx context.Context, project string, limit int) ([]core.Audit, error) {
	rows, err := s.q.ListAudits(ctx, dbgen.ListAuditsParams{Project: project, Lim: int32(limit)})
	if err != nil {
		return nil, err
	}
	out := make([]core.Audit, 0, len(rows))
	for _, r := range rows {
		a := toAudit(r.ID, r.RunID, r.TargetRunID, r.Trigger, r.Reasons, r.RequestedBy, r.Summary, r.Findings,
			dbgen.Audit{CreatedAt: r.CreatedAt, FinishedAt: r.FinishedAt})
		a.Status, a.ProjectID, a.TargetTeam = core.RunStatus(r.RunStatus), r.ProjectID, r.TargetTeam
		a.TargetLabel = r.TargetLabel
		if a.TargetLabel == "" {
			a.TargetLabel = r.TargetPrompt
		}
		out = append(out, a)
	}
	return out, nil
}

func toAudit(id, runID, target, trigger string, reasons []byte, by, summary string, findings []byte, t dbgen.Audit) core.Audit {
	a := core.Audit{ID: id, RunID: runID, TargetRunID: target, Trigger: trigger, RequestedBy: by, Summary: summary,
		CreatedAt: t.CreatedAt, FinishedAt: t.FinishedAt, Reasons: []string{}, Findings: []core.AuditFinding{}}
	_ = json.Unmarshal(reasons, &a.Reasons)
	_ = json.Unmarshal(findings, &a.Findings)
	return a
}
