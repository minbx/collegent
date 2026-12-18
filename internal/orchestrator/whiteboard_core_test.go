package orchestrator

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/eventbus"
)

func whiteboardRun(t *testing.T, fields []string) (*teamRun, *memStore) {
	t.Helper()
	st := newMemStore()
	r := newTestRunner(st, eventbus.New())
	r.files = &fakeSandbox{files: map[string]string{"run-w/nas/ir/report.pdf": "x"}}
	rs := &runState{id: "run-w", r: r, mission: core.Mission{NoteFields: fields}}
	tr := &teamRun{rs: rs, leader: seat{info: core.TeamAgent{ID: "leader", Name: "队长"}}, notes: map[string]core.Note{}, byName: map[string]*member{}}
	tr.cmds.add(cmdRecord{ID: "c7", Command: "pdftotext report.pdf -"})
	tr.cmds.add(cmdRecord{ID: "c8", Command: "curl -sf https://example.com/ir", Exit: 22})
	return tr, st
}

func lastNote(st *memStore) core.Note {
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.notes[len(st.notes)-1]
}

// Evidence of any recorded kind is checked and stored by kind; a reference
// the platform does not know is refused, and a failed command is accepted
// (a failure is an observation) with a warning.
func TestNoteEvidenceKinds(t *testing.T) {
	tr, st := whiteboardRun(t, nil)
	ctx := context.Background()
	if _, err := tr.addNote(ctx, "m1", noteAddInput{Content: "年报写着营业收入 314 亿日元", Evidence: []string{"c7", "/nas/ir/report.pdf"}}, false); err != nil {
		t.Fatal(err)
	}
	n := lastNote(st)
	if !slices.Equal(n.Commands, []string{"c7"}) || !slices.Equal(n.Files, []string{"/nas/ir/report.pdf"}) {
		t.Fatalf("commands %v files %v", n.Commands, n.Files)
	}
	if _, err := tr.addNote(ctx, "m1", noteAddInput{Content: "x", Evidence: []string{"c99"}}, false); err == nil || !strings.Contains(err.Error(), "c99") {
		t.Fatalf("an unknown command must be refused: %v", err)
	}
	if _, err := tr.addNote(ctx, "m1", noteAddInput{Content: "x", Evidence: []string{"/nas/none.txt"}}, false); err == nil {
		t.Fatal("a missing NAS file must be refused")
	}
	msg, err := tr.addNote(ctx, "m1", noteAddInput{Content: "IR 页面打不开", Evidence: []string{"c8"}}, false)
	if err != nil || !strings.Contains(msg, "c8") {
		t.Fatalf("a failed command is an observation, with a warning: %q %v", msg, err)
	}
	msg, _ = tr.addNote(ctx, "m1", noteAddInput{Content: "据说总部在大阪"}, false)
	if !strings.Contains(msg, "核实（无证据）") {
		t.Fatalf("a clue without evidence is told it will not count: %q", msg)
	}
}

// Tags are free; fields must be the mission's; a task without fields takes none.
func TestNoteTagsAndFields(t *testing.T) {
	tr, st := whiteboardRun(t, []string{"主体", "来源类别"})
	ctx := context.Background()
	if _, err := tr.addNote(ctx, "m1", noteAddInput{Content: "法人番号 …", Tags: []string{"#登记", "登记", " 财务 "},
		Fields: map[string]string{"主体": "さくらインターネット", "来源类别": "官方登记"}}, false); err != nil {
		t.Fatal(err)
	}
	n := lastNote(st)
	if !slices.Equal(n.Tags, []string{"登记", "财务"}) || n.Fields["主体"] != "さくらインターネット" {
		t.Fatalf("tags %v fields %v", n.Tags, n.Fields)
	}
	if _, err := tr.addNote(ctx, "m1", noteAddInput{Content: "x", Fields: map[string]string{"主机": "a"}}, false); err == nil || !strings.Contains(err.Error(), "主体") {
		t.Fatalf("an unknown field is refused, naming the task's fields: %v", err)
	}
	plain, _ := whiteboardRun(t, nil)
	if _, err := plain.addNote(ctx, "m1", noteAddInput{Content: "x", Fields: map[string]string{"主体": "a"}}, false); err == nil {
		t.Fatal("a task without note fields takes none")
	}
	out := tr.noteListTool()
	_ = out
	tr.mu.Lock()
	v := tr.noteView(n)
	tr.mu.Unlock()
	if v["checked_evidence"] != false || v["fields"] == nil {
		t.Fatalf("view %v", v)
	}
}

// answers takes a question; open questions nobody answered go into the
// report; a replaced note is marked, not removed.
func TestQuestionsAnswersAndSupersedes(t *testing.T) {
	tr, st := whiteboardRun(t, nil)
	ctx := context.Background()
	add := func(in noteAddInput) {
		t.Helper()
		if _, err := tr.addNote(ctx, "m1", in, false); err != nil {
			t.Fatal(err)
		}
	}
	add(noteAddInput{Kind: "question", Content: "最新财年是哪一年？"})                          // n1
	add(noteAddInput{Kind: "question", Content: "有没有行政处分？"})                           // n2
	add(noteAddInput{Content: "2025 年 3 月期", Evidence: []string{"c7"}, Answers: "n1"}) // n3
	if _, err := tr.addNote(ctx, "m1", noteAddInput{Content: "x", Answers: "n3"}, false); err == nil {
		t.Fatal("answers takes a question note")
	}
	add(noteAddInput{Content: "更正：2026 年 3 月期", Evidence: []string{"c7"}, Supersedes: "n3", Answers: "n1"}) // n4
	if _, err := tr.addNote(ctx, "m1", noteAddInput{Content: "x", Supersedes: "n3"}, false); err == nil {
		t.Fatal("a note already replaced cannot be replaced again")
	}
	st.mu.Lock()
	var n3 core.Note
	for _, n := range st.notes {
		if n.Ref == "n3" {
			n3 = n
		}
	}
	st.mu.Unlock()
	if n3.SupersededBy == "" {
		t.Fatalf("n3 must be marked as replaced: %+v", n3)
	}
	tr.mu.Lock()
	open := tr.openQuestions()
	tr.mu.Unlock()
	if len(open) != 1 || !strings.HasPrefix(open[0], "n2：") {
		t.Fatalf("only n2 is still open: %v", open)
	}
}

// Leaders post decisions only.
func TestLeaderPostsDecisions(t *testing.T) {
	tr, st := whiteboardRun(t, nil)
	ctx := context.Background()
	if _, err := tr.addNote(ctx, "leader", noteAddInput{Content: "只用官方来源；媒体报道只作线索"}, true); err != nil {
		t.Fatal(err)
	}
	if k := lastNote(st).Kind; k != core.NoteDecision {
		t.Fatalf("a leader's note defaults to a decision, got %s", k)
	}
	if _, err := tr.addNote(ctx, "leader", noteAddInput{Kind: "clue", Content: "x"}, true); err == nil {
		t.Fatal("a leader cannot post clues")
	}
}
