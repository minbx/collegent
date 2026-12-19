package orchestrator

import (
	"context"
	"fmt"
	"path"
	"regexp"
	"strings"

	"github.com/minbx/collegent/internal/core"
)

// Acceptance criteria say what "done" means for a mission. They are written
// when the mission is dispatched, given to each team's leader, and the
// report answers each one with evidence: command numbers (c…), whiteboard
// notes (n…), web sources, or files on the team's NAS. The platform checks
// that evidence — that the commands ran and succeeded, the notes and
// sources exist, the files are there — and records what it found. As with
// citations, a criterion that does not check out never makes the report
// fail; it is marked, so whoever reads the report sees it.

const (
	maxCriteria      = 8
	maxCriterionRune = 300
)

func cleanAcceptance(in []string) ([]string, error) {
	var out []string
	for _, c := range in {
		c = strings.TrimSpace(c)
		if c == "" {
			continue
		}
		if len([]rune(c)) > maxCriterionRune {
			return nil, fmt.Errorf("acceptance criterion too long (max %d characters): %s…", maxCriterionRune, string([]rune(c)[:40]))
		}
		out = append(out, c)
	}
	if len(out) > maxCriteria {
		return nil, fmt.Errorf("at most %d acceptance criteria", maxCriteria)
	}
	return out, nil
}

func numbered(items []string) string {
	var b strings.Builder
	for i, it := range items {
		fmt.Fprintf(&b, "\n%d. %s", i+1, it)
	}
	return b.String()
}

// acceptanceBlock is the part of the leader's brief that lists the criteria.
func acceptanceBlock(criteria []string) string {
	if len(criteria) == 0 {
		return ""
	}
	return "\n\n验收标准（全部达到才算完成）：" + numbered(criteria) +
		"\n交报告时，在 submit_report 的 criteria 里逐条说明是否达到，并给出证据：命令编号（c…，队员交回任务时附的平台回执里有）、" +
		"白板笔记（n…）、网页来源编号，或团队 NAS 上的文件路径（/nas/…）；每条证据只写一个编号或路径，说明放在 note 里。没达到就如实写没达到和原因，不要硬说达到了。"
}

type criterionInput struct {
	Number   int      `json:"number" jsonschema:"required,description=The criterion's number (1 = the first acceptance criterion)"`
	Met      bool     `json:"met" jsonschema:"required" jsonschema_description:"true only if it is actually achieved; false if not, or not fully"`
	Evidence []string `json:"evidence,omitempty" jsonschema_description:"What shows it, one reference per item and nothing else: a command number from the receipts (c123), a whiteboard note (n4), a web source_id, or a file path on the team NAS (/nas/report.md). Put explanations in note."`
	Note     string   `json:"note,omitempty" jsonschema_description:"One line: how it was checked, or why it is not met"`
}

var cmdRef = regexp.MustCompile(`^c\d+$`)

var (
	nasPathIn = regexp.MustCompile(`/nas/[^\s（），、；：。！？,;:()\[\]{}<>"'“”‘’【】《》]+`)
	numRefIn  = regexp.MustCompile(`\b[cn]\d+\b`)
	uuidIn    = regexp.MustCompile(`\b[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}\b`)
)

// evidenceRefs picks the references out of one evidence item. Leaders often
// write a sentence around them ("命令 c29866 退出码 0", "/nas/x.md（26918B，md5 …）"),
// and the evidence is the reference, not the words: run 01a1d52f… had all
// six criteria marked unproven over that. Returns nil when the item holds
// no reference (it is then checked as is, e.g. a source ID in another form).
func evidenceRefs(item string) []string {
	item = strings.TrimSpace(item)
	if cmdRef.MatchString(item) {
		return []string{item}
	}
	var out []string
	rest := item
	for _, p := range nasPathIn.FindAllString(item, -1) {
		out = append(out, strings.TrimRight(p, ".。"))
		rest = strings.Replace(rest, p, " ", 1) // a path's own c12/n3 are not references
	}
	out = append(out, numRefIn.FindAllString(rest, -1)...)
	out = append(out, uuidIn.FindAllString(rest, -1)...)
	if len(out) == 0 {
		return nil
	}
	return out
}

// checkCriteria turns the report's answers into results, checking each
// piece of cited evidence.
func (t *teamRun) checkCriteria(ctx context.Context, criteria []string, answers []criterionInput) ([]core.CriterionResult, error) {
	if len(criteria) == 0 {
		return nil, nil
	}
	byNum := map[int]criterionInput{}
	for _, a := range answers {
		if a.Number >= 1 && a.Number <= len(criteria) {
			byNum[a.Number] = a // a later answer for the same number wins
		}
	}
	var files map[string]bool // nas/… paths of the run, read once when needed
	out := make([]core.CriterionResult, len(criteria))
	for i, text := range criteria {
		res := core.CriterionResult{Text: text, Status: core.CriterionUnanswered, Evidence: []string{}}
		a, ok := byNum[i+1]
		if !ok {
			out[i] = res
			continue
		}
		res.Note = strings.TrimSpace(a.Note)
		got, err := t.checkRefs(ctx, a.Evidence, &files, true)
		if err != nil {
			return nil, err
		}
		res.Evidence, res.Problems = append(res.Evidence, got.ordered...), got.problems
		switch {
		case !a.Met:
			res.Status = core.CriterionUnmet
		case len(res.Problems) == 0 && len(res.Evidence) > 0:
			res.Status = core.CriterionMet
		default:
			res.Status = core.CriterionClaimed
			if len(res.Evidence) == 0 && len(res.Problems) == 0 {
				res.Problems = append(res.Problems, "没有给出证据")
			}
		}
		out[i] = res
	}
	return out, nil
}

// checkedRefs is cited evidence after the platform looked it up: what holds
// up, by kind and in the order cited, and what does not.
type checkedRefs struct {
	sources, notes, commands, files []string
	ordered                         []string // everything that holds up, in the order cited
	problems                        []string
}

func (c checkedRefs) any() bool { return len(c.ordered) > 0 }

// checkRefs looks up evidence items: commands of this run (c…), files on the
// team NAS (/nas/…), whiteboard notes (n…) and web sources fetched in this
// run. An item may be a sentence around its references. files caches the NAS
// listing across calls. success says the evidence must show that something
// worked, as an acceptance criterion's does: a failed command or a pipeline
// whose exit code covers only its last step is then a problem. A negative
// finding may rest on a failure ("the build fails"), so it passes false.
func (t *teamRun) checkRefs(ctx context.Context, items []string, files *map[string]bool, success bool) (checkedRefs, error) {
	var out checkedRefs
	var refs []string
	for _, item := range items {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		if rs := evidenceRefs(item); len(rs) > 0 {
			refs = append(refs, rs...)
		} else {
			refs = append(refs, item) // checked as is; reported if it is nothing known
		}
	}
	keep := func(list *[]string, ref string) {
		*list = append(*list, ref)
		out.ordered = append(out.ordered, ref)
	}
	for _, ref := range dedupe(refs) {
		switch {
		case cmdRef.MatchString(ref):
			c, found := t.lookupCommand(ctx, ref)
			switch {
			case !found:
				out.problems = append(out.problems, ref+" 不是这次任务里运行过的命令")
			case success && !c.OK():
				keep(&out.commands, ref)
				out.problems = append(out.problems, fmt.Sprintf("%s（%s）%s", ref, clipLine(c.Command, 60), c.Outcome()))
			case success && !c.Proves():
				keep(&out.commands, ref)
				out.problems = append(out.problems, fmt.Sprintf("%s（%s）是管道或多条命令，退出码 0 只代表最后一步，证明不了前面的命令成功（要证明每一步：每步之后用 rc=$? 记下退出码并 echo 出来，或者用 set -e / set -o pipefail）", ref, clipLine(c.Command, 60)))
			default:
				keep(&out.commands, ref)
			}
		case strings.HasPrefix(ref, "/nas/") || strings.HasPrefix(ref, "nas/"):
			if *files == nil {
				fs, err := t.nasFiles(ctx)
				if err != nil {
					return checkedRefs{}, err
				}
				*files = fs
			}
			key := strings.TrimPrefix(path.Clean("/"+strings.TrimPrefix(ref, "/")), "/")
			if (*files)[key] {
				keep(&out.files, "/"+key)
			} else {
				out.problems = append(out.problems, "/"+key+" 在团队 NAS 上不存在")
			}
		default:
			srcs, notes, unknown, err := t.sortEvidence(ctx, []string{ref})
			if err != nil {
				return checkedRefs{}, err
			}
			for _, s := range srcs {
				keep(&out.sources, s)
			}
			for _, n := range notes {
				keep(&out.notes, n)
			}
			for _, u := range unknown {
				out.problems = append(out.problems, u+" 不是命令编号、白板条目、网页来源或 NAS 文件")
			}
		}
	}
	out.sources, out.notes, out.commands, out.files = nonNilList(out.sources), dedupe(out.notes), nonNilList(out.commands), nonNilList(out.files)
	return out, nil
}

func nonNilList(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

// nasFiles lists the files on the run's NAS (as nas/… keys).
func (t *teamRun) nasFiles(ctx context.Context) (map[string]bool, error) {
	out := map[string]bool{}
	if t.rs.r.files == nil {
		return out, nil
	}
	es, err := t.rs.r.files.Tree(ctx, t.rs.id)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return out, nil // files unavailable: every path counts as missing
	}
	for _, e := range es {
		if !e.Dir {
			out[strings.TrimPrefix(path.Clean("/"+e.Path), "/")] = true
		}
	}
	return out, nil
}

var criterionLabel = map[string]string{
	core.CriterionMet:        "达到",
	core.CriterionClaimed:    "声称达到，未证实",
	core.CriterionUnmet:      "未达到",
	core.CriterionUnanswered: "报告没有回应",
}

// criteriaSummary is one line per criterion, for the leader and notices.
func criteriaSummary(cs []core.CriterionResult) string {
	var b strings.Builder
	for i, c := range cs {
		fmt.Fprintf(&b, "%d. %s：%s", i+1, clipLine(c.Text, 80), criterionLabel[c.Status])
		if len(c.Problems) > 0 {
			b.WriteString("（" + strings.Join(c.Problems, "；") + "）")
		}
		b.WriteString("\n")
	}
	return b.String()
}
