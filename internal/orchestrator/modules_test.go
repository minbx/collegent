package orchestrator

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/eventbus"
	"github.com/minbx/collegent/internal/module"
	"github.com/minbx/collegent/internal/prompts"
	"github.com/minbx/collegent/internal/tools"
)

// probe is a module that uses every extension point and remembers what it
// was asked.
type probe struct {
	mu     sync.Mutex
	loaded []string // run IDs LoadRun saw
	seats  []module.Seat
	host   module.Host
	ended  []module.RunEnd // RunEnded, after the background work it started
	tasks  []string        // MissionEnded
}

func (p *probe) MissionEnded(_ context.Context, id string) {
	p.mu.Lock()
	p.tasks = append(p.tasks, id)
	p.mu.Unlock()
}

type probeKey struct{}

func (p *probe) ID() string { return "probe" }

func (p *probe) LoadRun(_ context.Context, r module.Run) {
	p.mu.Lock()
	p.loaded = append(p.loaded, r.ID())
	p.mu.Unlock()
	r.SetValue(probeKey{}, "loaded:"+r.TeamID())
}

func (p *probe) Tools(_ context.Context, s module.Seat) []tools.Tool {
	p.mu.Lock()
	p.seats = append(p.seats, s)
	p.mu.Unlock()
	return []tools.Tool{fakeTool{name: "probe_" + string(s.Role), fn: func(json.RawMessage) (string, error) { return "ok", nil }}}
}

func (p *probe) Bind(h module.Host) { p.host = h }

func (p *probe) RunEnded(_ context.Context, e module.RunEnd) {
	p.host.Background(func(context.Context) {
		p.mu.Lock()
		p.ended = append(p.ended, e)
		p.mu.Unlock()
	})
}

func (p *probe) PromptLine(s module.Seat) string {
	v, _ := s.Run.Value(probeKey{}).(string)
	return "\n- PROBE " + string(s.Role) + " " + v
}

func (p *probe) ToolTraits() []module.ToolTrait {
	return []module.ToolTrait{{Name: "probe_member", Group: "probe", Catalog: "试探工具", Risky: true, ReadOnly: false, Progress: "试探了一下", Audit: "用了试探工具"}}
}

func TestModulesJoinRunsAndTheirLayouts(t *testing.T) {
	st, bus, p := newMemStore(), eventbus.New(), &probe{}
	r := New(Options{Store: st, Bus: bus, Endpoints: testEndpoints, BaseTools: webTools(st), Modules: module.MustRegistry(p)})
	done := make(chan bool)
	go func() { done <- waitFinished(t, bus) }()
	time.Sleep(10 * time.Millisecond)
	if _, err := r.Start(context.Background(), StartRequest{Prompt: "q", Team: testTeam(1)}); err != nil {
		t.Fatal(err)
	}
	<-done
	r.Shutdown(5 * time.Second)

	// Shutdown waited for the work RunEnded left in the background.
	if want := []module.RunEnd{{RunID: "run-1", Team: true, Status: core.RunSucceeded}}; !slices.Equal(p.ended, want) {
		t.Fatalf("RunEnded: %+v", p.ended)
	}
	if len(p.tasks) != 1 || p.tasks[0] == "" {
		t.Fatalf("MissionEnded once, for the run's task: %v", p.tasks)
	}
	if p.host.Traits().Kind("sandbox_run") != module.KindCommand || !p.host.Traits().Risky("probe_member") {
		t.Error("the host's traits are the platform's and the modules'")
	}

	// At start, before the run is recorded: no ID yet.
	if len(p.loaded) != 1 || p.loaded[0] != "" {
		t.Fatalf("LoadRun once per run: %v", p.loaded)
	}
	roles := map[prompts.Role]bool{}
	for _, s := range p.seats {
		roles[s.Role] = true
		if s.Run.ID() != "run-1" || s.Run.TeamID() != "team-1" || s.Gate != nil {
			t.Errorf("seat %+v", s)
		}
	}
	if !roles[prompts.Member] || !roles[prompts.Leader] {
		t.Errorf("both the leader and the member were asked: %v", roles)
	}
	started := map[string]core.AgentStartedPayload{}
	for _, ev := range st.events {
		if ev.Type == core.EvAgentStarted {
			var a core.AgentStartedPayload
			_ = json.Unmarshal(ev.Payload, &a)
			started[a.Agent.ID] = a
		}
	}
	m := started["member-1"]
	// Where it stands among them is TestArrangeFollowsTheLayout's.
	if !slices.Contains(m.Tools, "probe_member") || !slices.Contains(started["leader"].Tools, "probe_leader") {
		t.Errorf("the module's tools: %v", m.Tools)
	}
	if !strings.Contains(m.System, "\n- PROBE member loaded:team-1") {
		t.Error("the prompt line, with what LoadRun kept, is in the member's system prompt")
	}

	// Traits reach the catalog, the restart policy, the progress snapshot and audits.
	if !slices.ContainsFunc(r.Catalog(), func(c core.ToolInfo) bool { return c.Name == "probe_member" && c.Description == "试探工具" }) {
		t.Error("catalog")
	}
	call, _ := json.Marshal(core.ToolCalledPayload{Name: "probe_member", CallID: "c1"})
	evs := []core.Event{{Type: core.EvToolCalled, AgentID: "member-1", Payload: call}}
	if got := riskyUnsure(map[string][]pendingOp{"member-1": pendingFrom(evs, "member-1", r.traits)}); len(got) != 1 {
		t.Errorf("a risky module tool without a result holds the run: %v", got)
	}
	if got := progressActions(evs, r.traits); len(got) != 1 || progressPhrase(got[0]) != "试探了一下" {
		t.Errorf("progress wording: %+v", got)
	}
	if got := p.host.Traits().Audit("probe_member"); got != "用了试探工具" {
		t.Errorf("audit reason: %q", got)
	}
}

func TestArrangeFollowsTheLayout(t *testing.T) {
	reg := module.MustRegistry(named("late"), named("mid"))
	layouts := map[prompts.Role][]string{prompts.Member: {"a", "mid", "b"}}
	var got []string
	arrange(reg, prompts.Member, layouts, map[string]string{"b": "B", "a": "A"},
		func(s string) { got = append(got, s) },
		func(m module.Module) { got = append(got, m.ID()) })
	if strings.Join(got, " ") != "A mid B late" {
		t.Errorf("layout order, then unnamed modules: %v", got)
	}
}

func TestTheCommanderGetsItsGate(t *testing.T) {
	p := &probe{}
	cs := newChatStore(*testTeam(1))
	r := New(Options{Store: cs, Bus: eventbus.New(), Endpoints: testEndpoints, BaseTools: webTools(cs.memStore), RunTimeout: time.Minute, Modules: module.MustRegistry(p)})
	t.Cleanup(func() { r.Shutdown(5 * time.Second) })
	m := NewChatManager(r, cs, mockCommander)
	cs.addConv("c")
	say(t, cs, m, "c", "你好")
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.seats) == 0 || p.seats[0].Role != prompts.Commander || p.seats[0].Gate == nil || p.seats[0].Run.ID() != "c" {
		t.Fatalf("the Commander's seat: %+v", p.seats)
	}
	if _, err := p.seats[0].Gate.FindTeam(context.Background(), "红队"); err != nil {
		t.Errorf("the gate finds teams: %v", err)
	}
	// An approved action that started runs links them on its card.
	p.seats[0].Gate.Started(module.Approval{ID: "ap-9", By: "u1"}, "run-7")
	var got core.ApprovalResolvedPayload
	for _, ev := range cs.events {
		if ev.Type == core.EvApprovalResolved {
			_ = json.Unmarshal(ev.Payload, &got)
		}
	}
	if got.ApprovalID != "ap-9" || !got.Approved || got.RunID != "run-7" || len(got.RunIDs) != 1 {
		t.Errorf("Started: %+v", got)
	}
}

func TestCatalogKeepsGroupsTogether(t *testing.T) {
	got := byGroup([]core.ToolInfo{{Name: "a", Group: "x"}, {Name: "b", Group: "y"}, {Name: "c", Group: "x"}, {Name: "d", Group: "z"}, {Name: "e", Group: "y"}})
	var names []string
	for _, g := range got {
		names = append(names, g.Name)
	}
	if strings.Join(names, " ") != "a c b e d" {
		t.Errorf("%v", names)
	}
}

type named string

func (n named) ID() string { return string(n) }

func TestParticipantByHandle(t *testing.T) {
	h := &hub{mission: core.Mission{Mode: core.ModeCollab}, teams: map[string]*teamRun{}, who: map[string]addr{}}
	h.teams["run-blue"] = &teamRun{rs: &runState{id: "run-blue", teamID: "t-blue", project: "p1"}}
	h.who["K7"] = addr{"run-blue", "leader"}
	run := runView{&runState{hub: h}}
	if p, err := run.Participant(context.Background(), "@k7"); err != nil || p != (module.Participant{ProjectID: "p1", TeamID: "t-blue"}) {
		t.Fatalf("%+v %v", p, err)
	}
	if _, err := run.Participant(context.Background(), "Z9"); err == nil || !strings.Contains(err.Error(), "没有代号 Z9") {
		t.Fatalf("unknown handle: %v", err)
	}
	if _, err := (runView{&runState{}}).Participant(context.Background(), "K7"); err != module.ErrNoMission {
		t.Fatalf("outside a mission: %v", err)
	}
}

func callTool(t *testing.T, ts []tools.Tool, name string, in any) (string, error) {
	t.Helper()
	for _, tl := range ts {
		if tl.Spec().Name == name {
			raw, _ := json.Marshal(in)
			return tl.Call(context.Background(), tools.Env{}, raw)
		}
	}
	t.Fatalf("no tool %s", name)
	return "", nil
}

func TestHostAskAndEmit(t *testing.T) {
	st, bus, log := newMemStore(), eventbus.New(), &sessionLog{}
	r := New(Options{Store: st, Bus: bus, Endpoints: testEndpoints, Sessions: log.open})
	defer r.Shutdown(5 * time.Second)
	h := hostView{r}
	a, err := h.Ask(context.Background(), module.Ask{Name: "教训整理", Endpoint: "mock", Model: "mock-researcher", MaxTokens: 8000, System: "系统", Input: "你好"})
	if err != nil || a.Text == "" {
		t.Fatalf("ask: %+v %v", a, err)
	}
	if c := log.all(); len(c) != 1 || c[0].System != "系统" || c[0].Model.MaxTokens != 8000 || c[0].Model.ID != "mock-researcher" {
		t.Fatalf("session: %+v", c)
	}
	if _, err := h.Ask(context.Background(), module.Ask{Name: "教训整理", Endpoint: "nowhere", Model: "m"}); err == nil || !strings.Contains(err.Error(), "教训整理") {
		t.Fatalf("an unknown endpoint: %v", err)
	}

	sub := bus.Subscribe("run-9")
	defer sub.Close()
	if err := h.Emit(context.Background(), core.Event{RunID: "run-9", Type: core.EvKBLesson, Payload: json.RawMessage(`{}`)}); err != nil {
		t.Fatal(err)
	}
	select {
	case ev := <-sub.C:
		if ev.Type != core.EvKBLesson {
			t.Fatalf("bus: %+v", ev)
		}
	case <-time.After(time.Second):
		t.Fatal("not on the bus")
	}
	if !slices.ContainsFunc(st.events, func(e core.Event) bool { return e.RunID == "run-9" && e.Type == core.EvKBLesson }) {
		t.Fatal("not in the record")
	}
}
