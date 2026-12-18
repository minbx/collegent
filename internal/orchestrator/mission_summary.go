package orchestrator

// A mission's output flows upward when it ends: one kb_entries row with
// scope='project', kind='summary' and dedupe_key='mission:<mission_id>', so the
// knowledge outlives the team it came from (team-scope rows die with the team).
//
// The hook is called from Runner.finish (the run that saw FinishMissionIfDone
// return true: every run of the mission has written its final row by then) and
// from markDispatched (all runs ended before dispatch finished). It is a
// best-effort side effect: a failure is logged and recorded as an event, never
// returned, so a mission that finished stays finished.

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/store"
)

const (
	// missionSummaryBodyLimit bounds the entry body in runes. The knowledge
	// base trims by token_count for injection anyway; this keeps one very
	// chatty mission from producing a megabyte row.
	missionSummaryBodyLimit  = 6000
	missionSummaryTitleLimit = 80
	missionSummaryItemLimit  = 400
	missionSummaryTimeout    = 15 * time.Second
	// One Commander instruction is quoted to at most missionInterventionItemLimit
	// runes, and the whole section stops after missionInterventionTotalLimit, so
	// a chatty main agent cannot crowd the conclusions out of the body.
	missionInterventionItemLimit  = 500
	missionInterventionTotalLimit = 2000
)

// missionSummaryStore is the part of the store the hook needs. It is a separate
// interface so Runner.Store (and every test fake built on it) does not grow
// KB-only methods: a store without it simply logs a warning.
type missionSummaryStore interface {
	LoadMissionSummarySource(ctx context.Context, missionID string) (store.MissionSummarySource, []store.MissionSummaryRun, error)
	UpsertMissionSummary(ctx context.Context, in store.MissionSummaryInput) (store.KBRecord, bool, error)
}

// missionSummaryEventPayload travels on the bus and in the event log.
type missionSummaryEventPayload struct {
	MissionID string `json:"mission_id"`
	Ref       string `json:"ref,omitempty"`
	Inserted  bool   `json:"inserted,omitempty"`
	Runs      int    `json:"runs,omitempty"`
	Error     string `json:"error,omitempty"`
}

// missionSummaryDedupeKey is the idempotency key of one mission's summary.
func missionSummaryDedupeKey(missionID string) string {
	return "mission:" + strings.TrimSpace(missionID)
}

// writeMissionEndSummary writes the mission's project-scope summary. It never
// returns an error and never panics: the mission row is already finished when it
// runs, and nothing here may roll that back.
func (r *Runner) writeMissionEndSummary(ctx context.Context, missionID string) {
	missionID = strings.TrimSpace(missionID)
	if r == nil || r.store == nil || missionID == "" {
		return
	}
	defer func() {
		if p := recover(); p != nil {
			r.log.Warn("mission summary hook panicked", "mission", missionID, "panic", p)
		}
	}()
	st, ok := r.store.(missionSummaryStore)
	if !ok {
		r.log.Warn("store cannot write knowledge-base entries; mission summary skipped", "mission", missionID)
		return
	}
	// The caller may hand over a 5-second context (markDispatched) or one that
	// is already cancelled; the summary deserves its own budget, and its
	// failure must not leak into the mission path.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), missionSummaryTimeout)
	defer cancel()

	src, runs, err := st.LoadMissionSummarySource(ctx, missionID)
	if err != nil {
		r.missionSummaryFailed(ctx, missionID, "", err)
		return
	}
	if len(runs) == 0 {
		// Nothing ran: there is no output to roll up, and an empty project
		// summary would only add noise.
		r.log.Info("mission summary skipped: the mission has no runs", "mission", missionID)
		return
	}
	title, body, tokens, meta := buildMissionSummary(src, runs)
	rec, inserted, err := st.UpsertMissionSummary(ctx, store.MissionSummaryInput{
		MissionID: src.MissionID, ProjectID: src.ProjectID, Title: title, Body: body,
		TokenCount: tokens, DedupeKey: missionSummaryDedupeKey(src.MissionID), Meta: meta, Runs: runs,
	})
	if err != nil {
		r.missionSummaryFailed(ctx, missionID, runs[0].RunID, err)
		return
	}
	r.log.Info("mission summary written to the project knowledge base",
		"mission", missionID, "ref", rec.Ref, "inserted", inserted, "runs", len(runs), "tokens", tokens)
	r.missionSummaryEvent(ctx, runs[0].RunID, missionSummaryEventPayload{
		MissionID: missionID, Ref: rec.Ref, Inserted: inserted, Runs: len(runs),
	})
	// The lesson needs a model call; it runs in the background so the
	// finish path does not wait for it.
	if inserted {
		r.startMissionLesson(missionID)
	}
}

// missionSummaryFailed is the whole failure policy: a warning and an event.
func (r *Runner) missionSummaryFailed(ctx context.Context, missionID, runID string, err error) {
	r.log.Warn("mission summary failed; the mission stays finished", "mission", missionID, "err", err)
	r.missionSummaryEvent(ctx, runID, missionSummaryEventPayload{MissionID: missionID, Error: err.Error()})
}

// missionSummaryEvent records the outcome in the append-only event log and on
// the bus. Failing to record it is logged, never propagated.
func (r *Runner) missionSummaryEvent(ctx context.Context, runID string, p missionSummaryEventPayload) {
	raw, err := json.Marshal(p)
	if err != nil {
		return
	}
	ev := core.Event{RunID: runID, Type: core.EvKBMissionSummary, Payload: raw}
	if r.bus != nil {
		r.bus.Publish(ev)
	}
	e := ev
	if err := r.store.AppendEvent(ctx, &e); err != nil {
		r.log.Warn("record mission summary event", "mission", p.MissionID, "err", err)
	}
}

// buildMissionSummary turns the mission header and its runs into the entry's
// title/body/token estimate/meta. Pure: no model call, no database.
func buildMissionSummary(src store.MissionSummarySource, runs []store.MissionSummaryRun) (string, string, int, json.RawMessage) {
	title := "任务收尾：" + strings.TrimSpace(src.Title)
	if strings.TrimSpace(src.Title) == "" {
		title = "任务收尾：" + src.MissionID
	}
	title = clipRunes(title, missionSummaryTitleLimit)

	var b strings.Builder
	fmt.Fprintf(&b, "# 任务收尾汇总\n\n任务：%s\n", oneLine(src.Title))
	if !src.FinishedAt.IsZero() {
		fmt.Fprintf(&b, "结束时间：%s\n", src.FinishedAt.Local().Format("2006-01-02 15:04"))
	}
	statuses := make([]string, 0, len(runs))
	runMeta := make([]map[string]string, 0, len(runs))
	for i, run := range runs {
		label := missionRunLabel(src, run, i)
		status := strings.TrimSpace(run.Status)
		if status == "" {
			status = "unknown"
		}
		statuses = append(statuses, label+"="+status)
		runMeta = append(runMeta, map[string]string{"run_id": run.RunID, "team": label, "status": status})
	}
	fmt.Fprintf(&b, "参与：%d 个执行体（%s）\n", len(runs), strings.Join(statuses, "，"))

	var conclusions, findings, questions []string
	for i, run := range runs {
		label := missionRunLabel(src, run, i)
		var rep core.TeamReport
		if len(run.Report) > 0 {
			_ = json.Unmarshal(run.Report, &rep)
		}
		summary := strings.TrimSpace(rep.Summary)
		if summary == "" {
			summary = strings.TrimSpace(run.FinalText)
		}
		if summary != "" {
			conclusions = append(conclusions, fmt.Sprintf("- 【%s】%s", label, oneLine(clipRunes(summary, missionSummaryItemLimit))))
		}
		for _, f := range rep.Findings {
			if text := strings.TrimSpace(f.Text); text != "" {
				findings = append(findings, fmt.Sprintf("- 【%s】%s%s", label, findingMark(f), oneLine(clipRunes(text, missionSummaryItemLimit))))
			}
		}
		for _, q := range rep.OpenQuestions {
			if text := strings.TrimSpace(q); text != "" {
				questions = append(questions, fmt.Sprintf("- 【%s】%s", label, oneLine(clipRunes(text, missionSummaryItemLimit))))
			}
		}
		if summary == "" && len(rep.Findings) == 0 && len(rep.OpenQuestions) == 0 {
			conclusions = append(conclusions, fmt.Sprintf("- 【%s】本次没有留下报告", label))
		}
	}

	b.WriteString("\n## 结论\n")
	if len(conclusions) == 0 {
		b.WriteString("- （没有可汇总的结论）\n")
	} else {
		b.WriteString(strings.Join(conclusions, "\n") + "\n")
	}
	b.WriteString("\n## 关键发现\n")
	if len(findings) == 0 {
		b.WriteString("- （没有记录关键发现）\n")
	} else {
		b.WriteString(strings.Join(findings, "\n") + "\n")
	}
	b.WriteString("\n## 未决问题\n")
	if len(questions) == 0 {
		b.WriteString("- （没有记录未决问题）\n")
	} else {
		b.WriteString(strings.Join(questions, "\n") + "\n")
	}
	appendInterventions(&b, src.Interventions)
	body := b.String()
	if runes := []rune(body); len(runes) > missionSummaryBodyLimit {
		body = string(runes[:missionSummaryBodyLimit]) + "\n\n…（已截断）"
	}
	metaObj := map[string]any{
		"source":        "mission_end_hook",
		"mission_id":    src.MissionID,
		"mission_title": clipRunes(oneLine(src.Title), 200),
		"mission_mode":  src.Mode,
		"runs":          runMeta,
		"interventions": len(src.Interventions),
	}
	if !src.FinishedAt.IsZero() {
		metaObj["finished_at"] = src.FinishedAt.UTC().Format(time.RFC3339)
	}
	meta, _ := json.Marshal(metaObj)
	return title, body, estimateTokens(body), meta
}

// appendInterventions writes the "## 主智能体的介入" section: what the Commander
// changed while the mission was running, oldest first. Nothing is written when
// the mission was never steered and nothing was ever answered, so the summary
// of an untouched mission is exactly what it was before this section existed.
func appendInterventions(b *strings.Builder, ivs []store.MissionSummaryIntervention) {
	if len(ivs) == 0 {
		return
	}
	sorted := make([]store.MissionSummaryIntervention, len(ivs))
	copy(sorted, ivs)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].TS.Before(sorted[j].TS) })

	type line struct {
		ts   time.Time
		text string
	}
	items := make([]line, 0, len(sorted))
	for _, iv := range sorted {
		label, text := commanderMessage(iv.Kind, iv.Text)
		text = oneLine(clipRunes(strings.TrimSpace(text), missionInterventionItemLimit))
		if label == "" || text == "" {
			continue
		}
		if !strings.HasPrefix(text, label) {
			text = label + "：" + text
		}
		items = append(items, line{ts: iv.TS, text: text})
	}
	if len(items) == 0 {
		return
	}
	lines := make([]string, 0, len(items))
	used := 0
	for i, it := range items {
		s := "- "
		if !it.ts.IsZero() {
			s += it.ts.Local().Format("2006-01-02 15:04:05") + " "
		}
		s += it.text
		if used > 0 && used+len([]rune(s)) > missionInterventionTotalLimit {
			lines = append(lines, fmt.Sprintf("- （另有 %d 条介入未列出）", len(items)-i))
			break
		}
		used += len([]rune(s))
		lines = append(lines, s)
	}
	b.WriteString("\n## 主智能体的介入\n")
	b.WriteString(strings.Join(lines, "\n"))
	b.WriteString("\n")
}

// commanderMessage turns one Commander message into its type label and the text
// to show. The two mid-run actions are steer_run (a changed direction) and
// answer_team (the reply to a leader's request). The marker prefixes are built
// in orchestrator/ask.go; stripping them leaves the instruction itself in the
// bullet. An unknown kind yields no label and is left out of the section.
func commanderMessage(kind, text string) (string, string) {
	text = strings.TrimSpace(text)
	switch kind {
	case "answer":
		const prefix = "【主智能体答复请示 "
		if strings.HasPrefix(text, prefix) {
			if i := strings.Index(text, "】"); i > len(prefix) {
				return "答复请示 " + strings.TrimSpace(text[len(prefix):i]), text[i+len("】"):]
			}
		}
		return "答复请示", strings.TrimPrefix(text, "【主智能体答复请示】")
	case "message":
		return "方向调整", strings.TrimPrefix(text, "【主智能体调整要求】")
	}
	return "", ""
}

// missionRunLabel names a run's team. Missions in an open mode deliberately
// hide which team said what (agents only see handles), so their summary uses
// anonymous labels; otherwise the team name (or the run order) is clearer.
func missionRunLabel(src store.MissionSummarySource, run store.MissionSummaryRun, i int) string {
	if core.OpenMode(core.MissionMode(src.Mode)) {
		return fmt.Sprintf("团队%c", 'A'+rune(i%26))
	}
	if name := strings.TrimSpace(run.TeamName); name != "" {
		return oneLine(clipRunes(name, 40))
	}
	return fmt.Sprintf("执行体%d", i+1)
}

// oneLine collapses whitespace so a multi-line report stays one bullet.
func oneLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// estimateTokens is the rough CJK-per-rune / latin-per-word estimate the
// knowledge base uses for injection budgets (never exact, only for trimming).
func estimateTokens(s string) int {
	cjk, words := 0, 0
	inWord := false
	for _, r := range s {
		switch {
		case unicode.Is(unicode.Han, r), unicode.Is(unicode.Hiragana, r), unicode.Is(unicode.Katakana, r), unicode.Is(unicode.Hangul, r):
			cjk++
			inWord = false
		case unicode.IsLetter(r), unicode.IsDigit(r):
			if !inWord {
				words++
				inWord = true
			}
		default:
			inWord = false
		}
	}
	return cjk + words
}
