package prompts

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/minbx/collegent/internal/core"

	"github.com/minbx/collegent/internal/store"
)

type memStore map[string][]byte

func (m memStore) GetSetting(_ context.Context, k string, v any) error {
	b, ok := m[k]
	if !ok {
		return store.ErrNotFound
	}
	return json.Unmarshal(b, v)
}

func (m memStore) PutSetting(_ context.Context, k string, v any) error {
	b, err := json.Marshal(v)
	m[k] = b
	return err
}

func TestMatches(t *testing.T) {
	for _, c := range []struct {
		pat, ep, model string
		ok             bool
	}{
		{"claude-*", "anthropic", "claude-opus-5-5", true},
		{"Claude-*", "anthropic", "claude-opus-5-5", true},
		{"claude-*", "x", "anthropic/claude-opus", false},
		{"*claude*", "x", "anthropic/claude-opus", true},
		{"*deepseek*", "opencode-go", "deepseek-v4.1-flash", true},
		{"opencode-go/kimi-*", "opencode-go", "kimi-k3.1-pro", true},
		{"opencode-go/kimi-*", "moonshot", "kimi-k3.1-pro", false},
		{"glm-5.3", "x", "glm-5.3-flash", false},
		{"glm-5.3", "x", "glm-5.3", true},
		{"a.b", "x", "aXb", false}, // dots are literal
	} {
		if got := Matches(c.pat, c.ep, c.model); got != c.ok {
			t.Errorf("Matches(%q, %q, %q) = %v", c.pat, c.ep, c.model, got)
		}
	}
}

func TestRender(t *testing.T) {
	out := Render("你是「{{name}}」。{{ unknown }}", map[string]string{"name": "队长", "tools": "\n- 可以用 kb_search"})
	if !strings.Contains(out, "你是「队长」") || !strings.Contains(out, "{{ unknown }}") || !strings.HasSuffix(out, "kb_search") {
		t.Fatalf("render: %q", out)
	}
	if out := Render("A{{tools}}B", map[string]string{"tools": "X"}); out != "AXB" {
		t.Fatalf("tools placeholder: %q", out)
	}
	if got := Unknown(Leader, "{{name}} {{question}} {{date}}"); len(got) != 1 || got[0] != "question" {
		t.Fatalf("unknown placeholders for the leader: %v", got)
	}
}

func TestPickAndSave(t *testing.T) {
	st := memStore{}
	m, err := New(context.Background(), st)
	if err != nil {
		t.Fatal(err)
	}
	if p := m.Pick(Commander, "e", "m"); p.Variant != "builtin" || p.Template != builtinCommander {
		t.Fatalf("default pick: %+v", p)
	}
	before := m.Pick(Commander, "e", "claude-x").Version()
	_, err = m.Save(context.Background(), Commander, RoleConfig{Text: "自定义默认", Variants: []Variant{
		{Match: "claude-*", Text: "给 Claude 的"}, {Match: "*", Text: "兜底"},
	}}, "test", "")
	if err != nil {
		t.Fatal(err)
	}
	if p := m.Pick(Commander, "e", "claude-x"); p.Template != "给 Claude 的" || p.Variant != "claude-*" {
		t.Fatalf("first matching variant wins: %+v", p)
	}
	if p := m.Pick(Commander, "e", "gpt"); p.Template != "兜底" {
		t.Fatalf("second variant: %+v", p)
	}
	if m.Pick(Commander, "e", "claude-x").Version() == before {
		t.Fatal("version must change with the template")
	}
	// Saving the built-in text unchanged keeps following future built-ins.
	c, _ := m.Save(context.Background(), Leader, RoleConfig{Text: builtinLeader + "\n"}, "test", "")
	if c.Text != "" {
		t.Fatal("unchanged built-in text should be stored as empty")
	}
	m2, _ := New(context.Background(), st)
	if p := m2.Pick(Commander, "e", "gpt"); p.Template != "兜底" {
		t.Fatalf("settings must persist: %+v", p)
	}
	for name, c := range map[string]RoleConfig{
		"no match": {Variants: []Variant{{Text: "x"}}},
		"no text":  {Variants: []Variant{{Match: "x"}}},
		"dup":      {Variants: []Variant{{Match: "a*", Text: "1"}, {Match: "A*", Text: "2"}}},
	} {
		if _, err := m.Save(context.Background(), Member, c, "test", ""); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := m.Save(context.Background(), Role("boss"), RoleConfig{}, "test", ""); !errors.Is(err, ErrInvalid) {
		t.Error("unknown role must be refused")
	}
}

// versionedStore adds the defaults' history to memStore.
type versionedStore struct {
	memStore
	versions []core.DefaultPromptVersion
}

func (v *versionedStore) AddDefaultPromptVersion(_ context.Context, x core.DefaultPromptVersion, keep int) error {
	v.versions = append([]core.DefaultPromptVersion{x}, v.versions...)
	if len(v.versions) > keep {
		v.versions = v.versions[:keep]
	}
	return nil
}
func (v *versionedStore) DefaultPromptVersions(context.Context, string, int) ([]core.DefaultPromptVersion, error) {
	return v.versions, nil
}

func TestDefaultsHistoryAndParts(t *testing.T) {
	st := &versionedStore{memStore: memStore{}}
	m, _ := New(context.Background(), st)
	ctx := context.Background()
	if _, err := m.Save(ctx, Commander, RoleConfig{Text: "默认", Variants: []Variant{{Match: "deepseek*", Text: "ds"}}}, "user:a", "初始"); err != nil {
		t.Fatal(err)
	}
	// Saving the same again records nothing.
	_, _ = m.Save(ctx, Commander, RoleConfig{Text: "默认", Variants: []Variant{{Match: "deepseek*", Text: "ds"}}}, "user:a", "")
	if len(st.versions) != 1 || st.versions[0].Author != "user:a" || len(st.versions[0].Variants) != 1 {
		t.Fatalf("versions: %+v", st.versions)
	}
	// One variant changes, the rest stays.
	c, err := m.SetPart(ctx, Commander, "DeepSeek*", "新 ds", "commander:c1", "x")
	if err != nil || c.Text != "默认" || len(c.Variants) != 1 || c.Variants[0].Text != "新 ds" {
		t.Fatalf("set variant: %+v %v", c, err)
	}
	c, _ = m.SetPart(ctx, Commander, "claude-*", "cl", "commander:c1", "")
	if len(c.Variants) != 2 {
		t.Fatalf("add variant: %+v", c)
	}
	c, _ = m.SetPart(ctx, Commander, "deepseek*", "", "commander:c1", "")
	if len(c.Variants) != 1 || c.Variants[0].Match != "claude-*" {
		t.Fatalf("delete variant: %+v", c)
	}
	if _, err := m.SetPart(ctx, Commander, "nope*", "", "x", ""); err == nil {
		t.Fatal("deleting a missing variant accepted")
	}
	c, _ = m.SetPart(ctx, Commander, "", "", "commander:c1", "")
	if c.Text != "" || m.Pick(Commander, "e", "gpt").Variant != "builtin" {
		t.Fatalf("back to builtin: %+v", c)
	}
	if len(st.versions) != 5 || st.versions[0].Author != "commander:c1" {
		t.Fatalf("history: %d %+v", len(st.versions), st.versions[0])
	}
	vs, _ := m.Versions(ctx, Commander)
	if len(vs) != 5 {
		t.Fatalf("Versions: %d", len(vs))
	}
}
