package pluginmod

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/module"
	"github.com/minbx/collegent/internal/module/moduletest"
	"github.com/minbx/collegent/internal/plugins"
	"github.com/minbx/collegent/internal/prompts"
	"github.com/minbx/collegent/internal/tools"
)

// fakeService has plugin ctfd, granted to team t1.
type fakeService struct {
	mu      sync.Mutex
	calls   []string
	plugins []core.Plugin
	grants  map[string][]string
}

func newService() *fakeService {
	now := time.Now()
	return &fakeService{
		plugins: []core.Plugin{{ID: "ctfd", Name: "CTFd 测试赛", Description: "比赛平台", Enabled: true, CheckedAt: &now, Instructions: "先列题目再提交。",
			Tools: []core.PluginTool{
				{Name: "ctf_challenges", Description: "List challenges", Policy: core.PolicyAuto, ReadOnly: true},
				{Name: "ctf_submit_last_try", Description: "Submit when few tries are left", Policy: core.PolicyApprove},
				{Name: "ctf_unlock_hint", Description: "hint", Policy: core.PolicyOff},
			}}},
		grants: map[string][]string{"t1": {"ctfd"}},
	}
}

func (f *fakeService) ForTeam(team string) []core.Plugin {
	if slices.Contains(f.Grants()[team], "ctfd") {
		return f.plugins
	}
	return nil
}
func (f *fakeService) Plugins() []core.Plugin { return f.plugins }
func (f *fakeService) Grants() map[string][]string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := map[string][]string{}
	for k, v := range f.grants {
		out[k] = slices.Clone(v)
	}
	return out
}
func (f *fakeService) Grant(_ context.Context, team, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.grants[team] = append(f.grants[team], id)
	return nil
}
func (f *fakeService) Revoke(_ context.Context, team, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.grants[team] = slices.DeleteFunc(f.grants[team], func(x string) bool { return x == id })
	return nil
}
func (f *fakeService) Call(_ context.Context, id, tool string, args json.RawMessage) (core.PluginResult, error) {
	f.mu.Lock()
	f.calls = append(f.calls, id+"/"+tool+" "+string(args))
	f.mu.Unlock()
	if strings.Contains(string(args), "bad") {
		return core.PluginResult{Text: "the plugin said no", IsErr: true}, nil
	}
	if strings.Contains(string(args), "files") {
		return core.PluginResult{Text: "here", Files: []core.PluginFile{
			{Name: "3/cat.png", MIMEType: "image/png", Data: []byte("\x89PNG\r\n\x1a\n")},
			{Name: "4/cat.png", MIMEType: "image/png", Data: []byte("\x89PNG\r\n\x1a\nother")},
			{Name: "../../etc/../capture.pcap", Data: []byte{0xd4, 0xc3, 0xb2, 0xa1}}}}, nil
	}
	return core.PluginResult{Text: "done"}, nil
}
func (f *fakeService) n() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}
func (f *fakeService) Save(_ context.Context, p core.Plugin, _ plugins.HeaderChange, _ bool) (core.Plugin, error) {
	if p.ID == "" {
		return core.Plugin{}, plugins.ErrInvalid
	}
	return p, nil
}
func (f *fakeService) Delete(_ context.Context, id string) error {
	if id != "ctfd" {
		return plugins.ErrNotFound
	}
	return nil
}
func (f *fakeService) Check(_ context.Context, id string) (core.Plugin, error) {
	return core.Plugin{ID: id, CheckError: "unreachable"}, errors.New("unreachable")
}
func (f *fakeService) SetPolicy(_ context.Context, id, tool string, p core.PluginPolicy) (core.Plugin, error) {
	return core.Plugin{ID: id}, nil
}

var red, blue = core.Team{ID: "t1", Name: "红队", ProjectID: "p1"}, core.Team{ID: "t2", Name: "蓝队", ProjectID: "p1"}

type teams []core.Team

func (t teams) ListTeams(context.Context, string) ([]core.Team, error) { return t, nil }
func (t teams) GetTeam(_ context.Context, id string) (core.Team, error) {
	for _, x := range t {
		if x.ID == id {
			return x, nil
		}
	}
	return core.Team{}, errors.New("no such team")
}

func loaded(m *Module, team string) *moduletest.Run {
	r := &moduletest.Run{RunID: "run-p", Project: "p1", Team: team}
	m.LoadRun(context.Background(), r)
	return r
}

func toolByName(ts []tools.Tool, name string) tools.Tool {
	for _, t := range ts {
		if t.Spec().Name == name {
			return t
		}
	}
	return nil
}

func call(t *testing.T, ts []tools.Tool, name string, in any) (string, error) {
	t.Helper()
	tl := toolByName(ts, name)
	if tl == nil {
		t.Fatalf("no tool %s", name)
	}
	b, _ := json.Marshal(in)
	return tl.Call(context.Background(), tools.Env{AgentID: "m1"}, b)
}

func TestPluginToolsFollowPolicy(t *testing.T) {
	fs := newService()
	m := New(fs, teams{red, blue})
	r := loaded(m, "t1")
	ts := m.Tools(context.Background(), module.Seat{Role: prompts.Member, AgentID: "m1", Run: r})
	if len(ts) != 2 || toolByName(ts, "ctfd__ctf_unlock_hint") != nil {
		t.Fatalf("an off tool is not offered: %d tools", len(ts))
	}
	if !strings.Contains(toolByName(ts, "ctfd__ctf_submit_last_try").Spec().Description, "批准") {
		t.Fatal("an approve tool says so")
	}
	if out, err := call(t, ts, "ctfd__ctf_challenges", map[string]any{}); err != nil || out != "done" || fs.n() != 1 {
		t.Fatalf("auto tool: %q %v", out, err)
	}
	if _, err := call(t, ts, "ctfd__ctf_challenges", map[string]any{"x": "bad"}); err == nil || !strings.Contains(err.Error(), "said no") {
		t.Fatalf("a tool error comes back as an error: %v", err)
	}
	if l := m.PromptLine(module.Seat{Role: prompts.Leader, Run: r}); !strings.Contains(l, "ctfd__") || !strings.Contains(l, "先列题目再提交") {
		t.Fatalf("the brief names the tool prefix: %q", l)
	}
	if lt := m.Tools(context.Background(), module.Seat{Role: prompts.Leader, AgentID: "leader", Run: r}); len(lt) != 2 {
		t.Fatalf("the leader has them too: %d", len(lt))
	}

	// Another team, or a solo researcher: nothing.
	other := loaded(m, "t2")
	for _, s := range []module.Seat{{Role: prompts.Member, Run: other}, {Role: prompts.Researcher, Run: r}} {
		if ts := m.Tools(context.Background(), s); ts != nil || m.PromptLine(s) != "" {
			t.Fatalf("%s of %s got plugin tools", s.Role, s.Run.TeamID())
		}
	}
}

func TestApprovePolicyAsksAPerson(t *testing.T) {
	fs := newService()
	m := New(fs, teams{red})
	r := loaded(m, "t1")
	ts := m.Tools(context.Background(), module.Seat{Role: prompts.Member, AgentID: "m1", Run: r})
	args := map[string]any{"id": 2, "flag": "flag{x}", "why": "decoded from the pcap"}
	if _, err := call(t, ts, "ctfd__ctf_submit_last_try", args); err != nil || fs.n() != 1 {
		t.Fatalf("approved call: %v (%d calls)", err, fs.n())
	}
	a := r.Asked[0]
	if a.Name != "plugin:ctfd/ctf_submit_last_try" || a.Title != "插件「CTFd 测试赛」：ctf_submit_last_try" ||
		a.Reason != "decoded from the pcap" || !strings.Contains(a.Detail, "flag{x}") {
		t.Fatalf("ask %+v", a)
	}
	r.Answer = errors.New("没有被批准：先确认 flag 格式")
	if _, err := call(t, ts, "ctfd__ctf_submit_last_try", args); err == nil || !strings.Contains(err.Error(), "先确认 flag 格式") || fs.n() != 1 {
		t.Fatalf("rejected call: %v (%d calls)", err, fs.n())
	}
	if _, err := call(t, ts, "ctfd__ctf_challenges", map[string]any{}); err != nil || len(r.Asked) != 2 {
		t.Fatalf("an auto tool asks no one: %v %d", err, len(r.Asked))
	}
}

func TestPluginFilesGoToTheTeamNAS(t *testing.T) {
	m := New(newService(), teams{red})
	r := loaded(m, "t1")
	tool := func() []tools.Tool {
		return m.Tools(context.Background(), module.Seat{Role: prompts.Member, AgentID: "member-2", Run: r})
	}
	// Without a sandbox the agent is told the files were not kept.
	if out, _ := call(t, tool(), "ctfd__ctf_challenges", map[string]any{"x": "files"}); !strings.Contains(out, "没有保存") {
		t.Fatalf("no sandbox: %q", out)
	}
	nas := &moduletest.NAS{}
	r.Shared = nas
	out, err := call(t, tool(), "ctfd__ctf_challenges", map[string]any{"x": "files"})
	if err != nil || !strings.HasPrefix(out, "here") || !strings.Contains(out, "/nas/files/ctfd/3/cat.png") || !strings.Contains(out, "view_image") ||
		!strings.Contains(out, "/nas/files/ctfd/4/cat.png") || !strings.Contains(out, "/nas/files/ctfd/etc/capture.pcap") {
		t.Fatalf("result: %q %v", out, err)
	}
	// Two challenges' files of the same name both stay; ".." cannot leave the plugin's folder.
	if string(nas.Files["/nas/files/ctfd/3/cat.png"]) != "\x89PNG\r\n\x1a\n" || string(nas.Files["/nas/files/ctfd/4/cat.png"]) != "\x89PNG\r\n\x1a\nother" ||
		len(nas.Files["/nas/files/ctfd/etc/capture.pcap"]) != 4 {
		t.Fatalf("saved: %v", nas.Files)
	}
}

// A plugin's tools are calls outside the platform; the receipt lists the
// ones that change something.
func TestRunToolTrait(t *testing.T) {
	m := New(newService(), teams{red})
	r := loaded(m, "t1")
	if tr, ok := m.RunToolTrait(r, "ctfd__ctf_challenges"); !ok || tr.Kind != module.KindExternal || !tr.ReadOnly {
		t.Fatalf("read-only tool: %+v %v", tr, ok)
	}
	if tr, ok := m.RunToolTrait(r, "ctfd__ctf_submit_last_try"); !ok || tr.ReadOnly {
		t.Fatalf("submit: %+v %v", tr, ok)
	}
	if _, ok := m.RunToolTrait(r, "sandbox_run"); ok {
		t.Fatal("not a plugin tool")
	}
	if _, ok := m.RunToolTrait(loaded(m, "t2"), "ctfd__ctf_challenges"); ok {
		t.Fatal("not granted to this run's team")
	}
}

func TestCommanderSeesAndGrantsPlugins(t *testing.T) {
	fs := newService()
	m := New(fs, teams{red, blue})
	g := &moduletest.Gate{Teams: []core.Team{red, blue}, Refuse: "用户还没有确认"}
	ts := m.Tools(context.Background(), module.Seat{Role: prompts.Commander, AgentID: "commander", Run: &moduletest.Run{RunID: "conv-1", Project: "p1"}, Gate: g})

	out, err := call(t, ts, "list_plugins", map[string]any{})
	if err != nil || !strings.Contains(out, "CTFd 测试赛") || !strings.Contains(out, "ctfd__ctf_submit_last_try") ||
		!strings.Contains(out, `"approve"`) || !strings.Contains(out, "红队") || strings.Contains(out, "蓝队") {
		t.Fatalf("list_plugins: %s %v", out, err)
	}
	if d := m.DescribeTeam(red); !slices.Equal(d["plugins"].([]string), []string{"CTFd 测试赛"}) {
		t.Fatalf("describe: %v", d)
	}
	if d := m.DescribeTeam(blue); d != nil {
		t.Fatalf("a team without plugins: %v", d)
	}

	// Granting always waits for the user, even when asked.
	if out, err := call(t, ts, "grant_plugin", map[string]any{"team": "蓝队", "plugin": "ctfd", "reason": "x"}); err != nil || out != "用户还没有确认" || len(fs.Grants()["t2"]) != 0 {
		t.Fatalf("granted without the user's approval: %s %v %v", out, err, fs.Grants())
	}
	if a := g.Asked[0]; a.Name != "grant_plugin" || !a.Always || !strings.Contains(a.Detail, "直接执行：ctf_challenges；每次要人批准：ctf_submit_last_try") {
		t.Fatalf("grant ask: %+v", a)
	}
	g.Refuse = ""
	if out, err := call(t, ts, "grant_plugin", map[string]any{"team": "蓝队", "plugin": "CTFd 测试赛"}); err != nil || !strings.Contains(out, "已允许") || len(fs.Grants()["t2"]) != 1 {
		t.Fatalf("grant: %s %v", out, err)
	}
	if _, err := call(t, ts, "grant_plugin", map[string]any{"team": "蓝队", "plugin": "nope"}); err == nil || !strings.Contains(err.Error(), "ctfd（CTFd 测试赛）") {
		t.Fatalf("unknown plugin: %v", err)
	}

	// Revoking what the user asked for happens at once.
	g.Refuse = "用户还没有确认"
	out, err = call(t, ts, "revoke_plugin", map[string]any{"team": "红队", "plugin": "CTFd 测试赛", "requested_by_user": true})
	if err != nil || !strings.Contains(out, "已取消") || len(fs.Grants()["t1"]) != 0 {
		t.Fatalf("revoke: %s %v %v", out, err, fs.Grants())
	}
}

// Every tool the module names in advance has its traits.
func TestTraitsCoverCommanderTools(t *testing.T) {
	m := New(newService(), teams{})
	var given, traits []string
	for _, tl := range m.Tools(context.Background(), module.Seat{Role: prompts.Commander, Run: &moduletest.Run{}, Gate: &moduletest.Gate{}}) {
		given = append(given, tl.Spec().Name)
	}
	for _, tr := range m.ToolTraits() {
		traits = append(traits, tr.Name)
	}
	if !slices.Equal(given, traits) {
		t.Fatalf("tools %v, traits %v", given, traits)
	}
}

func TestRoutes(t *testing.T) {
	mux := http.NewServeMux()
	New(newService(), teams{red}).Routes(mux, moduletest.HTTP{})
	do := func(method, path, body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader(body)))
		return w
	}
	w := do("GET", "/api/settings/plugins", "")
	var ov PluginOverview
	_ = json.Unmarshal(w.Body.Bytes(), &ov)
	if w.Code != 200 || len(ov.Plugins) != 1 || len(ov.Grants) != 1 || ov.Grants[0].TeamName != "红队" {
		t.Fatalf("overview: %d %s", w.Code, w.Body)
	}
	if w := do("POST", "/api/settings/plugins", `{"name":"x"}`); w.Code != 400 {
		t.Fatalf("invalid: %d", w.Code)
	}
	if w := do("DELETE", "/api/settings/plugins/nope", ""); w.Code != 404 {
		t.Fatalf("missing: %d", w.Code)
	}
	if w := do("POST", "/api/settings/plugins/ctfd/check", ""); w.Code != 200 || !strings.Contains(w.Body.String(), "unreachable") {
		t.Fatalf("check: %d %s", w.Code, w.Body)
	}
	if w := do("PUT", "/api/settings/plugins/ctfd/grants/t9", ""); w.Code != 404 {
		t.Fatalf("grant to an unknown team: %d", w.Code)
	}
}
