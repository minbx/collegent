package orchestrator

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/eventbus"
	"github.com/minbx/collegent/internal/prompts"
	"github.com/minbx/collegent/internal/toolcfg"
	"github.com/minbx/collegent/internal/tools"
)

// A leader has the same tools on the team's remote computers as a member
// (11-30: the user lifted the read-only limit), and its first use brings the
// team NAS over like a member's.
func TestLeaderRemoteToolsFull(t *testing.T) {
	r := New(Options{Store: newMemStore(), Bus: eventbus.New(), Endpoints: testEndpoints})
	fs := &fakeSandbox{files: map[string]string{"run-l/nas/report.md": "# 报告"}}
	withSandbox(r, fs)
	r.files = fs
	fr := newFakeRemote()
	fr.files = map[string]string{"nas/out.log": "ok"}
	withRemote(r, fr)
	rs := &runState{id: "run-l", r: r, sandboxOn: true,
		kit: toolcfg.Kit{Snapshot: &core.ToolSnapshot{}, Downloader: &tools.Downloader{}, Budget: tools.NewBudget(0)}}

	names := func(agent string) []string {
		var out []string
		for _, tl := range remoteToolsOf(r, rs, fr, agent) {
			out = append(out, tl.Spec().Name)
		}
		slices.Sort(out)
		return out
	}
	leader, member := names("leader"), names("member-1")
	if !slices.Equal(leader, member) {
		t.Fatalf("leader %v, member %v", leader, member)
	}
	for _, want := range []string{"remote_run", "remote_write_file", "remote_download", "remote_read_file"} {
		if !slices.Contains(leader, want) {
			t.Fatalf("leader lacks %s: %v", want, leader)
		}
	}
	read := toolNamed(t, remoteToolsOf(r, rs, fr, "leader"), "remote_read_file")
	in, _ := json.Marshal(map[string]string{"path": "nas/out.log"})
	if _, err := read.Call(context.Background(), tools.Env{RunID: "run-l", AgentID: "leader"}, in); err != nil {
		t.Fatal(err)
	}
	if fr.seeds == nil {
		t.Fatal("the leader's first use did not bring the team NAS over")
	}
}

// The leader's prompt says what it may now do, and names the computers.
func TestLeaderPromptResearchAndRemote(t *testing.T) {
	if strings.Contains(prompts.Builtin(prompts.Leader), "不能搜索或阅读网页") {
		t.Fatal("the leader is still told it cannot search or read the web")
	}
	r := newTestRunner(newMemStore(), eventbus.New())
	fr := newFakeRemote()
	withRemote(r, fr)
	rs := &runState{r: r, id: "run-n"}
	remoteToolsOf(r, rs, fr, "leader") // authorizes the team, loads the run
	own := map[string]string{"notes": toolNotes(prompts.Leader)}
	notes := r.arrangeLines(moduleSeat(rs, prompts.Leader, idSeat("leader")), own)
	if !strings.Contains(notes, "remote_run") || !strings.Contains(notes, "和队员有一样的权限") || !strings.Contains(notes, "gpu") {
		t.Fatalf("the leader's notes do not name the remote computers: %q", notes)
	}
	other := &runState{r: r, id: "run-o", teamID: "team-without"}
	r.loadModules(context.Background(), other)
	if got := r.arrangeLines(moduleSeat(other, prompts.Leader, idSeat("leader")), own); got != own["notes"] {
		t.Fatalf("no computers must add nothing: %q", got)
	}
}
