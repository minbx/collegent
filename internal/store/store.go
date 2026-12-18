// Package store wraps the sqlc-generated queries with domain types.
package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"

	"github.com/minbx/collegent/db"
	"github.com/minbx/collegent/internal/auth"
	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/store/dbgen"
)

var (
	ErrNotFound = errors.New("not found")
	ErrConflict = errors.New("already exists")
)

type Store struct {
	pool *pgxpool.Pool
	q    *dbgen.Queries
}

// Open connects to Postgres, retrying until ctx expires (the database
// container may still be starting), then applies migrations.
func Open(ctx context.Context, dsn string) (*Store, error) {
	var pool *pgxpool.Pool
	var err error
	for {
		pool, err = pgxpool.New(ctx, dsn)
		if err == nil {
			if err = pool.Ping(ctx); err == nil {
				break
			}
			pool.Close()
		}
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("connect postgres: %w", err)
		case <-time.After(time.Second):
		}
	}
	if err := migrate(pool); err != nil {
		pool.Close()
		return nil, err
	}
	return &Store{pool: pool, q: dbgen.New(pool)}, nil
}

func migrate(pool *pgxpool.Pool) error {
	sqlDB := stdlib.OpenDBFromPool(pool)
	defer sqlDB.Close()
	goose.SetBaseFS(db.Migrations)
	goose.SetLogger(goose.NopLogger())
	if err := goose.SetDialect("postgres"); err != nil {
		return err
	}
	if err := goose.Up(sqlDB, "migrations"); err != nil {
		return fmt.Errorf("migrate: %w", err)
	}
	return nil
}

func (s *Store) Close() { s.pool.Close() }

func (s *Store) Ping(ctx context.Context) error { return s.pool.Ping(ctx) }

// ---- runs ----

// NewRun describes a run to create.
type NewRun struct {
	Kind      core.RunKind
	Endpoint  string
	Model     string
	Prompt    string
	TeamID    string
	TeamName  string
	Team      *core.TeamConfig
	CreatedBy string
	ContestID string
	MissionID string
	Label     string // the mission's short title
	Stage     string // part in a review mission (target, review, response)
	ProjectID string
	Tools     *core.ToolSnapshot
}

func (s *Store) CreateRun(ctx context.Context, n NewRun) (core.Run, error) {
	var snap json.RawMessage
	if n.Team != nil {
		snap, _ = json.Marshal(n.Team)
	}
	var toolSnap json.RawMessage
	if n.Tools != nil {
		toolSnap, _ = json.Marshal(n.Tools)
	}
	r, err := s.q.CreateRun(ctx, dbgen.CreateRunParams{
		Status: string(core.RunRunning), Endpoint: n.Endpoint, Model: n.Model, Prompt: n.Prompt,
		Kind: string(n.Kind), TeamID: strPtr(n.TeamID), TeamName: n.TeamName, TeamSnapshot: snap,
		CreatedBy: strPtr(n.CreatedBy), ContestID: strPtr(n.ContestID), ToolSnapshot: toolSnap,
		MissionID: strPtr(n.MissionID), Label: n.Label, Stage: n.Stage, ProjectID: n.ProjectID,
	})
	if err != nil {
		return core.Run{}, err
	}
	return toRun(r), nil
}

func (s *Store) SetRunReport(ctx context.Context, id string, rep core.TeamReport) error {
	raw, _ := json.Marshal(rep)
	return s.q.SetRunReport(ctx, dbgen.SetRunReportParams{ID: id, Report: raw})
}

func (s *Store) FinishRun(ctx context.Context, id string, p core.RunFinishedPayload) error {
	usage, _ := json.Marshal(p.Usage)
	return s.q.FinishRun(ctx, dbgen.FinishRunParams{
		ID: id, Status: string(p.Status), FinalText: p.FinalText, Error: p.Error,
		Usage: usage, CostUsd: p.CostUSD,
	})
}

// SetRunPauseReason records why a run was paused (the resume clears it).
func (s *Store) SetRunPauseReason(ctx context.Context, id, reason string) error {
	return s.q.SetRunPauseReason(ctx, dbgen.SetRunPauseReasonParams{ID: id, PauseReason: &reason})
}

// SetRunUsage records what a run has spent so far; it leaves runs that
// have finished alone, so a late write never overwrites the final totals.
func (s *Store) SetRunUsage(ctx context.Context, id string, u core.Usage, cost float64) error {
	usage, _ := json.Marshal(u)
	return s.q.SetRunUsage(ctx, dbgen.SetRunUsageParams{ID: id, Usage: usage, CostUsd: cost})
}

func (s *Store) GetRun(ctx context.Context, id string) (core.Run, error) {
	r, err := s.q.GetRun(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) || isInvalidInput(err) {
		return core.Run{}, ErrNotFound
	}
	if err != nil {
		return core.Run{}, err
	}
	runs := []core.Run{toRun(r)}
	s.attachProgress(ctx, runs)
	s.attachActive(ctx, runs)
	return runs[0], nil
}

// ListRuns lists recent runs of a project ("" = all projects).
func (s *Store) ListRuns(ctx context.Context, project string, limit int) ([]core.Run, error) {
	rows, err := s.q.ListRuns(ctx, dbgen.ListRunsParams{Project: optPtr(project), Lim: int32(limit)})
	if err != nil {
		return nil, err
	}
	out := make([]core.Run, 0, len(rows))
	for _, r := range rows {
		out = append(out, toRun(r))
	}
	// The progress snapshots in one more query, so a list can say how far
	// each cut-off run got without a request per row.
	s.attachProgress(ctx, out)
	s.attachActive(ctx, out)
	return out, nil
}

// MarkInterruptedRuns fails runs left "running" by a previous process and
// appends the run.finished event live clients are waiting for. It returns
// their IDs so the platform can put them back to work.
func (s *Store) MarkInterruptedRuns(ctx context.Context) ([]string, error) {
	const msg = "server restarted while the run was in progress"
	rows, err := s.q.MarkInterruptedRuns(ctx, msg)
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(rows))
	for _, r := range rows {
		var u core.Usage
		_ = json.Unmarshal(r.Usage, &u)
		payload, _ := json.Marshal(core.RunFinishedPayload{Status: core.RunFailed, Error: msg, Usage: u, CostUSD: r.CostUsd})
		ev := core.Event{RunID: r.ID, Type: core.EvRunFinished, Payload: payload}
		if err := s.AppendEvent(ctx, &ev); err != nil {
			return ids, err
		}
		ids = append(ids, r.ID)
	}
	return ids, nil
}

func toRun(r dbgen.Run) core.Run {
	var u core.Usage
	_ = json.Unmarshal(r.Usage, &u)
	run := core.Run{
		ID: r.ID, Kind: core.RunKind(r.Kind), CreatedAt: r.CreatedAt, FinishedAt: r.FinishedAt,
		Status: core.RunStatus(r.Status), Endpoint: r.Endpoint, Model: r.Model, Prompt: r.Prompt,
		TeamName: r.TeamName, FinalText: r.FinalText, Error: r.Error, Usage: u, CostUSD: r.CostUsd, Label: r.Label, Stage: r.Stage, ProjectID: r.ProjectID,
	}
	if r.PauseReason != nil {
		run.PauseReason = *r.PauseReason
	}
	if r.TeamID != nil {
		run.TeamID = *r.TeamID
	}
	if r.ContestID != nil {
		run.ContestID = *r.ContestID
	}
	if r.MissionID != nil {
		run.MissionID = *r.MissionID
	}
	if len(r.TeamSnapshot) > 0 {
		var tc core.TeamConfig
		if json.Unmarshal(r.TeamSnapshot, &tc) == nil {
			run.Team = &tc
		}
	}
	if len(r.ToolSnapshot) > 0 {
		var ts core.ToolSnapshot
		if json.Unmarshal(r.ToolSnapshot, &ts) == nil {
			run.Tools = &ts
		}
	}
	if len(r.Report) > 0 {
		var rep core.TeamReport
		if json.Unmarshal(r.Report, &rep) == nil {
			run.Report = &rep
		}
	}
	return run
}

// ---- events ----

// AppendEvent persists ev and fills in its ID and timestamp.
func (s *Store) AppendEvent(ctx context.Context, ev *core.Event) error {
	row, err := s.q.InsertEvent(ctx, dbgen.InsertEventParams{
		RunID: strPtr(ev.RunID), ConversationID: strPtr(ev.ConversationID), AgentID: ev.AgentID, ParentID: pgInt8(ev.ParentID),
		Type: string(ev.Type), Payload: ev.Payload,
	})
	if err != nil {
		return err
	}
	ev.ID, ev.TS = row.ID, row.Ts
	return nil
}

func (s *Store) ListMissionMessages(ctx context.Context, missionID string) ([]core.MissionMessage, error) {
	rows, err := s.q.ListMissionMessages(ctx, &missionID)
	if err != nil {
		return nil, err
	}
	out := make([]core.MissionMessage, 0, len(rows))
	for _, r := range rows {
		m := core.MissionMessage{ID: r.ID, TS: r.Ts}
		if json.Unmarshal(r.Payload, &m.Message) == nil {
			out = append(out, m)
		}
	}
	return out, nil
}

func (s *Store) ListRunEvents(ctx context.Context, runID string, afterID int64, limit int) ([]core.Event, error) {
	rows, err := s.q.ListRunEvents(ctx, dbgen.ListRunEventsParams{RunID: &runID, ID: afterID, Limit: int32(limit)})
	if err != nil {
		return nil, err
	}
	out := make([]core.Event, 0, len(rows))
	for _, r := range rows {
		ev := core.Event{ID: r.ID, TS: r.Ts, AgentID: r.AgentID, Type: core.EventType(r.Type), Payload: r.Payload}
		if r.RunID != nil {
			ev.RunID = *r.RunID
		}
		if r.ParentID.Valid {
			ev.ParentID = r.ParentID.Int64
		}
		out = append(out, ev)
	}
	return out, nil
}

// ---- sources ----

func (s *Store) InsertSource(ctx context.Context, runID, conversationID, url, finalURL, title, content string) (core.Source, error) {
	row, err := s.q.InsertSource(ctx, dbgen.InsertSourceParams{
		RunID: strPtr(runID), ConversationID: strPtr(conversationID), Url: url, FinalUrl: finalURL, Title: title, Content: content,
	})
	if err != nil {
		return core.Source{}, err
	}
	return core.Source{ID: row.ID, RunID: runID, URL: finalURL, Title: title, FetchedAt: row.FetchedAt, Chars: len([]rune(content))}, nil
}

func (s *Store) ListRunSources(ctx context.Context, runID string) ([]core.Source, error) {
	rows, err := s.q.ListRunSources(ctx, &runID)
	if err != nil {
		return nil, err
	}
	out := make([]core.Source, 0, len(rows))
	for _, r := range rows {
		out = append(out, core.Source{ID: r.ID, RunID: runID, URL: r.FinalUrl, Title: r.Title, FetchedAt: r.FetchedAt, Chars: int(r.Chars)})
	}
	return out, nil
}

func strPtr(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func pgInt8(v int64) pgtype.Int8 { return pgtype.Int8{Int64: v, Valid: v != 0} }

// CountRunSources counts how many of ids are sources of runID.
func (s *Store) CountRunSources(ctx context.Context, runID string, ids []string) (int, error) {
	n, err := s.q.CountRunSources(ctx, dbgen.CountRunSourcesParams{RunID: &runID, Ids: ids})
	return int(n), err
}

// ---- notes ----

func (s *Store) InsertNote(ctx context.Context, n core.Note) (core.Note, error) {
	if n.SourceIDs == nil {
		n.SourceIDs = []string{}
	}
	if n.BasedOn == nil {
		n.BasedOn = []string{}
	}
	if n.Kind == "" {
		n.Kind = core.NoteClue
	}
	fields, err := json.Marshal(nonNilMap(n.Fields))
	if err != nil {
		return core.Note{}, err
	}
	row, err := s.q.InsertNote(ctx, dbgen.InsertNoteParams{
		RunID: n.RunID, Author: n.Author, MilestoneID: n.MilestoneID, Content: n.Content, SourceIds: n.SourceIDs,
		Ref: n.Ref, Kind: string(n.Kind), BasedOn: n.BasedOn,
		Commands: nonNil(n.Commands), Files: nonNil(n.Files), Answers: n.Answers, Supersedes: n.Supersedes,
		Tags: nonNil(n.Tags), Fields: fields,
	})
	if err != nil {
		return core.Note{}, err
	}
	return toNote(row), nil
}

func (s *Store) ListRunNotes(ctx context.Context, runID string) ([]core.Note, error) {
	rows, err := s.q.ListRunNotes(ctx, runID)
	if err != nil {
		return nil, err
	}
	out := make([]core.Note, 0, len(rows))
	for _, r := range rows {
		out = append(out, toNote(r))
	}
	return out, nil
}

func toNote(r dbgen.Note) core.Note {
	n := core.Note{
		ID: r.ID, RunID: r.RunID, Ref: r.Ref, Author: r.Author, Kind: core.NoteKind(r.Kind), MilestoneID: r.MilestoneID,
		Content: r.Content, SourceIDs: nonNil(r.SourceIds), BasedOn: nonNil(r.BasedOn), Status: core.NoteStatus(r.Status),
		ReviewNote: r.ReviewNote, ReviewedBy: r.ReviewedBy, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
		Commands: nonNil(r.Commands), Files: nonNil(r.Files), Answers: r.Answers, Supersedes: r.Supersedes,
		SupersededBy: r.SupersededBy, Tags: nonNil(r.Tags),
	}
	if len(r.Fields) > 0 {
		_ = json.Unmarshal(r.Fields, &n.Fields)
		if len(n.Fields) == 0 {
			n.Fields = nil
		}
	}
	return n
}

func nonNilMap(m map[string]string) map[string]string {
	if m == nil {
		return map[string]string{}
	}
	return m
}

// SetNoteSupersededBy marks a note as replaced by another (by ID); the old
// note stays on the board.
func (s *Store) SetNoteSupersededBy(ctx context.Context, runID, noteID, by string) (core.Note, error) {
	row, err := s.q.SetNoteSupersededBy(ctx, dbgen.SetNoteSupersededByParams{ID: noteID, RunID: runID, SupersededBy: by})
	if errors.Is(err, pgx.ErrNoRows) {
		return core.Note{}, ErrNotFound
	}
	if err != nil {
		return core.Note{}, err
	}
	return toNote(row), nil
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

// ReviewNote sets a whiteboard item's status (by the team leader).
func (s *Store) ReviewNote(ctx context.Context, runID, noteID string, status core.NoteStatus, comment, by string) (core.Note, error) {
	row, err := s.q.ReviewNote(ctx, dbgen.ReviewNoteParams{ID: noteID, RunID: runID, Status: string(status), ReviewNote: comment, ReviewedBy: by})
	if errors.Is(err, pgx.ErrNoRows) {
		return core.Note{}, ErrNotFound
	}
	if err != nil {
		return core.Note{}, err
	}
	return toNote(row), nil
}

// ListArchivedNotes returns the whiteboard notes of finished missions,
// newest first, with the sources they cite.
func (s *Store) ListArchivedNotes(ctx context.Context, project string, limit int) ([]core.KBEntry, error) {
	rows, err := s.q.ListArchivedNotes(ctx, dbgen.ListArchivedNotesParams{Project: optPtr(project), Lim: int32(limit)})
	if err != nil {
		return nil, err
	}
	var ids []string
	for _, r := range rows {
		ids = append(ids, r.SourceIds...)
	}
	srcs := map[string]core.KBSource{}
	if len(ids) > 0 {
		found, err := s.q.SourcesByIDs(ctx, ids)
		if err != nil {
			return nil, err
		}
		for _, f := range found {
			srcs[f.ID] = core.KBSource{URL: f.Url, Title: f.Title}
		}
	}
	out := make([]core.KBEntry, 0, len(rows))
	for _, r := range rows {
		n := toNote(dbgen.Note{
			ID: r.ID, RunID: r.RunID, Author: r.Author, MilestoneID: r.MilestoneID, Content: r.Content, SourceIds: r.SourceIds,
			CreatedAt: r.CreatedAt, Ref: r.Ref, Kind: r.Kind, BasedOn: r.BasedOn, Status: r.Status, ReviewNote: r.ReviewNote,
			ReviewedBy: r.ReviewedBy, UpdatedAt: r.UpdatedAt,
		})
		e := core.KBEntry{Note: n, TeamName: r.TeamName, MissionID: r.MissionID, MissionTitle: r.MissionTitle, FinishedAt: r.MissionFinishedAt, Sources: []core.KBSource{}}
		for _, id := range n.SourceIDs {
			if src, ok := srcs[id]; ok {
				e.Sources = append(e.Sources, src)
			}
		}
		out = append(out, e)
	}
	return out, nil
}

// ---- memos ----

func (s *Store) InsertMemo(ctx context.Context, m core.Memo) (core.Memo, error) {
	row, err := s.q.InsertMemo(ctx, dbgen.InsertMemoParams{RunID: m.RunID, AgentID: m.AgentID, Content: m.Content})
	if err != nil {
		return core.Memo{}, err
	}
	return core.Memo{ID: row.ID, RunID: row.RunID, AgentID: row.AgentID, Content: row.Content, CreatedAt: row.CreatedAt}, nil
}

func (s *Store) ListRunMemos(ctx context.Context, runID string) ([]core.Memo, error) {
	rows, err := s.q.ListRunMemos(ctx, runID)
	if err != nil {
		return nil, err
	}
	out := make([]core.Memo, 0, len(rows))
	for _, r := range rows {
		out = append(out, core.Memo{ID: r.ID, RunID: r.RunID, AgentID: r.AgentID, Content: r.Content, CreatedAt: r.CreatedAt})
	}
	return out, nil
}

// ---- missions ----

type NewMission struct {
	Title          string
	Kind           string
	ConversationID string
	CreatedBy      string
	UseKB          bool
	Dispatched     bool
	Label          string // short title for lists
	Mode           string // how its teams work together
	ProjectID      string
	Acceptance     []string // what "done" means; the reports answer each
	AcceptanceBy   string   // user | commander | team | ""
	BudgetMinutes  int      // 0 = the platform's run limit
	NoteFields     []string // the fields its whiteboard notes may fill in
}

func toMission(m dbgen.Mission) core.Mission {
	out := core.Mission{ID: m.ID, ProjectID: m.ProjectID, CreatedAt: m.CreatedAt, Title: m.Title, Label: m.Label, Mode: m.Mode, Kind: m.Kind, UseKB: m.UseKb, Dispatched: m.Dispatched, FinishedAt: m.FinishedAt}
	if m.ConversationID != nil {
		out.ConversationID = *m.ConversationID
	}
	_ = json.Unmarshal(m.Acceptance, &out.Acceptance)
	out.AcceptanceBy, out.BudgetMinutes = m.AcceptanceBy, int(m.BudgetMinutes)
	if len(m.NoteFields) > 0 {
		out.NoteFields = m.NoteFields
	}
	return out
}

func acceptanceJSON(a []string) []byte {
	if a == nil {
		a = []string{}
	}
	b, _ := json.Marshal(a)
	return b
}

func (s *Store) CreateMission(ctx context.Context, n NewMission) (core.Mission, error) {
	m, err := s.q.CreateMission(ctx, dbgen.CreateMissionParams{
		Title: n.Title, Kind: n.Kind, ConversationID: strPtr(n.ConversationID), CreatedBy: strPtr(n.CreatedBy),
		UseKb: n.UseKB, Dispatched: n.Dispatched, Label: n.Label, Mode: n.Mode, ProjectID: n.ProjectID,
		Acceptance: acceptanceJSON(n.Acceptance), BudgetMinutes: int32(max(n.BudgetMinutes, 0)), AcceptanceBy: n.AcceptanceBy,
		NoteFields: nonNil(n.NoteFields),
	})
	if err != nil {
		return core.Mission{}, err
	}
	return toMission(m), nil
}

// SetMissionLabel sets a mission's short title and copies it to its runs.
func (s *Store) SetMissionLabel(ctx context.Context, id, label string) error {
	if err := s.q.SetMissionLabel(ctx, dbgen.SetMissionLabelParams{ID: id, Label: label}); err != nil {
		return err
	}
	return s.q.SetMissionRunsLabel(ctx, dbgen.SetMissionRunsLabelParams{MissionID: &id, Label: label})
}

func (s *Store) ListUnlabeledMissions(ctx context.Context) ([]core.Mission, error) {
	rows, err := s.q.ListUnlabeledMissions(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]core.Mission, 0, len(rows))
	for _, m := range rows {
		out = append(out, toMission(m))
	}
	return out, nil
}

func (s *Store) GetMission(ctx context.Context, id string) (core.Mission, error) {
	m, err := s.q.GetMission(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) || isInvalidInput(err) {
		return core.Mission{}, ErrNotFound
	}
	if err != nil {
		return core.Mission{}, err
	}
	return toMission(m), nil
}

func (s *Store) ListMissions(ctx context.Context, project string, limit int) ([]core.Mission, error) {
	rows, err := s.q.ListMissions(ctx, dbgen.ListMissionsParams{Project: optPtr(project), Lim: int32(limit)})
	if err != nil {
		return nil, err
	}
	out := make([]core.Mission, 0, len(rows))
	for _, r := range rows {
		out = append(out, toMission(r))
	}
	return out, nil
}

func (s *Store) ListMissionRuns(ctx context.Context, id string) ([]core.Run, error) {
	rows, err := s.q.ListMissionRuns(ctx, &id)
	if err != nil {
		return nil, err
	}
	out := make([]core.Run, 0, len(rows))
	for _, r := range rows {
		out = append(out, toRun(r))
	}
	return out, nil
}

// MissionNoteCounts returns the number of whiteboard notes per mission.
func (s *Store) MissionNoteCounts(ctx context.Context, ids []string) (map[string]int, error) {
	out := map[string]int{}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := s.q.MissionNoteCounts(ctx, ids)
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		out[r.MissionID] = int(r.Notes)
	}
	return out, nil
}

// MarkMissionDispatched records that all of a mission's runs were started
// and finishes it if they already ended. It reports whether it finished.
func (s *Store) MarkMissionDispatched(ctx context.Context, id string) (bool, error) {
	if err := s.q.MarkMissionDispatched(ctx, id); err != nil {
		return false, err
	}
	return s.FinishMissionIfDone(ctx, id)
}

// FinishMissionIfDone finishes a dispatched mission with no running runs.
func (s *Store) FinishMissionIfDone(ctx context.Context, id string) (bool, error) {
	n, err := s.q.FinishMissionIfDone(ctx, id)
	return n > 0, err
}

// MarkMissionNotified records that a mission's end notice reached its
// conversation (or was not needed).
func (s *Store) MarkMissionNotified(ctx context.Context, id string) error {
	return s.q.MarkMissionNotified(ctx, id)
}

// ListUnnotifiedMissions lists finished missions still owing their end
// notice (last 24 hours).
func (s *Store) ListUnnotifiedMissions(ctx context.Context) ([]string, error) {
	return s.q.ListUnnotifiedMissions(ctx)
}

// FinishIdleMissions closes missions left open by a previous process.
func (s *Store) FinishIdleMissions(ctx context.Context) error {
	return s.q.FinishIdleMissions(ctx)
}

// ---- milestones ----

// ReplaceMilestones replaces a run's milestone plan.
func (s *Store) ReplaceMilestones(ctx context.Context, runID string, ms []core.Milestone) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	q := s.q.WithTx(tx)
	if err := q.DeleteRunMilestones(ctx, runID); err != nil {
		return err
	}
	for i, m := range ms {
		if err := q.InsertMilestone(ctx, dbgen.InsertMilestoneParams{RunID: runID, ID: m.ID, Position: int32(i), Title: m.Title}); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

func (s *Store) UpdateMilestone(ctx context.Context, runID string, m core.Milestone) error {
	ids := m.EvidenceNoteIDs
	if ids == nil {
		ids = []string{}
	}
	return s.q.UpdateMilestone(ctx, dbgen.UpdateMilestoneParams{
		RunID: runID, ID: m.ID, Status: string(m.Status), EvidenceNoteIds: ids, Comment: m.Comment,
		Claimed: m.Claimed, Evidenced: m.Evidenced,
	})
}

func (s *Store) ListRunMilestones(ctx context.Context, runID string) ([]core.Milestone, error) {
	rows, err := s.q.ListRunMilestones(ctx, runID)
	if err != nil {
		return nil, err
	}
	out := make([]core.Milestone, 0, len(rows))
	for _, r := range rows {
		ids := r.EvidenceNoteIds
		if ids == nil {
			ids = []string{}
		}
		out = append(out, core.Milestone{
			ID: r.ID, Title: r.Title, Status: core.MilestoneStatus(r.Status), EvidenceNoteIDs: ids,
			Comment: r.Comment, Claimed: r.Claimed, Evidenced: r.Evidenced,
		})
	}
	return out, nil
}

// ---- users & sessions ----

// UserRecord includes the password hash; never send it to clients.
type UserRecord struct {
	auth.User
	PasswordHash string
}

func toUser(u dbgen.User) UserRecord {
	return UserRecord{User: auth.User{ID: u.ID, Username: u.Username, Role: auth.Role(u.Role), Disabled: u.Disabled}, PasswordHash: u.PasswordHash}
}

func (s *Store) CountUsers(ctx context.Context) (int, error) {
	n, err := s.q.CountUsers(ctx)
	return int(n), err
}

func (s *Store) CountActiveAdmins(ctx context.Context) (int, error) {
	n, err := s.q.CountActiveAdmins(ctx)
	return int(n), err
}

func (s *Store) CreateUser(ctx context.Context, username, hash string, role auth.Role) (auth.User, error) {
	u, err := s.q.CreateUser(ctx, dbgen.CreateUserParams{Username: username, PasswordHash: hash, Role: string(role)})
	if err != nil {
		if isUniqueViolation(err) {
			return auth.User{}, ErrConflict
		}
		return auth.User{}, err
	}
	return toUser(u).User, nil
}

func (s *Store) GetUserByUsername(ctx context.Context, username string) (UserRecord, error) {
	u, err := s.q.GetUserByUsername(ctx, username)
	if errors.Is(err, pgx.ErrNoRows) {
		return UserRecord{}, ErrNotFound
	}
	if err != nil {
		return UserRecord{}, err
	}
	return toUser(u), nil
}

func (s *Store) GetUser(ctx context.Context, id string) (auth.User, error) {
	u, err := s.q.GetUser(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) || isInvalidInput(err) {
		return auth.User{}, ErrNotFound
	}
	if err != nil {
		return auth.User{}, err
	}
	return toUser(u).User, nil
}

func (s *Store) ListUsers(ctx context.Context) ([]auth.User, error) {
	rows, err := s.q.ListUsers(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]auth.User, 0, len(rows))
	for _, r := range rows {
		out = append(out, toUser(r).User)
	}
	return out, nil
}

func (s *Store) UpdateUser(ctx context.Context, id string, role auth.Role, disabled bool) (auth.User, error) {
	u, err := s.q.UpdateUser(ctx, dbgen.UpdateUserParams{ID: id, Role: string(role), Disabled: disabled})
	if errors.Is(err, pgx.ErrNoRows) || isInvalidInput(err) {
		return auth.User{}, ErrNotFound
	}
	if err != nil {
		return auth.User{}, err
	}
	if disabled {
		_ = s.q.DeleteUserSessions(ctx, id)
	}
	return toUser(u).User, nil
}

func (s *Store) SetUserPassword(ctx context.Context, id, hash string) error {
	if err := s.q.SetUserPassword(ctx, dbgen.SetUserPasswordParams{ID: id, PasswordHash: hash}); err != nil {
		return err
	}
	return s.q.DeleteUserSessions(ctx, id)
}

func (s *Store) DeleteUser(ctx context.Context, id string) error {
	return s.q.DeleteUser(ctx, id)
}

func (s *Store) CreateSession(ctx context.Context, hash []byte, userID string, expires time.Time) error {
	return s.q.CreateSession(ctx, dbgen.CreateSessionParams{TokenHash: hash, UserID: userID, ExpiresAt: expires})
}

func (s *Store) SessionUser(ctx context.Context, hash []byte) (auth.User, error) {
	u, err := s.q.GetSessionUser(ctx, hash)
	if errors.Is(err, pgx.ErrNoRows) {
		return auth.User{}, ErrNotFound
	}
	if err != nil {
		return auth.User{}, err
	}
	return toUser(u).User, nil
}

func (s *Store) DeleteSession(ctx context.Context, hash []byte) error {
	return s.q.DeleteSession(ctx, hash)
}

func (s *Store) DeleteExpiredSessions(ctx context.Context) error {
	return s.q.DeleteExpiredSessions(ctx)
}

// ---- endpoints (raw rows; internal/settings owns decryption) ----

type EndpointRow = dbgen.Endpoint

func (s *Store) CountEndpoints(ctx context.Context) (int, error) {
	n, err := s.q.CountEndpoints(ctx)
	return int(n), err
}

func (s *Store) ListEndpointRows(ctx context.Context) ([]EndpointRow, error) {
	return s.q.ListEndpoints(ctx)
}

func (s *Store) UpsertEndpointRow(ctx context.Context, e EndpointRow) error {
	return s.q.UpsertEndpoint(ctx, dbgen.UpsertEndpointParams{
		ID: e.ID, Name: e.Name, Protocol: e.Protocol, BaseUrl: e.BaseUrl, Headers: e.Headers,
		MaxConcurrency: e.MaxConcurrency, FirstParty: e.FirstParty, RefusalFallback: e.RefusalFallback,
		Models: e.Models, Position: e.Position, SessionHeader: e.SessionHeader, Billing: e.Billing, MonthlyFee: e.MonthlyFee,
	})
}

func (s *Store) SetEndpointKey(ctx context.Context, id string, enc []byte, hint string) error {
	return s.q.SetEndpointKey(ctx, dbgen.SetEndpointKeyParams{ID: id, ApiKeyEnc: enc, ApiKeyHint: hint})
}

func (s *Store) DeleteEndpoint(ctx context.Context, id string) error {
	return s.q.DeleteEndpoint(ctx, id)
}

// ---- teams ----

func toTeam(t dbgen.Team) core.Team {
	var cfg core.TeamConfig
	_ = json.Unmarshal(t.Config, &cfg)
	return core.Team{ID: t.ID, ProjectID: t.ProjectID, Name: t.Name, Config: cfg, CreatedAt: t.CreatedAt, UpdatedAt: t.UpdatedAt}
}

// ListTeams lists the teams of a project ("" = all projects).
func (s *Store) ListTeams(ctx context.Context, project string) ([]core.Team, error) {
	rows, err := s.q.ListTeams(ctx, optPtr(project))
	if err != nil {
		return nil, err
	}
	out := make([]core.Team, 0, len(rows))
	for _, r := range rows {
		out = append(out, toTeam(r))
	}
	return out, nil
}

func (s *Store) GetTeam(ctx context.Context, id string) (core.Team, error) {
	t, err := s.q.GetTeam(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) || isInvalidInput(err) {
		return core.Team{}, ErrNotFound
	}
	if err != nil {
		return core.Team{}, err
	}
	return toTeam(t), nil
}

func (s *Store) CreateTeam(ctx context.Context, project, name string, cfg core.TeamConfig) (core.Team, error) {
	raw, _ := json.Marshal(cfg)
	t, err := s.q.CreateTeam(ctx, dbgen.CreateTeamParams{Name: name, Config: raw, ProjectID: project})
	if isUniqueViolation(err) {
		return core.Team{}, ErrConflict
	}
	if err != nil {
		return core.Team{}, err
	}
	return toTeam(t), nil
}

func (s *Store) UpdateTeam(ctx context.Context, id, name string, cfg core.TeamConfig) (core.Team, error) {
	raw, _ := json.Marshal(cfg)
	t, err := s.q.UpdateTeam(ctx, dbgen.UpdateTeamParams{ID: id, Name: name, Config: raw})
	switch {
	case errors.Is(err, pgx.ErrNoRows) || isInvalidInput(err):
		return core.Team{}, ErrNotFound
	case isUniqueViolation(err):
		return core.Team{}, ErrConflict
	case err != nil:
		return core.Team{}, err
	}
	return toTeam(t), nil
}

func (s *Store) DeleteTeam(ctx context.Context, id string) error {
	err := s.q.DeleteTeam(ctx, id)
	if isInvalidInput(err) {
		return ErrNotFound
	}
	return err
}

func isUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}

// isInvalidInput reports malformed IDs (e.g. a non-UUID path parameter).
func isInvalidInput(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "22P02"
}

// ---- conversations ----

func toConversation(c dbgen.Conversation) core.Conversation {
	var u core.Usage
	_ = json.Unmarshal(c.Usage, &u)
	out := core.Conversation{
		ID: c.ID, ProjectID: c.ProjectID, Title: c.Title, TitleSource: c.TitleSource, TitledTurns: int(c.TitledTurns), Endpoint: c.Endpoint, Model: c.Model, Effort: c.Effort, Status: c.Status,
		Usage: u, CostUSD: c.CostUsd, CreatedAt: c.CreatedAt, UpdatedAt: c.UpdatedAt,
	}
	if c.CreatedBy != nil {
		out.CreatedBy = *c.CreatedBy
	}
	return out
}

// ConversationState is the persisted provider transcript of a conversation.
type ConversationState struct {
	NativeKey     string
	NativeHistory json.RawMessage
}

func (s *Store) CreateConversation(ctx context.Context, project, title, userID, endpoint, model string) (core.Conversation, error) {
	c, err := s.q.CreateConversation(ctx, dbgen.CreateConversationParams{Title: title, CreatedBy: strPtr(userID), Endpoint: endpoint, Model: model, ProjectID: project})
	if err != nil {
		return core.Conversation{}, err
	}
	return toConversation(c), nil
}

func (s *Store) GetConversation(ctx context.Context, id string) (core.Conversation, ConversationState, error) {
	c, err := s.q.GetConversation(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) || isInvalidInput(err) {
		return core.Conversation{}, ConversationState{}, ErrNotFound
	}
	if err != nil {
		return core.Conversation{}, ConversationState{}, err
	}
	return toConversation(c), ConversationState{NativeKey: c.NativeKey, NativeHistory: c.NativeHistory}, nil
}

func (s *Store) ListConversations(ctx context.Context, userID, project string) ([]core.Conversation, error) {
	rows, err := s.q.ListConversations(ctx, dbgen.ListConversationsParams{UserID: &userID, Project: optPtr(project)})
	if err != nil {
		return nil, err
	}
	out := make([]core.Conversation, 0, len(rows))
	for _, r := range rows {
		out = append(out, toConversation(r))
	}
	return out, nil
}

func (s *Store) UpdateConversationMeta(ctx context.Context, id, title, endpoint, model string) (core.Conversation, error) {
	c, err := s.q.UpdateConversationMeta(ctx, dbgen.UpdateConversationMetaParams{ID: id, Title: title, Endpoint: endpoint, Model: model})
	if errors.Is(err, pgx.ErrNoRows) || isInvalidInput(err) {
		return core.Conversation{}, ErrNotFound
	}
	if err != nil {
		return core.Conversation{}, err
	}
	return toConversation(c), nil
}

// SetConversationEffort sets how hard the Commander thinks in a
// conversation (” = the model's own setting).
func (s *Store) SetConversationEffort(ctx context.Context, id, effort string) (core.Conversation, error) {
	c, err := s.q.SetConversationEffort(ctx, dbgen.SetConversationEffortParams{ID: id, Effort: effort})
	if errors.Is(err, pgx.ErrNoRows) || isInvalidInput(err) {
		return core.Conversation{}, ErrNotFound
	}
	if err != nil {
		return core.Conversation{}, err
	}
	return toConversation(c), nil
}

// SetConversationTitle changes the title without moving the conversation
// up the list.
func (s *Store) SetConversationTitle(ctx context.Context, id, title, source string, turns int) error {
	return s.q.SetConversationTitle(ctx, dbgen.SetConversationTitleParams{ID: id, Title: title, TitleSource: source, TitledTurns: int32(turns)})
}

// AddConversationCost adds usage that happened outside a reply (titling).
func (s *Store) AddConversationCost(ctx context.Context, id string, u core.Usage, cost float64) error {
	c, err := s.q.GetConversation(ctx, id)
	if err != nil {
		return err
	}
	var cur core.Usage
	_ = json.Unmarshal(c.Usage, &cur)
	cur.Add(u)
	raw, _ := json.Marshal(cur)
	return s.q.AddConversationCost(ctx, dbgen.AddConversationCostParams{ID: id, Usage: raw, CostUsd: cost})
}

// ListConversationsToTitle returns idle conversations whose title is still
// a placeholder.
func (s *Store) ListConversationsToTitle(ctx context.Context) ([]string, error) {
	return s.q.ListConversationsToTitle(ctx)
}

func (s *Store) SetConversationStatus(ctx context.Context, id, status string) error {
	return s.q.SetConversationStatus(ctx, dbgen.SetConversationStatusParams{ID: id, Status: status})
}

func (s *Store) SaveConversationState(ctx context.Context, id, status string, u core.Usage, cost float64, st ConversationState) error {
	usage, _ := json.Marshal(u)
	return s.q.SaveConversationState(ctx, dbgen.SaveConversationStateParams{
		ID: id, Status: status, Usage: usage, CostUsd: cost, NativeKey: st.NativeKey, NativeHistory: st.NativeHistory,
	})
}

func (s *Store) DeleteConversation(ctx context.Context, id string) error {
	return s.q.DeleteConversation(ctx, id)
}

// MarkInterruptedConversations resets conversations left "working" by a
// previous process and records the interruption in their event log.
func (s *Store) MarkInterruptedConversations(ctx context.Context) (int, error) {
	ids, err := s.q.MarkInterruptedConversations(ctx)
	if err != nil {
		return 0, err
	}
	for _, id := range ids {
		payload, _ := json.Marshal(core.ChatTurnFinishedPayload{Interrupted: true, Error: "server restarted during this reply"})
		ev := core.Event{ConversationID: id, Type: core.EvChatTurnFinished, Payload: payload}
		if err := s.AppendEvent(ctx, &ev); err != nil {
			return 0, err
		}
	}
	return len(ids), nil
}

func (s *Store) ListConversationEvents(ctx context.Context, convID string, afterID int64, limit int) ([]core.Event, error) {
	rows, err := s.q.ListConversationEvents(ctx, dbgen.ListConversationEventsParams{ConversationID: &convID, ID: afterID, Limit: int32(limit)})
	if err != nil {
		return nil, err
	}
	out := make([]core.Event, 0, len(rows))
	for _, r := range rows {
		ev := core.Event{ID: r.ID, TS: r.Ts, ConversationID: convID, AgentID: r.AgentID, Type: core.EventType(r.Type), Payload: r.Payload}
		if r.ParentID.Valid {
			ev.ParentID = r.ParentID.Int64
		}
		out = append(out, ev)
	}
	return out, nil
}

// SetNASFileOrigin records where a file of a run's shared directory came from.
func (s *Store) SetNASFileOrigin(ctx context.Context, runID string, o core.FileOrigin) error {
	return s.q.SetNASFileOrigin(ctx, dbgen.SetNASFileOriginParams{RunID: runID, Path: o.Path, AgentID: o.Agent, How: o.How, Computer: o.Computer})
}

// ListNASFileOrigins returns the recorded origins of a run's shared files by path.
func (s *Store) ListNASFileOrigins(ctx context.Context, runID string) (map[string]core.FileOrigin, error) {
	rows, err := s.q.ListNASFileOrigins(ctx, runID)
	if err != nil {
		return nil, err
	}
	out := make(map[string]core.FileOrigin, len(rows))
	for _, r := range rows {
		out[r.Path] = core.FileOrigin{Path: r.Path, Agent: r.AgentID, How: r.How, Computer: r.Computer, At: r.UpdatedAt}
	}
	return out, nil
}

// AgentHistory is a team agent's saved model context.
type AgentHistory struct {
	AgentID  string
	Endpoint string
	Model    string
	History  json.RawMessage
	// SavedAt: when the context was last saved. Tool calls logged after it
	// are what a resumed agent does not remember.
	SavedAt time.Time
}

// SaveAgentHistory keeps an agent's latest model context for its run.
func (s *Store) SaveAgentHistory(ctx context.Context, runID string, h AgentHistory) error {
	return s.q.SaveAgentHistory(ctx, dbgen.SaveAgentHistoryParams{RunID: runID, AgentID: h.AgentID, Endpoint: h.Endpoint, Model: h.Model, History: h.History})
}

// ListAgentHistories returns the saved contexts of a run's agents.
func (s *Store) ListAgentHistories(ctx context.Context, runID string) ([]AgentHistory, error) {
	rows, err := s.q.ListAgentHistories(ctx, runID)
	if err != nil {
		return nil, err
	}
	out := make([]AgentHistory, 0, len(rows))
	for _, r := range rows {
		out = append(out, AgentHistory{AgentID: r.AgentID, Endpoint: r.Endpoint, Model: r.Model, History: r.History, SavedAt: r.UpdatedAt})
	}
	return out, nil
}

// ReopenRun puts a finished run back to running, and its mission back to
// unfinished; it reports false when the run was already running.
func (s *Store) ReopenRun(ctx context.Context, runID, missionID string) (bool, error) {
	n, err := s.q.ReopenRun(ctx, runID)
	if err != nil || n == 0 {
		return false, err
	}
	if missionID != "" {
		if err := s.q.ReopenMission(ctx, missionID); err != nil {
			return false, err
		}
	}
	return true, nil
}

// ReopenMission puts a mission back to unfinished, e.g. when one of its runs
// is held after a restart instead of having ended.
func (s *Store) ReopenMission(ctx context.Context, missionID string) error {
	return s.q.ReopenMission(ctx, missionID)
}

// ListEventsOfRuns returns every event of the given runs, oldest first.
func (s *Store) ListEventsOfRuns(ctx context.Context, runIDs []string) ([]core.Event, error) {
	if len(runIDs) == 0 {
		return nil, nil
	}
	rows, err := s.q.ListEventsOfRuns(ctx, runIDs)
	if err != nil {
		return nil, err
	}
	out := make([]core.Event, 0, len(rows))
	for _, r := range rows {
		ev := core.Event{ID: r.ID, TS: r.Ts, AgentID: r.AgentID, Type: core.EventType(r.Type), Payload: r.Payload}
		if r.RunID != nil {
			ev.RunID = *r.RunID
		}
		if r.ParentID.Valid {
			ev.ParentID = r.ParentID.Int64
		}
		out = append(out, ev)
	}
	return out, nil
}

// DeleteAgentHistory forgets an agent's saved context (its seat changed hands).
func (s *Store) DeleteAgentHistory(ctx context.Context, runID, agentID string) error {
	return s.q.DeleteAgentHistory(ctx, dbgen.DeleteAgentHistoryParams{RunID: runID, AgentID: agentID})
}

// SetRunTeam records a run's roster after a member was replaced.
func (s *Store) SetRunTeam(ctx context.Context, runID string, cfg core.TeamConfig) error {
	b, err := json.Marshal(cfg)
	if err != nil {
		return err
	}
	return s.q.SetRunTeamSnapshot(ctx, dbgen.SetRunTeamSnapshotParams{ID: runID, TeamSnapshot: b})
}

// ListAgentEvents returns one agent's events of one type in a run, oldest first.
func (s *Store) ListAgentEvents(ctx context.Context, runID, agentID string, typ core.EventType) ([]core.Event, error) {
	rows, err := s.q.ListRunEventsOfAgentType(ctx, dbgen.ListRunEventsOfAgentTypeParams{RunID: &runID, AgentID: agentID, Type: string(typ)})
	if err != nil {
		return nil, err
	}
	out := make([]core.Event, 0, len(rows))
	for _, r := range rows {
		ev := core.Event{ID: r.ID, TS: r.Ts, RunID: runID, AgentID: r.AgentID, Type: core.EventType(r.Type), Payload: r.Payload}
		if r.ParentID.Valid {
			ev.ParentID = r.ParentID.Int64
		}
		out = append(out, ev)
	}
	return out, nil
}

// ConversationExchangeStart returns the ID of the user message that opens
// the earliest of the last n exchanges before beforeID (0: the end), and
// whether earlier exchanges exist. Without earlier ones it returns 0, so the
// page also takes what came before the first message.
func (s *Store) ConversationExchangeStart(ctx context.Context, convID string, beforeID int64, n int) (start int64, more bool, err error) {
	if beforeID <= 0 {
		beforeID = math.MaxInt64
	}
	start, err = s.q.ConversationExchangeStart(ctx, dbgen.ConversationExchangeStartParams{ConversationID: &convID, BeforeID: beforeID, Skip: int32(max(n-1, 0))})
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	more, err = s.q.ConversationHasUserMessageBefore(ctx, dbgen.ConversationHasUserMessageBeforeParams{ConversationID: &convID, ID: start})
	if err != nil || !more {
		return 0, false, err
	}
	return start, true, nil
}

// ListConversationEventsRange lists the events with fromID <= id < beforeID.
func (s *Store) ListConversationEventsRange(ctx context.Context, convID string, fromID, beforeID int64) ([]core.Event, error) {
	var out []core.Event
	for {
		rows, err := s.q.ListConversationEventsRange(ctx, dbgen.ListConversationEventsRangeParams{ConversationID: &convID, FromID: fromID, BeforeID: beforeID, MaxRows: 2000})
		if err != nil {
			return nil, err
		}
		for _, r := range rows {
			ev := core.Event{ID: r.ID, TS: r.Ts, ConversationID: convID, AgentID: r.AgentID, Type: core.EventType(r.Type), Payload: r.Payload}
			if r.ParentID.Valid {
				ev.ParentID = r.ParentID.Int64
			}
			out = append(out, ev)
		}
		if len(rows) < 2000 {
			return out, nil
		}
		fromID = rows[len(rows)-1].ID + 1
	}
}

// ---- app settings ----

// GetSetting decodes the setting into v; it returns ErrNotFound when unset.
func (s *Store) GetSetting(ctx context.Context, key string, v any) error {
	raw, err := s.q.GetSetting(ctx, key)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, v)
}

func (s *Store) PutSetting(ctx context.Context, key string, v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return s.q.PutSetting(ctx, dbgen.PutSettingParams{Key: key, Value: raw})
}

// ToolStats aggregates tool calls recorded since the given time.
func (s *Store) ToolStats(ctx context.Context, since time.Time) ([]core.ToolStat, error) {
	rows, err := s.q.ToolStats(ctx, since)
	if err != nil {
		return nil, err
	}
	out := make([]core.ToolStat, 0, len(rows))
	for _, r := range rows {
		out = append(out, core.ToolStat{Name: r.Name, Backend: r.Backend, Calls: int(r.Calls), Errors: int(r.Errors), AvgMS: r.AvgMs})
	}
	return out, nil
}

// ListArchivedTeamRuns lists team runs of finished missions.
func (s *Store) ListArchivedTeamRuns(ctx context.Context, project string) ([]core.ArchivedRun, error) {
	rows, err := s.q.ListArchivedTeamRuns(ctx, optPtr(project))
	if err != nil {
		return nil, err
	}
	out := make([]core.ArchivedRun, 0, len(rows))
	for _, r := range rows {
		out = append(out, core.ArchivedRun{RunID: r.ID, TeamName: r.TeamName, MissionTitle: r.MissionTitle})
	}
	return out, nil
}

// optPtr is nil for "" (an optional filter that is not set).
func optPtr(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}
