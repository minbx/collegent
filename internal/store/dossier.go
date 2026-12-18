package store

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/store/dbgen"
)

// DossierRecord is an agent record with the run it came from.
type DossierRecord struct {
	core.AgentRecord `tstype:",extends"`
	RunCreatedAt     string `json:"run_created_at"`
	RunLabel         string `json:"run_label"`
	RunTeam          string `json:"run_team"`
	RunStatus        string `json:"run_status"`
}

func (s *Store) UpsertAgentRecord(ctx context.Context, rec core.AgentRecord) error {
	b, _ := json.Marshal(rec.Facts)
	return s.q.UpsertAgentRecord(ctx, dbgen.UpsertAgentRecordParams{
		RunID: rec.RunID, AgentID: rec.AgentID, Model: rec.Model, Endpoint: rec.Endpoint, Name: rec.Name,
		Track: rec.Track, DutyKind: string(rec.DutyKind), Duty: rec.Duty, ProjectID: rec.ProjectID, Facts: b,
	})
}

func toAgentRecord(r dbgen.AgentRecord) core.AgentRecord {
	rec := core.AgentRecord{RunID: r.RunID, AgentID: r.AgentID, Model: r.Model, Endpoint: r.Endpoint, Name: r.Name,
		Track: r.Track, DutyKind: core.DutyKind(r.DutyKind), Duty: r.Duty, ProjectID: r.ProjectID, CreatedAt: r.CreatedAt}
	_ = json.Unmarshal(r.Facts, &rec.Facts)
	return rec
}

func (s *Store) ListRunAgentRecords(ctx context.Context, runID string) ([]core.AgentRecord, error) {
	rows, err := s.q.ListRunAgentRecords(ctx, runID)
	if err != nil {
		if isInvalidInput(err) {
			return []core.AgentRecord{}, nil
		}
		return nil, err
	}
	out := make([]core.AgentRecord, 0, len(rows))
	for _, r := range rows {
		out = append(out, toAgentRecord(r))
	}
	return out, nil
}

// ListAgentRecords lists records of a project ("" = all) and a model ("" =
// all), newest run first.
func (s *Store) ListAgentRecords(ctx context.Context, project, model string) ([]DossierRecord, error) {
	rows, err := s.q.ListAgentRecords(ctx, dbgen.ListAgentRecordsParams{Project: project, Model: model})
	if err != nil {
		return nil, err
	}
	out := make([]DossierRecord, 0, len(rows))
	for _, r := range rows {
		rec := toAgentRecord(dbgen.AgentRecord{RunID: r.RunID, AgentID: r.AgentID, Model: r.Model, Endpoint: r.Endpoint,
			Name: r.Name, Track: r.Track, DutyKind: r.DutyKind, Duty: r.Duty, ProjectID: r.ProjectID, Facts: r.Facts, CreatedAt: r.CreatedAt})
		label := r.RunLabel
		if label == "" {
			label = clip(r.RunPrompt, 80)
		}
		out = append(out, DossierRecord{AgentRecord: rec, RunCreatedAt: r.RunCreatedAt.UTC().Format("2006-01-02T15:04:05Z"),
			RunLabel: label, RunTeam: r.RunTeam, RunStatus: r.RunStatus})
	}
	return out, nil
}

// SetAgentRecordDutyKind corrects a craft record's kind of work.
func (s *Store) SetAgentRecordDutyKind(ctx context.Context, runID, agentID, model string, k core.DutyKind) error {
	n, err := s.q.SetAgentRecordDutyKind(ctx, dbgen.SetAgentRecordDutyKindParams{RunID: runID, AgentID: agentID, Model: model, DutyKind: string(k)})
	if err != nil {
		if isInvalidInput(err) {
			return ErrNotFound
		}
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// TeamRunsWithoutRecords lists finished team runs not yet in the dossier.
func (s *Store) TeamRunsWithoutRecords(ctx context.Context) ([]string, error) {
	return s.q.TeamRunsWithoutRecords(ctx)
}

func (s *Store) UpsertAgentScore(ctx context.Context, sc core.AgentScore) error {
	if sc.Dims == nil {
		sc.Dims = map[string]int{}
	}
	b, _ := json.Marshal(sc.Dims)
	err := s.q.UpsertAgentScore(ctx, dbgen.UpsertAgentScoreParams{RunID: sc.RunID, AgentID: sc.AgentID, Model: sc.Model, RaterID: sc.RaterID, Dims: b, Note: sc.Note})
	if isForeignKey(err) || isInvalidInput(err) {
		return ErrNotFound
	}
	return err
}

func (s *Store) DeleteAgentScore(ctx context.Context, runID, agentID, model, raterID string) error {
	n, err := s.q.DeleteAgentScore(ctx, dbgen.DeleteAgentScoreParams{RunID: runID, AgentID: agentID, Model: model, RaterID: raterID})
	if err != nil {
		if isInvalidInput(err) {
			return ErrNotFound
		}
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

func toAgentScore(runID, agentID, model, raterID string, dims []byte, note, rater string, r dbgen.AgentScore) core.AgentScore {
	sc := core.AgentScore{RunID: runID, AgentID: agentID, Model: model, RaterID: raterID, Rater: rater, Note: note,
		UpdatedAt: r.UpdatedAt, Dims: map[string]int{}}
	_ = json.Unmarshal(dims, &sc.Dims)
	return sc
}

func (s *Store) ListRunAgentScores(ctx context.Context, runID string) ([]core.AgentScore, error) {
	rows, err := s.q.ListRunAgentScores(ctx, runID)
	if err != nil {
		if isInvalidInput(err) {
			return []core.AgentScore{}, nil
		}
		return nil, err
	}
	out := make([]core.AgentScore, 0, len(rows))
	for _, r := range rows {
		out = append(out, toAgentScore(r.RunID, r.AgentID, r.Model, r.RaterID, r.Dims, r.Note, r.Rater, dbgen.AgentScore{UpdatedAt: r.UpdatedAt}))
	}
	return out, nil
}

func (s *Store) ListAgentScores(ctx context.Context, project, model string) ([]core.AgentScore, error) {
	rows, err := s.q.ListAgentScores(ctx, dbgen.ListAgentScoresParams{Project: project, Model: model})
	if err != nil {
		return nil, err
	}
	out := make([]core.AgentScore, 0, len(rows))
	for _, r := range rows {
		out = append(out, toAgentScore(r.RunID, r.AgentID, r.Model, r.RaterID, r.Dims, r.Note, r.Rater, dbgen.AgentScore{UpdatedAt: r.UpdatedAt}))
	}
	return out, nil
}

func isForeignKey(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23503"
}

func clip(s string, n int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= n {
		return string(r)
	}
	return string(r[:n]) + "…"
}

// AuditFindingsByRun maps audited runs to the findings of their finished audits.
func (s *Store) AuditFindingsByRun(ctx context.Context) (map[string][]core.AuditFinding, error) {
	rows, err := s.q.ListFinishedAuditFindings(ctx)
	if err != nil {
		return nil, err
	}
	out := map[string][]core.AuditFinding{}
	for _, r := range rows {
		var fs []core.AuditFinding
		if json.Unmarshal(r.Findings, &fs) == nil {
			out[r.TargetRunID] = append(out[r.TargetRunID], fs...)
		}
	}
	return out, nil
}
