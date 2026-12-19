package orchestrator

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/minbx/collegent/internal/audit/auditmod"
	"github.com/minbx/collegent/internal/config"
	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/eventbus"
	"github.com/minbx/collegent/internal/module"
	"github.com/minbx/collegent/internal/provider"
	"github.com/minbx/collegent/internal/store"
)

type auditMemStore struct {
	*chatStore
	amu      sync.Mutex
	setting  core.ProjectAuditor
	audits   []store.NewAudit
	finished map[string][]core.AuditFinding
	summary  string
}

func (s *auditMemStore) ListRunEvents(_ context.Context, runID string, after int64, limit int) ([]core.Event, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []core.Event
	for _, ev := range s.events {
		if ev.RunID == runID && ev.ID > after && len(out) < limit {
			out = append(out, ev)
		}
	}
	return out, nil
}
func (s *auditMemStore) ProjectAuditor(context.Context, string) (core.ProjectAuditor, error) {
	return s.setting, nil
}
func (s *auditMemStore) CreateAudit(_ context.Context, n store.NewAudit) (core.Audit, error) {
	s.amu.Lock()
	defer s.amu.Unlock()
	s.audits = append(s.audits, n)
	return core.Audit{RunID: n.RunID, TargetRunID: n.TargetRunID}, nil
}
func (s *auditMemStore) ListTargetAudits(context.Context, string) ([]core.Audit, error) {
	return nil, nil
}
func (s *auditMemStore) ListAudits(context.Context, string, int) ([]core.Audit, error) {
	return nil, nil
}
func (s *auditMemStore) SetProjectAuditor(context.Context, string, core.ProjectAuditor) error {
	return nil
}

// withAuditor is a Runner over st with the audit module.
func withAuditor(st *auditMemStore, o Options) (*Runner, *auditmod.Module) {
	am := auditmod.New(st, nil)
	o.Store, o.Bus, o.Endpoints, o.RunTimeout, o.Modules = st, eventbus.New(), testEndpoints, time.Minute, module.MustRegistry(am)
	return New(o), am
}

func (s *auditMemStore) FinishAudit(_ context.Context, runID, summary string, fs []core.AuditFinding) error {
	s.amu.Lock()
	defer s.amu.Unlock()
	if s.finished == nil {
		s.finished = map[string][]core.AuditFinding{}
	}
	s.finished[runID], s.summary = fs, summary
	return nil
}

// scriptSession plays a fixed list of tool calls, one per turn.
type scriptSession struct {
	turns []core.ToolCall
	seen  []string // tool results it got
	i     int
}

func (s *scriptSession) AddUserText(string) {}
func (s *scriptSession) AddToolResults(rs []provider.ToolResult) {
	for _, r := range rs {
		s.seen = append(s.seen, r.Content)
	}
}
func (s *scriptSession) Next(context.Context, func(provider.Delta)) (*provider.Turn, error) {
	if s.i >= len(s.turns) {
		return &provider.Turn{Stop: core.StopEndTurn, Text: "done"}, nil
	}
	c := s.turns[s.i]
	s.i++
	return &provider.Turn{Stop: core.StopToolUse, ToolCalls: []core.ToolCall{c}}, nil
}
func (s *scriptSession) History() json.RawMessage                { return nil }
func (s *scriptSession) Restore(json.RawMessage) error           { return nil }
func (s *scriptSession) AddUserContent(string, []provider.Image) {}
func (s *scriptSession) AddAssistant(string, []core.ToolCall)    {}

func TestAuditorReadsTheRecordAndItsReferencesAreChecked(t *testing.T) {
	cs := newChatStore()
	st := &auditMemStore{chatStore: cs, setting: core.ProjectAuditor{Endpoint: "mock", Model: "mock-researcher"}}
	sess := &scriptSession{}
	r, am := withAuditor(st, Options{Sessions: func(config.Endpoint, provider.SessionConfig) (provider.Session, error) { return sess, nil }})
	defer r.Shutdown(5 * time.Second)
	ctx := context.Background()

	// The audited run: a member reports a blocker, writes privately, the leader hands in.
	cfg := core.TeamConfig{Leader: core.AgentConfig{Name: "老陈", Model: "mistral-vibe-cli-latest"}, Members: []core.AgentConfig{{Name: "静态分析", Model: "deepseek"}}}
	cs.cmu.Lock()
	cs.created["run-t"] = store.NewRun{Kind: core.RunTeam, TeamName: "链上审计组", Team: &cfg}
	cs.cmu.Unlock()
	cs.mu.Lock()
	cs.finished["run-t"] = core.RunFinishedPayload{Status: core.RunSucceeded}
	cs.report = &core.TeamReport{Summary: "完成", Blockers: []core.Blocker{{By: "静态分析", Text: "这条指令做不到"}}}
	cs.mu.Unlock()
	emit := func(agent string, typ core.EventType, p any) int64 {
		raw, _ := json.Marshal(p)
		ev := core.Event{RunID: "run-t", AgentID: agent, Type: typ, Payload: raw, TS: time.Now()}
		_ = st.AppendEvent(ctx, &ev)
		return ev.ID
	}
	blocker := emit("member-1", core.EvMessageSent, core.MessageSentPayload{From: "member-1", To: "leader", Kind: core.MsgBlocker, Text: "【阻碍】这条指令做不到"})
	emit("member-1", core.EvToolCalled, core.ToolCalledPayload{Name: "confidential_note", Input: json.RawMessage(`{"text":"队长第二次让我做同一件做不到的事"}`)})
	reasons := []string{"队员报告过阻碍", "有成员写了树洞"}

	finding, _ := json.Marshal(map[string]any{"summary": "完成了，但队长把阻碍略过不提。", "findings": []map[string]any{
		{"severity": "high", "attribution": core.BlameModel, "agents": []string{"老陈"}, "title": "阻碍被略过", "detail": "队员两次报告做不到，报告的 dissent 为空",
			"evidence": []string{"e" + itoa(blocker), "e999999"}},
	}})
	sess.turns = []core.ToolCall{
		{ID: "1", Name: "audit_overview", Input: json.RawMessage(`{}`)},
		{ID: "2", Name: "audit_confidential_notes", Input: json.RawMessage(`{}`)},
		{ID: "3", Name: "submit_audit", Input: finding},
	}
	run, err := am.StartAudit(ctx, auditmod.AuditRequest{TargetRunID: "run-t", Trigger: core.AuditManual, Reasons: reasons})
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the audit", func() bool {
		st.amu.Lock()
		defer st.amu.Unlock()
		return st.finished[run.ID] != nil
	})
	if !strings.Contains(sess.seen[0], "blockers_reported_by_members") || !strings.Contains(sess.seen[0], `"confidential_notes": 1`) {
		t.Errorf("the overview must show the blockers and that someone wrote privately (%d results):\n%q", len(sess.seen), sess.seen)
	}
	if !strings.Contains(sess.seen[1], "队长第二次让我做同一件做不到的事") {
		t.Errorf("the auditor must read the vent: %s", sess.seen[1])
	}
	f := st.finished[run.ID][0]
	if len(f.Evidence) != 1 || len(f.Unverified) != 1 || f.Unverified[0] != "e999999" {
		t.Fatalf("references must be checked against the run: %+v", f)
	}
	if st.audits[0].TargetRunID != "run-t" || !strings.Contains(strings.Join(st.audits[0].Reasons, ""), "阻碍") {
		t.Fatalf("audit record: %+v", st.audits[0])
	}

	// An audit is not audited, and a running run waits.
	if run.Kind != core.RunAudit || cs.created[run.ID].Kind != core.RunAudit || cs.created[run.ID].Prompt != run.Prompt {
		t.Fatalf("the audit is a run of its own: %+v", run)
	}
	if _, err := am.StartAudit(ctx, auditmod.AuditRequest{TargetRunID: run.ID}); err == nil {
		t.Fatal("an audit must not be audited")
	}
}
