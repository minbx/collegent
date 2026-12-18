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
	r.files = &fakeSandbox{files: map[string]string{"run-l/nas/report.md": "# 报告"}}
	fr := newFakeRemote()
	fr.files = map[string]string{"nas/out.log": "ok"}
	r.remote = fr
	rs := &runState{id: "run-l", r: r, sandboxOn: true, remote: fr.comps,
		kit: toolcfg.Kit{Snapshot: &core.ToolSnapshot{}, Downloader: &tools.Downloader{}, Budget: tools.NewBudget(0)}}

	names := func(agent string) []string {
		var out []string
		for _, tl := range r.remoteTools(rs, agent) {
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
	var read tools.Tool
	for _, tl := range r.remoteTools(rs, "leader") {
		if tl.Spec().Name == "remote_read_file" {
			read = tl
		}
	}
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
	notes := toolNotes(prompts.Leader, false, true, newFakeRemote().comps)
	if !strings.Contains(notes, "remote_run") || !strings.Contains(notes, "和队员有一样的权限") || !strings.Contains(notes, "gpu") {
		t.Fatalf("the leader's notes do not name the remote computers: %q", notes)
	}
	if toolNotes(prompts.Leader, false, true, nil) != toolNotes(prompts.Leader, false, true, []core.RemoteComputer{}) {
		t.Fatal("no computers must add nothing")
	}
}
