package store

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

// LessonSource is what a mission did, as the platform recorded it: the
// material a lesson is written from (00034). It is the record, not anyone's
// account of it: commands with their results, the whiteboard, the acceptance
// criteria as the platform checked them, and the reports.
type LessonSource struct {
	MissionID  string
	ProjectID  string
	Title      string
	Acceptance []string
	FinishedAt time.Time
	Runs       []LessonRun
}

// LessonRun is one run of the mission.
type LessonRun struct {
	RunID     string
	TeamName  string
	Status    string
	Endpoint  string
	Model     string
	Prompt    string
	Report    []byte // runs.report (core.TeamReport); nil when none was submitted
	FinalText string
	Error     string
	Notes     []LessonNote
	// Tools: the tool.called / tool.result events of command tools
	// (sandbox_run, remote_run), oldest first.
	Tools []LessonToolEvent
}

// LessonNote is one whiteboard entry.
type LessonNote struct {
	Ref     string
	Kind    string
	Author  string
	Status  string
	Content string
}

// LessonToolEvent is one raw command-tool event.
type LessonToolEvent struct {
	ID       int64
	ParentID int64 // a tool.result's tool.called event
	Type     string
	AgentID  string
	Payload  json.RawMessage
}

// AddLessonSources records what a lesson was written from: the mission and
// its runs, so a reader can go back to the record.
func (s *Store) AddLessonSources(ctx context.Context, entryID, missionID string, runIDs []string) error {
	if _, err := s.pool.Exec(ctx, `
		INSERT INTO kb_entry_sources (entry_id, source_kind, source_ref, mission_id)
		VALUES ($1::uuid, 'mission', $2, $3::uuid)
		ON CONFLICT (entry_id, source_ref) DO NOTHING`,
		entryID, "mission:"+missionID, missionID); err != nil {
		return err
	}
	for _, id := range runIDs {
		if _, err := s.pool.Exec(ctx, `
			INSERT INTO kb_entry_sources (entry_id, source_kind, source_ref, run_id)
			VALUES ($1::uuid, 'run', $2, $3::uuid)
			ON CONFLICT (entry_id, source_ref) DO NOTHING`,
			entryID, "run:"+id, id); err != nil {
			return err
		}
	}
	return nil
}

// TagMissionSummary puts topics on a mission's summary and its other
// phrasings in its meta (other_phrasings), where kb_search matches them like
// the body. The summary's own text, rebuilt from the record when the mission
// ends again, is left alone; its upsert merges meta, so the tags stay.
func (s *Store) TagMissionSummary(ctx context.Context, missionID string, topics, phrasings []string) error {
	if phrasings == nil {
		phrasings = []string{}
	}
	_, err := s.pool.Exec(ctx, `
		UPDATE kb_entries
		   SET topics = $2::text[],
		       meta = meta || jsonb_build_object('other_phrasings', $3::text[]),
		       updated_at = now()
		 WHERE dedupe_key = 'mission:' || $1 AND kind = 'summary'`,
		missionID, topicsOrEmpty(topics), phrasings)
	return err
}

// ErrLessonReviewed: the mission's lesson was already reviewed by a person
// and is not replaced.
var ErrLessonReviewed = errors.New("lesson already reviewed")

// DeleteUnreviewedLesson removes a mission's lesson so it can be written
// again, unless a person has reviewed it (ErrLessonReviewed). No lesson is
// not an error.
func (s *Store) DeleteUnreviewedLesson(ctx context.Context, missionID string) error {
	var reviewed bool
	err := s.pool.QueryRow(ctx, `SELECT reviewed_at IS NOT NULL FROM kb_entries WHERE dedupe_key = $1`,
		"lesson:"+missionID).Scan(&reviewed)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return nil
	case err != nil:
		return err
	case reviewed:
		return ErrLessonReviewed
	}
	_, err = s.pool.Exec(ctx, `DELETE FROM kb_entries WHERE dedupe_key = $1 AND reviewed_at IS NULL`, "lesson:"+missionID)
	return err
}

// LoadLessonSource reads one finished mission's record. Missions without runs
// come back with no runs.
func (s *Store) LoadLessonSource(ctx context.Context, missionID string) (LessonSource, error) {
	var src LessonSource
	var acceptance []byte
	var finished *time.Time
	err := s.pool.QueryRow(ctx, `
		SELECT id::text, COALESCE(project_id::text, ''), COALESCE(NULLIF(label, ''), title), acceptance, finished_at
		  FROM missions WHERE id = $1::uuid`, missionID).Scan(&src.MissionID, &src.ProjectID, &src.Title, &acceptance, &finished)
	switch {
	case errors.Is(err, pgx.ErrNoRows), isInvalidInput(err):
		return LessonSource{}, ErrNotFound
	case err != nil:
		return LessonSource{}, err
	}
	if finished != nil {
		src.FinishedAt = *finished
	}
	if len(acceptance) > 0 {
		_ = json.Unmarshal(acceptance, &src.Acceptance)
	}

	rows, err := s.pool.Query(ctx, `
		SELECT id::text, COALESCE(team_name, ''), status, endpoint, model, prompt, report,
		       COALESCE(final_text, ''), COALESCE(error, '')
		  FROM runs WHERE mission_id = $1::uuid ORDER BY created_at`, missionID)
	if err != nil {
		return LessonSource{}, err
	}
	for rows.Next() {
		var r LessonRun
		if err := rows.Scan(&r.RunID, &r.TeamName, &r.Status, &r.Endpoint, &r.Model, &r.Prompt, &r.Report, &r.FinalText, &r.Error); err != nil {
			rows.Close()
			return LessonSource{}, err
		}
		src.Runs = append(src.Runs, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return LessonSource{}, err
	}

	for i := range src.Runs {
		r := &src.Runs[i]
		nrows, err := s.pool.Query(ctx, `
			SELECT COALESCE(ref, ''), COALESCE(kind, ''), author, COALESCE(status, ''), content
			  FROM notes WHERE run_id = $1::uuid ORDER BY created_at`, r.RunID)
		if err != nil {
			return LessonSource{}, err
		}
		for nrows.Next() {
			var n LessonNote
			if err := nrows.Scan(&n.Ref, &n.Kind, &n.Author, &n.Status, &n.Content); err != nil {
				nrows.Close()
				return LessonSource{}, err
			}
			r.Notes = append(r.Notes, n)
		}
		nrows.Close()

		trows, err := s.pool.Query(ctx, `
			SELECT id, COALESCE(parent_id, 0), type, COALESCE(agent_id, ''), payload
			  FROM events
			 WHERE run_id = $1::uuid AND type IN ('tool.called', 'tool.result')
			   AND payload->>'name' IN ('sandbox_run', 'remote_run')
			 ORDER BY id`, r.RunID)
		if err != nil {
			return LessonSource{}, err
		}
		for trows.Next() {
			var t LessonToolEvent
			if err := trows.Scan(&t.ID, &t.ParentID, &t.Type, &t.AgentID, &t.Payload); err != nil {
				trows.Close()
				return LessonSource{}, err
			}
			r.Tools = append(r.Tools, t)
		}
		trows.Close()
	}
	return src, nil
}
