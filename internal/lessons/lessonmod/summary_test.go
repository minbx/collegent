package lessonmod

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/module/moduletest"
	"github.com/minbx/collegent/internal/store"
)

// summaryFakeStore is a Store whose knowledge-base ability is exactly the
// mission-end upsert.
type summaryFakeStore struct {
	Store
	src       store.MissionSummarySource
	runs      []store.MissionSummaryRun
	loadErr   error
	upsertErr error
	rows      map[string]store.KBRecord
	upserts   []store.MissionSummaryInput
}

func newSummaryFakeStore() *summaryFakeStore {
	return &summaryFakeStore{rows: map[string]store.KBRecord{}}
}

func (f *summaryFakeStore) LoadMissionSummarySource(_ context.Context, _ string) (store.MissionSummarySource, []store.MissionSummaryRun, error) {
	if f.loadErr != nil {
		return store.MissionSummarySource{}, nil, f.loadErr
	}
	return f.src, f.runs, nil
}

func (f *summaryFakeStore) UpsertMissionSummary(_ context.Context, in store.MissionSummaryInput) (store.KBRecord, bool, error) {
	if f.upsertErr != nil {
		return store.KBRecord{}, false, f.upsertErr
	}
	f.upserts = append(f.upserts, in)
	if rec, ok := f.rows[in.DedupeKey]; ok {
		rec.Title, rec.Body, rec.TokenCount = in.Title, in.Body, in.TokenCount
		f.rows[in.DedupeKey] = rec
		return rec, false, nil
	}
	rec := store.KBRecord{
		ID: "kb-entry-1", Ref: "kb_0123456789abcdef0123456789abcdef",
		Scope: store.KBScopeProject, Kind: store.KBKindSummary,
		ProjectID: in.ProjectID, MissionID: in.MissionID, Title: in.Title, Body: in.Body,
		TokenCount: in.TokenCount, Status: store.KBStatusActive, Searchable: true, DedupeKey: in.DedupeKey,
	}
	f.rows[in.DedupeKey] = rec
	return rec, true, nil
}

// LoadLessonSource: the lesson the summary starts finds nothing to work on.
func (f *summaryFakeStore) LoadLessonSource(context.Context, string) (store.LessonSource, error) {
	return store.LessonSource{}, store.ErrNotFound
}

func newSummaryRunner(f *summaryFakeStore) *Module {
	m := New(f, slog.New(slog.NewTextHandler(io.Discard, nil)))
	m.Bind(&moduletest.Host{})
	return m
}

func mustReport(t *testing.T, rep core.TeamReport) []byte {
	t.Helper()
	raw, err := json.Marshal(rep)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestMissionEndSummaryIsIdempotentAndUpdates(t *testing.T) {
	f := newSummaryFakeStore()
	f.src = store.MissionSummarySource{MissionID: "mission-1", ProjectID: "project-1", Title: "调研 A 与 B 的差异", Mode: "normal"}
	f.runs = []store.MissionSummaryRun{
		{RunID: "run-1", TeamName: "甲队", Status: "succeeded", Report: mustReport(t, core.TeamReport{
			Summary:       "A 更快",
			Findings:      []core.Finding{{Text: "基准测试里 A 领先 20%"}},
			OpenQuestions: []string{"B 在长尾场景是否更稳？"},
		})},
		{RunID: "run-2", TeamName: "乙队", Status: "succeeded", FinalText: "没有结构化报告，但结论是 C 更省成本"},
	}
	r := newSummaryRunner(f)
	r.MissionEnded(context.Background(), "mission-1")

	if len(f.rows) != 1 {
		t.Fatalf("first trigger wrote %d rows, want 1", len(f.rows))
	}
	rec := f.rows[missionSummaryDedupeKey("mission-1")]
	if rec.Scope != store.KBScopeProject || rec.Kind != store.KBKindSummary {
		t.Fatalf("scope/kind = %s/%s, want project/summary", rec.Scope, rec.Kind)
	}
	for _, want := range []string{"A 更快", "甲队", "乙队", "长尾", "C 更省成本", "关键发现", "未决问题"} {
		if !strings.Contains(rec.Body, want) {
			t.Fatalf("body lacks %q:\n%s", want, rec.Body)
		}
	}
	if len(f.upserts) != 1 || f.upserts[0].TokenCount <= 0 {
		t.Fatalf("upsert 1 = %+v", f.upserts)
	}

	// The same mission fires again with a corrected report: one row, new body.
	f.runs[0].Report = mustReport(t, core.TeamReport{Summary: "复核后：A 只领先 10%"})
	r.MissionEnded(context.Background(), "mission-1")
	if len(f.rows) != 1 {
		t.Fatalf("second trigger left %d rows, want 1", len(f.rows))
	}
	rec = f.rows[missionSummaryDedupeKey("mission-1")]
	if !strings.Contains(rec.Body, "只领先 10%") || strings.Contains(rec.Body, "A 更快") {
		t.Fatalf("second trigger did not update the body:\n%s", rec.Body)
	}
	if len(f.upserts) != 2 || f.upserts[0].DedupeKey != f.upserts[1].DedupeKey {
		t.Fatalf("upserts = %d, dedupe keys %q vs %q", len(f.upserts), f.upserts[0].DedupeKey, f.upserts[1].DedupeKey)
	}
}

func TestMissionEndSummaryWithoutReportDoesNotPanic(t *testing.T) {
	f := newSummaryFakeStore()
	f.src = store.MissionSummarySource{MissionID: "mission-2", ProjectID: "project-2", Title: "一次没有报告的任务"}
	f.runs = []store.MissionSummaryRun{{RunID: "run-9", TeamName: "丙队", Status: "failed", Error: "timeout"}}
	r := newSummaryRunner(f)
	r.MissionEnded(context.Background(), "mission-2")
	if len(f.rows) != 1 {
		t.Fatalf("rows = %d, want 1", len(f.rows))
	}
	rec := f.rows[missionSummaryDedupeKey("mission-2")]
	if !strings.Contains(rec.Body, "没有留下报告") {
		t.Fatalf("body should say the run left no report:\n%s", rec.Body)
	}

	// A mission with no runs at all has nothing to roll up: no entry, no panic.
	empty := newSummaryFakeStore()
	empty.src = store.MissionSummarySource{MissionID: "mission-3", ProjectID: "project-3", Title: "空任务"}
	re := newSummaryRunner(empty)
	re.MissionEnded(context.Background(), "mission-3")
	if len(empty.rows) != 0 {
		t.Fatalf("empty mission wrote %d rows, want 0", len(empty.rows))
	}
}

func TestMissionEndSummaryFailuresAreSwallowed(t *testing.T) {
	f := newSummaryFakeStore()
	f.loadErr = errors.New("database down")
	r := newSummaryRunner(f)
	r.MissionEnded(context.Background(), "mission-4") // must not panic, must not block

	f2 := newSummaryFakeStore()
	f2.src = store.MissionSummarySource{MissionID: "mission-5", ProjectID: "project-5", Title: "写失败"}
	f2.runs = []store.MissionSummaryRun{{RunID: "run-5", Status: "succeeded", FinalText: "结论 X"}}
	f2.upsertErr = errors.New("unique violation")
	newSummaryRunner(f2).MissionEnded(context.Background(), "mission-5")

	if len(f.upserts) != 0 || len(f2.upserts) != 0 {
		t.Fatalf("failed writes must not be recorded: %d / %d", len(f.upserts), len(f2.upserts))
	}
}

// TestMissionEndSummaryRecordsCommanderInterventions covers the section the
// Commander's own actions add to the mission summary: present and time-ordered
// when the mission was steered / answered, absent (behaviour unchanged) when it
// was not, and still one row when the hook fires twice.
func TestMissionEndSummaryRecordsCommanderInterventions(t *testing.T) {
	f := newSummaryFakeStore()
	f.src = store.MissionSummarySource{
		MissionID: "mission-6", ProjectID: "project-6", Title: "中途被改过方向的任务",
		Interventions: []store.MissionSummaryIntervention{
			// Deliberately out of order: the section must sort by time, not by input order.
			{TS: time.Date(2026, 11, 16, 8, 41, 29, 0, time.Local), Kind: "message", RunID: "run-6",
				Text: "【主智能体调整要求】方向调整（用户明确要求）：改成只查" + strings.Repeat("长", 600)},
			{TS: time.Date(2026, 11, 15, 23, 54, 12, 0, time.Local), Kind: "answer", RunID: "run-6",
				Text: "【主智能体答复请示 q33717】按 A 做，不写任何数据。"},
		},
	}
	f.runs = []store.MissionSummaryRun{{RunID: "run-6", TeamName: "甲队", Status: "succeeded",
		Report: mustReport(t, core.TeamReport{Summary: "结论 Y"})}}
	r := newSummaryRunner(f)
	r.MissionEnded(context.Background(), "mission-6")
	if len(f.rows) != 1 {
		t.Fatalf("rows = %d, want 1", len(f.rows))
	}
	body := f.rows[missionSummaryDedupeKey("mission-6")].Body
	// The steer text already starts with "方向调整", so the label is not repeated;
	// the answer keeps its request number as the label.
	for _, want := range []string{"## 主智能体的介入", " 方向调整（用户明确要求）：改成只查", "答复请示 q33717：按 A 做，不写任何数据。"} {
		if !strings.Contains(body, want) {
			t.Fatalf("body lacks %q:\n%s", want, body)
		}
	}
	// Time order: the answer (23:54 the day before) precedes the steer (08:41).
	if i, j := strings.Index(body, "答复请示 q33717"), strings.Index(body, "方向调整（用户明确要求）"); i < 0 || j < 0 || i > j {
		t.Fatalf("interventions are not in time order (answer at %d, steer at %d):\n%s", i, j, body)
	}
	// One instruction is clipped to 500 runes.
	if strings.Contains(body, strings.Repeat("长", 501)) {
		t.Fatalf("an intervention was not clipped to 500 runes")
	}
	// The ordinary report sections are still there.
	if !strings.Contains(body, "## 结论") || !strings.Contains(body, "结论 Y") {
		t.Fatalf("the report sections got lost:\n%s", body)
	}

	// Firing again updates the same row: idempotency is not broken.
	r.MissionEnded(context.Background(), "mission-6")
	if len(f.rows) != 1 {
		t.Fatalf("second trigger left %d rows, want 1", len(f.rows))
	}
	if len(f.upserts) != 2 || f.upserts[0].DedupeKey != f.upserts[1].DedupeKey {
		t.Fatalf("upserts = %d", len(f.upserts))
	}

	// No interventions: no section at all, everything else unchanged.
	g := newSummaryFakeStore()
	g.src = store.MissionSummarySource{MissionID: "mission-7", ProjectID: "project-7", Title: "没被改过方向的任务"}
	g.runs = []store.MissionSummaryRun{{RunID: "run-7", Status: "succeeded", FinalText: "结论 Z"}}
	newSummaryRunner(g).MissionEnded(context.Background(), "mission-7")
	if len(g.rows) != 1 {
		t.Fatalf("rows = %d, want 1", len(g.rows))
	}
	plain := g.rows[missionSummaryDedupeKey("mission-7")].Body
	if strings.Contains(plain, "主智能体的介入") {
		t.Fatalf("a mission without interventions must not get the section:\n%s", plain)
	}
	if !strings.Contains(plain, "## 结论") || !strings.Contains(plain, "结论 Z") {
		t.Fatalf("plain summary changed:\n%s", plain)
	}
}
