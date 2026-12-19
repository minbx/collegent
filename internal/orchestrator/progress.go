package orchestrator

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/minbx/collegent/internal/core"
)

// Progress snapshots answer the question a cut-off run leaves behind: how far
// did it get? Until now the only answer was to open the run's work directory
// and guess from file times and leftover scripts.
//
// A snapshot is assembled from what the run already left behind — the tool
// calls in its event log, its error, and its files — by plain rules. No model
// is called: at most the snapshot says assembled: false when the event log
// holds no tool call to work from, which is honest and free; asking a model
// every time a run runs out of turns would cost more than the run.

const (
	// maxSnapshotItems is how many lines one category of a snapshot keeps.
	maxSnapshotItems = 10
	// maxSnapshotChars is how long one line may be; longer ones are cut.
	maxSnapshotChars = 120
	// snapshotTailEvents is how many of a run's latest events are read to
	// build a snapshot: enough for the last actions of a long run, cheap
	// enough to read at every abnormal ending.
	snapshotTailEvents = 400
	// snapshotHintChars caps the snapshot handed to an agent that carries on.
	snapshotHintChars = 1400
)

// ProgressInput is everything a snapshot is built from: plain data, so the
// rules can be tested without a database, a sandbox or a model.
type ProgressInput struct {
	Status        core.RunStatus
	Error         string    // how the run ended, e.g. why it was paused
	Turns         int       // model calls used
	InterruptedAt time.Time // when it was cut off; zero means now
	// Events is the run's latest events, oldest first (tool.called,
	// tool.result and the rest of its log).
	Events []core.Event
	// Files is what the run has on disk: its team NAS and the members'
	// computers, as the sandbox listed them.
	Files []string
	// traits words the modules' tools (ToolTrait.Progress).
	traits traitTable
}

// progressOutcome is what became of one tool call.
type progressOutcome int

const (
	// actionPending: the tool was called and never returned, so the run was
	// cut off in the middle of it.
	actionPending progressOutcome = iota
	actionDone
	actionFailed
)

// progressAction is one tool call of a run and what came of it.
type progressAction struct {
	name    string
	input   json.RawMessage
	outcome progressOutcome
	output  string // the result's text, for the blocked line
	say     string // how a module words this tool (ToolTrait.Progress)
}

// buildProgressSnapshot turns what a run left behind into its snapshot. It is
// the whole rule set, in one place, so it can be read and tested on its own.
func buildProgressSnapshot(in ProgressInput) core.ProgressSnapshot {
	at := in.InterruptedAt
	if at.IsZero() {
		at = time.Now()
	}
	snap := core.ProgressSnapshot{
		Status: in.Status, TurnsUsed: in.Turns, InterruptedAt: at,
		Done: []string{}, InProgress: []string{}, Blocked: []string{}, NextSteps: []string{}, Artifacts: []string{},
	}

	actions := progressActions(in.Events, in.traits)
	snap.Assembled = len(actions) > 0
	if !snap.Assembled {
		snap.Note = "这次执行没有留下工具调用记录（可能第一回合就断了），快照只能记下状态和错误。"
	}

	var done, failed []progressAction
	for _, a := range actions {
		switch a.outcome {
		case actionPending:
			snap.InProgress = append(snap.InProgress, "中断时「"+progressPhrase(a)+"」还没有返回结果")
		case actionDone:
			done = append(done, a)
		case actionFailed:
			failed = append(failed, a)
		}
	}
	snap.Done = lastDoneLines(done, maxSnapshotItems)
	snap.Blocked = progressBlocked(in, failed)
	snap.Artifacts = progressArtifacts(actions, in.Files)
	if len(snap.InProgress) == 0 {
		snap.InProgress = progressWasDoing(actions)
	}
	snap.NextSteps = progressNextSteps(in, snap, done, failed)
	snap.Summary = progressSummary(&snap)
	return snap
}

// progressActions pairs every tool.called with its tool.result, in the order
// the calls were made.
func progressActions(events []core.Event, tr traitTable) []progressAction {
	at := map[string]int{} // call ID → index in out
	var out []progressAction
	for _, ev := range events {
		switch ev.Type {
		case core.EvToolCalled:
			var p core.ToolCalledPayload
			if json.Unmarshal(ev.Payload, &p) != nil || progressQuiet(p.Name) {
				continue
			}
			at[p.CallID] = len(out)
			out = append(out, progressAction{name: p.Name, input: p.Input, say: tr[p.Name].Progress})
		case core.EvToolResult:
			var p core.ToolResultPayload
			if json.Unmarshal(ev.Payload, &p) != nil {
				continue
			}
			i, ok := at[p.CallID]
			if !ok {
				continue
			}
			a := &out[i]
			a.output = p.Content
			switch {
			case a.name == "sandbox_run" || a.name == "remote_run":
				// A command that fails is not a tool error: the shell ran,
				// its exit code says whether the command worked.
				if failed, _ := commandFailed(p.Content); failed || p.IsError {
					a.outcome = actionFailed
				} else {
					a.outcome = actionDone
				}
			case p.IsError:
				a.outcome = actionFailed
			default:
				a.outcome = actionDone
			}
		}
	}
	return out
}

// progressQuiet reports the one tool that leaves no trace of work: waiting for
// a teammate's message says nothing about how far the run got.
func progressQuiet(name string) bool {
	return name == "wait_for_messages"
}

// commandFailed reads a sandbox_run result: a shell that exited non-zero, or
// one the platform had to kill, means the command did not do its job.
func commandFailed(content string) (bool, string) {
	var out struct {
		ExitCode *int   `json:"exit_code"`
		TimedOut string `json:"timed_out"`
	}
	if json.Unmarshal([]byte(content), &out) != nil || out.ExitCode == nil {
		return false, ""
	}
	if out.TimedOut != "" {
		return true, "超时被终止"
	}
	if *out.ExitCode != 0 {
		return true, fmt.Sprintf("退出码 %d", *out.ExitCode)
	}
	return false, ""
}

// progressPhrase says in a few words what a tool call did, the way a person
// would describe it ("运行 npm run typecheck", "写了 report.md").
func progressPhrase(a progressAction) string {
	if a.say != "" {
		return a.say
	}
	switch a.name {
	case "sandbox_run", "remote_run":
		if cmd := firstLine(toolArg(a.input, "command")); cmd != "" {
			return "运行 " + clipLine(cmd, 80)
		}
		return "运行了一条命令"
	case "sandbox_write_file", "remote_write_file":
		if p := toolArg(a.input, "path"); p != "" {
			return "写了 " + pathBase(p)
		}
		return "写了一个文件"
	case "sandbox_read_file", "remote_read_file", "nas_read":
		if p := toolArg(a.input, "path"); p != "" {
			return "读了 " + pathBase(p)
		}
		return "读了一个文件"
	case "sandbox_list_files", "nas_list", "remote_list_files":
		if p := toolArg(a.input, "path"); p != "" {
			return "列了目录 " + trimmedPath(p)
		}
		return "列了目录"
	case "sandbox_download", "remote_download":
		if h := urlHost(toolArg(a.input, "url")); h != "" {
			return "下载了 " + h + " 上的文件"
		}
		return "下载了一个文件"
	case "sandbox_import":
		return "从知识库导入了一个文件"
	case "web_search":
		if q := toolArg(a.input, "query"); q != "" {
			return "搜索「" + clipLine(q, 60) + "」"
		}
		return "搜索了网页"
	case "web_fetch":
		if h := urlHost(toolArg(a.input, "url")); h != "" {
			return "读了网页 " + h
		}
		return "读了一个网页"
	case "submit_report":
		return "提交了报告"
	case "plan_milestones":
		return "拆了里程碑"
	case "report_progress":
		return "更新了里程碑进度"
	case "assign_task":
		return "给成员派了活"
	case "send_message":
		return "给队长发了消息"
	case "note_add":
		return "在白板上记了一条"
	case "note_review":
		return "审核了白板条目"
	case "note_list":
		return "看了白板"
	case "confidential_note":
		return "私下记了一笔"
	case "memo_write":
		return "记了私人备忘"
	case "memo_read":
		return "看了自己的备忘"
	case "kb_search":
		return "查了知识库"
	case "kb_read":
		return "读了知识库原文"
	case "ask_commander":
		return "请示了主智能体"
	case "wallet_transfer":
		return "申请了一笔转账"
	}
	return "调用了 " + a.name
}

// progressWasDoing says what the run was busy with when no tool call was left
// open: the last thing it did is as close as the log gets.
func progressWasDoing(actions []progressAction) []string {
	if len(actions) == 0 {
		return []string{"中断时还没有产生工具调用"}
	}
	last := actions[len(actions)-1]
	switch last.outcome {
	case actionDone:
		return []string{"中断时在等模型的下一步；最后一个动作是「" + progressPhrase(last) + "」"}
	case actionFailed:
		return []string{"中断时卡在「" + progressPhrase(last) + "」上"}
	}
	return []string{"中断时「" + progressPhrase(last) + "」还没有返回结果"}
}

// progressBlocked names the stop: the run's own error, and the last tool call
// that failed with the first line of what it said.
func progressBlocked(in ProgressInput, failed []progressAction) []string {
	out := []string{}
	if msg := strings.TrimSpace(in.Error); msg != "" {
		if reason, ok := strings.CutPrefix(msg, "paused: "); ok {
			out = append(out, "暂停原因："+reason)
		} else {
			out = append(out, msg)
		}
	}
	if len(failed) > 0 {
		a := failed[len(failed)-1]
		line := progressPhrase(a)
		if broken, why := commandFailed(a.output); broken {
			line += "（" + why + "）"
		}
		if detail := firstLine(a.output); detail != "" {
			line += "：" + detail
		}
		out = append(out, line)
	}
	for i := range out {
		out[i] = clipLine(out[i], maxSnapshotChars)
	}
	return out
}

// progressArtifacts lists the files the run produced: what is on its NAS (its
// shared deliverables first), then what it wrote or downloaded itself.
func progressArtifacts(actions []progressAction, files []string) []string {
	out := []string{}
	seen := map[string]bool{}
	add := func(p string) {
		p = trimmedPath(p)
		if p == "" || strings.HasSuffix(p, "/") || seen[p] {
			return
		}
		seen[p] = true
		out = append(out, clipLine(p, maxSnapshotChars))
	}
	var shared, other []string
	for _, f := range files {
		if strings.HasPrefix(trimmedPath(f), "nas/") {
			shared = append(shared, f)
		} else {
			other = append(other, f)
		}
	}
	for _, f := range shared {
		add(f)
	}
	for i := len(actions) - 1; i >= 0; i-- { // newest first: the latest work
		a := actions[i]
		if a.outcome != actionDone {
			continue
		}
		switch a.name {
		case "sandbox_write_file", "remote_write_file", "sandbox_download", "remote_download":
			add(toolArg(a.input, "path"))
		}
	}
	for _, f := range other {
		add(f)
	}
	if len(out) > maxSnapshotItems {
		out = out[:maxSnapshotItems]
	}
	return out
}

// progressNextSteps works out where to pick the run up, from its status and
// what it was doing. It never invents a plan: every line points at something
// the snapshot already knows.
func progressNextSteps(in ProgressInput, snap core.ProgressSnapshot, done, failed []progressAction) []string {
	last := ""
	if len(done) > 0 {
		last = progressPhrase(done[len(done)-1])
	}
	out := []string{}
	switch in.Status {
	case core.RunExhausted:
		out = append(out, "回合或时间用完了，任务没有做完：从"+afterLast(last)+"接着往下做，先把最后一个动作的结果核对一遍。")
	case core.RunCancelled:
		out = append(out, "执行被停止了：先看一眼下面的产出文件确认做到哪里，需要时用「继续」从"+afterLast(last)+"接着做。")
	case core.RunPaused:
		out = append(out, "执行被暂停了：恢复后从"+afterLast(last)+"接着做，文件、白板和会话上下文都还在。")
	case core.RunFailed:
		out = append(out, "执行出错中断：先解决卡点，再从"+afterLast(last)+"接着做。")
	default:
		out = append(out, "这次执行没有正常结束：先核对产出文件，再从"+afterLast(last)+"接着做。")
	}
	if len(failed) > 0 {
		out = append(out, "修好「"+progressPhrase(failed[len(failed)-1])+"」再继续：它是中断前最后失败的一步。")
	}
	if len(snap.Artifacts) > 0 {
		out = append(out, fmt.Sprintf("已经有 %d 个产物文件（如 %s）：接手前先看一遍，别重复劳动。", len(snap.Artifacts), snap.Artifacts[0]))
	}
	if !snap.Assembled {
		out = append(out, "这次没有工具调用记录：只能从任务说明和现有文件重新确认进度，不要假设哪一步已经做完。")
	}
	if len(out) > maxSnapshotItems {
		out = out[:maxSnapshotItems]
	}
	for i := range out {
		out[i] = clipLine(out[i], maxSnapshotChars)
	}
	return out
}

// afterLast reads naturally whether or not the run got an action done.
func afterLast(last string) string {
	if last == "" {
		return "第一步"
	}
	return "「" + last + "」之后"
}

// progressSummary is the one line a list shows: how far it got, what it was
// doing, how much it left behind.
func progressSummary(snap *core.ProgressSnapshot) string {
	var b strings.Builder
	fmt.Fprintf(&b, "已运行 %d 回合", snap.TurnsUsed)
	if len(snap.Done) > 0 {
		b.WriteString("，最后：" + snap.Done[len(snap.Done)-1])
	} else if !snap.Assembled {
		b.WriteString("，没有工具调用记录")
	}
	if len(snap.Artifacts) > 0 {
		fmt.Fprintf(&b, "，产出 %d 个文件", len(snap.Artifacts))
	}
	return clipLine(b.String(), maxSnapshotChars)
}

// progressHint is what the agent that carries the run on is told about where
// the last one stopped. Empty for a run that kept no snapshot.
func progressHint(p *core.ProgressSnapshot) string {
	if p == nil {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, "\n\n上次停下的地方（平台在中断时从事件记录里整理的，已运行 %d 回合，状态 %s）：", p.TurnsUsed, p.Status)
	list := func(label string, items []string) {
		if len(items) == 0 {
			return
		}
		b.WriteString("\n" + label + strings.Join(items, "；"))
	}
	list("已完成：", p.Done)
	list("中断时正在做：", p.InProgress)
	list("卡在：", p.Blocked)
	list("下一步建议：", p.NextSteps)
	list("已有的文件：", p.Artifacts)
	if !p.Assembled {
		b.WriteString("\n（这次没有工具调用记录，上面的内容只到状态和错误为止。）")
	}
	b.WriteString("\n先核对上面这些再动手（文件、白板都在），不要重新摸一遍，也不要把已经做完的再做一次。")
	return clipLine(b.String(), snapshotHintChars)
}

// keepsProgress reports whether a run's ending keeps a snapshot. A run that
// succeeded has its report instead; a refusal has nothing to show.
func keepsProgress(s core.RunStatus) bool {
	switch s {
	case core.RunExhausted, core.RunCancelled, core.RunFailed, core.RunPaused:
		return true
	}
	return false
}

// buildProgress reads what a snapshot needs from the store and the run's
// files, and assembles it. It reports whether this ending keeps one.
func (r *Runner) buildProgress(rs *runState, result core.RunFinishedPayload) (core.ProgressSnapshot, bool) {
	if !keepsProgress(result.Status) {
		return core.ProgressSnapshot{}, false
	}
	in := ProgressInput{Status: result.Status, Error: result.Error, Turns: result.Turns, InterruptedAt: time.Now(), traits: r.traits}
	// Reading the tail of the log and the file listing must never hold up the
	// end of a run: both are best-effort, under their own budget.
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	if src, ok := r.store.(recentEventStore); ok {
		if evs, err := src.RecentRunEvents(ctx, rs.id, snapshotTailEvents); err != nil {
			r.log.Warn("read events for the progress snapshot", "run", rs.id, "err", err)
		} else {
			in.Events = evs
		}
	}
	if r.files != nil {
		if entries, err := r.files.Tree(ctx, rs.id); err != nil {
			r.log.Warn("list files for the progress snapshot", "run", rs.id, "err", err)
		} else {
			for _, e := range entries {
				if !e.Dir {
					in.Files = append(in.Files, e.Path)
				}
			}
		}
	}
	return buildProgressSnapshot(in), true
}

// saveProgress builds the snapshot of a run that is ending and records it.
// A store that cannot keep one only costs a log line: the run's own finish
// never depends on this.
func (r *Runner) saveProgress(rs *runState, result core.RunFinishedPayload) {
	snap, keep := r.buildProgress(rs, result)
	ps, ok := r.store.(progressStore)
	if !ok {
		r.log.Warn("store cannot record a progress snapshot", "run", rs.id)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if !keep {
		// This ending has nothing to show: the run has its report, or ended
		// without anything worth carrying on from. A snapshot of an earlier
		// attempt must not survive it. A resume leaves one behind, and a run
		// that ends normally never writes one, so it would be shown for ever.
		if err := ps.ClearRunProgress(ctx, rs.id); err != nil {
			r.log.Warn("clear the progress snapshot", "run", rs.id, "err", err)
		}
		return
	}
	raw, err := json.Marshal(snap)
	if err != nil {
		r.log.Warn("encode the progress snapshot", "run", rs.id, "err", err)
		return
	}
	if err := ps.SetRunProgress(ctx, rs.id, raw); err != nil {
		r.log.Warn("record the progress snapshot", "run", rs.id, "err", err)
		return
	}
	r.log.Info("progress snapshot recorded", "run", rs.id, "status", result.Status,
		"done", len(snap.Done), "files", len(snap.Artifacts), "assembled", snap.Assembled)
}

// recentEventStore reads the latest events of a run (the real store does).
type recentEventStore interface {
	RecentRunEvents(ctx context.Context, runID string, limit int) ([]core.Event, error)
}

// progressStore records a run's snapshot (the real store does).
type progressStore interface {
	SetRunProgress(ctx context.Context, id string, snap json.RawMessage) error
	ClearRunProgress(ctx context.Context, id string) error
}

// progressReader reads a run's snapshot back (the real store does).
type progressReader interface {
	RunProgress(ctx context.Context, id string) (*core.ProgressSnapshot, error)
}

// ---- small helpers ----

// toolArg reads one string argument of a tool call.
func toolArg(input json.RawMessage, key string) string {
	if len(input) == 0 {
		return ""
	}
	var m map[string]any
	if json.Unmarshal(input, &m) != nil {
		return ""
	}
	s, _ := m[key].(string)
	return strings.TrimSpace(s)
}

// lastDoneLines keeps the last n finished actions, once each, oldest first: a
// run that read the same file ten times says so once.
func lastDoneLines(done []progressAction, n int) []string {
	out := []string{}
	seen := map[string]bool{}
	for i := len(done) - 1; i >= 0 && len(out) < n; i-- {
		line := progressDoneLine(done[i])
		if line == "" || seen[line] {
			continue
		}
		seen[line] = true
		out = append(out, clipLine(line, maxSnapshotChars))
	}
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out
}

// progressDoneLine is the done line of one call: a command says whether it
// passed, which is the difference between "ran the tests" and "the tests
// passed".
func progressDoneLine(a progressAction) string {
	s := progressPhrase(a)
	if a.name == "sandbox_run" || a.name == "remote_run" {
		s += "（通过）"
	}
	return s
}

// trimmedPath turns a tool's path into the one form the snapshot shows.
func trimmedPath(p string) string {
	p = strings.TrimSpace(strings.ReplaceAll(p, "\\", "/"))
	p = strings.TrimPrefix(p, "/workspace/")
	p = strings.TrimPrefix(p, "/")
	return p
}

// pathBase is the last element of a path, for "读了 report.md".
func pathBase(p string) string {
	p = trimmedPath(p)
	if p == "" {
		return ""
	}
	if i := strings.LastIndexByte(p, '/'); i >= 0 {
		return p[i+1:]
	}
	return p
}

// urlHost is the host of a URL, for "读了网页 example.com".
func urlHost(u string) string {
	u = strings.TrimSpace(u)
	if i := strings.Index(u, "://"); i >= 0 {
		u = u[i+3:]
	}
	if u == "" {
		return ""
	}
	if i := strings.IndexAny(u, "/?#"); i >= 0 {
		u = u[:i]
	}
	return u
}

// firstLine is the first non-empty line of a text, for a short "what did it
// say" on a failed call.
func firstLine(s string) string {
	for _, line := range strings.Split(s, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			return line
		}
	}
	return ""
}

// snapshotAfterRestart records the snapshot of a run that a restart
// interrupted. Such a run never reached finish — the process died — so its
// snapshot is built here, before it is put back to work.
func (r *Runner) snapshotAfterRestart(ctx context.Context, runID string) {
	st, ok := r.store.(interface {
		GetRun(ctx context.Context, id string) (core.Run, error)
	})
	if !ok {
		return
	}
	run, err := st.GetRun(ctx, runID)
	if err != nil {
		r.log.Warn("read a run interrupted by the restart", "run", runID, "err", err)
		return
	}
	if run.Progress != nil || !keepsProgress(run.Status) {
		return
	}
	turns := 0
	in := ProgressInput{Status: run.Status, Error: run.Error, InterruptedAt: time.Now(), traits: r.traits}
	if src, ok := r.store.(recentEventStore); ok {
		if evs, err := src.RecentRunEvents(ctx, runID, snapshotTailEvents); err == nil {
			in.Events = evs
			for _, ev := range evs {
				if ev.Type == core.EvLLMCompleted {
					turns++
				}
			}
		}
	}
	if r.files != nil {
		if entries, err := r.files.Tree(ctx, runID); err == nil {
			for _, e := range entries {
				if !e.Dir {
					in.Files = append(in.Files, e.Path)
				}
			}
		}
	}
	in.Turns = turns
	snap := buildProgressSnapshot(in)
	ps, ok := r.store.(progressStore)
	if !ok {
		return
	}
	raw, err := json.Marshal(snap)
	if err != nil {
		return
	}
	if err := ps.SetRunProgress(ctx, runID, raw); err != nil {
		r.log.Warn("record the progress snapshot of a run a restart interrupted", "run", runID, "err", err)
		return
	}
	r.log.Info("progress snapshot recorded after a restart", "run", runID, "turns", turns, "files", len(snap.Artifacts))
}
