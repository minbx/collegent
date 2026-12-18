package orchestrator

import (
	"context"
	"strings"
	"testing"

	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/eventbus"
)

// Milestone evidence: a note counts when it rests on something the platform
// checked — a command this run ran, a file on the team NAS, a web source, or
// (for an inference) a note that does. A leader's review alone no longer
// makes a note evidence: before notes could cite commands and files, a
// verified note counted on the leader's word, and 53 clues with no evidence
// at all counted that way on the test copy.
func TestMilestoneEvidenceRules(t *testing.T) {
	const title = "m1 store 层最小查询 + dbgen + go build ./... 退出码 0 + go vet"
	type step struct {
		note   noteAddInput
		review string // status the leader then sets on this note ("" = none)
	}
	cases := []struct {
		name     string
		steps    []step
		evidence []string // evidence_note_ids passed to report_progress
		want     bool
	}{
		{
			name:     "note citing a command this run ran is evidence",
			steps:    []step{{note: noteAddInput{Content: "go build ./... 退出码 0", Evidence: []string{"c5"}, MilestoneID: "m1"}}},
			evidence: []string{"n1"},
			want:     true,
		},
		{
			name:  "note with a NAS file, tagged with the milestone, counts unnamed",
			steps: []step{{note: noteAddInput{Content: "测试日志全部 PASS", Evidence: []string{"/nas/logs/test.log"}, MilestoneID: "m1"}}},
			want:  true,
		},
		{
			name:     "verified note without evidence is not evidence",
			steps:    []step{{note: noteAddInput{Content: "internal/store/kb.go 356 行；go build ./... 退出码 0", MilestoneID: "m1"}, review: "verified"}},
			evidence: []string{"n1"},
			want:     false,
		},
		{
			name: "inference built on a note with evidence counts",
			steps: []step{
				{note: noteAddInput{Content: "go build ./... 退出码 0", Evidence: []string{"c5"}}},
				{note: noteAddInput{Kind: "inference", Content: "store 层可以编译", BasedOn: []string{"n1"}, MilestoneID: "m1"}},
			},
			evidence: []string{"n2"},
			want:     true,
		},
		{
			name: "a replaced note is not evidence",
			steps: []step{
				{note: noteAddInput{Content: "go build ./... 退出码 0", Evidence: []string{"c5"}, MilestoneID: "m1"}},
				{note: noteAddInput{Content: "更正：构建其实没跑完", Supersedes: "n1", MilestoneID: "m1"}},
			},
			evidence: []string{"n1"},
			want:     false,
		},
		{
			name:     "a rejected note is not evidence",
			steps:    []step{{note: noteAddInput{Content: "go build ./... 退出码 0", Evidence: []string{"c5"}, MilestoneID: "m1"}, review: "rejected"}},
			evidence: []string{"n1"},
			want:     false,
		},
		{
			name:  "note about another milestone is not evidence",
			steps: []step{{note: noteAddInput{Content: "配色与截图：主色改成蓝色", Evidence: []string{"c5"}, MilestoneID: "m2"}}},
			want:  false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			st := newMemStore()
			r := newTestRunner(st, eventbus.New())
			r.files = &fakeSandbox{files: map[string]string{"run-x/nas/logs/test.log": "PASS"}}
			rs := &runState{id: "run-x", r: r}
			tr := &teamRun{rs: rs, leader: seat{info: core.TeamAgent{ID: "leader", Name: "队长"}}, notes: map[string]core.Note{}, byName: map[string]*member{}}
			tr.cmds.add(cmdRecord{ID: "c5", Command: "go build ./..."})
			ctx := context.Background()
			if _, err := tr.plan(ctx, planInput{Milestones: []string{title, "m2 配色与截图"}}); err != nil {
				t.Fatal(err)
			}
			for i, s := range tc.steps {
				if _, err := tr.addNote(ctx, "member-1", s.note, false); err != nil {
					t.Fatalf("note %d: %v", i+1, err)
				}
				if s.review != "" {
					if _, err := tr.review(ctx, noteReviewInput{Note: "n" + string(rune('1'+i)), Status: s.review}); err != nil {
						t.Fatal(err)
					}
				}
			}
			msg, err := tr.progress(ctx, progressInput{MilestoneID: "m1", Status: "done", EvidenceNoteIDs: tc.evidence})
			if err != nil {
				t.Fatal(err)
			}
			m := st.milestones["m1"]
			if !m.Claimed {
				t.Fatalf("milestone should be claimed: %+v", m)
			}
			if m.Evidenced != tc.want {
				t.Fatalf("evidenced=%v want %v (msg %q, milestone %+v)", m.Evidenced, tc.want, msg, m)
			}
			if !tc.want && !strings.Contains(msg, "不计入") {
				t.Fatalf("message should say it does not count: %q", msg)
			}
		})
	}
}
