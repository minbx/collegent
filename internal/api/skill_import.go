package api

// POST /api/skills/import (operator): a skill from outside the platform, as
// an uploaded zip or SKILL.md (multipart field "file"), or a GitHub folder
// ({"url": "https://github.com/OWNER/REPO/tree/REF/PATH"}). It is checked by
// internal/skillpkg and stored as pending: a person reviews it before any
// project may enable it, with the import check's marks in front of them.

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"path"
	"strings"

	"github.com/minbx/collegent/internal/auth"
	"github.com/minbx/collegent/internal/skillpkg"
	"github.com/minbx/collegent/internal/store"
)

// SkillImportRequest imports a skill folder from GitHub.
type SkillImportRequest struct {
	URL string `json:"url"`
}

// SkillImportResult is the stored skill and what the check marked.
type SkillImportResult struct {
	Skill store.Skill     `json:"skill"`
	Flags []skillpkg.Flag `json:"flags"`
	Notes []string        `json:"notes"`
}

func (s *Server) github() *skillpkg.GitHub {
	if s.SkillGitHub == nil {
		s.SkillGitHub = skillpkg.NewGitHub()
	}
	return s.SkillGitHub
}

func (s *Server) importSkill(w http.ResponseWriter, r *http.Request, u auth.User) {
	var pkg skillpkg.Package
	var source string
	var err error
	if strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data") {
		r.Body = http.MaxBytesReader(w, r.Body, skillpkg.MaxTotal*2+1<<20)
		f, hdr, ferr := r.FormFile("file")
		if ferr != nil {
			writeErr(w, http.StatusBadRequest, "No file received (field name: file), or the file is too large")
			return
		}
		data, rerr := io.ReadAll(io.LimitReader(f, skillpkg.MaxTotal*2+1))
		f.Close()
		if rerr != nil {
			writeErr(w, http.StatusBadRequest, "Could not read the uploaded file")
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
		if !decodeBody(w, r, &in) {
			return
		}
		loc, perr := skillpkg.ParseURL(in.URL)
		if perr != nil {
			writeErr(w, http.StatusBadRequest, strings.TrimPrefix(perr.Error(), skillpkg.ErrInvalid.Error()+": "))
			return
		}
		source = loc.String()
		pkg, err = s.github().Fetch(r.Context(), loc)
	}
	switch {
	case errors.Is(err, skillpkg.ErrInvalid):
		writeErr(w, http.StatusBadRequest, "Cannot import: "+strings.TrimPrefix(err.Error(), skillpkg.ErrInvalid.Error()+": "))
		return
	case err != nil:
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	k, err := s.Runner.ImportSkillPackage(r.Context(), pkg, source, u.ID)
	var dup store.ErrSkillDuplicate
	if errors.As(err, &dup) {
		writeErr(w, http.StatusConflict, fmt.Sprintf("The same files were already imported: %s (%s)", dup.Name, dup.ID))
		return
	}
	if err != nil {
		s.internal(w, err)
		return
	}
	if pkg.Flags == nil {
		pkg.Flags = []skillpkg.Flag{}
	}
	writeJSON(w, http.StatusCreated, SkillImportResult{Skill: k, Flags: pkg.Flags, Notes: pkg.Notes})
}
