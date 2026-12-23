package kbmod

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/minbx/collegent/internal/module"
	"github.com/minbx/collegent/internal/module/moduletest"
	"github.com/minbx/collegent/internal/prompts"
	"github.com/minbx/collegent/internal/store"
)

func names(m *Module, s module.Seat) string {
	var out []string
	for _, t := range m.Tools(context.Background(), s) {
		out = append(out, t.Spec().Name)
	}
	return strings.Join(out, " ")
}

// Who gets the knowledge base, and as whom it reads.
func TestSeats(t *testing.T) {
	f := &kbFake{}
	m := newKBTestModule(f)
	off := &moduletest.Run{RunID: "run-1", Project: "p"}
	on := &moduletest.Run{RunID: "run-1", Team: "team-1", Project: "p", KB: true}
	for _, c := range []struct {
		seat module.Seat
		want string
	}{
		{module.Seat{Role: prompts.Member, AgentID: "member-1", Run: off}, ""},
		{module.Seat{Role: prompts.Member, AgentID: "member-1", Run: on}, "kb_search kb_read"},
		{module.Seat{Role: prompts.Researcher, AgentID: "researcher", Run: on}, "kb_search kb_read"},
		{module.Seat{Role: prompts.Auditor, AgentID: "auditor", Run: on}, ""},
		{module.Seat{Role: prompts.Commander, AgentID: "commander", Run: off}, "kb_search kb_read"},
	} {
		if got := names(m, c.seat); got != c.want {
			t.Errorf("%s (kb %v): %q, want %q", c.seat.Role, c.seat.Run.KnowledgeBase(), got, c.want)
		}
	}
	for role, want := range map[prompts.Role]store.Principal{
		prompts.Leader:     {RunID: "run-1", TeamID: "team-1", AgentID: "leader", Role: "leader"},
		prompts.Member:     {RunID: "run-1", TeamID: "team-1", AgentID: "leader", Role: "member"},
		prompts.Researcher: {RunID: "run-1", TeamID: "team-1", AgentID: "leader", Role: "solo"},
		prompts.Commander:  {IsCommander: true},
	} {
		ts := m.Tools(context.Background(), module.Seat{Role: role, AgentID: "leader", Run: on})
		callKBTool(t, ts[0], `{"query":"x"}`)
		if f.principal != want || f.project != "p" {
			t.Errorf("%s searches as %+v in %q", role, f.principal, f.project)
		}
	}

	if m.PromptLine(module.Seat{Role: prompts.Member, Run: off}) != "" || m.PromptLine(module.Seat{Role: prompts.Commander, Run: on}) != "" ||
		!strings.Contains(m.PromptLine(module.Seat{Role: prompts.Leader, Run: on}), "kb_search") {
		t.Error("the line is for agents of a mission that allows it")
	}
	if m.PreviewLine(prompts.Commander) != "" || m.PreviewLine(prompts.Member) == "" {
		t.Error("preview")
	}
}

// Files of earlier teams come with the search; only the Commander learns
// which team wrote them.
func TestSearchFindsArchivedFiles(t *testing.T) {
	m := New(&kbFake{}, nil)
	m.Bind(&moduletest.Host{Archive: []module.ArchivedFile{{Run: "r0", Path: "/nas/save.go", Excerpt: "func save", Mission: "存档", Team: "红队"}}})
	for _, c := range []struct {
		who  caller
		team string
	}{{fileCaller("run-1", prompts.Leader), ""}, {fileCaller("run-1", prompts.Researcher), ""}, {kbTestCommander("p"), "红队"}} {
		var out kbSearchOutput
		_ = json.Unmarshal([]byte(callKBTool(t, m.kbSearchTool(c.who), `{"query":"存档"}`)), &out)
		if len(out.Files) != 1 || out.Files[0] != (kbFileHit{Ref: "r0:/nas/save.go", Path: "/nas/save.go", Mission: "存档", Team: c.team, Excerpt: "func save"}) ||
			!strings.Contains(out.FilesNote, c.who.files) || out.Note != "" {
			t.Errorf("reveal %v: %+v", c.who.reveal, out)
		}
	}
}

func fileCaller(run string, r prompts.Role) caller {
	c := kbTestMember(run, "team-1", "p")
	c.role, c.files = seatRole(r), fileUse(r)
	return c
}

// Members do not get other teams' files, not even by searching.
func TestMembersFindNoFiles(t *testing.T) {
	m := New(&kbFake{}, nil)
	m.Bind(&moduletest.Host{Archive: []module.ArchivedFile{{Run: "r0", Path: "/nas/save.go"}}})
	ts := m.Tools(context.Background(), module.Seat{Role: prompts.Member, AgentID: "member-1", Run: &moduletest.Run{RunID: "run-1", Project: "p", KB: true}})
	if out := callKBTool(t, ts[0], `{"query":"save"}`); strings.Contains(out, "save.go") {
		t.Fatalf("a member's search: %s", out)
	}
}
