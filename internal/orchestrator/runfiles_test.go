package orchestrator

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/eventbus"
	"github.com/minbx/collegent/internal/store"
	"github.com/minbx/collegent/internal/tools"
)

func TestCommanderSharesRunFiles(t *testing.T) {
	cs, m := setupChat(t)
	ctx := context.Background()
	run, err := cs.CreateRun(ctx, store.NewRun{Kind: "team", TeamName: "开发组", Prompt: "做个小游戏", ProjectID: "p1"})
	if err != nil {
		t.Fatal(err)
	}
	project := run.ProjectID // whatever the test store assigns
	m.r.files = &fakeSandbox{files: map[string]string{
		run.ID + "/nas/index.html":      "<html>game</html>",
		run.ID + "/nas/js/app.js":       "console.log(1)",
		run.ID + "/member-1/scratch.py": "print(1)",
		"other-run/nas/secret.txt":      "nope",
	}}
	st := &chatState{project: project}
	byName := map[string]tools.Tool{}
	for _, tl := range m.fileTools(st) {
		byName[tl.Spec().Name] = tl
	}
	call := func(name string, in any) (string, error) {
		raw, _ := json.Marshal(in)
		return byName[name].Call(ctx, tools.Env{}, raw)
	}

	out, err := call("list_run_files", map[string]any{"run_id": run.ID})
	if err != nil || !strings.Contains(out, "nas/index.html") || !strings.Contains(out, "agents/member-1/scratch.py") || strings.Contains(out, "secret") {
		t.Fatalf("list: %v %s", err, out)
	}
	out, err = call("read_run_file", map[string]any{"run_id": run.ID, "path": "/nas/index.html"})
	if err != nil || out != "<html>game</html>" {
		t.Fatalf("read: %v %q", err, out)
	}

	// No paths: the whole shared folder, nothing from members' own computers.
	out, err = call("share_files", map[string]any{"run_id": run.ID, "note": "打开 index.html"})
	if err != nil {
		t.Fatal(err)
	}
	var sf SharedFiles
	if err := json.Unmarshal([]byte(out), &sf); err != nil || !sf.Shared || len(sf.Files) != 2 || sf.Files[0].Path != "nas/index.html" || sf.Note != "打开 index.html" {
		t.Fatalf("share all: %v %+v", err, sf)
	}
	// A folder and a file, by path.
	out, _ = call("share_files", map[string]any{"run_id": run.ID, "paths": []string{"nas/js", "agents/member-1/scratch.py"}})
	_ = json.Unmarshal([]byte(out), &sf)
	if len(sf.Files) != 2 || sf.Files[0].Path != "agents/member-1/scratch.py" || sf.Files[1].Path != "nas/js/app.js" {
		t.Fatalf("share picked: %+v", sf.Files)
	}
	if _, err := call("share_files", map[string]any{"run_id": run.ID, "paths": []string{"nas/missing.txt"}}); err == nil {
		t.Fatal("a missing path should be an error")
	}
	// Another project's run is out of reach.
	if _, err := m.fileTools(&chatState{project: project + "-other"})[0].Call(ctx, tools.Env{}, json.RawMessage(`{"run_id":"`+run.ID+`"}`)); err == nil {
		t.Fatal("a run of another project should not be listed")
	}
}

// A team asked to carry on gets the earlier run's files and is told what
// that run did.
func TestStartRunContinuesFromEarlierRun(t *testing.T) {
	team := *testTeam(2)
	cs := newChatStore(team)
	sb := &fakeSandbox{}
	r := New(onSandbox(Options{Store: cs, Bus: eventbus.New(), Endpoints: testEndpoints, Tools: sandboxSource{webTools(cs.memStore)}, RunTimeout: time.Minute}, sb))
	t.Cleanup(func() { r.Shutdown(5 * time.Second) })
	m := NewChatManager(r, cs, mockCommander)
	cs.addConv("cc")
	ctx := context.Background()

	prev, _ := cs.CreateRun(ctx, store.NewRun{Kind: core.RunTeam, TeamName: team.Name, Prompt: "做一个网页小游戏"})
	_ = cs.FinishRun(ctx, prev.ID, core.RunFinishedPayload{Status: core.RunExhausted, Error: "leader reached its turn limit without submitting a report"})
	sb.files = map[string]string{prev.ID + "/nas/index.html": "<html>v2</html>", prev.ID + "/member-1/scratch.txt": "mine"}
	r.files = sb

	out, err := m.startRun(ctx, "cc", m.state("cc"), startRunInput{
		Teams: []string{team.Name}, Prompt: "修一下遮挡排序", Title: "修复遮挡", RequestedByUser: true, Acceptance: []string{"遮挡排序正确"}, AcceptanceFromUser: true, ContinueFrom: prev.ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, `"continued_from"`) {
		t.Fatalf("result: %s", out)
	}
	var next core.Run
	waitFor(t, "the new run", func() bool {
		cs.cmu.Lock()
		defer cs.cmu.Unlock()
		for id, n := range cs.created {
			if id != prev.ID && strings.Contains(n.Prompt, "修一下遮挡排序") {
				next = core.Run{ID: id, Prompt: n.Prompt}
				return true
			}
		}
		return false
	})
	for _, want := range []string{"接着上一次做", "/nas/index.html", "turn limit", "本次任务"} {
		if !strings.Contains(next.Prompt, want) {
			t.Errorf("the task should mention %q:\n%s", want, next.Prompt)
		}
	}
	sb.mu.Lock()
	got := sb.files[next.ID+"/nas/index.html"]
	_, leaked := sb.files[next.ID+"/member-1/scratch.txt"]
	sb.mu.Unlock()
	if got != "<html>v2</html>" || leaked {
		t.Fatalf("the NAS should be carried over (and only it): %v", sb.files)
	}

	// Several teams, or a run still going: refused.
	if _, err := m.startRun(ctx, "cc", m.state("cc"), startRunInput{Teams: []string{team.Name}, Mode: "collab", Prompt: "x", Title: "x", RequestedByUser: true, Acceptance: []string{"x"}, AcceptanceFromUser: true, ContinueFrom: prev.ID}); err == nil {
		t.Error("continue_from with a mode should be refused")
	}
}
