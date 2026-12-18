package orchestrator

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/minbx/collegent/internal/config"
	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/eventbus"
	"github.com/minbx/collegent/internal/prompts"
	"github.com/minbx/collegent/internal/tools"
)

// fakeLayers keeps overrides in memory: key project|team|role.
type fakeLayers struct {
	over   map[string]string
	duties []string // "team:seat=duty" changes recorded
	sets   int
}

func (f *fakeLayers) Effective(_ context.Context, p, t string, r prompts.Role) (prompts.Effective, error) {
	if t != "" && prompts.TeamRole(r) {
		if s, ok := f.over[p+"|"+t+"|"+string(r)]; ok {
			return prompts.Effective{Text: s, Source: "team"}, nil
		}
	}
	if s, ok := f.over[p+"||"+string(r)]; ok {
		return prompts.Effective{Text: s, Source: "project"}, nil
	}
	return prompts.Effective{}, nil
}
func (f *fakeLayers) Set(_ context.Context, p, t string, r prompts.Role, text, _, _ string) (bool, error) {
	if f.over == nil {
		f.over = map[string]string{}
	}
	f.sets++
	f.over[p+"|"+t+"|"+string(r)] = text
	return true, nil
}
func (f *fakeLayers) Reset(_ context.Context, p, t string, r prompts.Role, _, _ string) (bool, error) {
	_, ok := f.over[p+"|"+t+"|"+string(r)]
	delete(f.over, p+"|"+t+"|"+string(r))
	return ok, nil
}
func (f *fakeLayers) RecordDuties(_ context.Context, _, team string, before, after core.TeamConfig, _, _ string) error {
	old := map[string]string{before.Leader.Name: before.Leader.Duty}
	for _, m := range before.Members {
		old[m.Name] = m.Duty
	}
	for _, m := range append([]core.AgentConfig{after.Leader}, after.Members...) {
		if old[m.Name] != m.Duty {
			f.duties = append(f.duties, team+":"+m.Name+"="+m.Duty)
		}
	}
	return nil
}

func TestPromptLayersResolve(t *testing.T) {
	r := newTestRunner(newMemStore(), eventbus.New())
	fl := &fakeLayers{over: map[string]string{"p1||member": "项目队员 {{name}}", "p1|t1|member": "红队队员 {{name}}"}}
	r.layers = fl
	s := seat{info: core.TeamAgent{Name: "队员A", Duty: "只查日文媒体"}, ep: config.Endpoint{ID: "mock"}, model: config.Model{ID: "mock"}}
	ctx := context.Background()
	got := r.system(ctx, &runState{project: "p1", teamID: "t1"}, prompts.Member, s, map[string]string{"name": "队员A"})
	if got.variant != "team" || !strings.HasPrefix(got.text, "红队队员 队员A") || !strings.Contains(got.text, "你的职责：只查日文媒体") {
		t.Fatalf("team layer: %+v", got)
	}
	if got := r.system(ctx, &runState{project: "p1", teamID: "t2"}, prompts.Member, s, nil); got.variant != "project" {
		t.Fatalf("project layer: %+v", got)
	}
	// Teams cannot override the commander; a project without layers gets the default.
	if got := r.system(ctx, &runState{project: "p2"}, prompts.Commander, s, nil); got.variant != "builtin" {
		t.Fatalf("default: %+v", got)
	}
	// {{duty}} in the template is filled in place, not appended.
	fl.over["p1||leader"] = "队长。职责：{{duty}}。"
	if got := r.system(ctx, &runState{project: "p1"}, prompts.Leader, s, nil); got.text != "队长。职责：只查日文媒体。" {
		t.Fatalf("duty placeholder: %q", got.text)
	}
}

func TestCommanderPromptTools(t *testing.T) {
	red := core.Team{ID: "t1", Name: "红队", ProjectID: "p1", Config: core.TeamConfig{Topology: core.TopologyHierarchical,
		Leader: core.AgentConfig{Name: "队长", Endpoint: "mock", Model: "mock"}, Members: []core.AgentConfig{{Name: "队员A", Endpoint: "mock", Model: "mock"}}}}
	cs := newChatStore(red)
	r := newTestRunner(cs.memStore, eventbus.New())
	fl := &fakeLayers{}
	r.layers = fl
	m := NewChatManager(r, cs, mockCommander)
	st := &chatState{project: "p1", rs: &runState{id: "conv-1", r: r, conv: true}}
	st.agent = &agent{rs: st.rs, seat: seat{info: core.TeamAgent{ID: "commander", Name: "主智能体"}, ep: config.Endpoint{ID: "mock"}, model: config.Model{ID: "mock"}}}
	ts := m.promptTools("conv-1", st)

	// The user asked: a team's member template changes at once.
	out, err := callTool(t, ts, "set_prompt", map[string]any{"role": "member", "team": "红队", "text": "你是红队队员 {{name}} {{bogus}}", "reason": "分工", "requested_by_user": true})
	if err != nil || !strings.Contains(out, "已修改团队「红队」的队员提示词") || !strings.Contains(out, "{{bogus}}") {
		t.Fatalf("set team: %s %v", out, err)
	}
	if fl.over["p1|t1|member"] != "你是红队队员 {{name}} {{bogus}}" {
		t.Fatalf("not saved: %+v", fl.over)
	}
	got, _ := callTool(t, ts, "get_prompt", map[string]any{"role": "member", "team": "红队"})
	if !strings.Contains(got, "团队自己的") || !strings.Contains(got, "你是红队队员") {
		t.Fatalf("get: %s", got)
	}
	// A duty goes into the team configuration and its history.
	out, err = callTool(t, ts, "set_prompt", map[string]any{"role": "member", "team": "红队", "member": "队员A", "text": "只查日文媒体", "reason": "x", "requested_by_user": true})
	if err != nil || !strings.Contains(out, "职责说明") {
		t.Fatalf("duty: %s %v", out, err)
	}
	if len(fl.duties) != 1 || fl.duties[0] != "t1:队员A=只查日文媒体" {
		t.Fatalf("duty history: %v", fl.duties)
	}
	if ts, _ := cs.ListTeams(context.Background(), "p1"); ts[0].Config.Members[0].Duty != "只查日文媒体" {
		t.Fatalf("duty not saved: %+v", ts[0].Config.Members[0])
	}
	// A team cannot have its own commander prompt.
	if _, err := callTool(t, ts, "set_prompt", map[string]any{"role": "commander", "team": "红队", "text": "x", "reason": "x", "requested_by_user": true}); err == nil {
		t.Fatal("team commander prompt accepted")
	}
	// Its own prompt always waits for the user, even when asked.
	sets := fl.sets
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	for _, tl := range ts {
		if tl.Spec().Name == "set_prompt" {
			_, _ = tl.Call(ctx, tools.Env{}, []byte(`{"role":"commander","text":"新的我","reason":"x","requested_by_user":true}`))
		}
	}
	if fl.sets != sets {
		t.Fatal("own prompt changed without the user's approval")
	}
	// Reset drops the team's template.
	if out, err := callTool(t, ts, "reset_prompt", map[string]any{"role": "member", "team": "红队", "reason": "x", "requested_by_user": true}); err != nil || !strings.Contains(out, "已恢复") {
		t.Fatalf("reset: %s %v", out, err)
	}
}

// fakeDefaults is the admin defaults (prompts.Manager) in memory.
type fakeDefaults struct {
	mu  sync.Mutex
	cfg map[prompts.Role]prompts.RoleConfig
	log []string
}

func (f *fakeDefaults) Pick(r prompts.Role, ep, model string) prompts.Picked {
	return f.Get(r).Pick(r, ep, model)
}
func (f *fakeDefaults) Get(r prompts.Role) prompts.RoleConfig {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.cfg[r]
}
func (f *fakeDefaults) SetPart(_ context.Context, r prompts.Role, match, text, author, _ string) (prompts.RoleConfig, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.cfg == nil {
		f.cfg = map[prompts.Role]prompts.RoleConfig{}
	}
	c := f.cfg[r]
	if match == "" {
		c.Text = text
	} else {
		c.Variants = append(c.Variants, prompts.Variant{Match: match, Text: text})
	}
	f.cfg[r] = c
	f.log = append(f.log, author+":"+match+"="+text)
	return c, nil
}

func TestCommanderDefaultPromptTools(t *testing.T) {
	cs := newChatStore()
	r := newTestRunner(cs.memStore, eventbus.New())
	fd := &fakeDefaults{cfg: map[prompts.Role]prompts.RoleConfig{prompts.Commander: {Variants: []prompts.Variant{{Match: "deepseek*", Text: "旧的 deepseek 版本"}}}}}
	r.prompts = fd
	m := NewChatManager(r, cs, mockCommander)
	st := &chatState{project: "p1", userID: "u-admin", rs: &runState{id: "conv-1", r: r, conv: true}}
	st.agent = &agent{rs: st.rs, seat: seat{info: core.TeamAgent{ID: "commander", Name: "主智能体"}, ep: config.Endpoint{ID: "mock"}, model: config.Model{ID: "mock"}}}
	ts := m.defaultPromptTools("conv-1", st)

	// Without an admin check (or for a non-admin) nothing is readable or changeable.
	if _, err := callTool(t, ts, "get_default_prompt", map[string]any{"role": "commander"}); err == nil {
		t.Fatal("non-admin read the defaults")
	}
	m.SetAdminCheck(func(_ context.Context, id string) bool { return id == "u-admin" })
	got, err := callTool(t, ts, "get_default_prompt", map[string]any{"role": "commander"})
	if err != nil || !strings.Contains(got, "旧的 deepseek 版本") || !strings.Contains(strings.ReplaceAll(got, " ", ""), `"builtin":true`) {
		t.Fatalf("get: %s %v", got, err)
	}

	// A change waits for the user even though the user asked; approving applies it.
	done := make(chan string, 1)
	go func() {
		out, err := callTool(t, ts, "set_default_prompt", map[string]any{"role": "commander", "variant": "deepseek*", "text": "新的 deepseek 版本", "reason": "用户要求"})
		if err != nil {
			out = "error: " + err.Error()
		}
		done <- out
	}()
	var id string
	for range 100 {
		m.mu.Lock()
		for k := range m.approvals {
			id = k
		}
		m.mu.Unlock()
		if id != "" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if id == "" || len(fd.log) != 0 {
		t.Fatalf("no approval requested (or changed before it): %v", fd.log)
	}
	if err := m.Resolve("conv-1", id, true, "", "admin"); err != nil {
		t.Fatal(err)
	}
	if out := <-done; !strings.Contains(out, "已修改所有项目的主智能体按模型「deepseek*」匹配的版本") {
		t.Fatalf("set: %s", out)
	}
	if len(fd.log) != 1 || fd.log[0] != "commander:conv-1:deepseek*=新的 deepseek 版本" {
		t.Fatalf("change: %v", fd.log)
	}

	// Another user's conversation cannot.
	st.userID = "u-operator"
	if _, err := callTool(t, ts, "set_default_prompt", map[string]any{"role": "member", "text": "x", "reason": "x"}); err == nil || !strings.Contains(err.Error(), "管理员") {
		t.Fatalf("operator: %v", err)
	}
}
