package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// Skill is one way of doing a kind of work (00036): distilled from reviewed
// lessons, reviewed by a person, enabled per project, read by agents.
type Skill struct {
	ID           string          `json:"id"`
	Name         string          `json:"name"`
	Title        string          `json:"title"`
	Description  string          `json:"description"`
	Body         string          `json:"body,omitempty"`
	ReferencesMD string          `json:"references_md,omitempty"`
	Status       string          `json:"status"`
	Origin       string          `json:"origin"`
	Theme        string          `json:"theme"`
	Topics       []string        `json:"topics"`
	Version      int             `json:"version"`
	Error        string          `json:"error,omitempty"`
	Meta         json.RawMessage `json:"meta,omitempty"`
	CreatedBy    string          `json:"created_by,omitempty"`
	CreatedAt    time.Time       `json:"created_at"`
	UpdatedAt    time.Time       `json:"updated_at"`
	ReviewedAt   *time.Time      `json:"reviewed_at,omitempty"`
	ReviewedBy   string          `json:"reviewed_by,omitempty"`
	// Imported skills (00037): where from, a fingerprint of the files, the licence.
	Source      string `json:"source,omitempty"`
	Fingerprint string `json:"fingerprint,omitempty"`
	License     string `json:"license,omitempty"`
	// Filled by the readers that say so.
	SourceCount int      `json:"source_count"`
	Reads       int      `json:"reads"`
	Projects    []string `json:"projects,omitempty"` // projects that enable it
}

// Skill statuses (00036).
const (
	SkillDrafting = "drafting"
	SkillPending  = "pending"
	SkillActive   = "active"
	SkillFailed   = "failed"
	SkillRetired  = "retired"
)

var (
	// ErrSkillSources: a lesson given for a skill is not a reviewed, active lesson.
	ErrSkillSources = errors.New("skill sources must be reviewed lessons")
	// ErrSkillState: the skill is not in a status that allows this.
	ErrSkillState = errors.New("skill is not in a status that allows this")
)

const skillColumns = `s.id, s.name, s.title, s.description, s.body, s.references_md, s.status, s.origin,
	s.theme, s.topics, s.version, s.error, s.meta, s.created_by, s.created_at, s.updated_at,
	s.reviewed_at, s.reviewed_by, s.source, s.fingerprint, s.license,
	(SELECT count(*) FROM skill_sources ss WHERE ss.skill_id = s.id),
	(SELECT count(*) FROM skill_reads sr WHERE sr.skill_id = s.id)`

func scanSkill(row pgx.Row) (Skill, error) {
	var k Skill
	var by, rby *string
	var meta []byte
	err := row.Scan(&k.ID, &k.Name, &k.Title, &k.Description, &k.Body, &k.ReferencesMD, &k.Status, &k.Origin,
		&k.Theme, &k.Topics, &k.Version, &k.Error, &meta, &by, &k.CreatedAt, &k.UpdatedAt,
		&k.ReviewedAt, &rby, &k.Source, &k.Fingerprint, &k.License, &k.SourceCount, &k.Reads)
	if err != nil {
		return Skill{}, err
	}
	k.CreatedBy, k.ReviewedBy, k.Meta = deref(by), deref(rby), meta
	if k.Topics == nil {
		k.Topics = []string{}
	}
	return k, nil
}

// SkillLesson is one reviewed lesson a skill rests on, with its text.
type SkillLesson struct {
	EntryID     string          `json:"-"`
	Ref         string          `json:"ref"`
	Title       string          `json:"title"`
	Body        string          `json:"-"`
	Meta        json.RawMessage `json:"-"`
	Topics      []string        `json:"topics"`
	ProjectName string          `json:"project_name"`
	Live        bool            `json:"live"` // still an active entry
}

// CreateSkillDraft records that a person asked for a skill on theme from the
// given lessons: a drafting row and its sources. Every ref must be a reviewed,
// active lesson (ErrSkillSources otherwise): the grounds of a skill are lessons
// a person has looked at, the way CAST works from analysed data only.
func (s *Store) CreateSkillDraft(ctx context.Context, theme, userID string, lessonRefs []string) (Skill, error) {
	refs := uniqueStrings(lessonRefs)
	if len(refs) == 0 {
		return Skill{}, ErrSkillSources
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Skill{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	rows, err := tx.Query(ctx, `
		SELECT id::text FROM kb_entries
		 WHERE ref = ANY($1::text[]) AND kind = 'lesson' AND status = 'active' AND reviewed_at IS NOT NULL`, refs)
	if err != nil {
		return Skill{}, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return Skill{}, err
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return Skill{}, err
	}
	if len(ids) != len(refs) {
		return Skill{}, ErrSkillSources
	}
	var id string
	if err := tx.QueryRow(ctx, `
		INSERT INTO skills (status, theme, created_by) VALUES ('drafting', $1, $2::uuid) RETURNING id::text`,
		strings.TrimSpace(theme), strPtr(userID)).Scan(&id); err != nil {
		return Skill{}, err
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO skill_sources (skill_id, entry_id) SELECT $1::uuid, unnest($2::uuid[])`, id, ids); err != nil {
		return Skill{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Skill{}, err
	}
	return s.GetSkill(ctx, id)
}

// LoadSkillLessons is the lessons a skill rests on, in the order they were written.
func (s *Store) LoadSkillLessons(ctx context.Context, skillID string) ([]SkillLesson, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT e.id::text, e.ref, e.title, e.body, e.meta, e.topics, COALESCE(p.name, ''), e.status = 'active'
		  FROM skill_sources ss
		  JOIN kb_entries e ON e.id = ss.entry_id
		  LEFT JOIN projects p ON p.id = e.project_id
		 WHERE ss.skill_id = $1
		 ORDER BY e.created_at`, skillID)
	if isInvalidInput(err) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SkillLesson
	for rows.Next() {
		var l SkillLesson
		var meta []byte
		if err := rows.Scan(&l.EntryID, &l.Ref, &l.Title, &l.Body, &meta, &l.Topics, &l.ProjectName, &l.Live); err != nil {
			return nil, err
		}
		l.Meta = meta
		out = append(out, l)
	}
	return out, rows.Err()
}

// SkillDraft is what the drafting model wrote, checked and rendered.
type SkillDraft struct {
	Name         string
	Title        string
	Description  string
	Body         string
	ReferencesMD string
	Topics       []string
	Meta         json.RawMessage
}

// FinishSkillDraft stores a written draft and puts it in front of a person
// (pending). The name is the model's; when a live skill already has it, -2,
// -3, ... is added, since an agent asks for a skill by its name.
func (s *Store) FinishSkillDraft(ctx context.Context, id string, d SkillDraft) (Skill, error) {
	base := d.Name
	for n := 1; n <= 50; n++ {
		name := base
		if n > 1 {
			suffix := fmt.Sprintf("-%d", n)
			name = strings.TrimRight(clipString(base, 64-len(suffix)), "-") + suffix
		}
		k, err := scanSkill(s.pool.QueryRow(ctx, `
			WITH u AS (
				UPDATE skills SET name = $2, title = $3, description = $4, body = $5, references_md = $6,
				       topics = $7, meta = COALESCE($8::jsonb, '{}'::jsonb), status = 'pending', error = '', updated_at = now()
				 WHERE id = $1 AND status = 'drafting'
				RETURNING *)
			SELECT `+skillColumns+` FROM u s`,
			id, name, d.Title, d.Description, d.Body, d.ReferencesMD, topicsOrEmpty(d.Topics), jsonOrNil(d.Meta)))
		switch {
		case isUniqueViolation(err):
			continue
		case errors.Is(err, pgx.ErrNoRows):
			return Skill{}, ErrSkillState
		case isInvalidInput(err):
			return Skill{}, ErrNotFound
		}
		return k, err
	}
	return Skill{}, fmt.Errorf("no free name for %q", base)
}

// FailSkillDraft records that a draft could not be written.
func (s *Store) FailSkillDraft(ctx context.Context, id, reason string, meta json.RawMessage) error {
	_, err := s.pool.Exec(ctx, `
		UPDATE skills SET status = 'failed', error = $2, meta = meta || COALESCE($3::jsonb, '{}'::jsonb), updated_at = now()
		 WHERE id = $1 AND status = 'drafting'`, id, clipString(reason, 2000), jsonOrNil(meta))
	return err
}

// FailStaleSkillDrafts ends drafts nobody is writing any more: the server
// stopped while the model was at it.
func (s *Store) FailStaleSkillDrafts(ctx context.Context, olderThan time.Duration) (int64, error) {
	tag, err := s.pool.Exec(ctx, `
		UPDATE skills SET status = 'failed', error = '服务重启，起草中断了，请重新起草', updated_at = now()
		 WHERE status = 'drafting' AND updated_at <= now() - $1::interval`, fmt.Sprintf("%d seconds", int(olderThan.Seconds())))
	return tag.RowsAffected(), err
}

// StartSkillRedraft puts a pending or failed skill back to drafting, to be
// written again from the same lessons (after the drafting changed, say).
func (s *Store) StartSkillRedraft(ctx context.Context, id string) (Skill, error) {
	return s.skillTransition(ctx, id, `status = 'drafting', error = '', updated_at = now()`, nil, SkillPending, SkillFailed)
}

// ReviewSkill: a person read the pending draft and lets projects use it.
func (s *Store) ReviewSkill(ctx context.Context, id, userID string) (Skill, error) {
	return s.skillTransition(ctx, id, `status = 'active', reviewed_at = now(), reviewed_by = $3::uuid, updated_at = now()`, strPtr(userID), SkillPending)
}

// RetireSkill takes a skill out of use; no project hands it out any more.
func (s *Store) RetireSkill(ctx context.Context, id string) (Skill, error) {
	k, err := s.skillTransition(ctx, id, `status = 'retired', updated_at = now()`, nil, SkillDrafting, SkillPending, SkillActive, SkillFailed)
	if err != nil {
		return k, err
	}
	_, err = s.pool.Exec(ctx, `DELETE FROM project_skills WHERE skill_id = $1`, id)
	return k, err
}

// skillTransition moves a skill from one of the statuses in from; set may use
// $3, which is arg.
func (s *Store) skillTransition(ctx context.Context, id, set string, arg any, from ...string) (Skill, error) {
	args := []any{id, from}
	if strings.Contains(set, "$3") {
		args = append(args, arg)
	}
	k, err := scanSkill(s.pool.QueryRow(ctx, `
		WITH u AS (UPDATE skills SET `+set+` WHERE id = $1 AND status = ANY($2::text[]) RETURNING *)
		SELECT `+skillColumns+` FROM u s`, args...))
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		if _, gerr := s.GetSkill(ctx, id); gerr != nil {
			return Skill{}, gerr
		}
		return Skill{}, ErrSkillState
	case isInvalidInput(err):
		return Skill{}, ErrNotFound
	}
	return k, err
}

// GetSkill is one skill with its text and the projects that enable it.
func (s *Store) GetSkill(ctx context.Context, id string) (Skill, error) {
	k, err := scanSkill(s.pool.QueryRow(ctx, `SELECT `+skillColumns+` FROM skills s WHERE s.id = $1`, id))
	switch {
	case errors.Is(err, pgx.ErrNoRows), isInvalidInput(err):
		return Skill{}, ErrNotFound
	case err != nil:
		return Skill{}, err
	}
	rows, err := s.pool.Query(ctx, `SELECT project_id::text FROM project_skills WHERE skill_id = $1 ORDER BY enabled_at`, id)
	if err != nil {
		return Skill{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			return Skill{}, err
		}
		k.Projects = append(k.Projects, p)
	}
	return k, rows.Err()
}

// ListSkills is every skill but the retired ones (all of them with retired),
// newest first, without bodies, each with the projects that enable it.
func (s *Store) ListSkills(ctx context.Context, withRetired bool) ([]Skill, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT `+skillColumns+`,
		       COALESCE((SELECT array_agg(ps.project_id::text ORDER BY ps.enabled_at) FROM project_skills ps WHERE ps.skill_id = s.id), '{}')
		  FROM skills s
		 WHERE $1::boolean OR s.status <> 'retired'
		 ORDER BY s.created_at DESC`, withRetired)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Skill{}
	for rows.Next() {
		var k Skill
		var by, rby *string
		var meta []byte
		if err := rows.Scan(&k.ID, &k.Name, &k.Title, &k.Description, &k.Body, &k.ReferencesMD, &k.Status, &k.Origin,
			&k.Theme, &k.Topics, &k.Version, &k.Error, &meta, &by, &k.CreatedAt, &k.UpdatedAt,
			&k.ReviewedAt, &rby, &k.Source, &k.Fingerprint, &k.License, &k.SourceCount, &k.Reads, &k.Projects); err != nil {
			return nil, err
		}
		k.CreatedBy, k.ReviewedBy, k.Meta = deref(by), deref(rby), meta
		k.Body, k.ReferencesMD = "", ""
		if k.Topics == nil {
			k.Topics = []string{}
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

// SetProjectSkill lets a project hand a skill to its agents, or stop. Only an
// active skill can be enabled (ErrSkillState).
func (s *Store) SetProjectSkill(ctx context.Context, projectID, skillID, userID string, enabled bool) error {
	if !enabled {
		_, err := s.pool.Exec(ctx, `DELETE FROM project_skills WHERE project_id = $1 AND skill_id = $2`, projectID, skillID)
		if isInvalidInput(err) {
			return ErrNotFound
		}
		return err
	}
	tag, err := s.pool.Exec(ctx, `
		INSERT INTO project_skills (project_id, skill_id, enabled_by)
		SELECT $1::uuid, s.id, $3::uuid FROM skills s WHERE s.id = $2 AND s.status = 'active'
		ON CONFLICT (project_id, skill_id) DO NOTHING`, projectID, skillID, strPtr(userID))
	switch {
	case isInvalidInput(err):
		return ErrNotFound
	case err != nil:
		var fk interface{ SQLState() string }
		if errors.As(err, &fk) && fk.SQLState() == "23503" {
			return ErrNotFound // no such project
		}
		return err
	}
	if tag.RowsAffected() == 0 {
		k, gerr := s.GetSkill(ctx, skillID)
		if gerr != nil {
			return gerr
		}
		if k.Status != SkillActive {
			return ErrSkillState
		}
	}
	return nil
}

// ProjectSkill is a skill as a run of the project sees it.
type ProjectSkill struct {
	ID          string
	Name        string
	Description string
	Version     int
}

// ProjectSkills is what a project's agents are handed: its enabled, active
// skills, by name.
func (s *Store) ProjectSkills(ctx context.Context, projectID string) ([]ProjectSkill, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT s.id::text, s.name, s.description, s.version
		  FROM project_skills ps JOIN skills s ON s.id = ps.skill_id
		 WHERE ps.project_id = $1 AND s.status = 'active'
		 ORDER BY s.name`, projectID)
	if isInvalidInput(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ProjectSkill
	for rows.Next() {
		var p ProjectSkill
		if err := rows.Scan(&p.ID, &p.Name, &p.Description, &p.Version); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// ProjectSkillByName is one skill a project hands out, with its text; ErrNotFound
// when the project does not (or no longer does) hand out a skill of that name.
func (s *Store) ProjectSkillByName(ctx context.Context, projectID, name string) (Skill, error) {
	k, err := scanSkill(s.pool.QueryRow(ctx, `
		SELECT `+skillColumns+`
		  FROM project_skills ps JOIN skills s ON s.id = ps.skill_id
		 WHERE ps.project_id = $1 AND s.name = $2 AND s.status = 'active'`, projectID, name))
	switch {
	case errors.Is(err, pgx.ErrNoRows), isInvalidInput(err):
		return Skill{}, ErrNotFound
	}
	return k, err
}

// SkillRead is one skill_read by an agent.
type SkillRead struct {
	SkillID   string
	Version   int
	ProjectID string
	RunID     string
	AgentID   string
	Path      string
}

// LogSkillRead records one skill_read.
func (s *Store) LogSkillRead(ctx context.Context, r SkillRead) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO skill_reads (skill_id, version, project_id, run_id, agent_id, path)
		VALUES ($1, $2, $3::uuid, $4::uuid, $5, $6)`,
		r.SkillID, r.Version, strPtr(r.ProjectID), strPtr(r.RunID), r.AgentID, r.Path)
	return err
}

// ListReviewedLessons is every reviewed, active lesson of every project, newest
// first: what a person may build a skill from.
func (s *Store) ListReviewedLessons(ctx context.Context, limit int) ([]KBSearchCandidate, error) {
	if limit <= 0 {
		limit = 500
	}
	rows, err := s.pool.Query(ctx, `
		SELECT e.ref, e.title, e.mission_id::text, e.meta, e.created_at, e.body, COALESCE(m.title, ''),
		       e.project_id::text, COALESCE(pr.name, ''), e.shared_at IS NOT NULL, e.topics
		  FROM kb_entries e
		  LEFT JOIN missions m ON m.id = e.mission_id
		  LEFT JOIN projects pr ON pr.id = e.project_id
		 WHERE e.kind = 'lesson' AND e.status = 'active' AND e.reviewed_at IS NOT NULL
		 ORDER BY e.created_at DESC
		 LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []KBSearchCandidate
	for rows.Next() {
		var c KBSearchCandidate
		var mission *string
		var meta []byte
		if err := rows.Scan(&c.Ref, &c.Title, &mission, &meta, &c.CreatedAt, &c.Body, &c.MissionTitle,
			&c.ProjectID, &c.ProjectName, &c.Shared, &c.Topics); err != nil {
			return nil, err
		}
		c.Kind, c.Scope, c.MissionID, c.Meta = KBKindLesson, KBScopeProject, deref(mission), meta
		out = append(out, c)
	}
	return out, rows.Err()
}

func uniqueStrings(in []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, s := range in {
		if s = strings.TrimSpace(s); s != "" && !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

func clipString(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}
