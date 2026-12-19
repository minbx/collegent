package orchestrator

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/minbx/collegent/internal/config"
	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/eventbus"
	"github.com/minbx/collegent/internal/provider"
	"github.com/minbx/collegent/internal/store"
)

// lessonFake is the lesson hook's slice of the store, in memory.
type lessonFake struct {
	Store
	src     store.LessonSource
	prior   []store.KBSearchCandidate
	written []store.NewKBEntry
	sources []string
	events  []core.Event
	tagged  []string // "mission|topics|phrasings"

}

func (f *lessonFake) LoadLessonSource(context.Context, string) (store.LessonSource, error) {
	return f.src, nil
}

func (f *lessonFake) ListKBSearchCandidates(_ context.Context, _ string, kinds []store.KBKind, _ store.Principal, _ int) ([]store.KBSearchCandidate, error) {
	if len(kinds) != 1 || kinds[0] != store.KBKindLesson {
		return nil, nil
	}
	return f.prior, nil
}

func (f *lessonFake) InsertEntry(_ context.Context, in store.NewKBEntry) (store.KBRecord, bool, error) {
	f.written = append(f.written, in)
	return store.KBRecord{Ref: kbRefOf('9'), Kind: in.Kind}, true, nil
}

func (f *lessonFake) TagMissionSummary(_ context.Context, missionID string, topics, phrasings []string) error {
	f.tagged = append(f.tagged, missionID+"|"+strings.Join(topics, ",")+"|"+strings.Join(phrasings, ";"))
	return nil
}

func (f *lessonFake) AddLessonSources(_ context.Context, entryID, missionID string, runIDs []string) error {
	f.sources = append(f.sources, "mission:"+missionID)
	for _, id := range runIDs {
		f.sources = append(f.sources, "run:"+id)
	}
	return nil
}

func (f *lessonFake) AppendEvent(_ context.Context, e *core.Event) error {
	f.events = append(f.events, *e)
	return nil
}

// replySession answers once with fixed text and keeps what it was given.
type replySession struct {
	reply  string
	system string
	input  string
}

func (s *replySession) AddUserText(t string)                    { s.input += t }
func (s *replySession) AddToolResults([]provider.ToolResult)    {}
func (s *replySession) History() json.RawMessage                { return nil }
func (s *replySession) Restore(json.RawMessage) error           { return nil }
func (s *replySession) AddUserContent(string, []provider.Image) {}
func (s *replySession) AddAssistant(string, []core.ToolCall)    {}
func (s *replySession) Next(context.Context, func(provider.Delta)) (*provider.Turn, error) {
	return &provider.Turn{Stop: core.StopEndTurn, Text: s.reply}, nil
}

func lessonToolEv(id, parent int64, typ core.EventType, payload any) store.LessonToolEvent {
	raw, _ := json.Marshal(payload)
	return store.LessonToolEvent{ID: id, ParentID: parent, Type: string(typ), AgentID: "member-1", Payload: raw}
}

// A run that first failed and then fixed a deadlock, with one criterion met.
func lessonSource() store.LessonSource {
	rep, _ := json.Marshal(core.TeamReport{
		Summary:  "按 slot 升序加锁后，并发存档压测不再死锁",
		Criteria: []core.CriterionResult{{Text: "并发压测 0 次死锁", Status: core.CriterionMet}},
	})
	return store.LessonSource{
		MissionID: "m-1", ProjectID: "p-game", Title: "存档并发死锁",
		Runs: []store.LessonRun{{
			RunID: "run-1", TeamName: "数据库组", Status: "succeeded", Endpoint: "mock", Model: "mock-researcher",
			Prompt: "多个玩家同时存档偶尔死锁", Report: rep,
			Notes: []store.LessonNote{{Ref: "n1", Kind: "clue", Status: "accepted", Content: "两条代码路径加锁顺序相反"}},
			Tools: []store.LessonToolEvent{
				lessonToolEv(10, 0, core.EvToolCalled, core.ToolCalledPayload{Name: "sandbox_run", Input: json.RawMessage(`{"command":"python3 stress.py --old"}`)}),
				lessonToolEv(11, 10, core.EvToolResult, core.ToolResultPayload{Name: "sandbox_run", Content: `{"exit_code":1,"stderr":"deadlock detected"}`}),
				lessonToolEv(12, 0, core.EvToolCalled, core.ToolCalledPayload{Name: "sandbox_run", Input: json.RawMessage(`{"command":"python3 stress.py --ordered"}`)}),
				lessonToolEv(13, 12, core.EvToolResult, core.ToolResultPayload{Name: "sandbox_run", Content: `{"exit_code":0,"stdout":"0 deadlocks"}`}),
			},
		}},
	}
}

func TestLessonDigestListsTheRecordWithCitableIDs(t *testing.T) {
	digest, ev := buildLessonDigest(lessonSource(), nil)
	for _, want := range []string{"c11 [退出码 1]", "python3 stress.py --old", "c13 [退出码 0]", "验收#1 [met]", "两条代码路径加锁顺序相反"} {
		if !strings.Contains(digest, want) {
			t.Fatalf("digest lacks %q:\n%s", want, digest)
		}
	}
	if ev["c13"].text != "c13（退出码 0）" || ev["c11"].text != "c11（退出码 1）" || ev["验收#1"].text != "验收#1（met）" {
		t.Fatalf("evidence table = %+v", ev)
	}
}

// The platform looks citations up and says what the record shows; it does not
// judge the conclusion (a reproduction that works exits 1).
func TestCheckLessonLooksUpTheRecord(t *testing.T) {
	_, ev := buildLessonDigest(lessonSource(), nil)
	c := checkLesson(lessonDraft{Evidence: []string{"命令 c11 报 deadlock", "c13", "验收#1", "c999", "c13"}}, ev)
	if strings.Join(c.Cited, ",") != "c11,c13,验收#1" || strings.Join(c.Unknown, ",") != "c999" {
		t.Fatalf("check = %+v", c)
	}
	if strings.Join(c.Records, "；") != "c11（退出码 1）；c13（退出码 0）；验收#1（met）" {
		t.Fatalf("records = %v", c.Records)
	}
}

func TestParseLessonReplyInsideAFence(t *testing.T) {
	r, err := parseLessonReply("好的：\n```json\n{\"lessons\":[{\"title\":\"统一加锁顺序\",\"essence\":\"x\"}],\"skip_reason\":\"\"}\n```")
	if err != nil || len(r.Lessons) != 1 || r.Lessons[0].Title != "统一加锁顺序" {
		t.Fatalf("got %+v, %v", r, err)
	}
	if _, err := parseLessonReply("没有可写的"); err == nil {
		t.Fatal("a reply without JSON must be an error")
	}
}

// The whole hook: the model sees the record and an earlier lesson, and the
// stored entry carries the other phrasings (so another domain's words can
// find it) and the platform's verdict on each lesson.
func TestWriteMissionLessonEndToEnd(t *testing.T) {
	f := &lessonFake{src: lessonSource(), prior: []store.KBSearchCandidate{{
		Ref: kbRefOf('7'), Title: "教训：按固定顺序锁库存行", Kind: store.KBKindLesson, Scope: store.KBScopeProject,
		Body: "存档 死锁 加锁顺序 inventory", ProjectID: "p-shop", ProjectName: "超市系统", MissionID: "m-0", CreatedAt: time.Now(),
	}}}
	sess := &replySession{reply: `{"lessons":[
		{"title":"统一加锁顺序消除存档死锁","essence":"两个事务以相反的顺序锁同一组记录","mechanism":"先锁 players 行，再按 slot 升序 SELECT … FOR UPDATE",
		 "outcome":"worked","evidence":["c13","验收#1","c404"],"domain_terms":["存档死锁"],"topics":["CWE-411","cwe-557","not-a-topic"],
		 "other_phrasings":["优惠券重复核销时锁冲突","两个订单同时扣库存卡死","deadlock when two requests update the same rows"],
		 "relation":"与 ` + kbRefOf('7') + ` 是同一个模式"},
		{"title":"","essence":""}],"skip_reason":"",
		"summary_topics":["CWE-411","nope"],"summary_phrasings":["两个人同时改同一行","两个人同时改同一行","orders stuck on row locks"]}`}
	r := New(Options{Store: f, Bus: eventbus.New(), Endpoints: testEndpoints, RunTimeout: time.Minute,
		Sessions: func(_ config.Endpoint, c provider.SessionConfig) (provider.Session, error) {
			sess.system = c.System
			return sess, nil
		}})
	defer r.Shutdown(5 * time.Second)

	r.writeMissionLesson(context.Background(), "m-1")

	if !strings.Contains(sess.input, "c13 [退出码 0]") || !strings.Contains(sess.input, "教训：按固定顺序锁库存行") || !strings.Contains(sess.input, "超市系统") {
		t.Fatalf("the model did not get the record and the earlier lesson:\n%s", sess.input)
	}
	if len(f.written) != 1 {
		t.Fatalf("want one entry, got %d", len(f.written))
	}
	e := f.written[0]
	if strings.Join(e.Topics, ",") != "CWE-411,CWE-557" {
		t.Fatalf("topics = %v", e.Topics)
	}
	if !strings.Contains(sess.input, "CWE-411 资源加锁问题 / Resource Locking Problems") {
		t.Fatal("the model did not get the topic list")
	}
	if e.Kind != store.KBKindLesson || e.Scope != store.KBScopeProject || e.ProjectID != "p-game" || !e.Searchable || e.DedupeKey != "lesson:m-1" {
		t.Fatalf("entry = %+v", e)
	}
	for _, want := range []string{"问题本质：两个事务以相反的顺序锁同一组记录", "优惠券重复核销时锁冲突",
		"依据（平台记下的实际结果）：c13（退出码 0）；验收#1（met）", "记录里没有的编号，已删去：c404",
		"主题：CWE-411 资源加锁问题（Resource Locking Problems）；CWE-557 并发问题（Concurrency Issues）"} {
		if !strings.Contains(e.Body, want) {
			t.Fatalf("body lacks %q:\n%s", want, e.Body)
		}
	}
	if strings.Join(f.sources, ",") != "mission:m-1,run:run-1" {
		t.Fatalf("sources = %v", f.sources)
	}
	if strings.Contains(e.Body, "## 2.") {
		t.Fatalf("the empty second lesson must be dropped:\n%s", e.Body)
	}
	if len(f.tagged) != 1 || f.tagged[0] != "m-1|CWE-411|两个人同时改同一行;orders stuck on row locks" {
		t.Fatalf("summary tags = %v", f.tagged)
	}
	if len(f.events) != 1 || f.events[0].Type != core.EvKBLesson {
		t.Fatalf("events = %+v", f.events)
	}
	var p lessonEventPayload
	_ = json.Unmarshal(f.events[0].Payload, &p)
	if p.Lessons != 1 || p.Cited != 1 || p.Ref == "" {
		t.Fatalf("event payload = %+v", p)
	}
}

// Nothing worth keeping: no entry, and the reason is recorded.
func TestWriteMissionLessonSkips(t *testing.T) {
	f := &lessonFake{src: lessonSource()}
	sess := &replySession{reply: `{"lessons":[],"skip_reason":"只是资料汇总","summary_topics":[],"summary_phrasings":["查竞品价格"]}`}
	r := New(Options{Store: f, Bus: eventbus.New(), Endpoints: testEndpoints, RunTimeout: time.Minute,
		Sessions: func(config.Endpoint, provider.SessionConfig) (provider.Session, error) { return sess, nil }})
	defer r.Shutdown(5 * time.Second)
	r.writeMissionLesson(context.Background(), "m-1")
	if len(f.written) != 0 {
		t.Fatalf("nothing should be written: %+v", f.written)
	}
	var p lessonEventPayload
	if len(f.events) == 1 {
		_ = json.Unmarshal(f.events[0].Payload, &p)
	}
	if p.Skipped != "只是资料汇总" {
		t.Fatalf("skip not recorded: %+v", f.events)
	}
	// No lesson, but the summary is still tagged.
	if len(f.tagged) != 1 || f.tagged[0] != "m-1||查竞品价格" || !p.SummaryTagged {
		t.Fatalf("summary tags without a lesson = %v (event %+v)", f.tagged, p)
	}
}
