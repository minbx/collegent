package api

import (
	"errors"
	"net/http"
	"strings"

	"github.com/minbx/collegent/internal/auth"
	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/orchestrator"
	"github.com/minbx/collegent/internal/prompts"
)

func (s *Server) promptRole(ri prompts.RoleInfo) PromptRole {
	c := s.Prompts.Get(ri.Role)
	out := PromptRole{Role: string(ri.Role), Label: ri.Label, Description: ri.Description, Builtin: ri.Builtin, Text: c.Text,
		Placeholders: []PromptPlaceholder{}, Variants: []PromptVariant{}}
	for _, p := range ri.Placeholders {
		out.Placeholders = append(out.Placeholders, PromptPlaceholder{Key: p.Key, Desc: p.Desc})
	}
	for _, v := range c.Variants {
		out.Variants = append(out.Variants, PromptVariant{Match: v.Match, Text: v.Text})
	}
	return out
}

func roleInfo(name string) (prompts.RoleInfo, bool) {
	for _, ri := range prompts.Roles {
		if string(ri.Role) == name {
			return ri, true
		}
	}
	return prompts.RoleInfo{}, false
}

func toConfig(text string, vs []PromptVariant) prompts.RoleConfig {
	c := prompts.RoleConfig{Text: text}
	for _, v := range vs {
		c.Variants = append(c.Variants, prompts.Variant{Match: v.Match, Text: v.Text})
	}
	return c
}

func (s *Server) listPrompts(w http.ResponseWriter, _ *http.Request, _ auth.User) {
	out := make([]PromptRole, 0, len(prompts.Roles))
	for _, ri := range prompts.Roles {
		out = append(out, s.promptRole(ri))
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) savePrompt(w http.ResponseWriter, r *http.Request, u auth.User) {
	ri, ok := roleInfo(r.PathValue("role"))
	if !ok {
		writeErr(w, http.StatusNotFound, "Unknown role")
		return
	}
	var req SavePromptRequest
	if !decodeBody(w, r, &req) {
		return
	}
	if _, err := s.Prompts.Save(r.Context(), ri.Role, toConfig(req.Text, req.Variants), "user:"+u.Username, req.Reason); err != nil {
		if errors.Is(err, prompts.ErrInvalid) {
			writeErr(w, http.StatusBadRequest, strings.TrimPrefix(err.Error(), prompts.ErrInvalid.Error()+": "))
			return
		}
		s.internal(w, err)
		return
	}
	writeJSON(w, http.StatusOK, s.promptRole(ri))
}

// previewPrompt renders a draft configuration for a model with sample values.
func (s *Server) previewPrompt(w http.ResponseWriter, r *http.Request, _ auth.User) {
	ri, ok := roleInfo(r.PathValue("role"))
	if !ok {
		writeErr(w, http.StatusNotFound, "Unknown role")
		return
	}
	var req PromptPreviewRequest
	if !decodeBody(w, r, &req) {
		return
	}
	cfg := toConfig(strings.TrimSpace(req.Text), req.Variants)
	if strings.TrimSpace(cfg.Text) == strings.TrimSpace(ri.Builtin) {
		cfg.Text = ""
	}
	p := cfg.Pick(ri.Role, req.Endpoint, req.Model)
	out := PromptPreview{Variant: p.Variant, Text: prompts.Render(p.Template, orchestrator.PreviewVars(ri.Role)), Unknown: prompts.Unknown(ri.Role, p.Template)}
	if out.Unknown == nil {
		out.Unknown = []string{}
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) promptVersions(w http.ResponseWriter, r *http.Request, _ auth.User) {
	ri, ok := roleInfo(r.PathValue("role"))
	if !ok {
		writeErr(w, http.StatusNotFound, "Unknown role")
		return
	}
	vs, err := s.Prompts.Versions(r.Context(), ri.Role)
	if err != nil {
		s.internal(w, err)
		return
	}
	if vs == nil {
		vs = []core.DefaultPromptVersion{}
	}
	writeJSON(w, http.StatusOK, vs)
}
