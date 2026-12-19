package orchestrator

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/module"
)

// Receipts: when a member hands a task back, the platform adds what the
// member actually did — the commands it ran with their exit codes, the
// files it wrote, the pages it fetched — from its own record. A leader
// then reads "12 tests passed" next to whether any test command ran.
//
// Every command gets a number (c + the ID of its tool.result event), shown
// to the agent that ran it and in the receipt. The report cites these
// numbers as evidence for the acceptance criteria, and because the number
// is the event's ID, the platform can check it even after a resume.

type cmdRecord struct {
	ID       string // c22239
	Agent    string
	Computer string // "" = the agent's own sandbox
	Command  string
	Exit     int
	Failed   string // the call itself failed: why (no exit code)
	TimedOut bool
	// LastStep: the exit code may be the last step's only (a pipe, or
	// several statements), so it does not prove the earlier ones succeeded.
	LastStep bool
	// Steps: the step codes the command saved and printed itself
	// (label -> code); when present they stand for the steps, and the
	// exit code is no longer the last step's only.
	Steps map[string]int
	// Tests: what a test runner in the output said, if one did.
	Tests *testSummary
	// OtherRun: it reached into another run's directory.
	OtherRun bool
}

func (c cmdRecord) ok() bool {
	return c.Failed == "" && !c.TimedOut && c.Exit == 0 && (c.Tests == nil || c.Tests.Failed == 0) && c.failedStep() == ""
}

// failedStep names the printed step codes that are not 0 ("" = none).
func (c cmdRecord) failedStep() string {
	var bad []string
	for l, v := range c.Steps {
		if v != 0 {
			bad = append(bad, fmt.Sprintf("%s=%d", l, v))
		}
	}
	sort.Strings(bad)
	return strings.Join(bad, " ")
}

func (c cmdRecord) stepsText() string {
	var ls []string
	for l, v := range c.Steps {
		ls = append(ls, fmt.Sprintf("%s=%d", l, v))
	}
	sort.Strings(ls)
	return strings.Join(ls, " ")
}

func (c cmdRecord) outcome() string {
	var s string
	switch {
	case c.Failed != "":
		return "调用失败：" + clipLine(c.Failed, 80)
	case c.TimedOut:
		s = "超时被终止"
	default:
		s = fmt.Sprintf("退出码 %d", c.Exit)
		switch {
		case c.failedStep() != "":
			s += "，但记下的分步退出码有失败：" + c.failedStep()
		case len(c.Steps) > 0:
			s += "（分步退出码：" + c.stepsText() + "）"
		case c.LastStep:
			s += "（管道或多条命令，只代表最后一步）"
		}
	}
	if c.Tests != nil {
		s += fmt.Sprintf("；%s：%d 通过，%d 失败", c.Tests.Runner, c.Tests.Passed, c.Tests.Failed)
	}
	return s
}

// proves reports whether the command's result shows it succeeded as a
// whole: its exit code stands for the whole command, or a test runner's
// summary says so.
func (c cmdRecord) proves() bool {
	return c.ok() && (!c.LastStep || c.Tests != nil)
}

// commandRecord reads a command tool call and its result.
func commandRecord(agent string, eventID int64, c core.ToolCall, content string, isErr bool) cmdRecord {
	var in struct {
		Command  string `json:"command"`
		Computer string `json:"computer"`
	}
	_ = json.Unmarshal(c.Input, &in)
	rec := cmdRecord{ID: "c" + strconv.FormatInt(eventID, 10), Agent: agent, Command: strings.TrimSpace(in.Command), Computer: in.Computer,
		LastStep: lastStepOnly(in.Command)}
	if isErr {
		rec.Failed = content
		return rec
	}
	var out struct {
		ExitCode *int   `json:"exit_code"`
		Computer string `json:"computer"`
		TimedOut any    `json:"timed_out"`
		Stdout   string `json:"stdout"`
		Stderr   string `json:"stderr"`
	}
	if err := json.Unmarshal([]byte(content), &out); err != nil || out.ExitCode == nil {
		rec.Failed = "没有退出码"
		return rec
	}
	rec.Exit = *out.ExitCode
	if out.Computer != "" {
		rec.Computer = out.Computer
	}
	rec.TimedOut = out.TimedOut != nil && out.TimedOut != false
	rec.Tests = readTests(out.Stdout + "\n" + out.Stderr)
	if rec.LastStep {
		if codes, ok := stepCodes(in.Command, out.Stdout+"\n"+out.Stderr); ok {
			rec.Steps, rec.LastStep = codes, false
		}
	}
	return rec
}

// commandLog holds the commands run in this run, by number.
type commandLog struct {
	mu   sync.Mutex
	byID map[string]cmdRecord
}

func (l *commandLog) add(c cmdRecord) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.byID == nil {
		l.byID = map[string]cmdRecord{}
	}
	l.byID[c.ID] = c
}

func (l *commandLog) get(id string) (cmdRecord, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	c, ok := l.byID[id]
	return c, ok
}

// eventLister reads a run's events (the database store does).
type eventLister interface {
	ListRunEvents(ctx context.Context, runID string, afterID int64, limit int) ([]core.Event, error)
}

// lookupCommand finds a command by its number: in this run's log, or (for
// a command from before a resume) in the run's recorded events.
func (t *teamRun) lookupCommand(ctx context.Context, id string) (cmdRecord, bool) {
	if c, ok := t.cmds.get(id); ok {
		return c, true
	}
	n, err := strconv.ParseInt(strings.TrimPrefix(id, "c"), 10, 64)
	if err != nil || n <= 0 || !strings.HasPrefix(id, "c") {
		return cmdRecord{}, false
	}
	st, ok := t.rs.r.store.(eventLister)
	if !ok {
		return cmdRecord{}, false
	}
	evs, err := st.ListRunEvents(ctx, t.rs.id, n-1, 1)
	if err != nil || len(evs) == 0 || evs[0].ID != n || evs[0].Type != core.EvToolResult {
		return cmdRecord{}, false
	}
	var res core.ToolResultPayload
	if json.Unmarshal(evs[0].Payload, &res) != nil || t.rs.r.traits.kind(res.Name) != module.KindCommand {
		return cmdRecord{}, false
	}
	// The command itself is on the tool.called event the result points to.
	call := core.ToolCall{Name: res.Name}
	if evs[0].ParentID > 0 {
		if cs, err := st.ListRunEvents(ctx, t.rs.id, evs[0].ParentID-1, 1); err == nil && len(cs) == 1 && cs[0].ID == evs[0].ParentID {
			var called core.ToolCalledPayload
			if json.Unmarshal(cs[0].Payload, &called) == nil {
				call.Input = called.Input
			}
		}
	}
	c := commandRecord(evs[0].AgentID, n, call, res.Content, res.IsError)
	t.cmds.add(c)
	return c, true
}

// trail is what one agent did during one task.
type trail struct {
	mu          sync.Mutex
	cmds        []cmdRecord
	written     []string
	downloads   []string
	fetched     int
	fetchFailed int
	notes       int
	otherRuns   []string // operations that reached into other runs' directories
	// Plugin calls that change something (not marked read-only), with their
	// results: a CTF flag submitted and what the range said was missing from
	// receipts, so members wrote it out at length in their reports.
	plugins []string
}

// maxReceiptPlugins: a receipt lists at most this many plugin calls (the last ones).
const maxReceiptPlugins = 15

func (tr *trail) recordPlugin(name string, input json.RawMessage, content string, isErr bool) {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	res := clipLine(strings.Join(strings.Fields(content), " "), 160)
	if isErr {
		res = "出错：" + res
	}
	tr.plugins = append(tr.plugins, fmt.Sprintf("%s %s → %s", name, clipLine(string(input), 160), res))
}

func (tr *trail) record(c core.ToolCall, kind module.ToolKind, isErr bool, cmd *cmdRecord) {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	if cmd != nil {
		tr.cmds = append(tr.cmds, *cmd)
		if cmd.OtherRun {
			tr.otherRuns = append(tr.otherRuns, cmd.ID)
		}
		return
	}
	var in struct {
		Path string `json:"path"`
		URL  string `json:"url"`
	}
	_ = json.Unmarshal(c.Input, &in)
	switch {
	case kind == module.KindWrite:
		if !isErr {
			tr.written = append(tr.written, in.Path)
		}
	case kind == module.KindDownload:
		if !isErr {
			tr.downloads = append(tr.downloads, firstNonEmpty(in.Path, in.URL))
		}
	case c.Name == "web_fetch":
		tr.fetched++
		if isErr {
			tr.fetchFailed++
		}
	case c.Name == "note_add":
		if !isErr {
			tr.notes++
		}
	}
}

func firstNonEmpty(s ...string) string {
	for _, x := range s {
		if strings.TrimSpace(x) != "" {
			return x
		}
	}
	return ""
}

// maxReceiptCommands: a receipt lists at most this many commands (the last ones).
const maxReceiptCommands = 15

// receipt renders the trail for the leader.
func (tr *trail) receipt() string {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	var b strings.Builder
	b.WriteString("【平台回执】下面是平台记录的这次任务实际做过的操作，不是队员的自述：\n")
	if len(tr.cmds) == 0 {
		b.WriteString("- 没有运行任何命令。\n")
	} else {
		failed := 0
		for _, c := range tr.cmds {
			if !c.ok() {
				failed++
			}
		}
		fmt.Fprintf(&b, "- 运行命令 %d 条", len(tr.cmds))
		if failed > 0 {
			fmt.Fprintf(&b, "，其中 %d 条没有成功", failed)
		}
		b.WriteString("：\n")
		shown := tr.cmds
		if len(shown) > maxReceiptCommands {
			fmt.Fprintf(&b, "  （前 %d 条略）\n", len(shown)-maxReceiptCommands)
			shown = shown[len(shown)-maxReceiptCommands:]
		}
		for _, c := range shown {
			where := ""
			if c.Computer != "" {
				where = "（" + c.Computer + "）"
			}
			fmt.Fprintf(&b, "  %s %s%s → %s\n", c.ID, clipLine(c.Command, 140), where, c.outcome())
		}
	}
	if len(tr.written) > 0 {
		fmt.Fprintf(&b, "- 用文件工具手写的文件：%s\n", strings.Join(dedupe(tr.written), "、"))
	}
	if len(tr.downloads) > 0 {
		fmt.Fprintf(&b, "- 下载：%s\n", strings.Join(dedupe(tr.downloads), "、"))
	}
	if tr.fetched > 0 {
		fmt.Fprintf(&b, "- 抓取网页 %d 次", tr.fetched)
		if tr.fetchFailed > 0 {
			fmt.Fprintf(&b, "（%d 次失败）", tr.fetchFailed)
		}
		b.WriteString("\n")
	}
	if tr.notes > 0 {
		fmt.Fprintf(&b, "- 白板笔记 %d 条\n", tr.notes)
	}
	if len(tr.plugins) > 0 {
		fmt.Fprintf(&b, "- 插件调用（会改变状态的）%d 次：\n", len(tr.plugins))
		shown := tr.plugins
		if len(shown) > maxReceiptPlugins {
			fmt.Fprintf(&b, "  （前 %d 次略）\n", len(shown)-maxReceiptPlugins)
			shown = shown[len(shown)-maxReceiptPlugins:]
		}
		for _, p := range shown {
			b.WriteString("  " + p + "\n")
		}
	}
	if len(tr.otherRuns) > 0 {
		fmt.Fprintf(&b, "- 访问了其他任务的目录 %d 次（%s）：用到的材料不是这次任务给的，没有核对过\n", len(tr.otherRuns), strings.Join(dedupe(tr.otherRuns), "、"))
	}
	return b.String()
}

// watch is what the team's agents report each tool call to: commands are
// numbered and logged, and a member's calls go into its current trail.
// It returns text to append to the result the agent sees.
func (t *teamRun) watch(a *agent) func(c core.ToolCall, content string, isErr bool, eventID int64) string {
	return func(c core.ToolCall, content string, isErr bool, eventID int64) string {
		var cmd *cmdRecord
		kind := t.rs.r.traits.kind(c.Name)
		if kind == module.KindCommand && eventID > 0 {
			rec := commandRecord(a.id(), eventID, c, content, isErr)
			rec.OtherRun = otherRunDirs(t.rs.id, rec.Command)
			t.cmds.add(rec)
			cmd = &rec
		}
		if tr := a.currentTrail(); tr != nil {
			tr.record(c, kind, isErr, cmd)
			if mt, ok := t.rs.r.runTrait(t.rs, c.Name); ok && mt.Kind == module.KindExternal && !mt.ReadOnly {
				tr.recordPlugin(c.Name, c.Input, content, isErr)
			}
			if cmd == nil && strings.Contains(content, otherRunWarning) {
				tr.mu.Lock()
				tr.otherRuns = append(tr.otherRuns, c.Name)
				tr.mu.Unlock()
			}
		}
		if cmd != nil {
			return "\n[命令编号 " + cmd.ID + "]"
		}
		return ""
	}
}
