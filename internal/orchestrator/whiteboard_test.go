package orchestrator

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/eventbus"
	"github.com/minbx/collegent/internal/tools"
)

func runTeam(t *testing.T, r *Runner, bus *eventbus.Bus, prompt string, mission *core.Mission) core.Run {
	t.Helper()
	done := make(chan bool)
	go func() { done <- waitFinished(t, bus) }()
	time.Sleep(10 * time.Millisecond)
	run, err := r.Start(context.Background(), StartRequest{Prompt: prompt, Team: testTeam(2), Mission: mission})
	if err != nil {
		t.Fatal(err)
	}
	<-done
	time.Sleep(20 * time.Millisecond) // finish() marks the mission after publishing run.finished
	return run
}

func TestWhiteboardMemosAndMissionCompletion(t *testing.T) {
	st, bus := newMemStore(), eventbus.New()
	r := newTestRunner(st, bus)
	run := runTeam(t, r, bus, "固态电池进展", nil)

	notes, _ := st.ListRunNotes(context.Background(), run.ID)
	if len(notes) != 2 || notes[0].Ref == notes[1].Ref || !strings.HasPrefix(notes[0].Ref, "n") {
		t.Fatalf("notes need distinct short refs: %+v", notes)
	}
	verified := 0
	for _, n := range notes {
		if n.Kind != core.NoteClue {
			t.Errorf("default kind should be clue: %+v", n)
		}
		if n.Status == core.NoteVerified && n.ReviewedBy == "leader" {
			verified++
		}
	}
	if verified != 1 {
		t.Errorf("the mock leader reviews one note: %+v", notes)
	}
	if !strings.Contains(strings.Join(st.types("leader"), " "), string(core.EvNoteReviewed)) {
		t.Error("note.reviewed event missing")
	}
	if len(st.memos) != 2 || st.memos[0].AgentID == st.memos[1].AgentID {
		t.Errorf("each member writes one private memo: %+v", st.memos)
	}
	// Milestone evidence was given as refs and stored as note IDs.
	for _, m := range st.milestones {
		for _, id := range m.EvidenceNoteIDs {
			if !strings.HasPrefix(id, "note-") {
				t.Errorf("evidence must be stored as note IDs: %+v", m)
			}
		}
	}
	if ms := st.mission(run.MissionID); ms.FinishedAt == nil || ms.Kind != string(core.RunTeam) {
		t.Fatalf("a standalone run's mission finishes with it: %+v", ms)
	}
}

func TestMemosArePrivateAndKBCanBeOff(t *testing.T) {
	st := newMemStore()
	r := newTestRunner(st, eventbus.New())
	rs := &runState{id: "run-x", r: r, mission: core.Mission{UseKB: false}}
	call := func(ts []tools.Tool, name, in string) string {
		for _, tl := range ts {
			if tl.Spec().Name == name {
				out, err := tl.Call(context.Background(), tools.Env{}, json.RawMessage(in))
				if err != nil {
					t.Fatal(err)
				}
				return out
			}
		}
		t.Fatalf("tool %s missing", name)
		return ""
	}
	a, b := r.ownTools(rs, "member-1"), r.ownTools(rs, "member-2")
	call(a, "memo_write", `{"content":"我怀疑来源 3 是转载"}`)
	if out := call(b, "memo_read", `{}`); strings.Contains(out, "转载") {
		t.Fatalf("member-2 read member-1's memo: %s", out)
	}
	if out := call(a, "memo_read", `{}`); !strings.Contains(out, "转载") {
		t.Fatalf("member-1 cannot read its own memo: %s", out)
	}
	for _, tl := range a {
		if tl.Spec().Name == "kb_search" {
			t.Fatal("kb_search must be absent when the mission turns the knowledge base off")
		}
	}
}

func TestAgentsDoNotSeeAuthors(t *testing.T) {
	t.Parallel()
	tr := &teamRun{notes: map[string]core.Note{"note-1": {ID: "note-1", Ref: "n1", Author: "member-1", Kind: core.NoteClue, Content: "x", Status: core.NoteOpen}}}
	v := tr.noteView(tr.notes["note-1"])
	if _, ok := v["author"]; ok {
		t.Fatalf("whiteboard items must not name their author to agents: %v", v)
	}
}
