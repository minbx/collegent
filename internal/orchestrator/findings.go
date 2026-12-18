package orchestrator

import (
	"context"
	"fmt"
	"strings"

	"github.com/minbx/collegent/internal/core"
)

// A report's findings are checked the way its acceptance criteria are: what
// each one cites is looked up (commands, NAS files, notes, web sources), and
// the finding says how the team knows it — seen directly, or inferred, and
// for an inference what it assumes. Keeping what was seen apart from what was
// concluded is the first rule of intelligence reporting (ICD 203, analytic
// standard 3); a "not found" says what was tried, because one failed attempt
// is not absence. Nothing here refuses a report: a finding that does not
// hold up keeps its problems, for whoever reads it.
//
// Before this, a finding could only cite web sources and notes; commands and
// files it cited were dropped without a mark. On the test copy 55 of 299
// findings (11-08…11-17) were left with nothing behind them, 21 of those
// with the paths and numbers written into the text instead.

// checkFinding turns one finding of the report into what is stored.
func (t *teamRun) checkFinding(ctx context.Context, f findingInput, files *map[string]bool) (core.Finding, error) {
	items := append(append(append([]string{}, f.Evidence...), f.SourceIDs...), f.NoteRefs...)
	// A "not found / cannot" may rest on a command that failed — that is
	// what it reports. Anything else that cites a command says it worked,
	// so the command is held to what a criterion's is: it ran and succeeded,
	// and a pipeline proves only its last step. (A rerun on the test copy
	// had "the tests pass" resting on `build.py && test.py > log`, unmarked.)
	got, err := t.checkRefs(ctx, items, files, !f.Negative)
	if err != nil {
		return core.Finding{}, err
	}
	out := core.Finding{
		Text: strings.TrimSpace(f.Text), SourceIDs: got.sources, NoteRefs: got.notes,
		Commands: got.commands, Files: got.files,
		Assumption: strings.TrimSpace(f.Assumption), Negative: f.Negative, Tried: strings.TrimSpace(f.Tried),
		Problems: got.problems,
	}
	if len(out.NoteRefs) == 0 {
		out.NoteRefs = nil // omitted, as before
	}
	if len(out.Commands) == 0 {
		out.Commands = nil
	}
	if len(out.Files) == 0 {
		out.Files = nil
	}
	switch b := strings.ToLower(strings.TrimSpace(f.Basis)); b {
	case core.BasisObserved, core.BasisInferred:
		out.Basis = b
	default:
		out.Problems = append(out.Problems, "没标明是看到的（observed）还是推断的（inferred）")
	}
	switch {
	case out.Basis == core.BasisObserved && !got.any():
		out.Problems = append(out.Problems, "标为看到的，但没有对得上的证据")
	case out.Basis == core.BasisObserved && t.onlyInferenceNotes(got):
		out.Problems = append(out.Problems, "标为看到的，但依据的白板条目都是推断")
	case out.Basis == core.BasisInferred && out.Assumption == "":
		out.Problems = append(out.Problems, "推断没写依据的假设")
	}
	if out.Negative && out.Tried == "" {
		out.Problems = append(out.Problems, "否定结论没写试过什么")
	}
	return out, nil
}

// onlyInferenceNotes: everything the finding rests on is whiteboard notes,
// and each of them is an inference — so nothing in it was seen.
func (t *teamRun) onlyInferenceNotes(got checkedRefs) bool {
	if len(got.notes) == 0 || len(got.notes) != len(got.ordered) {
		return false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	kinds := map[string]core.NoteKind{}
	for _, n := range t.notes {
		kinds[n.Ref] = n.Kind
	}
	for _, ref := range got.notes {
		if kinds[ref] != core.NoteInference {
			return false
		}
	}
	return true
}

// basisTag is how a finding is shown: whether it was seen or inferred, and
// whether it is a "not found".
func basisTag(f core.Finding) string {
	var parts []string
	switch f.Basis {
	case core.BasisObserved:
		parts = append(parts, "看到的")
	case core.BasisInferred:
		p := "推断"
		if f.Assumption != "" {
			p += "，假设：" + f.Assumption
		}
		parts = append(parts, p)
	}
	if f.Negative {
		p := "否定结论"
		if f.Tried != "" {
			p += "，试过：" + f.Tried
		}
		parts = append(parts, p)
	}
	if len(parts) == 0 {
		return ""
	}
	return "【" + strings.Join(parts, "；") + "】"
}

// findingProblems is one line per finding the check marked, for the leader.
func findingProblems(fs []core.Finding) string {
	var b strings.Builder
	for i, f := range fs {
		if len(f.Problems) > 0 {
			fmt.Fprintf(&b, "发现 %d「%s」：%s\n", i+1, clipLine(f.Text, 60), strings.Join(f.Problems, "；"))
		}
	}
	return b.String()
}

// findingTally counts the findings by how they are known, for notices. It
// says nothing for a report from before findings carried a basis.
func findingTally(fs []core.Finding) string {
	var seen, inferred, unmarked, negative, problems int
	for _, f := range fs {
		switch f.Basis {
		case core.BasisObserved:
			seen++
		case core.BasisInferred:
			inferred++
		default:
			unmarked++
		}
		if f.Negative {
			negative++
		}
		if len(f.Problems) > 0 {
			problems++
		}
	}
	if seen+inferred == 0 && problems == 0 {
		return ""
	}
	parts := []string{fmt.Sprintf("看到的 %d", seen), fmt.Sprintf("推断的 %d", inferred)}
	if unmarked > 0 {
		parts = append(parts, fmt.Sprintf("没标明的 %d", unmarked))
	}
	line := fmt.Sprintf("发现 %d 条：%s", len(fs), strings.Join(parts, "，"))
	if negative > 0 {
		line += fmt.Sprintf("；其中否定结论 %d 条", negative)
	}
	if problems > 0 {
		line += fmt.Sprintf("；%d 条核对出问题", problems)
	}
	return line
}

// findingMark is the short form for summaries that go into the knowledge
// base: an inference or a finding that did not check out must not be read
// later as an established fact.
func findingMark(f core.Finding) string {
	var m string
	if f.Basis == core.BasisInferred {
		m = "（推断）"
	}
	if len(f.Problems) > 0 {
		m += "（平台核对有问题）"
	}
	return m
}

// nextStepLines lists what the report asks the reader to decide.
func nextStepLines(ns []core.NextStep) []string {
	var out []string
	for _, n := range ns {
		l := n.Option
		if n.Recommended {
			l = "（推荐）" + l
		}
		if n.Cost != "" {
			l += "——代价：" + n.Cost
		}
		out = append(out, l)
	}
	return out
}
