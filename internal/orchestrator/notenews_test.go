package orchestrator

import (
	"context"
	"strings"
	"testing"

	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/eventbus"
)

// A CTF member's flag sat on the whiteboard for 40 minutes, unsubmitted,
// because the leader only saw the board when it happened to read it.
func TestMembersNotesReachTheLeader(t *testing.T) {
	r := newTestRunner(newMemStore(), eventbus.New())
	rs := &runState{id: "run-1", r: r}
	tr := &teamRun{rs: rs, leader: seat{info: core.TeamAgent{ID: "leader"}}, notes: map[string]core.Note{}, byName: map[string]*member{}}
	ctx := context.Background()
	if _, err := tr.addNote(ctx, "member-1", noteAddInput{Content: "第 7 题 flag 在 birdwatching1290 的简介里"}, false); err != nil {
		t.Fatal(err)
	}
	if _, err := tr.addNote(ctx, "leader", noteAddInput{Kind: "decision", Content: "队长自己的决定：先做密码题，因为附件小，所以先出分"}, true); err != nil {
		t.Fatal(err)
	}
	if _, err := tr.addNote(ctx, "member-2", noteAddInput{Kind: "question", Content: "第 23 题的附件打不开"}, false); err != nil {
		t.Fatal(err)
	}
	news := tr.takeNoteNews()
	if !strings.Contains(news, "n1（线索）第 7 题 flag 在 birdwatching1290 的简介里") || !strings.Contains(news, "n3（疑点）第 23 题") {
		t.Fatalf("members' items: %q", news)
	}
	if strings.Contains(news, "队长自己") || strings.Contains(news, "member-") {
		t.Fatalf("not the leader's own items, and no authors: %q", news)
	}
	if again := tr.takeNoteNews(); again != "" {
		t.Fatalf("shown once: %q", again)
	}
}
