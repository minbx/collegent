package store

// The mission-end project summary: the upward roll-up.
//
// A mission that ends writes one scope='project' / kind='summary' entry with
// dedupe_key 'mission:<mission_id>'. Team-scope knowledge goes away with its
// team (00027 cascades on teams); this row does not. The constraints in
// 00027_kb_scope.sql shape the implementation:
//
//   * kb_entries_summary_scope        kind='summary' ⇒ scope must be 'project'
//   * kb_entries_one_project_summary  since 00031 only for a project summary
//     that belongs to no mission: every mission summary stays active (before,
//     each new one marked the previous 'superseded' and only the latest was
//     searchable)
//   * kb_entries_dedupe               one row per non-empty dedupe_key, so a
//     second trigger for the same mission updates instead of inserting
//   * kb_entry_sources_ref_kind       only 'mission:<uuid>' / 'run:<uuid>'
//
// InsertEntry (kb.go) is the "insert once" primitive; this one needs
// update-on-conflict, which is why it is its own statement
// sequence inside one transaction.

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// MissionSummarySource is the mission header the finish hook needs.
type MissionSummarySource struct {
	MissionID      string
	ProjectID      string
	Title          string
	Kind           string
	Mode           string
	ConversationID string
	FinishedAt     time.Time
	// Interventions are the Commander's own messages into this mission's runs
	// (steer_run / answer_team), oldest first. Empty for a mission the main
	// agent never touched.
	Interventions []MissionSummaryIntervention
}

// MissionSummaryRun is one run's contribution to the mission summary.
type MissionSummaryRun struct {
	RunID     string
	TeamName  string
	Status    string
	Report    []byte // runs.report (the structured TeamReport); nil when none was submitted
	FinalText string
	Error     string
}

// MissionSummaryIntervention is one message the Commander (the main agent) sent
// into a run of the mission while it was going.
//
// Neither Commander action has a table of its own: SteerRun and AnswerAsk
// (orchestrator/ask.go) emit message.sent events with from='commander' -
// kind='message' for a changed direction, kind='answer' for the reply to a
// leader's request - and the text carries the marker 【主智能体调整要求】 /
// 【主智能体答复请示 <id>】. runs.report never mentions them, which is why a
// summary built from reports alone cannot say the direction changed mid-run.
type MissionSummaryIntervention struct {
	TS    time.Time
	Kind  string // the message.sent kind: "message" (steer) or "answer"
	RunID string
	Text  string // the text as delivered, marker prefix included
}

// MissionSummaryInput is one upsert of the mission-end project summary.
type MissionSummaryInput struct {
	MissionID  string
	ProjectID  string
	Title      string
	Body       string
	TokenCount int
	DedupeKey  string
	Meta       json.RawMessage
	Runs       []MissionSummaryRun
}

// LoadMissionSummarySource reads the mission header and its runs, oldest run
// first. Read-only, safe to call on the mission-finish path.
func (s *Store) LoadMissionSummarySource(ctx context.Context, missionID string) (MissionSummarySource, []MissionSummaryRun, error) {
	var src MissionSummarySource
	var finishedAt *time.Time
	err := s.pool.QueryRow(ctx, `
		SELECT id::text, project_id::text, title, kind, mode,
		       COALESCE(conversation_id::text, ''), finished_at
		  FROM missions
		 WHERE id = $1::uuid`, missionID).
		Scan(&src.MissionID, &src.ProjectID, &src.Title, &src.Kind, &src.Mode, &src.ConversationID, &finishedAt)
	switch {
	case errors.Is(err, pgx.ErrNoRows), isInvalidInput(err):
		return MissionSummarySource{}, nil, ErrNotFound
	case err != nil:
		return MissionSummarySource{}, nil, err
	}
	if finishedAt != nil {
		src.FinishedAt = *finishedAt
	}
	rows, err := s.pool.Query(ctx, `
		SELECT id::text, team_name, status, report, final_text, error
		  FROM runs
		 WHERE mission_id = $1::uuid
		 ORDER BY created_at, id`, missionID)
	switch {
	case isInvalidInput(err):
		return MissionSummarySource{}, nil, ErrNotFound
	case err != nil:
		return MissionSummarySource{}, nil, err
	}
	defer rows.Close()
	var out []MissionSummaryRun
	for rows.Next() {
		var run MissionSummaryRun
		if err := rows.Scan(&run.RunID, &run.TeamName, &run.Status, &run.Report, &run.FinalText, &run.Error); err != nil {
			return MissionSummarySource{}, nil, err
		}
		out = append(out, run)
	}
	if err := rows.Err(); err != nil {
		return MissionSummarySource{}, nil, err
	}
	ivs, err := s.loadMissionInterventions(ctx, missionID)
	if err != nil {
		return MissionSummarySource{}, nil, err
	}
	src.Interventions = ivs
	return src, out, nil
}

// loadMissionInterventions reads what the Commander sent into this mission's
// runs, oldest first. The event log is the record (see
// MissionSummaryIntervention) and runs.mission_id is the join that puts each
// message in the right mission; emit() leaves events.mission_id empty. A
// mission nobody steered and nobody asked about returns nil.
func (s *Store) loadMissionInterventions(ctx context.Context, missionID string) ([]MissionSummaryIntervention, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT e.ts, e.payload->>'kind', COALESCE(e.run_id::text, ''), COALESCE(e.payload->>'text', '')
		  FROM events e
		  JOIN runs r ON r.id = e.run_id
		 WHERE r.mission_id = $1::uuid
		   AND e.type = 'message.sent'
		   AND e.payload->>'from' = 'commander'
		   AND e.payload->>'kind' IN ('message', 'answer')
		 ORDER BY e.ts, e.id`, missionID)
	switch {
	case isInvalidInput(err):
		return nil, ErrNotFound
	case err != nil:
		return nil, err
	}
	defer rows.Close()
	var out []MissionSummaryIntervention
	for rows.Next() {
		var iv MissionSummaryIntervention
		if err := rows.Scan(&iv.TS, &iv.Kind, &iv.RunID, &iv.Text); err != nil {
			return nil, err
		}
		out = append(out, iv)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// UpsertMissionSummary writes the mission's project summary in one transaction:
// update when this mission already has one, insert otherwise. It reports
// whether the row was inserted (false = an earlier trigger's row was updated).
func (s *Store) UpsertMissionSummary(ctx context.Context, in MissionSummaryInput) (KBRecord, bool, error) {
	if strings.TrimSpace(in.MissionID) == "" || strings.TrimSpace(in.ProjectID) == "" || strings.TrimSpace(in.DedupeKey) == "" {
		return KBRecord{}, false, ErrNotFound
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return KBRecord{}, false, err
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	rec, inserted, err := upsertMissionSummary(ctx, tx, in)
	if err != nil {
		return KBRecord{}, false, err
	}
	if err := tx.Commit(ctx); err != nil {
		return KBRecord{}, false, err
	}
	return rec, inserted, nil
}

// upsertMissionSummary is the transaction body, split out so a live-database
// test can run it inside its own BEGIN … ROLLBACK.
func upsertMissionSummary(ctx context.Context, tx pgx.Tx, in MissionSummaryInput) (KBRecord, bool, error) {
	// 1) Same mission again: update the row in place. Status is left alone: a
	//    summary superseded by a later mission must not jump back to active.
	rec, err := scanKBRecord(tx.QueryRow(ctx, `SELECT `+kbRecordColumns+` FROM kb_entries WHERE dedupe_key = $1 FOR UPDATE`, in.DedupeKey))
	switch {
	case err == nil:
		rec, err = scanKBRecord(tx.QueryRow(ctx, `
			UPDATE kb_entries
			   SET title = $2, body = $3, token_count = $4, updated_at = now(),
			       -- merged, not replaced: keys written after the summary
			       -- (other_phrasings, from the lesson hook) survive a rewrite
			       meta = meta || COALESCE($5::jsonb, '{}'::jsonb)
			 WHERE dedupe_key = $1
			RETURNING `+kbRecordColumns,
			in.DedupeKey, in.Title, in.Body, in.TokenCount, jsonOrNil(in.Meta)))
		if err != nil {
			return KBRecord{}, false, err
		}
		if err := upsertMissionSummarySources(ctx, tx, rec.ID, in); err != nil {
			return KBRecord{}, false, err
		}
		return rec, false, nil
	case errors.Is(err, pgx.ErrNoRows):
		// first write of this mission; fall through
	default:
		return KBRecord{}, false, err
	}

	// 2) Every mission keeps its own active summary (00031). The one-active
	//    rule of kb_entries_one_project_summary now covers only a project
	//    summary that belongs to no mission; a mission summary never pushes
	//    another one out, so earlier missions stay searchable.

	// 3) Insert as an active mission summary. ref has no database default
	//    (00027), so it is generated here the same way InsertEntry does.
	rec, err = scanKBRecord(tx.QueryRow(ctx, `
		INSERT INTO kb_entries
			(ref, scope, kind, project_id, mission_id, title, body, token_count,
			 status, searchable, dedupe_key, meta)
		VALUES (
			'kb_' || replace(gen_random_uuid()::text, '-', ''),
			'project', 'summary', $1::uuid, $2::uuid, $3, $4, $5,
			'active', true, $6, COALESCE($7::jsonb, '{}'::jsonb))
		RETURNING `+kbRecordColumns,
		in.ProjectID, in.MissionID, in.Title, in.Body, in.TokenCount, in.DedupeKey, jsonOrNil(in.Meta)))
	if err != nil {
		return KBRecord{}, false, err
	}
	if err := upsertMissionSummarySources(ctx, tx, rec.ID, in); err != nil {
		return KBRecord{}, false, err
	}
	return rec, true, nil
}

// upsertMissionSummarySources records the mission and each run it covers.
// Re-running is safe through kb_entry_sources_uniq (entry_id, source_ref).
func upsertMissionSummarySources(ctx context.Context, tx pgx.Tx, entryID string, in MissionSummaryInput) error {
	if _, err := tx.Exec(ctx, `
		INSERT INTO kb_entry_sources (entry_id, source_kind, source_ref, mission_id)
		VALUES ($1::uuid, 'mission', $2, $3::uuid)
		ON CONFLICT (entry_id, source_ref) DO NOTHING`,
		entryID, "mission:"+in.MissionID, in.MissionID); err != nil {
		return err
	}
	for _, run := range in.Runs {
		if strings.TrimSpace(run.RunID) == "" {
			continue
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO kb_entry_sources (entry_id, source_kind, source_ref, run_id)
			VALUES ($1::uuid, 'run', $2, $3::uuid)
			ON CONFLICT (entry_id, source_ref) DO NOTHING`,
			entryID, "run:"+run.RunID, run.RunID); err != nil {
			return err
		}
	}
	return nil
}

// jsonOrNil maps an empty json.RawMessage to SQL NULL (COALESCE keeps the old
// value in that case).
func jsonOrNil(raw json.RawMessage) any {
	if len(raw) == 0 {
		return nil
	}
	return []byte(raw)
}
