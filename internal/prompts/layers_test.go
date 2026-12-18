package prompts

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/minbx/collegent/internal/core"
)

type memLayers struct {
	over     map[string]core.PromptOverride // project|team|role
	versions []core.PromptVersion
}

func (m *memLayers) PromptOverrides(_ context.Context, p, t string) ([]core.PromptOverride, error) {
	var out []core.PromptOverride
	for k, o := range m.over {
		if strings.HasPrefix(k, p+"|"+t+"|") {
			out = append(out, o)
		}
	}
	return out, nil
}
func (m *memLayers) SetPromptOverride(_ context.Context, p, t, r, text, by string) error {
	m.over[p+"|"+t+"|"+r] = core.PromptOverride{Role: r, Text: text, UpdatedBy: by}
	return nil
}
func (m *memLayers) DeletePromptOverride(_ context.Context, p, t, r string) (bool, error) {
	_, ok := m.over[p+"|"+t+"|"+r]
	delete(m.over, p+"|"+t+"|"+r)
	return ok, nil
}
func (m *memLayers) AddPromptVersion(_ context.Context, _, _ string, v core.PromptVersion, _ int) error {
	m.versions = append(m.versions, v)
	return nil
}
func (m *memLayers) PromptVersions(context.Context, string, string, string, string, int) ([]core.PromptVersion, error) {
	return m.versions, nil
}

func TestLayers(t *testing.T) {
	st := &memLayers{over: map[string]core.PromptOverride{}}
	l := NewLayers(st, nil)
	ctx := context.Background()
	if e, _ := l.Effective(ctx, "p", "t", Member); e.Source != "" {
		t.Fatalf("nothing set: %+v", e)
	}
	if ok, err := l.Set(ctx, "p", "", Member, "  项目队员  ", "user:a", "因为"); !ok || err != nil {
		t.Fatal(ok, err)
	}
	if ok, _ := l.Set(ctx, "p", "", Member, "项目队员", "user:a", ""); ok || len(st.versions) != 1 {
		t.Fatal("unchanged text recorded again")
	}
	if e, _ := l.Effective(ctx, "p", "t", Member); e.Source != "project" || e.Text != "项目队员" {
		t.Fatalf("project: %+v", e)
	}
	_, _ = l.Set(ctx, "p", "t", Member, "红队队员", "commander:c1", "")
	if e, _ := l.Effective(ctx, "p", "t", Member); e.Source != "team" {
		t.Fatalf("team: %+v", e)
	}
	// The team layer shows what it would inherit: the project's text.
	sc, _ := l.Scope(ctx, "p", "t")
	if len(sc) != 2 || sc[1].Role != Member || sc[1].Override == nil || sc[1].InheritedFrom != "project" || sc[1].Inherited != "项目队员" {
		t.Fatalf("scope: %+v", sc)
	}
	if sc[0].InheritedFrom != "builtin" || sc[0].Inherited != Builtin(Leader) {
		t.Fatalf("leader inherits builtin: %+v", sc[0])
	}
	for _, bad := range []func() (bool, error){
		func() (bool, error) { return l.Set(ctx, "p", "t", Commander, "x", "", "") },
		func() (bool, error) { return l.Set(ctx, "p", "", Member, "  ", "", "") },
		func() (bool, error) {
			return l.Set(ctx, "p", "", Member, strings.Repeat("长", maxStored+1), "", "")
		},
		func() (bool, error) { return l.Set(ctx, "", "", Member, "x", "", "") },
	} {
		if _, err := bad(); !errors.Is(err, ErrInvalid) {
			t.Errorf("accepted: %v", err)
		}
	}
	if ok, _ := l.Reset(ctx, "p", "t", Member, "user:a", ""); !ok {
		t.Fatal("reset")
	}
	if ok, _ := l.Reset(ctx, "p", "t", Member, "user:a", ""); ok {
		t.Fatal("reset twice")
	}
	if v := st.versions[len(st.versions)-1]; v.Text != "" || v.Role != "member" {
		t.Fatalf("reset version: %+v", v)
	}

	// Duties: only changed members are recorded, matched by name.
	st.versions = nil
	before := core.TeamConfig{Leader: core.AgentConfig{Name: "队长"}, Members: []core.AgentConfig{{Name: "A", Duty: "查资料"}, {Name: "B"}}}
	after := core.TeamConfig{Leader: core.AgentConfig{Name: "队长", Duty: "统筹"}, Members: []core.AgentConfig{{Name: "A", Duty: "查资料"}, {Name: "B"}, {Name: "C", Duty: "核查"}}}
	_ = l.RecordDuties(ctx, "p", "t", before, after, "user:a", "")
	if len(st.versions) != 2 || st.versions[0].Seat != "队长" || st.versions[0].Role != "leader" || st.versions[1].Seat != "C" {
		t.Fatalf("duties: %+v", st.versions)
	}
	// No length rule: a long duty (or template) is fine.
	if err := CheckDuties(core.TeamConfig{Members: []core.AgentConfig{{Name: "A", Duty: strings.Repeat("x", 50000)}}}); err != nil {
		t.Fatal(err)
	}
	if ok, err := l.Set(ctx, "p", "", Leader, strings.Repeat("长", 80000), "u", ""); !ok || err != nil {
		t.Fatal("long template refused", err)
	}
}
