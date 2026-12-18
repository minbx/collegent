package orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/minbx/collegent/internal/config"
	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/eventbus"
	"github.com/minbx/collegent/internal/prompts"
	"github.com/minbx/collegent/internal/provider"
	"github.com/minbx/collegent/internal/store"
	"github.com/minbx/collegent/internal/toolcfg"
	"github.com/minbx/collegent/internal/tools"
)

// ---- fakes ----

type memStore struct {
	mu         sync.Mutex
	events     []core.Event
	finished   map[string]core.RunFinishedPayload
	sources    map[string]bool
	notes      []core.Note
	milestones map[string]core.Milestone
	report     *core.TeamReport
	runs       int
	missions   map[string]*core.Mission
	runMission map[string]string
	memos      []core.Memo
	origins    map[string]map[string]core.FileOrigin // run → path → origin
	progress   map[string][]byte                     // run -> snapshot
}

func newMemStore() *memStore {
	return &memStore{finished: map[string]core.RunFinishedPayload{}, sources: map[string]bool{}, milestones: map[string]core.Milestone{},
		missions: map[string]*core.Mission{}, runMission: map[string]string{}, progress: map[string][]byte{}}
}

func (m *memStore) CreateMission(_ context.Context, n store.NewMission) (core.Mission, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	ms := &core.Mission{ID: fmt.Sprintf("mission-%d", len(m.missions)+1), Title: n.Title, Label: n.Label, Mode: n.Mode, Kind: n.Kind,
		UseKB: n.UseKB, Dispatched: n.Dispatched, ConversationID: n.ConversationID, ProjectID: n.ProjectID, CreatedAt: time.Now()}
	m.missions[ms.ID] = ms
	return *ms, nil
}

func (m *memStore) SetMissionLabel(_ context.Context, id, label string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if ms, ok := m.missions[id]; ok {
		ms.Label = label
	}
	return nil
}

func (m *memStore) ListUnlabeledMissions(context.Context) ([]core.Mission, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []core.Mission
	for _, ms := range m.missions {
		if ms.Label == "" {
			out = append(out, *ms)
		}
	}
	return out, nil
}

func (m *memStore) ListRunSources(context.Context, string) ([]core.Source, error) { return nil, nil }

func (m *memStore) MarkMissionDispatched(ctx context.Context, id string) (bool, error) {
	m.mu.Lock()
	m.missions[id].Dispatched = true
	m.mu.Unlock()
	return m.FinishMissionIfDone(ctx, id)
}

func (m *memStore) FinishMissionIfDone(_ context.Context, id string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	ms := m.missions[id]
	if ms == nil || !ms.Dispatched || ms.FinishedAt != nil {
		return false, nil
	}
	for run, mid := range m.runMission {
		if _, done := m.finished[run]; mid == id && !done {
			return false, nil
		}
	}
	now := time.Now()
	ms.FinishedAt = &now
	return true, nil
}

func (m *memStore) ListArchivedTeamRuns(context.Context, string) ([]core.ArchivedRun, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []core.ArchivedRun
	for run, mid := range m.runMission {
		if ms := m.missions[mid]; ms != nil && ms.FinishedAt != nil {
			out = append(out, core.ArchivedRun{RunID: run, MissionTitle: ms.Title})
		}
	}
	return out, nil
}

func (m *memStore) mission(id string) core.Mission {
	m.mu.Lock()
	defer m.mu.Unlock()
	return *m.missions[id]
}

func (m *memStore) ReviewNote(_ context.Context, runID, noteID string, status core.NoteStatus, comment, by string) (core.Note, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i, n := range m.notes {
		if n.ID == noteID && n.RunID == runID {
			n.Status, n.ReviewNote, n.ReviewedBy = status, comment, by
			m.notes[i] = n
			return n, nil
		}
	}
	return core.Note{}, store.ErrNotFound
}

func (m *memStore) SetNoteSupersededBy(_ context.Context, runID, noteID, by string) (core.Note, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i, n := range m.notes {
		if n.ID == noteID && n.RunID == runID {
			n.SupersededBy = by
			m.notes[i] = n
			return n, nil
		}
	}
	return core.Note{}, store.ErrNotFound
}

func (m *memStore) InsertMemo(_ context.Context, x core.Memo) (core.Memo, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	x.ID = fmt.Sprintf("memo-%d", len(m.memos)+1)
	m.memos = append(m.memos, x)
	return x, nil
}

func (m *memStore) ListArchivedNotes(_ context.Context, _ string, _ int) ([]core.KBEntry, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []core.KBEntry
	for _, n := range m.notes {
		ms := m.missions[m.runMission[n.RunID]]
		if ms != nil && ms.FinishedAt != nil {
			out = append(out, core.KBEntry{Note: n, MissionID: ms.ID, MissionTitle: ms.Title, FinishedAt: ms.FinishedAt, TeamName: "红队"})
		}
	}
	return out, nil
}

func (m *memStore) ListRunNotes(_ context.Context, runID string) ([]core.Note, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []core.Note
	for _, n := range m.notes {
		if n.RunID == runID {
			out = append(out, n)
		}
	}
	return out, nil
}

func (m *memStore) CreateRun(_ context.Context, n store.NewRun) (core.Run, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.runs++
	id := fmt.Sprintf("run-%d", m.runs)
	m.runMission[id] = n.MissionID
	return core.Run{ID: id, Kind: n.Kind, Prompt: n.Prompt, Status: core.RunRunning, Tools: n.Tools, MissionID: n.MissionID}, nil
}

func (m *memStore) FinishRun(_ context.Context, id string, p core.RunFinishedPayload) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.finished[id] = p
	return nil
}

func (m *memStore) SetRunReport(_ context.Context, _ string, rep core.TeamReport) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.report = &rep
	return nil
}

func (m *memStore) AppendEvent(_ context.Context, ev *core.Event) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	ev.ID = int64(len(m.events) + 1)
	m.events = append(m.events, *ev)
	return nil
}

func (m *memStore) CountRunSources(_ context.Context, _ string, ids []string) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for _, id := range ids {
		if m.sources[id] {
			n++
		}
	}
	return n, nil
}

func (m *memStore) InsertNote(_ context.Context, n core.Note) (core.Note, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	n.ID = fmt.Sprintf("note-%d", len(m.notes)+1)
	n.CreatedAt = time.Now()
	if n.Status == "" {
		n.Status = core.NoteOpen
	}
	m.notes = append(m.notes, n)
	return n, nil
}

func (m *memStore) ReplaceMilestones(_ context.Context, _ string, ms []core.Milestone) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.milestones = map[string]core.Milestone{}
	for _, x := range ms {
		m.milestones[x.ID] = x
	}
	return nil
}

func (m *memStore) UpdateMilestone(_ context.Context, _ string, x core.Milestone) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.milestones[x.ID] = x
	return nil
}

func (m *memStore) types(agent string) []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []string
	for _, ev := range m.events {
		if agent == "*" || ev.AgentID == agent {
			out = append(out, string(ev.Type))
		}
	}
	return out
}

type fakeEndpoints map[string]config.Endpoint

func (f fakeEndpoints) Get(id string) (config.Endpoint, bool) { ep, ok := f[id]; return ep, ok }
func (f fakeEndpoints) List() []config.Endpoint {
	var out []config.Endpoint
	for _, id := range []string{"mock", "claude"} {
		if ep, ok := f[id]; ok {
			out = append(out, ep)
		}
	}
	return out
}

func (f fakeEndpoints) Acquire(context.Context, string) (func(), error) {
	return func() {}, nil
}

var testEndpoints = fakeEndpoints{
	"mock":   {ID: "mock", Name: "Mock", Protocol: config.ProtoMock, MaxConcurrency: 4, Models: []config.Model{{ID: "mock-researcher"}}},
	"claude": {ID: "claude", Name: "Claude", Protocol: config.ProtoAnthropic, MaxConcurrency: 1},
}

type fakeTool struct {
	name string
	fn   func(json.RawMessage) (string, error)
}

func (f fakeTool) Spec() provider.ToolSpec {
	return provider.ToolSpec{Name: f.name, Schema: map[string]any{"type": "object", "properties": map[string]any{}}}
}
func (f fakeTool) Call(_ context.Context, _ tools.Env, in json.RawMessage) (string, error) {
	return f.fn(in)
}

// webTools returns search/fetch fakes; each fetch registers a new source.
func webTools(st *memStore) []tools.Tool {
	var mu sync.Mutex
	n := 0
	return []tools.Tool{
		fakeTool{"web_search", func(json.RawMessage) (string, error) {
			return `{"results":[{"title":"Example","url":"https://example.com/","snippet":"s"}]}`, nil
		}},
		fakeTool{"web_fetch", func(json.RawMessage) (string, error) {
			mu.Lock()
			n++
			id := fmt.Sprintf("src-%d", n)
			mu.Unlock()
			st.mu.Lock()
			st.sources[id] = true
			st.mu.Unlock()
			return fmt.Sprintf(`{"source_id":%q,"title":"Example","url":"https://example.com/","content":"Example Domain text"}`, id), nil
		}},
	}
}

func newTestRunner(st *memStore, bus *eventbus.Bus, extra ...tools.Tool) *Runner {
	base := extra
	if base == nil {
		base = webTools(st)
	}
	return New(Options{Store: st, Bus: bus, Endpoints: testEndpoints, BaseTools: base, RunTimeout: time.Minute})
}

func waitFinished(t *testing.T, bus *eventbus.Bus) (sawDelta bool) {
	t.Helper()
	live := bus.Subscribe("")
	defer live.Close()
	deadline := time.After(30 * time.Second)
	var lastID int64
	for {
		select {
		case ev := <-live.C:
			if ev.ID != 0 {
				if ev.ID <= lastID {
					t.Errorf("event %d (%s) published after %d: live order must follow IDs", ev.ID, ev.Type, lastID)
				}
				lastID = ev.ID
			}
			if ev.Type == core.EvLLMDelta {
				sawDelta = true
				if ev.ID != 0 {
					t.Errorf("llm.delta must be ephemeral, got id %d", ev.ID)
				}
			}
			if ev.Type == core.EvRunFinished {
				return sawDelta
			}
		case <-deadline:
			t.Fatal("run did not finish")
		}
	}
}

// ---- tests ----

func TestSoloRunEndToEnd(t *testing.T) {
	st, bus := newMemStore(), eventbus.New()
	r := newTestRunner(st, bus)
	done := make(chan bool)
	go func() { done <- waitFinished(t, bus) }()
	time.Sleep(10 * time.Millisecond) // let the subscriber attach
	if _, err := r.Start(context.Background(), StartRequest{Endpoint: "mock", Model: "mock", Prompt: "什么是 example.com"}); err != nil {
		t.Fatal(err)
	}
	if !<-done {
		t.Error("no llm.delta events were published")
	}
	res := st.finished["run-1"]
	if res.Status != core.RunSucceeded || !strings.Contains(res.FinalText, "[source:src-1]") || res.Turns != 3 {
		t.Fatalf("final: %+v", res)
	}
	got := strings.Join(st.types("researcher"), " ")
	want := "agent.started agent.status llm.requested llm.completed tool.called tool.result llm.requested llm.completed tool.called tool.result llm.requested llm.completed agent.status"
	if got != want {
		t.Fatalf("researcher events:\n got %s\nwant %s", got, want)
	}
	byID := map[int64]core.Event{}
	for _, ev := range st.events {
		byID[ev.ID] = ev
	}
	for _, ev := range st.events {
		if ev.Type == core.EvToolCalled && byID[ev.ParentID].Type != core.EvLLMCompleted {
			t.Errorf("tool.called parent is %s", byID[ev.ParentID].Type)
		}
		if ev.Type == core.EvToolResult && byID[ev.ParentID].Type != core.EvToolCalled {
			t.Errorf("tool.result parent is %s", byID[ev.ParentID].Type)
		}
	}
}

func testTeam(members int) *core.Team {
	cfg := core.TeamConfig{Topology: core.TopologyHierarchical, Leader: core.AgentConfig{Name: "队长", Endpoint: "mock", Model: "mock"}}
	for i := 0; i < members; i++ {
		cfg.Members = append(cfg.Members, core.AgentConfig{Name: fmt.Sprintf("研究员%c", 'A'+i), Endpoint: "mock", Model: "mock"})
	}
	return &core.Team{ID: "team-1", Name: "红队", Config: cfg}
}

func TestTeamRunEndToEnd(t *testing.T) {
	st, bus := newMemStore(), eventbus.New()
	r := newTestRunner(st, bus)
	done := make(chan bool)
	go func() { done <- waitFinished(t, bus) }()
	time.Sleep(10 * time.Millisecond)
	if _, err := r.Start(context.Background(), StartRequest{Prompt: "固态电池进展", Team: testTeam(2)}); err != nil {
		t.Fatal(err)
	}
	<-done
	r.Shutdown(5 * time.Second)

	res := st.finished["run-1"]
	if res.Status != core.RunSucceeded {
		t.Fatalf("status: %+v", res)
	}
	if st.report == nil || len(st.report.Findings) != 2 {
		t.Fatalf("report: %+v", st.report)
	}
	for _, f := range st.report.Findings {
		if len(f.SourceIDs) != 1 {
			t.Errorf("finding without source: %+v", f)
		}
	}
	if len(st.notes) != 2 {
		t.Fatalf("notes: %+v", st.notes)
	}
	for id, m := range st.milestones {
		if !m.Claimed || !m.Evidenced {
			t.Errorf("milestone %s not evidenced: %+v", id, m)
		}
	}
	if !strings.Contains(res.FinalText, "## 主要发现") {
		t.Errorf("final text should render the report: %q", res.FinalText)
	}

	// Each member got exactly one task and reported once.
	var tasks, reports int
	for _, ev := range st.events {
		if ev.Type != core.EvMessageSent {
			continue
		}
		var p core.MessageSentPayload
		_ = json.Unmarshal(ev.Payload, &p)
		switch p.Kind {
		case core.MsgTask:
			tasks++
			if p.From != "leader" || !strings.HasPrefix(p.To, "member-") {
				t.Errorf("task routing: %+v", p)
			}
		case core.MsgReport:
			reports++
			if p.To != "leader" {
				t.Errorf("report routing: %+v", p)
			}
		}
	}
	if tasks != 2 || reports != 2 {
		t.Fatalf("tasks=%d reports=%d", tasks, reports)
	}
	leader := strings.Join(st.types("leader"), " ")
	for _, want := range []string{"milestones.planned", "progress.updated", "report.submitted", "agent.status"} {
		if !strings.Contains(leader, want) {
			t.Errorf("leader events missing %s: %s", want, leader)
		}
	}
}

func TestProgressWithoutEvidenceIsClaimedOnly(t *testing.T) {
	st := newMemStore()
	r := newTestRunner(st, eventbus.New())
	rs := &runState{id: "run-x", r: r}
	tr := &teamRun{rs: rs, leader: seat{info: core.TeamAgent{ID: "leader", Name: "队长"}}, notes: map[string]core.Note{}, byName: map[string]*member{}}
	ctx := context.Background()
	if _, err := tr.plan(ctx, planInput{Milestones: []string{"a", "b"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := tr.addNote(ctx, "member-1", noteAddInput{Content: "no source", MilestoneID: "m1"}, false); err != nil {
		t.Fatal(err)
	}
	if _, err := tr.addNote(ctx, "member-1", noteAddInput{Content: "bad", SourceIDs: []string{"nope"}}, false); err == nil {
		t.Fatal("unknown source must be rejected")
	}
	msg, err := tr.progress(ctx, progressInput{MilestoneID: "m1", Status: "done", EvidenceNoteIDs: []string{"note-1"}})
	if err != nil {
		t.Fatal(err)
	}
	m := st.milestones["m1"]
	if !m.Claimed || m.Evidenced || !strings.Contains(msg, "不计入") {
		t.Fatalf("milestone %+v msg %q", m, msg)
	}
	if _, err := tr.progress(ctx, progressInput{MilestoneID: "m9", Status: "done"}); err == nil {
		t.Fatal("unknown milestone must be rejected")
	}
	// A note cited as a source becomes what the new note builds on.
	if _, err := tr.addNote(ctx, "member-2", noteAddInput{Content: "builds on n1", Kind: "inference", SourceIDs: []string{"n1"}}, false); err != nil {
		t.Fatalf("a note reference given as a source: %v", err)
	}
	var second core.Note
	for _, n := range tr.notes {
		if n.Ref == "n2" {
			second = n
		}
	}
	if len(second.BasedOn) != 1 || len(second.SourceIDs) != 0 {
		t.Fatalf("n2 should build on n1 and cite no web source: %+v", second)
	}

	// The report is always taken: whiteboard notes count as evidence (work on
	// files, commands and tests has no web pages), unknown IDs are dropped
	// and named instead of refusing the whole report.
	msg, err = tr.submit(ctx, reportInput{Summary: "x", Confidence: "high", Findings: []findingInput{
		{Text: "f", SourceIDs: []string{"ghost", "n1"}},
		{Text: "g", NoteRefs: []string{"N2"}},
	}})
	if err != nil || !strings.Contains(msg, "ghost") {
		t.Fatalf("report with a note and an unknown ID: %q %v", msg, err)
	}
	if f := tr.report.Findings[0]; len(f.SourceIDs) != 0 || len(f.NoteRefs) != 1 || f.NoteRefs[0] != "n1" {
		t.Fatalf("first finding: %+v", f)
	}
	if f := tr.report.Findings[1]; len(f.NoteRefs) != 1 || f.NoteRefs[0] != "n2" || f.SourceIDs == nil {
		t.Fatalf("second finding (no web source must be an empty list, not null): %+v", f)
	}
	if b, _ := json.Marshal(tr.report.Findings[1]); strings.Contains(string(b), "null") {
		t.Fatalf("a finding must not carry null lists: %s", b)
	}
	if !strings.Contains(renderReport(*tr.report, tr), "白板 n1") {
		t.Fatalf("the written report should show the notes: %s", renderReport(*tr.report, tr))
	}
}

func TestWaitReturnsImmediatelyWhenIdle(t *testing.T) {
	st := newMemStore()
	r := newTestRunner(st, eventbus.New())
	tr := &teamRun{rs: &runState{id: "r", r: r}, leader: seat{info: core.TeamAgent{ID: "leader"}}, leaderInbox: make(chan inboxMsg, 4)}
	start := time.Now()
	out, err := tr.wait(context.Background(), waitInput{TimeoutSeconds: 30})
	if err != nil || time.Since(start) > time.Second || !strings.Contains(out, "没有进行中的任务") {
		t.Fatalf("wait: %q %v", out, err)
	}
}

func TestStartValidation(t *testing.T) {
	r := newTestRunner(newMemStore(), eventbus.New())
	bad := testTeam(1)
	bad.Config.Members[0].Name = "队长" // duplicate name
	noMembers := testTeam(0)
	noKey := testTeam(1)
	noKey.Config.Members[0].Endpoint = "claude"
	cases := []StartRequest{
		{Endpoint: "nope", Model: "m", Prompt: "p"},
		{Endpoint: "claude", Model: "m", Prompt: "p"}, // no API key
		{Endpoint: "mock", Model: "", Prompt: "p"},
		{Endpoint: "mock", Model: "m", Prompt: "  "},
		{Prompt: "p", Team: bad},
		{Prompt: "p", Team: noMembers},
		{Prompt: "p", Team: noKey},
	}
	for i, c := range cases {
		if _, err := r.Start(context.Background(), c); err == nil {
			t.Errorf("case %d: expected error", i)
		}
	}
}

func TestCancel(t *testing.T) {
	st := newMemStore()
	block := make(chan struct{})
	r := newTestRunner(st, eventbus.New(),
		fakeTool{"web_search", func(json.RawMessage) (string, error) { <-block; return "{}", nil }})
	if _, err := r.Start(context.Background(), StartRequest{Endpoint: "mock", Model: "mock", Prompt: "x"}); err != nil {
		t.Fatal(err)
	}
	for i := 0; ; i++ {
		ty := st.types("*")
		if len(ty) > 0 && ty[len(ty)-1] == string(core.EvToolCalled) {
			break
		}
		if i > 500 {
			t.Fatal("tool never called")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !r.Cancel("run-1") {
		t.Fatal("cancel returned false")
	}
	close(block)
	r.Shutdown(5 * time.Second)
	if got := st.finished["run-1"]; got.Status != core.RunCancelled || got.Error != "cancelled by user" {
		t.Fatalf("finished = %+v", got)
	}
}

// A shutdown (deploy, restart) is not a stop: the run gets no final status,
// so it stays "running" for the next start to recover, and the event log says
// why it stopped. Before, it was written "cancelled" and never came back.
func TestShutdownLeavesARunToRecover(t *testing.T) {
	st := newMemStore()
	block := make(chan struct{})
	r := newTestRunner(st, eventbus.New(),
		fakeTool{"web_search", func(json.RawMessage) (string, error) { <-block; return "{}", nil }})
	if _, err := r.Start(context.Background(), StartRequest{Endpoint: "mock", Model: "mock", Prompt: "x"}); err != nil {
		t.Fatal(err)
	}
	for i := 0; ; i++ {
		ty := st.types("*")
		if len(ty) > 0 && ty[len(ty)-1] == string(core.EvToolCalled) {
			break
		}
		if i > 500 {
			t.Fatal("tool never called")
		}
		time.Sleep(10 * time.Millisecond)
	}
	// The tool finishes while the shutdown is under way (this fake ignores
	// cancellation; a run still busy when the wait runs out is the crash case).
	time.AfterFunc(100*time.Millisecond, func() { close(block) })
	r.Shutdown(5 * time.Second)
	st.mu.Lock()
	got, finished := st.finished["run-1"]
	st.mu.Unlock()
	if finished {
		t.Fatalf("a run the shutdown cut off must not get a final status: %+v", got)
	}
	ty := st.types("*")
	if ty[len(ty)-1] != string(core.EvRunInterrupted) {
		t.Fatalf("the log should end with run.interrupted, got %v", ty[len(ty)-3:])
	}
}

type fakeToolSource struct {
	tools []tools.Tool
	err   error
	calls int
}

func (f *fakeToolSource) Research() (toolcfg.Kit, error) {
	f.calls++
	if f.err != nil {
		return toolcfg.Kit{}, f.err
	}
	return toolcfg.Kit{Tools: f.tools, Snapshot: &core.ToolSnapshot{Settings: core.ToolSettings{FetchMaxChars: 1234}}}, nil
}

func TestRunRecordsToolSnapshot(t *testing.T) {
	st, bus := newMemStore(), eventbus.New()
	src := &fakeToolSource{tools: webTools(st)}
	r := New(Options{Store: st, Bus: bus, Endpoints: testEndpoints, Tools: src, RunTimeout: time.Minute})
	done := make(chan bool)
	go func() { done <- waitFinished(t, bus) }()
	time.Sleep(10 * time.Millisecond)
	run, err := r.Start(context.Background(), StartRequest{Endpoint: "mock", Model: "mock", Prompt: "什么是 example.com"})
	if err != nil {
		t.Fatal(err)
	}
	<-done
	if run.Tools == nil || run.Tools.Settings.FetchMaxChars != 1234 || src.calls != 1 {
		t.Fatalf("snapshot = %+v, Research calls = %d", run.Tools, src.calls)
	}

	src.err = errors.New("默认搜索后端不存在")
	if _, err := r.Start(context.Background(), StartRequest{Endpoint: "mock", Model: "mock", Prompt: "x"}); !errors.Is(err, ErrBadRequest) {
		t.Fatalf("a broken tool configuration must refuse the run: %v", err)
	}
}

type fixedPrompts map[prompts.Role]prompts.Picked

func (f fixedPrompts) Pick(role prompts.Role, _, model string) prompts.Picked {
	if p, ok := f[role]; ok && strings.HasPrefix(model, "mock") {
		return p
	}
	return prompts.Picked{Template: prompts.Builtin(role), Variant: "builtin"}
}

func TestPromptVariantsAreUsedAndRecorded(t *testing.T) {
	st, bus := newMemStore(), eventbus.New()
	r := New(Options{Store: st, Bus: bus, Endpoints: testEndpoints, BaseTools: webTools(st), RunTimeout: time.Minute,
		Prompts: fixedPrompts{prompts.Member: {Template: "我是{{name}}，队长{{leader}}。{{date}}", Variant: "mock*"}}})
	runTeam(t, r, bus, "固态电池进展", nil)
	r.Shutdown(5 * time.Second)
	for _, ev := range st.events {
		if ev.Type != core.EvAgentStarted {
			continue
		}
		var p core.AgentStartedPayload
		_ = json.Unmarshal(ev.Payload, &p)
		switch p.Agent.Role {
		case core.RoleMember:
			if p.PromptVariant != "mock*" || !strings.HasPrefix(p.System, "我是"+p.Agent.Name+"，队长") || !strings.Contains(p.System, "私人备忘") {
				t.Errorf("member prompt: %q (%s)", p.System, p.PromptVariant)
			}
		case core.RoleLeader:
			if p.PromptVariant != "builtin" || !strings.Contains(p.System, "队长") {
				t.Errorf("leader prompt: %s", p.PromptVariant)
			}
		}
	}
}

// A single agent that runs out of turns gets one last turn to write its
// answer: the run is still "not finished", but its work is not an empty text.
// (Seen on the test stack: six solo runs stopped at 20 turns with nothing.)
func TestSoloOutOfTurnsStillAnswers(t *testing.T) {
	st, bus := newMemStore(), eventbus.New()
	r := New(Options{Store: st, Bus: bus, Endpoints: testEndpoints, BaseTools: webTools(st), RunTimeout: time.Minute, MaxTurns: 1})
	done := make(chan bool)
	go func() { done <- waitFinished(t, bus) }()
	time.Sleep(10 * time.Millisecond)
	if _, err := r.Start(context.Background(), StartRequest{Endpoint: "mock", Model: "mock-researcher", Prompt: "固态电池进展"}); err != nil {
		t.Fatal(err)
	}
	<-done
	r.Shutdown(5 * time.Second)
	res := st.finished["run-1"]
	if res.Status != core.RunExhausted || !strings.Contains(res.FinalText, "回合用完前的最终答案") {
		t.Fatalf("an exhausted solo run should still carry an answer: %+v", res)
	}
}

// A leader that runs out of turns before writing the report gets a last
// chance to submit it, so the team's work is not thrown away.
func TestLeaderOutOfTurnsStillReports(t *testing.T) {
	st, bus := newMemStore(), eventbus.New()
	r := New(Options{Store: st, Bus: bus, Endpoints: testEndpoints, BaseTools: webTools(st), RunTimeout: time.Minute, MaxTurns: 1})
	done := make(chan bool)
	go func() { done <- waitFinished(t, bus) }()
	time.Sleep(10 * time.Millisecond)
	if _, err := r.Start(context.Background(), StartRequest{Prompt: "固态电池进展", Team: testTeam(2)}); err != nil {
		t.Fatal(err)
	}
	<-done
	r.Shutdown(5 * time.Second)
	res := st.finished["run-1"]
	if res.Status != core.RunSucceeded || st.report == nil {
		t.Fatalf("a leader out of turns should still hand in its report: %+v", res)
	}
	var sawLastChance bool
	for _, ev := range st.events {
		if ev.Type == core.EvLLMCompleted && ev.AgentID == "leader" {
			var p core.LLMCompletedPayload
			_ = json.Unmarshal(ev.Payload, &p)
			if strings.Contains(p.Text, "立刻整理") {
				sawLastChance = true
			}
		}
	}
	if !sawLastChance {
		t.Error("the report should come from the last-chance turns")
	}
}
