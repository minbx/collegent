// Package dossiermod is the model dossier: when a team run ends, each model
// in each seat gets a record of what the platform saw it do (facts). People
// score records on the run page; the dossier page sums records and scores
// per model and track, and the Commander reads it when it staffs a team.
package dossiermod

import (
	"context"
	"log/slog"
	"time"

	"github.com/minbx/collegent/internal/config"
	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/module"
	"github.com/minbx/collegent/internal/prompts"
	"github.com/minbx/collegent/internal/store"
	"github.com/minbx/collegent/internal/tools"
)

// Store is what the dossier keeps and reads.
type Store interface {
	GetRun(ctx context.Context, id string) (core.Run, error)
	ListRunEvents(ctx context.Context, runID string, afterID int64, limit int) ([]core.Event, error)
	TeamRunsWithoutRecords(ctx context.Context) ([]string, error)
	UpsertAgentRecord(ctx context.Context, rec core.AgentRecord) error
	ListRunAgentRecords(ctx context.Context, runID string) ([]core.AgentRecord, error)
	ListAgentRecords(ctx context.Context, project, model string) ([]store.DossierRecord, error)
	SetAgentRecordDutyKind(ctx context.Context, runID, agentID, model string, k core.DutyKind) error
	UpsertAgentScore(ctx context.Context, sc core.AgentScore) error
	DeleteAgentScore(ctx context.Context, runID, agentID, model, raterID string) error
	ListRunAgentScores(ctx context.Context, runID string) ([]core.AgentScore, error)
	ListAgentScores(ctx context.Context, project, model string) ([]core.AgentScore, error)
	// The auditors' findings go with the records they are about.
	ListTargetAudits(ctx context.Context, targetRunID string) ([]core.Audit, error)
	AuditFindingsByRun(ctx context.Context) (map[string][]core.AuditFinding, error)
}

// Module is the model dossier.
type Module struct {
	st   Store
	log  *slog.Logger
	h    module.Host
	http module.HTTP
}

// New is the dossier over st.
func New(st Store, log *slog.Logger) *Module {
	if log == nil {
		log = slog.Default()
	}
	return &Module{st: st, log: log}
}

func (m *Module) ID() string { return "dossier" }

func (m *Module) Bind(h module.Host) { m.h = h }

// RunEnded writes the records of a team run that ended, in the background.
func (m *Module) RunEnded(ctx context.Context, e module.RunEnd) {
	if !e.Team {
		return
	}
	m.h.Background(func(ctx context.Context) {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
		defer cancel()
		if err := m.Record(ctx, e.RunID); err != nil {
			m.log.Warn("dossier record", "run", e.RunID, "err", err)
		}
	})
}

func (m *Module) Tools(_ context.Context, s module.Seat) []tools.Tool {
	if s.Role != prompts.Commander {
		return nil
	}
	return m.commanderTools()
}

func (m *Module) ToolTraits() []module.ToolTrait {
	return []module.ToolTrait{{Name: "get_dossier", Group: "commander", ReadOnly: true,
		Catalog: "查看模型档案（某个岗位上各模型的评分分布、评语和平台记录，不含总分和排名）。"}}
}

// Record writes the dossier records of a finished team run.
func (m *Module) Record(ctx context.Context, runID string) error {
	st := m.st
	run, err := st.GetRun(ctx, runID)
	if err != nil {
		return err
	}
	if run.Kind != core.RunTeam || run.Team == nil || run.Status == core.RunRunning {
		return nil
	}
	var evs []core.Event
	var after int64
	for {
		page, err := st.ListRunEvents(ctx, runID, after, 1000)
		if err != nil {
			return err
		}
		evs = append(evs, page...)
		if len(page) < 1000 {
			break
		}
		after = page[len(page)-1].ID
	}
	for _, rec := range agentRecords(run, evs, m.h.Traits()) {
		// The offline mock does not really work; its seats are no record of a model.
		if ep, ok := m.h.Endpoint(rec.Endpoint); ok && ep.Protocol == config.ProtoMock {
			continue
		}
		if err := st.UpsertAgentRecord(ctx, rec); err != nil {
			return err
		}
	}
	return nil
}

// Start writes records for finished team runs from before the dossier
// existed, in the background.
func (m *Module) Start(context.Context) { m.h.Background(m.backfill) }

func (m *Module) backfill(ctx context.Context) {
	ids, err := m.st.TeamRunsWithoutRecords(ctx)
	if err != nil {
		m.log.Warn("dossier backfill", "err", err)
		return
	}
	for _, id := range ids {
		if err := m.Record(ctx, id); err != nil {
			m.log.Warn("dossier backfill", "run", id, "err", err)
		}
	}
	if len(ids) > 0 {
		m.log.Info("dossier backfilled", "runs", len(ids))
	}
}
