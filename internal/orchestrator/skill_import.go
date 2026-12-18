package orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/minbx/collegent/internal/skillpkg"
	"github.com/minbx/collegent/internal/store"
)

// skillImportStore is what importing a skill needs of the store.
type skillImportStore interface {
	ImportSkill(ctx context.Context, in store.ImportedSkill, userID string) (store.Skill, error)
}

var _ skillImportStore = (*store.Store)(nil)

// ImportSkillPackage stores a checked package (internal/skillpkg) as a
// pending skill: the web page and the Commander import through here, and in
// both cases a person reviews it before a project may enable it.
func (r *Runner) ImportSkillPackage(ctx context.Context, pkg skillpkg.Package, source, userID string) (store.Skill, error) {
	st, ok := r.store.(skillImportStore)
	if !ok {
		return store.Skill{}, errors.New("this store has no skills")
	}
	in := store.ImportedSkill{
		Name: pkg.Name, Title: pkg.Name, Description: pkg.Description, Body: pkg.Body,
		Source: source, Fingerprint: pkg.Fingerprint, License: pkg.License,
	}
	if t := strings.TrimSpace(pkg.Metadata["title"]); t != "" {
		in.Title = t
	}
	flags := pkg.Flags
	if flags == nil {
		flags = []skillpkg.Flag{}
	}
	in.Meta, _ = json.Marshal(map[string]any{
		"flags": flags, "notes": pkg.Notes, "original_name": pkg.Name,
		"compatibility": pkg.Compatibility, "allowed_tools": pkg.AllowedTools, "metadata": pkg.Metadata,
	})
	for _, f := range pkg.Files {
		in.Files = append(in.Files, store.ImportedFile{Path: f.Path, Content: f.Content, SHA256: f.SHA256, Text: f.Text})
	}
	return st.ImportSkill(ctx, in, userID)
}
