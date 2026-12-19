package skillmod

// POST /api/skills/import (operator): a skill from outside the platform, as
// an uploaded zip or SKILL.md (multipart field "file"), or a GitHub folder
// ({"url": "https://github.com/OWNER/REPO/tree/REF/PATH"}). It is checked by
// internal/skillpkg and stored as pending: a person reviews it before any
// project may enable it, with the import check's marks in front of them.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path"
	"strings"

	"github.com/minbx/collegent/internal/auth"
	"github.com/minbx/collegent/internal/module"
	"github.com/minbx/collegent/internal/skillpkg"
	"github.com/minbx/collegent/internal/store"
)

// importPackage stores a checked package (internal/skillpkg) as a
// pending skill: the web page and the Commander import through here, and in
// both cases a person reviews it before a project may enable it.
func (m *Module) importPackage(ctx context.Context, pkg skillpkg.Package, source, userID string) (store.Skill, error) {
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
	return m.st.ImportSkill(ctx, in, userID)
}

func (m *Module) importSkill(w http.ResponseWriter, r *http.Request, u auth.User) {
	var pkg skillpkg.Package
	var source string
	var err error
	if strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data") {
		r.Body = http.MaxBytesReader(w, r.Body, skillpkg.MaxTotal*2+1<<20)
		f, hdr, ferr := r.FormFile("file")
		if ferr != nil {
			module.WriteErr(w, http.StatusBadRequest, "No file received (field name: file), or the file is too large")
			return
		}
		data, rerr := io.ReadAll(io.LimitReader(f, skillpkg.MaxTotal*2+1))
		f.Close()
		if rerr != nil {
			module.WriteErr(w, http.StatusBadRequest, "Could not read the uploaded file")
			return
		}
		name := path.Base(strings.ReplaceAll(hdr.Filename, "\\", "/"))
		source = "上传：" + name
		if strings.EqualFold(path.Ext(name), ".md") {
			pkg, err = skillpkg.FromFiles(map[string][]byte{"SKILL.md": data})
		} else {
			pkg, err = skillpkg.FromZip(data)
		}
	} else {
		var in SkillImportRequest
		if !module.DecodeBody(w, r, &in) {
			return
		}
		loc, perr := skillpkg.ParseURL(in.URL)
		if perr != nil {
			module.WriteErr(w, http.StatusBadRequest, strings.TrimPrefix(perr.Error(), skillpkg.ErrInvalid.Error()+": "))
			return
		}
		source = loc.String()
		pkg, err = m.gh().Fetch(r.Context(), loc)
	}
	switch {
	case errors.Is(err, skillpkg.ErrInvalid):
		module.WriteErr(w, http.StatusBadRequest, "Cannot import: "+strings.TrimPrefix(err.Error(), skillpkg.ErrInvalid.Error()+": "))
		return
	case err != nil:
		module.WriteErr(w, http.StatusBadGateway, err.Error())
		return
	}
	k, err := m.importPackage(r.Context(), pkg, source, u.ID)
	var dup store.ErrSkillDuplicate
	if errors.As(err, &dup) {
		module.WriteErr(w, http.StatusConflict, fmt.Sprintf("The same files were already imported: %s (%s)", dup.Name, dup.ID))
		return
	}
	if err != nil {
		m.h.Internal(w, err)
		return
	}
	if pkg.Flags == nil {
		pkg.Flags = []skillpkg.Flag{}
	}
	module.WriteJSON(w, http.StatusCreated, SkillImportResult{Skill: k, Flags: pkg.Flags, Notes: pkg.Notes})
}
