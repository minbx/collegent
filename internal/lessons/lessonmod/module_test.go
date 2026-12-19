package lessonmod

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/module/moduletest"
	"github.com/minbx/collegent/internal/store"
)

// routeStore answers what the routes ask; a draft goes nowhere.
type routeStore struct {
	Store
	stale     int
	commander core.CommanderModel
	drafts    []string // theme|user|refs
	missions  map[string]store.LessonSource
	reviewed  bool // the lesson a person already reviewed
	deleted   []string
}

func (f *routeStore) FailStaleSkillDrafts(context.Context, time.Duration) (int64, error) {
	f.stale++
	return 1, nil
}
func (f *routeStore) GetSetting(_ context.Context, key string, v any) error {
	if key != "commander" || f.commander.Model == "" {
		return store.ErrNotFound
	}
	*(v.(*core.CommanderModel)) = f.commander
	return nil
}
func (f *routeStore) ListReviewedLessons(context.Context, int) ([]store.KBSearchCandidate, error) {
	return []store.KBSearchCandidate{{Ref: kbRefOf('1'), Title: "统一加锁顺序", Body: "死锁 加锁顺序", Topics: []string{"CWE-411"}}}, nil
}
func (f *routeStore) CreateSkillDraft(_ context.Context, theme, user string, refs []string) (store.Skill, error) {
	f.drafts = append(f.drafts, theme+"|"+user+"|"+strings.Join(refs, ","))
	return store.Skill{ID: "s1", Theme: theme, Status: "drafting"}, nil
}
func (f *routeStore) GetSkill(_ context.Context, id string) (store.Skill, error) {
	if id == "imported" {
		return store.Skill{ID: id, Origin: "imported"}, nil
	}
	return store.Skill{}, store.ErrNotFound
}
func (f *routeStore) StartSkillRedraft(_ context.Context, id string) (store.Skill, error) {
	return store.Skill{}, store.ErrSkillState
}
func (f *routeStore) LoadSkillLessons(context.Context, string) ([]store.SkillLesson, error) {
	return nil, nil // the background draft then fails quietly
}
func (f *routeStore) FailSkillDraft(context.Context, string, string, json.RawMessage) error {
	return nil
}
func (f *routeStore) LoadLessonSource(_ context.Context, id string) (store.LessonSource, error) {
	src, ok := f.missions[id]
	if !ok {
		return store.LessonSource{}, store.ErrNotFound
	}
	return src, nil
}
func (f *routeStore) DeleteUnreviewedLesson(_ context.Context, id string) error {
	if f.reviewed {
		return store.ErrLessonReviewed
	}
	f.deleted = append(f.deleted, id)
	return nil
}

func TestStartEndsStaleDrafts(t *testing.T) {
	f := &routeStore{}
	New(f, nil).Start(context.Background())
	if f.stale != 1 {
		t.Fatal("a server that stopped mid-draft leaves no draft running")
	}
}

func TestRoutes(t *testing.T) {
	f := &routeStore{missions: map[string]store.LessonSource{
		"running": {MissionID: "running", Runs: []store.LessonRun{{RunID: "r"}}},
		"empty":   {MissionID: "empty", FinishedAt: time.Now()},
		"done":    {MissionID: "done", FinishedAt: time.Now(), Runs: []store.LessonRun{{RunID: "r"}}},
	}}
	m := New(f, nil)
	m.Bind(&moduletest.Host{AskErr: context.Canceled})
	mux := http.NewServeMux()
	m.Routes(mux, moduletest.HTTP{})
	do := func(method, path, body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader(body)))
		return w
	}
	if w := do("GET", "/api/skills/candidates?q=加锁顺序", ""); w.Code != 200 || !strings.Contains(w.Body.String(), kbRefOf('1')) {
		t.Fatalf("candidates: %d %s", w.Code, w.Body)
	}
	// No Commander model yet: drafting says so.
	body := `{"theme":"并发加锁","lesson_refs":["` + kbRefOf('1') + `"]}`
	if w := do("POST", "/api/skills", body); w.Code != 400 || !strings.Contains(w.Body.String(), "no model yet") {
		t.Fatalf("draft without a model: %d %s", w.Code, w.Body)
	}
	f.commander = core.CommanderModel{Endpoint: "e", Model: "m"}
	if w := do("POST", "/api/skills", `{"theme":" ","lesson_refs":["x"]}`); w.Code != 400 || !strings.Contains(w.Body.String(), "topic is empty") {
		t.Fatalf("empty theme: %d %s", w.Code, w.Body)
	}
	if w := do("POST", "/api/skills", body); w.Code != 202 || len(f.drafts) != 1 || f.drafts[0] != "并发加锁|u1|"+kbRefOf('1') {
		t.Fatalf("draft: %d %v", w.Code, f.drafts)
	}
	if w := do("POST", "/api/skills/imported/redraft", ""); w.Code != 400 {
		t.Fatalf("redraft an imported skill: %d", w.Code)
	}
	if w := do("POST", "/api/skills/s9/redraft", ""); w.Code != 409 {
		t.Fatalf("redraft in the wrong state: %d", w.Code)
	}
	for _, c := range []struct {
		id   string
		code int
	}{{"nope", 404}, {"running", 400}, {"empty", 400}, {"done", 202}} {
		if w := do("POST", "/api/missions/"+c.id+"/lesson", ""); w.Code != c.code {
			t.Fatalf("rewrite %s: %d %s", c.id, w.Code, w.Body)
		}
	}
	if len(f.deleted) != 1 || f.deleted[0] != "done" {
		t.Fatalf("the old lesson goes first: %v", f.deleted)
	}
	f.reviewed = true
	if w := do("POST", "/api/missions/done/lesson", ""); w.Code != 409 {
		t.Fatalf("a reviewed lesson stays: %d", w.Code)
	}
}
