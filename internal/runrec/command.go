package runrec

// What a run's record says about the commands its agents ran: the receipts
// a member hands back, the dossier, the lessons and the auditor all read
// commands the same way.
//
// Every command gets a number (c + the ID of its tool.result event), shown
// to the agent that ran it and in the receipt. The report cites these
// numbers as evidence for the acceptance criteria, and because the number
// is the event's ID, the platform can check it even after a resume.

import (
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/tools"
)

// Command is a command an agent ran.
type Command struct {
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
	Tests *TestSummary
	// OtherRun: it reached into another run's directory.
	OtherRun bool
}

func (c Command) OK() bool {
	return c.Failed == "" && !c.TimedOut && c.Exit == 0 && (c.Tests == nil || c.Tests.Failed == 0) && c.FailedStep() == ""
}

// failedStep names the printed step codes that are not 0 ("" = none).
func (c Command) FailedStep() string {
	var bad []string
	for l, v := range c.Steps {
		if v != 0 {
			bad = append(bad, fmt.Sprintf("%s=%d", l, v))
		}
	}
	sort.Strings(bad)
	return strings.Join(bad, " ")
}

func (c Command) StepsText() string {
	var ls []string
	for l, v := range c.Steps {
		ls = append(ls, fmt.Sprintf("%s=%d", l, v))
	}
	sort.Strings(ls)
	return strings.Join(ls, " ")
}

func (c Command) Outcome() string {
	var s string
	switch {
	case c.Failed != "":
		return "调用失败：" + tools.ClipLine(c.Failed, 80)
	case c.TimedOut:
		s = "超时被终止"
	default:
		s = fmt.Sprintf("退出码 %d", c.Exit)
		switch {
		case c.FailedStep() != "":
			s += "，但记下的分步退出码有失败：" + c.FailedStep()
		case len(c.Steps) > 0:
			s += "（分步退出码：" + c.StepsText() + "）"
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
func (c Command) Proves() bool {
	return c.OK() && (!c.LastStep || c.Tests != nil)
}

// Parse reads a command tool call and its result.
func Parse(agent string, eventID int64, c core.ToolCall, content string, isErr bool) Command {
	var in struct {
		Command  string `json:"command"`
		Computer string `json:"computer"`
	}
	_ = json.Unmarshal(c.Input, &in)
	rec := Command{ID: "c" + strconv.FormatInt(eventID, 10), Agent: agent, Command: strings.TrimSpace(in.Command), Computer: in.Computer,
		LastStep: LastStepOnly(in.Command)}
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
	rec.Tests = ReadTests(out.Stdout + "\n" + out.Stderr)
	if rec.LastStep {
		if codes, ok := StepCodes(in.Command, out.Stdout+"\n"+out.Stderr); ok {
			rec.Steps, rec.LastStep = codes, false
		}
	}
	return rec
}
