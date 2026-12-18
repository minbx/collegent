package prompts

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/minbx/collegent/internal/core"
)

// Prompts come in three layers: the admin's defaults (Manager, for every
// project), a project's own, and a team's own. An agent gets the nearest:
// team, then project, then default. Team members also carry a duty.

// KeepVersions is how many versions are kept per item; older ones are
// dropped, which is what keeps the history from growing without end.
const KeepVersions = 30

type LayerStore interface {
	PromptOverrides(ctx context.Context, projectID, teamID string) ([]core.PromptOverride, error)
	SetPromptOverride(ctx context.Context, projectID, teamID, role, text, by string) error
	DeletePromptOverride(ctx context.Context, projectID, teamID, role string) (bool, error)
	AddPromptVersion(ctx context.Context, projectID, teamID string, v core.PromptVersion, keep int) error
	PromptVersions(ctx context.Context, projectID, teamID, role, seat string, limit int) ([]core.PromptVersion, error)
}

type Layers struct {
	st  LayerStore
	def *Manager
}

func NewLayers(st LayerStore, def *Manager) *Layers { return &Layers{st: st, def: def} }

// TeamRole reports whether a team can have its own template for the role.
func TeamRole(r Role) bool { return r == Leader || r == Member }

// Effective is the template a layer stack gives a role. Source is "team",
// "project", or "" when neither overrides it (the default applies).
type Effective struct {
	Text      string    `json:"text"`
	Source    string    `json:"source"`
	UpdatedBy string    `json:"updated_by"`
	UpdatedAt time.Time `json:"updated_at"`
}

func find(os []core.PromptOverride, r Role) (core.PromptOverride, bool) {
	for _, o := range os {
		if o.Role == string(r) {
			return o, true
		}
	}
	return core.PromptOverride{}, false
}

// Effective returns the nearest override of a role (teamID may be empty).
func (l *Layers) Effective(ctx context.Context, projectID, teamID string, r Role) (Effective, error) {
	if projectID == "" {
		return Effective{}, nil
	}
	if teamID != "" && TeamRole(r) {
		os, err := l.st.PromptOverrides(ctx, projectID, teamID)
		if err != nil {
			return Effective{}, err
		}
		if o, ok := find(os, r); ok {
			return Effective{Text: o.Text, Source: "team", UpdatedBy: o.UpdatedBy, UpdatedAt: o.UpdatedAt}, nil
		}
	}
	os, err := l.st.PromptOverrides(ctx, projectID, "")
	if err != nil {
		return Effective{}, err
	}
	if o, ok := find(os, r); ok {
		return Effective{Text: o.Text, Source: "project", UpdatedBy: o.UpdatedBy, UpdatedAt: o.UpdatedAt}, nil
	}
	return Effective{}, nil
}

// LayerRole is what a layer's editor shows for one role.
type LayerRole struct {
	Role         Role                 `json:"role"`
	Label        string               `json:"label"`
	Description  string               `json:"description"`
	Placeholders []Placeholder        `json:"placeholders"`
	Override     *core.PromptOverride `json:"override,omitempty"` // this layer's own text
	Inherited    string               `json:"inherited"`          // what applies without it
	// InheritedFrom: "project", "default" (the admin's) or "builtin".
	InheritedFrom string `json:"inherited_from"`
	// DefaultVariants: the admin default has this many per-model variants
	// (they apply only while nothing overrides the role).
	DefaultVariants int `json:"default_variants"`
}

func (l *Layers) defaultOf(r Role) (string, string, int) {
	if l.def == nil {
		return Builtin(r), "builtin", 0
	}
	c := l.def.Get(r)
	if c.Text != "" {
		return c.Text, "default", len(c.Variants)
	}
	return Builtin(r), "builtin", len(c.Variants)
}

// Scope describes a layer: the project's (teamID "") or a team's.
func (l *Layers) Scope(ctx context.Context, projectID, teamID string) ([]LayerRole, error) {
	own, err := l.st.PromptOverrides(ctx, projectID, teamID)
	if err != nil {
		return nil, err
	}
	var parent []core.PromptOverride
	if teamID != "" {
		if parent, err = l.st.PromptOverrides(ctx, projectID, ""); err != nil {
			return nil, err
		}
	}
	var out []LayerRole
	for _, ri := range Roles {
		if teamID != "" && !TeamRole(ri.Role) {
			continue
		}
		lr := LayerRole{Role: ri.Role, Label: ri.Label, Description: ri.Description, Placeholders: ri.Placeholders}
		if o, ok := find(own, ri.Role); ok {
			lr.Override = &o
		}
		if o, ok := find(parent, ri.Role); ok {
			lr.Inherited, lr.InheritedFrom = o.Text, "project"
		} else {
			lr.Inherited, lr.InheritedFrom, lr.DefaultVariants = l.defaultOf(ri.Role)
		}
		out = append(out, lr)
	}
	return out, nil
}

func checkScope(projectID, teamID string, r Role) error {
	if _, ok := info(r); !ok {
		return fmt.Errorf("%w: Unknown role %q", ErrInvalid, r)
	}
	if projectID == "" {
		return fmt.Errorf("%w: No project given", ErrInvalid)
	}
	if teamID != "" && !TeamRole(r) {
		return fmt.Errorf("%w: A team can only have its own leader and member prompts", ErrInvalid)
	}
	return nil
}

// Set saves a layer's template for a role. It reports false when the text
// is what the layer already has (nothing is recorded then).
func (l *Layers) Set(ctx context.Context, projectID, teamID string, r Role, text, author, reason string) (bool, error) {
	if err := checkScope(projectID, teamID, r); err != nil {
		return false, err
	}
	text = strings.TrimSpace(text)
	switch {
	case text == "":
		return false, fmt.Errorf("%w: The prompt is empty; to go back to the level above, use \"Restore inherited\"", ErrInvalid)
	case len([]rune(text)) > maxStored:
		return false, fmt.Errorf("%w: The prompt is over %d characters, longer than any model can read", ErrInvalid, maxStored)
	}
	own, err := l.st.PromptOverrides(ctx, projectID, teamID)
	if err != nil {
		return false, err
	}
	if o, ok := find(own, r); ok && o.Text == text {
		return false, nil
	}
	if err := l.st.SetPromptOverride(ctx, projectID, teamID, string(r), text, author); err != nil {
		return false, err
	}
	return true, l.record(ctx, projectID, teamID, core.PromptVersion{Role: string(r), Text: text, Author: author, Reason: reason})
}

// Reset removes a layer's template, so the role inherits again.
func (l *Layers) Reset(ctx context.Context, projectID, teamID string, r Role, author, reason string) (bool, error) {
	if err := checkScope(projectID, teamID, r); err != nil {
		return false, err
	}
	gone, err := l.st.DeletePromptOverride(ctx, projectID, teamID, string(r))
	if err != nil || !gone {
		return false, err
	}
	return true, l.record(ctx, projectID, teamID, core.PromptVersion{Role: string(r), Author: author, Reason: reason})
}

func (l *Layers) record(ctx context.Context, projectID, teamID string, v core.PromptVersion) error {
	v.Reason = clip(strings.TrimSpace(v.Reason), 500)
	return l.st.AddPromptVersion(ctx, projectID, teamID, v, KeepVersions)
}

func clip(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

// Versions lists an item's history, newest first: a layer's template for a
// role (seat ""), or a member's duty (seat = the member's name).
func (l *Layers) Versions(ctx context.Context, projectID, teamID string, r Role, seat string) ([]core.PromptVersion, error) {
	return l.st.PromptVersions(ctx, projectID, teamID, string(r), seat, KeepVersions)
}

// CheckDuties validates the duties in a team configuration.
func CheckDuties(cfg core.TeamConfig) error {
	for _, a := range append([]core.AgentConfig{cfg.Leader}, cfg.Members...) {
		if len([]rune(strings.TrimSpace(a.Duty))) > maxStored {
			return fmt.Errorf("%w: The duty description of \"%s\" is over %d characters, longer than any model can read", ErrInvalid, a.Name, maxStored)
		}
	}
	return nil
}

// RecordDuties records the members whose duty changed between two team
// configurations (matched by name).
func (l *Layers) RecordDuties(ctx context.Context, projectID, teamID string, before, after core.TeamConfig, author, reason string) error {
	old := map[string]string{strings.TrimSpace(before.Leader.Name): strings.TrimSpace(before.Leader.Duty)}
	for _, m := range before.Members {
		old[strings.TrimSpace(m.Name)] = strings.TrimSpace(m.Duty)
	}
	check := func(r Role, a core.AgentConfig) error {
		name, duty := strings.TrimSpace(a.Name), strings.TrimSpace(a.Duty)
		if prev, ok := old[name]; (ok && prev == duty) || (!ok && duty == "") {
			return nil
		}
		return l.record(ctx, projectID, teamID, core.PromptVersion{Role: string(r), Seat: name, Text: duty, Author: author, Reason: reason})
	}
	if err := check(Leader, after.Leader); err != nil {
		return err
	}
	for _, m := range after.Members {
		if err := check(Member, m); err != nil {
			return err
		}
	}
	return nil
}
