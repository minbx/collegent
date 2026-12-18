package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
)

// ErrSkillDuplicate: a skill with the same files is already on the platform
// (not retired). The error names it.
type ErrSkillDuplicate struct{ ID, Name string }

func (e ErrSkillDuplicate) Error() string {
	return fmt.Sprintf("the same skill is already here: %s (%s)", e.Name, e.ID)
}

// ImportedFile is one file of an imported skill.
type ImportedFile struct {
	Path    string
	Content []byte
	SHA256  string
	Text    bool
}

// ImportedSkill is a checked skill package (internal/skillpkg) to store.
type ImportedSkill struct {
	Name        string
	Title       string
	Description string
	Body        string
	Source      string
	Fingerprint string
	License     string
	Meta        json.RawMessage // flags, notes, the frontmatter's other fields
	Files       []ImportedFile
}

// SkillFileInfo is a file of a skill, without its content.
type SkillFileInfo struct {
	Path   string `json:"path"`
	Size   int    `json:"size"`
	SHA256 string `json:"sha256"`
	Text   bool   `json:"text"`
}

// ImportSkill stores a skill from outside as pending, with its files. Its
// name is kept when free; a live skill already called that gets -2, -3, ...
// (the original name is in meta). The same files twice is ErrSkillDuplicate.
func (s *Store) ImportSkill(ctx context.Context, in ImportedSkill, userID string) (Skill, error) {
	var dupID, dupName string
	err := s.pool.QueryRow(ctx, `
		SELECT id::text, name FROM skills WHERE fingerprint = $1 AND status <> 'retired' ORDER BY created_at LIMIT 1`,
		in.Fingerprint).Scan(&dupID, &dupName)
	switch {
	case err == nil:
		return Skill{}, ErrSkillDuplicate{ID: dupID, Name: dupName}
	case !errors.Is(err, pgx.ErrNoRows):
		return Skill{}, err
	}
	for n := 1; n <= 50; n++ {
		name := in.Name
		if n > 1 {
			suffix := fmt.Sprintf("-%d", n)
			name = strings.TrimRight(clipString(in.Name, 64-len(suffix)), "-") + suffix
		}
		k, err := s.insertImported(ctx, in, name, userID)
		if isUniqueViolation(err) {
			continue
		}
		return k, err
	}
	return Skill{}, fmt.Errorf("no free name for %q", in.Name)
}

func (s *Store) insertImported(ctx context.Context, in ImportedSkill, name, userID string) (Skill, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Skill{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	var id string
	if err := tx.QueryRow(ctx, `
		INSERT INTO skills (name, title, description, body, status, origin, theme, meta, created_by, source, fingerprint, license)
		VALUES ($1, $2, $3, $4, 'pending', 'imported', '', COALESCE($5::jsonb, '{}'::jsonb), $6::uuid, $7, $8, $9)
		RETURNING id::text`,
		name, in.Title, in.Description, in.Body, jsonOrNil(in.Meta), strPtr(userID), in.Source, in.Fingerprint, clipString(in.License, 500)).Scan(&id); err != nil {
		return Skill{}, err
	}
	for _, f := range in.Files {
		if _, err := tx.Exec(ctx, `
			INSERT INTO skill_files (skill_id, path, content, size, sha256, is_text) VALUES ($1, $2, $3, $4, $5, $6)`,
			id, f.Path, f.Content, len(f.Content), f.SHA256, f.Text); err != nil {
			return Skill{}, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return Skill{}, err
	}
	return s.GetSkill(ctx, id)
}

// SkillFiles lists a skill's stored files (imported skills have them).
func (s *Store) SkillFiles(ctx context.Context, skillID string) ([]SkillFileInfo, error) {
	rows, err := s.pool.Query(ctx, `SELECT path, size, sha256, is_text FROM skill_files WHERE skill_id = $1 ORDER BY path`, skillID)
	if isInvalidInput(err) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SkillFileInfo{}
	for rows.Next() {
		var f SkillFileInfo
		if err := rows.Scan(&f.Path, &f.Size, &f.SHA256, &f.Text); err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

// SkillFileContent is one stored file of a skill; ErrNotFound when it has none by that path.
func (s *Store) SkillFileContent(ctx context.Context, skillID, path string) ([]byte, bool, error) {
	var b []byte
	var text bool
	err := s.pool.QueryRow(ctx, `SELECT content, is_text FROM skill_files WHERE skill_id = $1 AND path = $2`, skillID, path).Scan(&b, &text)
	switch {
	case errors.Is(err, pgx.ErrNoRows), isInvalidInput(err):
		return nil, false, ErrNotFound
	}
	return b, text, err
}
