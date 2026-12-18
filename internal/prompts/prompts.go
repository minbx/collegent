// Package prompts manages the agents' system prompts: a built-in template
// per role, an admin-edited default, and variants picked by model ID.
package prompts

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/store"
)

type Role string

const (
	Commander  Role = "commander"
	Leader     Role = "leader"
	Member     Role = "member"
	Researcher Role = "researcher"
	Auditor    Role = "auditor"
)

var ErrInvalid = errors.New("invalid prompt settings")

// Variant replaces the role's default prompt for matching models.
type Variant struct {
	// Match is a model ID pattern: * matches anything, case is ignored,
	// e.g. "claude-*" or "*deepseek*". "endpoint/model" patterns also
	// match against the endpoint ID.
	Match string `json:"match"`
	Text  string `json:"text"`
}

// RoleConfig is what an admin saved for a role. An empty Text means the
// built-in template.
type RoleConfig struct {
	Text     string    `json:"text"`
	Variants []Variant `json:"variants"`
}

type Placeholder struct {
	Key  string `json:"key"`
	Desc string `json:"desc"`
}

// RoleInfo describes a role for the settings page.
type RoleInfo struct {
	Role         Role          `json:"role"`
	Label        string        `json:"label"`
	Description  string        `json:"description"`
	Builtin      string        `json:"builtin"`
	Placeholders []Placeholder `json:"placeholders"`
}

var (
	phDate  = Placeholder{"date", "今天的日期，例如 2026-11-11"}
	phTools = Placeholder{"tools", "本次任务开启的功能说明（私人备忘、电脑和 NAS、知识库），按实际情况自动生成；模板里没有它时会加在末尾"}
	phDuty  = Placeholder{"duty", "这个成员的职责说明（团队里给每个成员单独填写）；模板里没有它时，填了职责的成员会在末尾加上「你的职责」"}
)

// Roles lists the editable roles in display order.
var Roles = []RoleInfo{
	{Commander, "主智能体", "和你对话、替你操作平台的智能体。", builtinCommander, []Placeholder{phDate}},
	{Leader, "队长", "团队的负责人：拆分任务、分配给队员、审核白板、提交报告。", builtinLeader,
		[]Placeholder{phDate, {"name", "队长的名字"}, {"members", "队员名单，用顿号分隔"}, phDuty, phTools}},
	{Member, "队员", "团队里动手完成工作的成员。", builtinMember,
		[]Placeholder{phDate, {"name", "队员的名字"}, {"leader", "队长的名字"}, {"question", "团队的任务"}, phDuty, phTools}},
	{Researcher, "单智能体", "不组队、单独完成任务的智能体。", builtinResearcher, []Placeholder{phDate, phTools}},
	{Auditor, "审计员", "独立审查一次已结束的任务：核对说法和记录，判定问题出在模型、平台还是任务本身，报告直接给用户。默认不参与。", builtinAuditor, []Placeholder{phDate}},
}

func info(r Role) (RoleInfo, bool) {
	for _, ri := range Roles {
		if ri.Role == r {
			return ri, true
		}
	}
	return RoleInfo{}, false
}

// Builtin returns the built-in template of a role.
func Builtin(r Role) string {
	ri, _ := info(r)
	return ri.Builtin
}

type Store interface {
	GetSetting(ctx context.Context, key string, v any) error
	PutSetting(ctx context.Context, key string, v any) error
}

const settingsKey = "prompts"

type Manager struct {
	st  Store
	mu  sync.RWMutex
	cfg map[Role]RoleConfig
}

func New(ctx context.Context, st Store) (*Manager, error) {
	m := &Manager{st: st, cfg: map[Role]RoleConfig{}}
	if err := st.GetSetting(ctx, settingsKey, &m.cfg); err != nil && !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}
	return m, nil
}

func (m *Manager) Get(r Role) RoleConfig {
	m.mu.RLock()
	defer m.mu.RUnlock()
	c := m.cfg[r]
	c.Variants = slices.Clone(c.Variants)
	if c.Variants == nil {
		c.Variants = []Variant{}
	}
	return c
}

// maxStored only guards the database against runaway input (a million
// characters is far beyond any model's context); it is not a length rule.
const maxStored = 1_000_000

// DefaultVersionStore keeps the history of the defaults (optional).
type DefaultVersionStore interface {
	AddDefaultPromptVersion(ctx context.Context, v core.DefaultPromptVersion, keep int) error
	DefaultPromptVersions(ctx context.Context, role string, limit int) ([]core.DefaultPromptVersion, error)
}

// Save replaces a role's default configuration and records the change
// (author: user:<name> or commander:<conversation>). Saving what is already
// there records nothing.
func (m *Manager) Save(ctx context.Context, r Role, c RoleConfig, author, reason string) (RoleConfig, error) {
	ri, ok := info(r)
	if !ok {
		return c, fmt.Errorf("%w: Unknown role %q", ErrInvalid, r)
	}
	c.Text = strings.TrimSpace(c.Text)
	if c.Text == strings.TrimSpace(ri.Builtin) {
		c.Text = "" // saved unchanged: keep following the built-in template
	}
	if len([]rune(c.Text)) > maxStored {
		return c, fmt.Errorf("%w: The prompt is over %d characters, longer than any model can read", ErrInvalid, maxStored)
	}
	clean := []Variant{}
	seen := map[string]bool{}
	for i, v := range c.Variants {
		v.Match, v.Text = strings.TrimSpace(v.Match), strings.TrimSpace(v.Text)
		switch {
		case v.Match == "":
			return c, fmt.Errorf("%w: Variant %d has no model to match", ErrInvalid, i+1)
		case v.Text == "":
			return c, fmt.Errorf("%w: The prompt of variant \"%s\" is empty", ErrInvalid, v.Match)
		case len([]rune(v.Text)) > maxStored:
			return c, fmt.Errorf("%w: The prompt of variant \"%s\" is too long", ErrInvalid, v.Match)
		case seen[strings.ToLower(v.Match)]:
			return c, fmt.Errorf("%w: Match rule \"%s\" is a duplicate", ErrInvalid, v.Match)
		}
		seen[strings.ToLower(v.Match)] = true
		clean = append(clean, v)
	}
	c.Variants = clean
	m.mu.Lock()
	defer m.mu.Unlock()
	old := m.cfg[r]
	if old.Text == c.Text && slices.Equal(old.Variants, c.Variants) {
		return c, nil
	}
	next := map[Role]RoleConfig{}
	for k, v := range m.cfg {
		next[k] = v
	}
	next[r] = c
	if err := m.st.PutSetting(ctx, settingsKey, next); err != nil {
		return c, err
	}
	m.cfg = next
	if vs, ok := m.st.(DefaultVersionStore); ok {
		v := core.DefaultPromptVersion{Role: string(r), Text: c.Text, Author: author, Reason: clip(strings.TrimSpace(reason), 500)}
		for _, x := range c.Variants {
			v.Variants = append(v.Variants, core.PromptVariant{Match: x.Match, Text: x.Text})
		}
		if err := vs.AddDefaultPromptVersion(ctx, v, KeepVersions); err != nil {
			return c, fmt.Errorf("record prompt version: %w", err)
		}
	}
	return c, nil
}

// Versions lists the saved states of a role's defaults, newest first.
func (m *Manager) Versions(ctx context.Context, r Role) ([]core.DefaultPromptVersion, error) {
	vs, ok := m.st.(DefaultVersionStore)
	if !ok {
		return nil, nil
	}
	return vs.DefaultPromptVersions(ctx, string(r), KeepVersions)
}

// SetPart changes one part of a role's defaults: the default text (match
// empty) or the variant for a model pattern, created if new. Empty text
// removes that part: the default falls back to the built-in template, a
// variant is deleted.
func (m *Manager) SetPart(ctx context.Context, r Role, match, text, author, reason string) (RoleConfig, error) {
	c := m.Get(r)
	match, text = strings.TrimSpace(match), strings.TrimSpace(text)
	if match == "" {
		c.Text = text
		return m.Save(ctx, r, c, author, reason)
	}
	i := slices.IndexFunc(c.Variants, func(v Variant) bool { return strings.EqualFold(v.Match, match) })
	switch {
	case text == "" && i < 0:
		return c, fmt.Errorf("%w: No variant matches \"%s\"", ErrInvalid, match)
	case text == "":
		c.Variants = slices.Delete(c.Variants, i, i+1)
	case i < 0:
		c.Variants = append(c.Variants, Variant{Match: match, Text: text})
	default:
		c.Variants[i].Text = text
	}
	return m.Save(ctx, r, c, author, reason)
}

// Picked is the template chosen for an agent.
type Picked struct {
	Template string
	// Variant names what was used: "builtin", "default" (the admin's
	// default text) or the matching pattern.
	Variant string
}

// Pick chooses the template for a role and model: the first matching
// variant, else the admin's default, else the built-in template.
func (m *Manager) Pick(r Role, endpoint, model string) Picked {
	return m.Get(r).Pick(r, endpoint, model)
}

// Pick applies a role configuration (saved or a draft) to a model.
func (c RoleConfig) Pick(r Role, endpoint, model string) Picked {
	for _, v := range c.Variants {
		if Matches(v.Match, endpoint, model) {
			return Picked{Template: v.Text, Variant: v.Match}
		}
	}
	if c.Text != "" {
		return Picked{Template: c.Text, Variant: "default"}
	}
	return Picked{Template: Builtin(r), Variant: "builtin"}
}

// Version identifies the template a role/model would get, so cached
// sessions can notice a change.
func (p Picked) Version() string {
	h := sha256.Sum256([]byte(p.Variant + "\x00" + p.Template))
	return hex.EncodeToString(h[:6])
}

// Matches reports whether a pattern matches the model ID (or, for
// patterns with a slash that is not part of the model ID,
// "endpoint/model").
func Matches(pattern, endpoint, model string) bool {
	var b strings.Builder
	b.WriteString("(?i)^")
	for i, part := range strings.Split(strings.TrimSpace(pattern), "*") {
		if i > 0 {
			b.WriteString(".*")
		}
		b.WriteString(regexp.QuoteMeta(part))
	}
	b.WriteString("$")
	re, err := regexp.Compile(b.String())
	if err != nil {
		return false
	}
	return re.MatchString(model) || re.MatchString(endpoint+"/"+model)
}

var placeholder = regexp.MustCompile(`\{\{\s*([a-z_]+)\s*\}\}`)

// Render fills placeholders. Unknown ones are left as written. When the
// template has no {{duty}} or {{tools}}, a member's duty and the feature
// notes are appended, so neither is silently lost.
func Render(tmpl string, vars map[string]string) string {
	hasTools, hasDuty := false, false
	out := placeholder.ReplaceAllStringFunc(tmpl, func(m string) string {
		key := placeholder.FindStringSubmatch(m)[1]
		switch key {
		case "tools":
			hasTools = true
		case "duty":
			hasDuty = true
		}
		if v, ok := vars[key]; ok {
			return v
		}
		return m
	})
	if d := vars["duty"]; !hasDuty && strings.TrimSpace(d) != "" {
		out = strings.TrimRight(out, "\n") + "\n\n你的职责：" + d
	}
	if t := vars["tools"]; !hasTools && strings.TrimSpace(t) != "" {
		out = strings.TrimRight(out, "\n") + "\n\n可用的其他功能：" + t
	}
	return out
}

// Unknown lists placeholders in a template that the role does not fill.
func Unknown(r Role, tmpl string) []string {
	ri, _ := info(r)
	var out []string
	for _, m := range placeholder.FindAllStringSubmatch(tmpl, -1) {
		if !slices.ContainsFunc(ri.Placeholders, func(p Placeholder) bool { return p.Key == m[1] }) && !slices.Contains(out, m[1]) {
			out = append(out, m[1])
		}
	}
	return out
}
