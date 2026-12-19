package dossiermod

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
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

// fakeStore keeps records and scores in memory.
type fakeStore struct {
	runs    map[string]core.Run
	events  map[string][]core.Event
	records []core.AgentRecord
	scores  []core.AgentScore
}

func (f *fakeStore) GetRun(_ context.Context, id string) (core.Run, error) {
	if r, ok := f.runs[id]; ok {
		return r, nil
	}
	return core.Run{}, store.ErrNotFound
}
func (f *fakeStore) ListRunEvents(_ context.Context, id string, after int64, _ int) ([]core.Event, error) {
	if after > 0 {
		return nil, nil
	}
	return f.events[id], nil
}
func (f *fakeStore) TeamRunsWithoutRecords(context.Context) ([]string, error) {
	var out []string
	for id, r := range f.runs {
		if r.Kind == core.RunTeam && !slices.ContainsFunc(f.records, func(rec core.AgentRecord) bool { return rec.RunID == id }) {
			out = append(out, id)
		}
	}
	return out, nil
}
func (f *fakeStore) UpsertAgentRecord(_ context.Context, rec core.AgentRecord) error {
	f.records = slices.DeleteFunc(f.records, func(r core.AgentRecord) bool {
		return r.RunID == rec.RunID && r.AgentID == rec.AgentID && r.Model == rec.Model
	})
	f.records = append(f.records, rec)
	return nil
}
func (f *fakeStore) ListRunAgentRecords(_ context.Context, id string) ([]core.AgentRecord, error) {
	var out []core.AgentRecord
	for _, r := range f.records {
		if r.RunID == id {
			out = append(out, r)
		}
	}
	return out, nil
}
func (f *fakeStore) ListAgentRecords(_ context.Context, _, model string) ([]store.DossierRecord, error) {
	var out []store.DossierRecord
	for _, r := range f.records {
		if model == "" || r.Model == model {
			out = append(out, store.DossierRecord{AgentRecord: r})
		}
	}
	return out, nil
}
func (f *fakeStore) SetAgentRecordDutyKind(_ context.Context, run, agent, model string, k core.DutyKind) error {
	for i, r := range f.records {
		if r.RunID == run && r.AgentID == agent && r.Model == model && r.Track == core.TrackCraft {
			f.records[i].DutyKind = k
			return nil
		}
	}
	return store.ErrNotFound
}
func (f *fakeStore) UpsertAgentScore(_ context.Context, sc core.AgentScore) error {
	f.scores = append(f.scores, sc)
	return nil
}
func (f *fakeStore) DeleteAgentScore(_ context.Context, run, agent, model, rater string) error {
	n := len(f.scores)
	f.scores = slices.DeleteFunc(f.scores, func(s core.AgentScore) bool {
		return s.RunID == run && s.AgentID == agent && s.Model == model && s.RaterID == rater
	})
	if len(f.scores) == n {
		return store.ErrNotFound
	}
	return nil
}
func (f *fakeStore) ListRunAgentScores(_ context.Context, id string) ([]core.AgentScore, error) {
	var out []core.AgentScore
	for _, s := range f.scores {
		if s.RunID == id {
			out = append(out, s)
		}
	}
	return out, nil
}
func (f *fakeStore) ListAgentScores(context.Context, string, string) ([]core.AgentScore, error) {
	return f.scores, nil
}
func (f *fakeStore) ListTargetAudits(context.Context, string) ([]core.Audit, error) { return nil, nil }
func (f *fakeStore) AuditFindingsByRun(context.Context) (map[string][]core.AuditFinding, error) {
	return nil, nil
}

func team(id, endpoint string) core.Run {
	return core.Run{ID: id, Kind: core.RunTeam, Status: core.RunSucceeded, ProjectID: "p1", Team: &core.TeamConfig{
		Leader:  core.AgentConfig{Name: "队长", Endpoint: endpoint, Model: "lead-m"},
		Members: []core.AgentConfig{{Name: "测试", Endpoint: endpoint, Model: "test-m", DutyKind: "test"}},
	}}
}

func newModule() (*Module, *fakeStore) {
	fs := &fakeStore{runs: map[string]core.Run{"r1": team("r1", "e"), "r-mock": team("r-mock", "mock"),
		"r-old": team("r-old", "e"), "r-solo": {ID: "r-solo", Kind: core.RunSolo, Status: core.RunSucceeded}}, events: map[string][]core.Event{}}
	fs.events["r1"] = []core.Event{
		ev(1, "member-1", core.EvToolResult, core.ToolResultPayload{Name: "sandbox_run", Content: `{"exit_code":2}`}),
		ev(2, "member-1", core.EvToolResult, core.ToolResultPayload{Name: "sandbox_write_file", Content: "ok"}),
	}
	m := New(fs, nil)
	m.Bind(&moduletest.Host{Kinds: map[string]module.ToolKind{"sandbox_run": module.KindCommand, "sandbox_write_file": module.KindWrite},
		Eps: []config.Endpoint{{ID: "e", APIKey: "k", Models: []config.Model{{ID: "lead-m"}, {ID: "test-m"}, {ID: "fresh-m"}}}, {ID: "mock", Protocol: config.ProtoMock}}})
	return m, fs
}

func TestRunEndedRecordsTeamRuns(t *testing.T) {
	m, fs := newModule()
	m.RunEnded(context.Background(), module.RunEnd{RunID: "r1", Team: true, Status: core.RunSucceeded})
	m.RunEnded(context.Background(), module.RunEnd{RunID: "r-solo", Status: core.RunSucceeded})
	m.RunEnded(context.Background(), module.RunEnd{RunID: "r-mock", Team: true, Status: core.RunSucceeded})
	if len(fs.records) != 2 {
		t.Fatalf("records: %+v", fs.records)
	}
	for _, r := range fs.records {
		if r.RunID != "r1" {
			t.Fatalf("only the real team run has records: %+v", r)
		}
		if r.AgentID == "member-1" && (r.Facts.Commands != 1 || r.Facts.FailedCommands != 1 || r.Facts.HandWrites != 1) {
			t.Fatalf("the kinds of tools come from the host's traits: %+v", r.Facts)
		}
	}
	// What was there before the dossier is caught up at start.
	m.Start(context.Background())
	if recs, _ := fs.ListRunAgentRecords(context.Background(), "r-old"); len(recs) != 2 {
		t.Fatalf("backfill: %+v", recs)
	}
}

func TestCommanderDossier(t *testing.T) {
	m, _ := newModule()
	m.Start(context.Background())
	if ts := m.Tools(context.Background(), module.Seat{Role: prompts.Member}); ts != nil {
		t.Fatal("only the Commander reads the dossier")
	}
	ts := m.Tools(context.Background(), module.Seat{Role: prompts.Commander})
	out, err := ts[0].Call(context.Background(), tools.Env{}, json.RawMessage(`{"role":"test"}`))
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Seat       string `json:"seat"`
		Candidates []struct {
			Model   string `json:"model"`
			OnTrial bool   `json:"on_trial"`
		} `json:"candidates"`
	}
	_ = json.Unmarshal([]byte(out), &got)
	var models []string
	for _, c := range got.Candidates {
		models = append(models, c.Model)
	}
	// test-m has a record; the endpoint's other models come after, on trial; the mock's none.
	if got.Seat != core.DutyKindLabels[core.DutyTest] || len(models) != 3 || models[0] != "test-m" || !got.Candidates[2].OnTrial {
		t.Fatalf("dossier: %s", out)
	}
	if _, err := ts[0].Call(context.Background(), tools.Env{}, json.RawMessage(`{"role":"cook"}`)); err == nil {
		t.Fatal("an unknown seat")
	}
	var names []string
	for _, tr := range m.ToolTraits() {
		names = append(names, tr.Name)
		if !tr.ReadOnly {
			t.Fatal("get_dossier only reads")
		}
	}
	if !slices.Equal(names, []string{ts[0].Spec().Name}) {
		t.Fatalf("traits %v", names)
	}
}

func TestRoutes(t *testing.T) {
	m, fs := newModule()
	mux := http.NewServeMux()
	m.Routes(mux, moduletest.HTTP{})
	do := func(method, path, body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader(body)))
		return w
	}
	// A run whose records are not written yet gets them on its page.
	w := do("GET", "/api/runs/r1/scores", "")
	var rs RunScores
	_ = json.Unmarshal(w.Body.Bytes(), &rs)
	if w.Code != 200 || len(rs.Entries) != 2 || !rs.CanScore || rs.Me != "u1" {
		t.Fatalf("scores: %d %s", w.Code, w.Body)
	}
	for _, c := range []struct {
		body string
		code int
	}{
		{`{"agent_id":"member-1","model":"test-m","dims":{"delivery":2},"note":"稳"}`, 200},
		{`{"agent_id":"member-1","model":"test-m","dims":{"dispatch":2}}`, 400}, // a leader's dimension
		{`{"agent_id":"member-1","model":"test-m","dims":{"delivery":3}}`, 400},
		{`{"agent_id":"member-1","model":"test-m"}`, 400},
		{`{"agent_id":"member-9","model":"test-m","dims":{"delivery":1}}`, 404},
	} {
		if w := do("PUT", "/api/runs/r1/scores", c.body); w.Code != c.code {
			t.Fatalf("%s: %d %s", c.body, w.Code, w.Body)
		}
	}
	if len(fs.scores) != 1 || fs.scores[0].RaterID != "u1" {
		t.Fatalf("scores: %+v", fs.scores)
	}
	if w := do("PUT", "/api/runs/r1/records/kind", `{"agent_id":"member-1","model":"test-m","duty_kind":"code"}`); w.Code != 200 {
		t.Fatalf("kind: %d", w.Code)
	}
	if w := do("PUT", "/api/runs/r1/records/kind", `{"agent_id":"leader","model":"lead-m","duty_kind":"code"}`); w.Code != 404 {
		t.Fatalf("a leader has no kind of work: %d", w.Code)
	}
	if w := do("DELETE", "/api/runs/r1/scores?agent_id=member-1&model=test-m", ""); w.Code != 200 || len(fs.scores) != 0 {
		t.Fatalf("delete: %d", w.Code)
	}
	if w := do("DELETE", "/api/runs/r1/scores?agent_id=member-1&model=test-m", ""); w.Code != 404 {
		t.Fatalf("delete again: %d", w.Code)
	}
	if w := do("GET", "/api/dossier", ""); w.Code != 200 || !strings.Contains(w.Body.String(), "test-m") {
		t.Fatalf("dossier: %d %s", w.Code, w.Body)
	}
	if w := do("GET", "/api/dossier/model?model=test-m", ""); w.Code != 200 || !strings.Contains(w.Body.String(), `"model":{"model":"test-m"`) {
		t.Fatalf("model: %d %s", w.Code, w.Body)
	}
	if w := do("GET", "/api/dossier/model", ""); w.Code != 400 {
		t.Fatalf("no model: %d", w.Code)
	}
	if w := do("GET", "/api/dossier/model?model=nobody", ""); w.Code != 404 {
		t.Fatalf("unknown model: %d", w.Code)
	}
}
