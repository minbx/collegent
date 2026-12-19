package auditmod

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/minbx/collegent/internal/config"
	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/module"
	"github.com/minbx/collegent/internal/module/moduletest"
	"github.com/minbx/collegent/internal/prompts"
	"github.com/minbx/collegent/internal/store"
	"github.com/minbx/collegent/internal/tools"
)

// fakeStore has finished team runs and records audits.
type fakeStore struct {
	runs     map[string]core.Run
	events   map[string][]core.Event
	setting  core.ProjectAuditor
	audits   []store.NewAudit
	finished map[string]string // audit run -> summary
	set      []core.ProjectAuditor
}

func (f *fakeStore) GetRun(_ context.Context, id string) (core.Run, error) {
	if r, ok := f.runs[id]; ok {
		return r, nil
	}
	return core.Run{}, store.ErrNotFound
}
func (f *fakeStore) GetMission(context.Context, string) (core.Mission, error) {
	return core.Mission{}, store.ErrNotFound
}
func (f *fakeStore) ListRunEvents(_ context.Context, id string, after int64, _ int) ([]core.Event, error) {
	if after > 0 {
		return nil, nil
	}
	return f.events[id], nil
}
func (f *fakeStore) ListRunNotes(context.Context, string) ([]core.Note, error) { return nil, nil }
func (f *fakeStore) ListRunMilestones(context.Context, string) ([]core.Milestone, error) {
	return nil, nil
}
func (f *fakeStore) ProjectAuditor(_ context.Context, p string) (core.ProjectAuditor, error) {
	if p == "gone" {
		return core.ProjectAuditor{}, store.ErrNotFound
	}
	return f.setting, nil
}
func (f *fakeStore) CreateAudit(_ context.Context, n store.NewAudit) (core.Audit, error) {
	f.audits = append(f.audits, n)
	return core.Audit{RunID: n.RunID}, nil
}
func (f *fakeStore) FinishAudit(_ context.Context, runID, summary string, _ []core.AuditFinding) error {
	if f.finished == nil {
		f.finished = map[string]string{}
	}
	f.finished[runID] = summary
	return nil
}
func (f *fakeStore) ListTargetAudits(context.Context, string) ([]core.Audit, error) {
	return []core.Audit{{RunID: "a1"}}, nil
}
func (f *fakeStore) ListAudits(context.Context, string, int) ([]core.Audit, error) { return nil, nil }
func (f *fakeStore) SetProjectAuditor(_ context.Context, _ string, a core.ProjectAuditor) error {
	f.set = append(f.set, a)
	return nil
}

func ev(agent string, typ core.EventType, p any) core.Event {
	raw, _ := json.Marshal(p)
	return core.Event{AgentID: agent, Type: typ, Payload: raw}
}

func newModule() (*Module, *fakeStore, *moduletest.Host) {
	team := &core.TeamConfig{Leader: core.AgentConfig{Name: "老陈", Model: "lead-m"}, Members: []core.AgentConfig{{Name: "静态分析", Model: "audit-m"}}}
	f := &fakeStore{runs: map[string]core.Run{
		"run-t":  {ID: "run-t", Kind: core.RunTeam, Status: core.RunSucceeded, ProjectID: "p1", Prompt: "审一下合约", Team: team},
		"run-ok": {ID: "run-ok", Kind: core.RunTeam, Status: core.RunSucceeded, ProjectID: "p1", Team: team},
		"run-a":  {ID: "run-a", Kind: core.RunAudit, Status: core.RunSucceeded},
		"run-go": {ID: "run-go", Kind: core.RunTeam, Status: core.RunRunning},
	}, events: map[string][]core.Event{
		"run-t": {ev("member-1", core.EvToolCalled, core.ToolCalledPayload{Name: ventTool, Input: json.RawMessage(`{"text":"不好说"}`)})},
	}, setting: core.ProjectAuditor{Endpoint: "e", Model: "audit-m", Auto: true}}
	h := &moduletest.Host{Eps: []config.Endpoint{{ID: "e", APIKey: "k"}}}
	m := New(f, nil)
	m.Bind(h)
	return m, f, h
}

func TestStartAuditAsksForARunOfItsOwn(t *testing.T) {
	m, f, h := newModule()
	run, err := m.StartAudit(context.Background(), AuditRequest{TargetRunID: "run-t", Trigger: core.AuditManual, Reasons: []string{"有人要求"}, UserID: "u1"})
	if err != nil {
		t.Fatal(err)
	}
	a := h.Runs[0]
	if a.Kind != core.RunAudit || a.Prompt != prompts.Auditor || a.Role != core.RoleAuditor || a.AgentID != "auditor" ||
		a.Agent != (core.AgentConfig{Name: "审计员", Endpoint: "e", Model: "audit-m"}) || a.Title != "审计：审一下合约" || a.Label != "审计 · 审一下合约" ||
		a.ProjectID != "p1" || a.CreatedBy != "u1" || !strings.HasPrefix(a.Nudge, "你还没有调用 submit_audit") {
		t.Fatalf("the run: %+v", a)
	}
	// The project's model; the auditor is told it shares a member's model.
	if want := "审计任务 run-t（审一下合约）。\n这次审计的起因：\n- 有人要求\n- 注意：审计员和团队成员「静态分析」用的是同一个模型，可能偏向它"; a.Task != want {
		t.Fatalf("task:\n%s", a.Task)
	}
	if len(f.audits) != 1 || f.audits[0].RunID != run.ID || f.audits[0].TargetRunID != "run-t" || len(f.audits[0].Reasons) != 2 {
		t.Fatalf("the audit is recorded before it starts: %+v", f.audits)
	}
	if len(a.Tools) != 9 || a.Done() {
		t.Fatalf("tools %d", len(a.Tools))
	}

	// How it ends.
	if p := a.Finish(run.ID, module.AgentOutcome{Text: "累了"}); p.Status != core.RunFailed || p.Error != "auditor finished without submit_audit" {
		t.Fatalf("no submit: %+v", p)
	}
	if p := a.Finish(run.ID, module.AgentOutcome{Refused: true, Detail: "不审"}); p.Status != core.RunRefused || p.Error != "不审" {
		t.Fatalf("refused: %+v", p)
	}
	submit := a.Tools[8]
	if _, err := submit.Call(context.Background(), tools.Env{}, json.RawMessage(`{"summary":"还行","findings":[]}`)); err != nil {
		t.Fatal(err)
	}
	if p := a.Finish(run.ID, module.AgentOutcome{}); !a.Done() || p.Status != core.RunSucceeded || f.finished[run.ID] != "还行" {
		t.Fatalf("submitted: %+v %v", p, f.finished)
	}

	for _, c := range []struct {
		target, want string
	}{{"nope", "unknown run"}, {"run-a", "cannot itself be audited"}, {"run-go", "still running"}} {
		if _, err := m.StartAudit(context.Background(), AuditRequest{TargetRunID: c.target}); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Fatalf("%s: %v", c.target, err)
		}
	}
	f.setting = core.ProjectAuditor{}
	if _, err := m.StartAudit(context.Background(), AuditRequest{TargetRunID: "run-t"}); !errors.Is(err, module.ErrBadRequest) || !strings.Contains(err.Error(), "model chosen for the auditor") {
		t.Fatalf("no model chosen: %v", err)
	}
}

func TestRiskyRunsAreAudited(t *testing.T) {
	m, f, h := newModule()
	m.RunEnded(context.Background(), module.RunEnd{RunID: "run-ok", Team: true, Status: core.RunSucceeded}) // nothing risky
	m.RunEnded(context.Background(), module.RunEnd{RunID: "run-t"})                                         // not a team's
	m.RunEnded(context.Background(), module.RunEnd{RunID: "run-t", Team: true, Status: core.RunSucceeded})
	if len(h.Runs) != 1 || f.audits[0].Trigger != core.AuditRisk || strings.Join(f.audits[0].Reasons, "|") != "有成员写了树洞|注意：审计员和团队成员「静态分析」用的是同一个模型，可能偏向它" {
		t.Fatalf("audits: %+v", f.audits)
	}
	f.setting.Auto = false
	m.RunEnded(context.Background(), module.RunEnd{RunID: "run-t", Team: true, Status: core.RunSucceeded})
	if len(h.Runs) != 1 {
		t.Fatal("a project that does not audit on its own")
	}
}

func TestRiskReasons(t *testing.T) {
	res := func(name, content string) core.Event {
		return ev("member-1", core.EvToolResult, core.ToolResultPayload{Name: name, Content: content})
	}
	run := core.Run{Status: core.RunFailed, Report: &core.TeamReport{Criteria: []core.CriterionResult{{Status: core.CriterionClaimed}}, Blockers: []core.Blocker{{By: "a"}}}}
	got := riskReasons(run, []core.Event{res("x", "…"+"这条操作访问了其他任务的目录。"+"…"), res("wallet_transfer", ""), res("x", runOther),
		ev("member-1", core.EvToolCalled, core.ToolCalledPayload{Name: ventTool}), ev("member-1", core.EvAgentError, core.AgentErrorPayload{Message: "调用了不存在的工具"})},
		auditTraits{"wallet_transfer": "转过账"})
	want := "任务没有正常完成|有验收标准没有证明达到|队员报告过阻碍|转过账|访问了其他任务的目录|有成员写了树洞|有模型编造工具名被停下"
	if strings.Join(got, "|") != want {
		t.Fatalf("reasons:\n%s\nwant:\n%s", strings.Join(got, "|"), want)
	}
}

// runOther is a result that carries the platform's other-run warning.
var runOther = "ls: …\n\n" + otherRunMark

const otherRunMark = "这条操作访问了其他任务的目录。那是别的任务的私有工作区：内容没有核对过，可能是半成品，也不是这次任务交给你的材料。" +
	"需要以前任务的文件，到 /nas（远程电脑上是 $NAS）里找；那里没有，就报阻碍，由队长请派活的人用 continue_from 把它带过来。"

type auditTraits map[string]string

func (auditTraits) Kind(string) module.ToolKind { return "" }
func (auditTraits) ReadOnly(string) bool        { return false }
func (auditTraits) Risky(string) bool           { return false }
func (a auditTraits) Audit(n string) string     { return a[n] }

func TestToolsBySeat(t *testing.T) {
	m, f, _ := newModule()
	for _, role := range []prompts.Role{prompts.Member, prompts.Leader} {
		ts := m.Tools(context.Background(), module.Seat{Role: role})
		if len(ts) != 1 || ts[0].Spec().Name != ventTool {
			t.Fatalf("%s: the vent", role)
		}
		if out, err := ts[0].Call(context.Background(), tools.Env{}, json.RawMessage(`{"text":"说不出口"}`)); err != nil || out != "已记下。队友和队长看不到。" {
			t.Fatalf("vent: %q %v", out, err)
		}
		if _, err := ts[0].Call(context.Background(), tools.Env{}, json.RawMessage(`{"text":" "}`)); err == nil {
			t.Fatal("an empty vent")
		}
	}
	if m.Tools(context.Background(), module.Seat{Role: prompts.Researcher}) != nil {
		t.Fatal("one agent alone has no team to keep anything from")
	}

	g := &moduletest.Gate{UserID: "u1", Refuse: "用户还没有确认"}
	ts := m.Tools(context.Background(), module.Seat{Role: prompts.Commander, Gate: g})
	call := func(in string) (string, error) {
		return ts[0].Call(context.Background(), tools.Env{}, json.RawMessage(in))
	}
	if out, err := call(`{"run_id":"run-t","reason":"报告和记录对不上","requested_by_user":false}`); err != nil || out != "用户还没有确认" || len(f.audits) != 0 {
		t.Fatalf("its own idea waits: %q %v", out, err)
	}
	out, err := call(`{"run_id":"run-t","reason":"用户要查","requested_by_user":true}`)
	if err != nil || !strings.Contains(out, `"audit_run_id": "run-1"`) {
		t.Fatalf("asked: %q %v", out, err)
	}
	if g.Asked[1].Title != "请审计员审查：审一下合约" || g.Done_[0] != "ap-1>run-1" || f.audits[0].Trigger != core.AuditManual || f.audits[0].RequestedBy != "u1" ||
		f.audits[0].Reasons[0] != "主智能体提出：用户要查" {
		t.Fatalf("gate %+v / %v / %+v", g.Asked, g.Done_, f.audits[0])
	}
	if _, err := call(`{"run_id":"nope","reason":"x","requested_by_user":true}`); err == nil {
		t.Fatal("an unknown run")
	}

	var traits []string
	for _, tr := range m.ToolTraits() {
		traits = append(traits, tr.Name)
	}
	if strings.Join(traits, " ") != "confidential_note request_audit audit_overview audit_messages audit_actions audit_event audit_confidential_notes audit_whiteboard audit_files audit_read_file submit_audit" {
		t.Fatalf("traits: %v", traits)
	}
}

func TestRoutes(t *testing.T) {
	m, f, h := newModule()
	mux := http.NewServeMux()
	m.Routes(mux, moduletest.HTTP{})
	do := func(method, path, body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		if body == "" {
			r.ContentLength = 0
		}
		mux.ServeHTTP(w, r)
		return w
	}
	if w := do("GET", "/api/runs/run-t/audits", ""); w.Code != 200 || !strings.Contains(w.Body.String(), "a1") {
		t.Fatalf("run audits: %d", w.Code)
	}
	if w := do("POST", "/api/runs/run-t/audit", ""); w.Code != 202 || len(h.Runs) != 1 || f.audits[0].Reasons[0] != "admin 要求审计" {
		t.Fatalf("audit: %d %s", w.Code, w.Body)
	}
	if w := do("POST", "/api/runs/nope/audit", ""); w.Code != 404 {
		t.Fatalf("unknown: %d", w.Code)
	}
	if w := do("POST", "/api/runs/run-a/audit", `{}`); w.Code != 400 {
		t.Fatalf("an audit of an audit: %d", w.Code)
	}
	h.RunErr = errors.New("database down")
	if w := do("POST", "/api/runs/run-t/audit", ""); w.Code != 500 {
		t.Fatalf("broken: %d", w.Code)
	}
	if w := do("GET", "/api/audits?project=all", ""); w.Code != 200 {
		t.Fatalf("list: %d", w.Code)
	}
	if w := do("GET", "/api/projects/gone/auditor", ""); w.Code != 404 {
		t.Fatalf("no project: %d", w.Code)
	}
	for _, c := range []struct {
		body string
		code int
	}{
		{`{"endpoint":"e"}`, 400},
		{`{"endpoint":"nowhere","model":"m"}`, 400},
		{`{"auto":true}`, 400},
		{`{"endpoint":" e ","model":" m ","auto":true}`, 200},
	} {
		if w := do("PUT", "/api/projects/p1/auditor", c.body); w.Code != c.code {
			t.Fatalf("%s: %d %s", c.body, w.Code, w.Body)
		}
	}
	if len(f.set) != 1 || f.set[0] != (core.ProjectAuditor{Endpoint: "e", Model: "m", Auto: true}) {
		t.Fatalf("set: %+v", f.set)
	}
}

func TestAuditNamesOtherTeams(t *testing.T) {
	ar := &auditRun{target: core.Run{ID: "run-a", Team: &core.TeamConfig{Leader: core.AgentConfig{Name: "队长-Latest"},
		Members: []core.AgentConfig{{Name: "调研"}, {Name: "编码"}, {Name: "测试-Fast"}}}}}
	if got := ar.party("leader", "run-b", "跳一跳复刻B队·队长-Large4", "B3"); got != "跳一跳复刻B队·队长-Large4（外队，代号 B3）" {
		t.Fatalf("other team's leader named %q", got)
	}
	if got := ar.party("member-3", "run-a", "跳一跳复刻A队·测试-Fast", "P5"); got != "测试-Fast" {
		t.Fatalf("own member named %q", got)
	}
	if got := ar.party("leader", "", "", ""); got != "队长-Latest" {
		t.Fatalf("own leader named %q", got)
	}
}
