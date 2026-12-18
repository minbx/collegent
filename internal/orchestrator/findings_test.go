package orchestrator

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/eventbus"
)

// A finding cites what a criterion can cite, is checked the same way, and
// says how it is known; what does not hold up is marked on it, never dropped
// and never a reason to refuse the report.
func TestFindingsAreCheckedAndSayHowTheyAreKnown(t *testing.T) {
	st := eventMemStore{newMemStore()}
	r := New(Options{Store: st, Bus: eventbus.New(), Endpoints: testEndpoints})
	r.files = &fakeSandbox{files: map[string]string{"run-f/nas/out/a.md": "x"}}
	rs := &runState{id: "run-f", r: r}
	tr := &teamRun{rs: rs, leader: seat{info: core.TeamAgent{ID: "leader"}}, byName: map[string]*member{}, notes: map[string]core.Note{
		"note-1": {ID: "note-1", Ref: "n1", Kind: core.NoteClue},
		"note-2": {ID: "note-2", Ref: "n2", Kind: core.NoteInference},
	}}
	tr.cmds.add(cmdRecord{ID: "c5", Command: "go test ./..."})
	tr.cmds.add(cmdRecord{ID: "c6", Command: "solc a.sol", Exit: 1})
	st.sources["src-1"] = true
	ctx := context.Background()

	msg, err := tr.submit(ctx, reportInput{Summary: "x", Confidence: "medium",
		Findings: []findingInput{
			// 0: a failed command is evidence for "it does not build"
			{Text: "0.5.16 编译不了", Basis: "observed", Evidence: []string{"c6"}, Negative: true, Tried: "solc 0.5.16 编译一次"},
			// 1: one file there, one not
			{Text: "报告写好了", Basis: "observed", Evidence: []string{"/nas/out/a.md", "/nas/out/missing.md"}},
			// 2: seen, with nothing behind it
			{Text: "测试都过了", Basis: "observed"},
			// 3: seen, but only inferences behind it
			{Text: "接口不安全", Basis: "observed", NoteRefs: []string{"n2"}},
			// 4: an inference without its assumption
			{Text: "多半是缓存问题", Basis: "inferred", Evidence: []string{"n1"}},
			// 5: a "not found" without what was tried
			{Text: "没有公开联系方式", Basis: "inferred", Assumption: "官网是唯一渠道", Negative: true},
			// 6: no basis; a reference inside a sentence; an unknown ID
			{Text: "构建通过", Evidence: []string{"命令 c5 退出码 0", "ghost"}, SourceIDs: []string{"src-1"}},
		},
		NextSteps: []nextStepInput{
			{Option: "换 0.8 版本编译器重跑", Cost: "约 20 分钟", Recommended: true},
			{Option: "  "},
			{Option: "接受只有静态分析的结果", Cost: "没有动态验证"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	fs := tr.report.Findings
	problems := func(i int) string { return strings.Join(fs[i].Problems, "；") }

	if len(fs[0].Problems) != 0 || len(fs[0].Commands) != 1 || fs[0].Commands[0] != "c6" || !fs[0].Negative || fs[0].Basis != core.BasisObserved {
		t.Errorf("a failed command backs a negative finding: %+v", fs[0])
	}
	if len(fs[1].Files) != 1 || fs[1].Files[0] != "/nas/out/a.md" || !strings.Contains(problems(1), "missing.md") {
		t.Errorf("the file there is kept, the missing one marked: %+v", fs[1])
	}
	if !strings.Contains(problems(2), "没有对得上的证据") {
		t.Errorf("observed with nothing behind it: %+v", fs[2])
	}
	if !strings.Contains(problems(3), "都是推断") {
		t.Errorf("observed resting only on inferences: %+v", fs[3])
	}
	if !strings.Contains(problems(4), "假设") || len(fs[4].NoteRefs) != 1 {
		t.Errorf("an inference names its assumption: %+v", fs[4])
	}
	if !strings.Contains(problems(5), "试过什么") {
		t.Errorf("a negative says what was tried: %+v", fs[5])
	}
	if !strings.Contains(problems(6), "没标明") || !strings.Contains(problems(6), "ghost") ||
		len(fs[6].Commands) != 1 || len(fs[6].SourceIDs) != 1 {
		t.Errorf("no basis, a sentence around c5, an unknown ID: %+v", fs[6])
	}
	if !strings.Contains(msg, "ghost") || !strings.Contains(msg, "发现 3") {
		t.Errorf("the leader is told what the check marked: %q", msg)
	}

	if ns := tr.report.NextSteps; len(ns) != 2 || !ns[0].Recommended || ns[1].Cost != "没有动态验证" {
		t.Errorf("next steps (a blank option is dropped): %+v", ns)
	}
	text := renderReport(*tr.report, tr)
	for _, want := range []string{"【看到的；否定结论，试过：solc 0.5.16 编译一次】0.5.16 编译不了", "（c6）", "【推断，假设：官网是唯一渠道", "平台核对：", "## 需要你决定", "（推荐）换 0.8 版本编译器重跑——代价：约 20 分钟"} {
		if !strings.Contains(text, want) {
			t.Errorf("written report lacks %q:\n%s", want, text)
		}
	}
	if got := findingTally(fs); got != "发现 7 条：看到的 4，推断的 2，没标明的 1；其中否定结论 2 条；6 条核对出问题" {
		t.Errorf("tally: %q", got)
	}
	if b, _ := json.Marshal(fs); strings.Contains(string(b), "null") {
		t.Errorf("findings must not carry null lists: %s", b)
	}
}

// Only a "not found / cannot" may rest on a command that failed. A finding
// that says something worked is held to what a criterion is: a failed
// command, or a pipeline whose exit code is only its last step's, is marked.
func TestPositiveFindingsNeedCommandsThatProveIt(t *testing.T) {
	st := eventMemStore{newMemStore()}
	r := New(Options{Store: st, Bus: eventbus.New(), Endpoints: testEndpoints})
	tr := &teamRun{rs: &runState{id: "run-p", r: r}, byName: map[string]*member{}, notes: map[string]core.Note{}}
	tr.cmds.add(cmdRecord{ID: "c7", Command: "python3 build.py && python3 test.py > test.log", LastStep: true})
	tr.cmds.add(cmdRecord{ID: "c8", Command: "solc a.sol", Exit: 1})
	tr.cmds.add(cmdRecord{ID: "c9", Command: "go test ./..."})
	var files map[string]bool
	check := func(f findingInput) core.Finding {
		got, err := tr.checkFinding(context.Background(), f, &files)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	if f := check(findingInput{Text: "测试都通过了", Basis: "observed", Evidence: []string{"c7"}}); !strings.Contains(strings.Join(f.Problems, ""), "只代表最后一步") {
		t.Errorf("a pass resting on a pipeline: %+v", f)
	}
	if f := check(findingInput{Text: "构建成功", Basis: "observed", Evidence: []string{"c8"}}); !strings.Contains(strings.Join(f.Problems, ""), "退出码 1") {
		t.Errorf("a success resting on a failed command: %+v", f)
	}
	if f := check(findingInput{Text: "0.5.16 编译不了", Basis: "observed", Evidence: []string{"c8"}, Negative: true, Tried: "编译一次"}); len(f.Problems) != 0 {
		t.Errorf("a negative may rest on the failure it reports: %+v", f)
	}
	if f := check(findingInput{Text: "测试通过", Basis: "observed", Evidence: []string{"c9"}}); len(f.Problems) != 0 || len(f.Commands) != 1 {
		t.Errorf("a command that proves it: %+v", f)
	}
}

// A report from before findings said how they are known gets no tally.
func TestFindingTallyIsSilentForOldReports(t *testing.T) {
	if got := findingTally([]core.Finding{{Text: "a"}, {Text: "b"}}); got != "" {
		t.Fatalf("old report: %q", got)
	}
}
