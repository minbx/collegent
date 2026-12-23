package kbmod

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/minbx/collegent/internal/module/moduletest"

	"github.com/minbx/collegent/internal/store"
	"github.com/minbx/collegent/internal/tools"
)

// kbFake implements the tools' part of the Store; the embedded nil Store
// stands in for the library page's, which these tests never call.
type kbFake struct {
	Store
	cands     []store.KBSearchCandidate
	kinds     []store.KBKind
	project   string
	principal store.Principal
	entries   map[string]store.KBRecord
	bySrc     map[string]store.KBRecord
	sources   map[string][]store.KBSourceRef
	deny      bool
}

func (f *kbFake) ListKBSearchCandidates(_ context.Context, project string, kinds []store.KBKind, principal store.Principal, _ int) ([]store.KBSearchCandidate, error) {
	f.kinds, f.project, f.principal = kinds, project, principal
	return f.cands, nil
}

func (f *kbFake) GetEntryByRef(_ context.Context, ref string) (store.KBRecord, error) {
	if e, ok := f.entries[ref]; ok {
		return e, nil
	}
	return store.KBRecord{}, store.ErrNotFound
}

func (f *kbFake) FindEntryBySourceRef(_ context.Context, ref string) (store.KBRecord, error) {
	if e, ok := f.bySrc[ref]; ok {
		return e, nil
	}
	return store.KBRecord{}, store.ErrNotFound
}

func (f *kbFake) CanReadKBEntry(context.Context, store.KBRecord, store.Principal) (bool, error) {
	return !f.deny, nil
}

func (f *kbFake) ListKBSources(_ context.Context, entryID string) ([]store.KBSourceRef, error) {
	return f.sources[entryID], nil
}

func (f *kbFake) LogKBAccess(context.Context, store.KBAccess) error { return nil }

// kbLogFake also keeps the access log.
type kbLogFake struct {
	*kbFake
	log []store.KBAccess
}

func (f *kbLogFake) LogKBAccess(_ context.Context, a store.KBAccess) error {
	f.log = append(f.log, a)
	return nil
}

func newKBTestModule(st Store) *Module {
	m := New(st, nil)
	m.Bind(&moduletest.Host{})
	return m
}

// kbTestCommander is the Commander of conversation conv-1.
func kbTestCommander(project string) caller {
	return kbCommanderOf("conv-1", project)
}

func kbCommanderOf(conv, project string) caller {
	return caller{run: &moduletest.Run{RunID: conv, Project: project}, agentID: "commander", project: func() string { return project }, reveal: true, files: "read_run_file"}
}

// kbTestMember is member-1 of a team run.
func kbTestMember(run, team, project string) caller {
	return caller{run: &moduletest.Run{RunID: run, Team: team, Project: project}, agentID: "member-1", role: "member", project: func() string { return project }}
}

// Every search and read is logged with what was found and read, so whether
// the knowledge base is used can be counted; a shared entry from another
// project is marked cross_project.
func TestKBAccessIsLogged(t *testing.T) {
	shared := store.KBSearchCandidate{
		Ref: kbRefOf('e'), Title: "任务收尾：订单模块：并发下单", Kind: store.KBKindSummary, Scope: store.KBScopeProject,
		Body: "并发下单偶发死锁", CreatedAt: time.Now(), ProjectID: "other", ProjectName: "超市系统", Shared: true,
	}
	f := &kbLogFake{kbFake: &kbFake{
		cands: []store.KBSearchCandidate{shared},
		entries: map[string]store.KBRecord{shared.Ref: {
			ID: "id-e", Ref: shared.Ref, Title: shared.Title, Kind: shared.Kind, Scope: shared.Scope,
			ProjectID: "other", Body: shared.Body, Status: store.KBStatusActive,
		}},
	}}
	r := newKBTestModule(f)
	agent := kbTestMember("run-1", "team-1", "p")

	callKBTool(t, r.kbSearchTool(agent), `{"query":"存档死锁","alternatives":["死锁"]}`)
	callKBTool(t, r.kbSearchTool(agent), `{"query":"排行榜"}`)
	callKBTool(t, r.kbReadTool(agent), `{"ref":"`+shared.Ref+`"}`)
	callKBTool(t, r.kbReadTool(kbTestCommander("p")), `{"ref":"`+kbRefOf('f')+`"}`)

	if len(f.log) != 4 {
		t.Fatalf("want 4 log rows, got %+v", f.log)
	}
	s := f.log[0]
	if s.Action != "search" || s.AsRole != "agent" || s.RunID != "run-1" || s.TeamID != "team-1" || s.AgentID != "member-1" ||
		s.ProjectID != "p" || s.Query != "存档死锁 | 死锁" || !reflect.DeepEqual(s.HitRefs, []string{shared.Ref}) || !s.CrossProject {
		t.Fatalf("search row = %+v", s)
	}
	if miss := f.log[1]; len(miss.HitRefs) != 0 || miss.CrossProject {
		t.Fatalf("a search that found nothing = %+v", miss)
	}
	if rd := f.log[2]; rd.Action != "read" || rd.Result != "ok" || rd.EntryRef != shared.Ref || !rd.CrossProject || rd.CrossScope {
		t.Fatalf("read row = %+v", rd)
	}
	if c := f.log[3]; c.AsRole != "commander" || c.ConversationID != "conv-1" || c.RunID != "" || c.Result != "tombstone" {
		t.Fatalf("commander tombstone row = %+v", c)
	}
}

func callKBTool(t *testing.T, tool tools.Tool, body string) string {
	t.Helper()
	out, err := tool.Call(context.Background(), tools.Env{}, json.RawMessage(body))
	if err != nil {
		t.Fatalf("%s: %v", tool.Spec().Name, err)
	}
	return out
}

func kbRefOf(b byte) string { return "kb_" + strings.Repeat(string(b), 32) }

func TestKBSearchDefaultKindsAndExplicitNote(t *testing.T) {
	f := &kbFake{cands: []store.KBSearchCandidate{{
		Ref: kbRefOf('a'), Title: "固态电池进展", Kind: store.KBKindSummary, Scope: store.KBScopeProject,
		Body: "丰田计划 2027 年量产全固态电池", CreatedAt: time.Now(),
	}}}
	r := newKBTestModule(f)
	tool := r.kbSearchTool(kbTestCommander("p"))

	if out := callKBTool(t, tool, `{"query":"电池"}`); !strings.Contains(out, "固态电池进展") {
		t.Fatalf("default search missed the summary: %s", out)
	}
	if len(f.kinds) != 3 || f.kinds[0] != store.KBKindLesson || f.kinds[1] != store.KBKindSummary || f.kinds[2] != store.KBKindProgress {
		t.Fatalf("default kinds = %v, want [lesson summary progress]", f.kinds)
	}
	callKBTool(t, tool, `{"query":"电池","kinds":["note"]}`)
	if len(f.kinds) != 1 || f.kinds[0] != store.KBKindNote {
		t.Fatalf("explicit kinds = %v, want [note]", f.kinds)
	}
	callKBTool(t, tool, `{"query":"电池","kinds":["note","note"]}`)
	if len(f.kinds) != 1 || f.kinds[0] != store.KBKindNote {
		t.Fatalf("duplicate kinds should be deduped: %v", f.kinds)
	}
}

// An entry written in other words is found through an alternative phrasing;
// a result from another, shared project says where it comes from.
func TestKBSearchAlternativesAndFromProject(t *testing.T) {
	f := &kbFake{cands: []store.KBSearchCandidate{{
		Ref: kbRefOf('c'), Title: "任务收尾：订单模块：并发下单", Kind: store.KBKindSummary, Scope: store.KBScopeProject,
		Body: "## 关键发现\n- 并发下单偶发死锁：改成按商品 ID 升序加锁。", CreatedAt: time.Now(),
		ProjectID: "other", ProjectName: "超市系统", Shared: true,
	}}}
	r := newKBTestModule(f)
	tool := r.kbSearchTool(kbTestCommander("p"))
	if out := callKBTool(t, tool, `{"query":"deadlock"}`); strings.Contains(out, "订单模块") {
		t.Fatalf("the English word alone should not match Chinese text: %s", out)
	}
	out := callKBTool(t, tool, `{"query":"deadlock","alternatives":["死锁","锁顺序"]}`)
	if !strings.Contains(out, "订单模块") || !strings.Contains(out, `"from_project": "超市系统"`) {
		t.Fatalf("an alternative should find it, marked as another project's: %s", out)
	}
}

// The caller's trusted identity, not a requested scope, grants global search.
// An unshared foreign entry found by the Commander still records its origin.
func TestKBSearchCommanderGlobalIdentityAndOrigin(t *testing.T) {
	entry := store.KBSearchCandidate{
		Ref: kbRefOf('d'), Title: "数据库死锁", Kind: store.KBKindNote, Scope: store.KBScopeAgent,
		Body: "数据库死锁按固定顺序加锁", ProjectID: "other", ProjectName: "平台自举", Shared: false,
	}
	f := &kbLogFake{kbFake: &kbFake{cands: []store.KBSearchCandidate{entry}}}
	r := newKBTestModule(f)
	tool := r.kbSearchTool(kbTestCommander("current"))
	out := callKBTool(t, tool, `{"query":"死锁","kinds":["note"]}`)
	if f.project != "current" || !f.principal.IsCommander || f.principal.BypassKBScope || f.principal.RunID != "" {
		t.Fatalf("commander identity = %+v, project=%q", f.principal, f.project)
	}
	var got kbSearchOutput
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Results) != 1 || got.Results[0].Ref != entry.Ref || got.Results[0].FromProject != entry.ProjectName {
		t.Fatalf("unshared foreign result = %s", out)
	}
	if len(f.log) != 1 || !f.log[0].CrossProject || f.log[0].AsRole != "commander" ||
		f.log[0].ProjectID != "current" || !reflect.DeepEqual(f.log[0].HitRefs, []string{entry.Ref}) {
		t.Fatalf("unshared cross-project search log = %+v", f.log)
	}
	if !strings.Contains(tool.Spec().Description, "all projects") || !strings.Contains(tool.Spec().Description, "unshared") {
		t.Fatalf("Commander description must explain global, unshared visibility: %s", tool.Spec().Description)
	}
	member := kbTestMember("run-1", "team-1", "current")
	memberTool := r.kbSearchTool(member)
	callKBTool(t, memberTool, `{"query":"死锁","scope":"commander"}`)
	if f.principal.IsCommander || f.principal.BypassKBScope || f.principal.RunID != "run-1" || f.principal.TeamID != "team-1" {
		t.Fatalf("scope input changed member identity: %+v", f.principal)
	}
	if strings.Contains(memberTool.Spec().Description, "all projects") || !strings.Contains(memberTool.Spec().Description, "shared") {
		t.Fatalf("member description must keep its narrower visibility: %s", memberTool.Spec().Description)
	}
}

// A lesson written in another domain's words is found through a shared
// topic, with no word in common; an unknown topic is named, not an error.
func TestKBSearchByTopic(t *testing.T) {
	f := &kbFake{cands: []store.KBSearchCandidate{{
		Ref: kbRefOf('t'), Title: "教训：一次性动作要在数据库层强制", Kind: store.KBKindLesson, Scope: store.KBScopeProject,
		Body: "## 1. 优惠券核销加唯一约束\n- 问题本质：同一份权益被并发请求重复兑现", CreatedAt: time.Now(),
		ProjectID: "shop", ProjectName: "超市系统", Shared: true, Topics: []string{"CWE-840", "CWE-557"},
	}}}
	r := newKBTestModule(f)
	tool := r.kbSearchTool(kbTestCommander("game"))
	if out := callKBTool(t, tool, `{"query":"道具被复制"}`); strings.Contains(out, "一次性动作") {
		t.Fatalf("no shared word and no topic: should not match: %s", out)
	}
	out := callKBTool(t, tool, `{"query":"道具被复制","topics":["cwe-840","CWE-12345"]}`)
	if !strings.Contains(out, "一次性动作") || !strings.Contains(out, "CWE-840 业务逻辑错误") {
		t.Fatalf("a shared topic should find it and show its topics: %s", out)
	}
	if !strings.Contains(out, "CWE-12345") {
		t.Fatalf("an unknown topic should be named in the note: %s", out)
	}
}

// A mission summary is found through the other phrasings in its meta.
func TestKBSearchMatchesSummaryPhrasings(t *testing.T) {
	f := &kbFake{cands: []store.KBSearchCandidate{{
		Ref: kbRefOf('s'), Title: "任务收尾：会员积分上线", Kind: store.KBKindSummary, Scope: store.KBScopeProject,
		Body: "## 结论\n- 积分批量写入改成分批提交", CreatedAt: time.Now(),
		Meta: json.RawMessage(`{"source":"mission_end_hook","other_phrasings":["夜里跑批把白天的单子卡住","nightly batch locks the tables"]}`),
	}}}
	r := newKBTestModule(f)
	tool := r.kbSearchTool(kbTestCommander("p"))
	if out := callKBTool(t, tool, `{"query":"夜里跑批"}`); !strings.Contains(out, "会员积分上线") {
		t.Fatalf("the summary's other phrasings should match: %s", out)
	}
}

func TestKBSearchResultHasNoBodyAndIsCapped(t *testing.T) {
	var cands []store.KBSearchCandidate
	for i := 0; i < 20; i++ {
		ref := "kb_" + strings.Repeat(string(rune('a'+i)), 32)
		cands = append(cands, store.KBSearchCandidate{
			Ref: ref, Title: "电池进展", Kind: store.KBKindSummary, Scope: store.KBScopeProject,
			Body: strings.Repeat("固态电池", 120), CreatedAt: time.Now(),
		})
	}
	f := &kbFake{cands: cands}
	r := newKBTestModule(f)
	out := callKBTool(t, r.kbSearchTool(kbTestCommander("p")), `{"query":"电池","limit":20}`)

	if len(out) > kbMaxBytes {
		t.Fatalf("response is %d bytes, want <= %d", len(out), kbMaxBytes)
	}
	if strings.Contains(out, `"body"`) || strings.Contains(out, `"content"`) {
		t.Fatalf("kb_search leaked a body/content field: %s", out)
	}
	typ := reflect.TypeOf(kbSearchHit{})
	for i := 0; i < typ.NumField(); i++ {
		switch strings.ToLower(typ.Field(i).Name) {
		case "body", "content":
			t.Fatalf("kbSearchHit must not have a %s field", typ.Field(i).Name)
		}
	}
	var got kbSearchOutput
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Results) == 0 {
		t.Fatal("expected hits")
	}
	for _, h := range got.Results {
		if utf8.RuneCountInString(h.Excerpt) > 200 {
			t.Fatalf("excerpt is %d runes, want <= 200", utf8.RuneCountInString(h.Excerpt))
		}
	}
}

func TestKBReadForbidden(t *testing.T) {
	ref := kbRefOf('b')
	f := &kbFake{
		entries: map[string]store.KBRecord{ref: {Ref: ref, Body: "绝密原文", Status: store.KBStatusActive}},
		deny:    true,
	}
	r := newKBTestModule(f)
	out := callKBTool(t, r.kbReadTool(kbTestCommander("p")), `{"ref":"`+ref+`"}`)
	var got kbReadOutput
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatal(err)
	}
	if got.Status != "forbidden" || got.Error != "forbidden" {
		t.Fatalf("want forbidden, got %s", out)
	}
	if strings.Contains(out, "绝密原文") {
		t.Fatalf("forbidden response leaked the body: %s", out)
	}
}

func TestKBReadTombstone(t *testing.T) {
	f := &kbFake{}
	r := newKBTestModule(f)
	out := callKBTool(t, r.kbReadTool(kbTestCommander("p")),
		`{"ref":"note:11111111-1111-1111-1111-111111111111"}`)
	var got kbReadOutput
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatal(err)
	}
	if got.Status != "tombstone" || got.Text != "" {
		t.Fatalf("missing ref must be a tombstone, got %s", out)
	}
	if got.Error != "" {
		t.Fatalf("tombstone must not be an error: %s", out)
	}
}

func TestKBReadTruncatesByRuneAndContinues(t *testing.T) {
	ref := kbRefOf('c')
	f := &kbFake{entries: map[string]store.KBRecord{ref: {
		ID: "id-1", Ref: ref, Title: "长文", Kind: store.KBKindNote, Scope: store.KBScopeTeam,
		Body: "0123456789", Status: store.KBStatusActive,
	}}}
	r := newKBTestModule(f)
	tool := r.kbReadTool(kbTestCommander("p"))

	out := callKBTool(t, tool, `{"ref":"`+ref+`","max_chars":4}`)
	var first kbReadOutput
	if err := json.Unmarshal([]byte(out), &first); err != nil {
		t.Fatal(err)
	}
	if first.Text != "0123" || !first.Truncated || first.NextOffset != 4 {
		t.Fatalf("first page = %+v", first)
	}
	out = callKBTool(t, tool, `{"ref":"`+ref+`","offset":8,"max_chars":4}`)
	var second kbReadOutput
	if err := json.Unmarshal([]byte(out), &second); err != nil {
		t.Fatal(err)
	}
	if second.Text != "89" || second.Truncated || second.NextOffset != 0 {
		t.Fatalf("second page = %+v", second)
	}
	// A zero max_chars takes the default 8000 and never errors.
	out = callKBTool(t, tool, `{"ref":"`+ref+`"}`)
	var all kbReadOutput
	if err := json.Unmarshal([]byte(out), &all); err != nil {
		t.Fatal(err)
	}
	if all.Text != "0123456789" || all.Truncated {
		t.Fatalf("default read = %+v", all)
	}
}

func TestKBReadBySourceRefAndExpectScope(t *testing.T) {
	src := "note:22222222-2222-2222-2222-222222222222"
	e := store.KBRecord{ID: "id-2", Ref: kbRefOf('d'), Title: "笔记", Kind: store.KBKindNote,
		Scope: store.KBScopeTeam, Body: "原文内容", Status: store.KBStatusActive}
	f := &kbFake{
		bySrc:   map[string]store.KBRecord{src: e},
		sources: map[string][]store.KBSourceRef{"id-2": {{Kind: "note", Ref: src, Live: true}}},
	}
	r := newKBTestModule(f)
	out := callKBTool(t, r.kbReadTool(kbTestCommander("p")), `{"ref":"`+src+`"}`)
	var got kbReadOutput
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatal(err)
	}
	if got.Text != "原文内容" || len(got.Sources) != 1 || !got.Sources[0].Live {
		t.Fatalf("source ref read = %s", out)
	}
	out = callKBTool(t, r.kbReadTool(kbTestCommander("p")), `{"ref":"`+src+`","expect_scope":"agent"}`)
	var denied kbReadOutput
	if err := json.Unmarshal([]byte(out), &denied); err != nil {
		t.Fatal(err)
	}
	if denied.Status != "forbidden" {
		t.Fatalf("expect_scope mismatch must be forbidden: %s", out)
	}
}
