package orchestrator

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/provider"
)

// A platform start is reported by the Commander itself: exactly one model
// call, no conversation. The answer is stored on the startup notice and shown
// in the platform-notice bell, so nothing lands in a chat log, no tool runs
// and no run or mission is touched.

// StartupBrief is what the Commander is told about one platform start.
type StartupBrief struct {
	StartedAt      time.Time // when the server began to start
	Reason         string    // cold | restart
	Recovered      int       // interrupted runs picked up again
	MaxTurns       int       // model calls per agent task (web-editable)
	LeaderMaxTurns int       // model calls for a leader / the Commander
	TurnsUnlimited bool      // runs have no turn limit, only the time limit
	TimeoutMinutes int       // wall-clock limit per run
	Tools          []string  // tools the Commander has right now (filled in when empty)
}

const startupBriefSystem = `你是 Collegent（一个多智能体平台）的主智能体（Commander，指挥官）。平台进程刚刚启动完成，平台请你向用户报个到：告诉用户平台已经可用，以及这次启动的关键情况。

规则：
- 只输出一句话，直接对用户说，中文不超过 60 个字；不要分点、不要 Markdown、不要引号、不要解释你在做什么。
- 必须说清楚：启动时间、是冷启动还是重启；如果是重启，说明恢复了几个被中断的任务（没有就说没有被中断的任务）。
- 这一轮不要调用任何工具，也不要派人干活或改动任何东西，用户之后会自己找你。
- 不要写“平台通知”“系统提示”这类字样，也不要编造没有给你的信息。`

// prompt renders what the model is told about this start.
func (b StartupBrief) prompt() string {
	when := b.StartedAt.Local().Format("2006-01-02 15:04:05")
	kind := "冷启动（上次不是热重启，或这是第一次启动）"
	if b.Reason == "restart" {
		kind = "重启（同一个引导进程下换了一个新的服务进程）"
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "平台启动时间：%s（服务器本地时间）\n", when)
	fmt.Fprintf(&sb, "启动类型：%s\n", kind)
	fmt.Fprintf(&sb, "被中断并已恢复的任务：%d 个\n", b.Recovered)
	if b.TurnsUnlimited {
		fmt.Fprintf(&sb, "当前运行上限：任务不限回合数；单次运行最多 %d 分钟；和你对话的单次回复最多 %d 回合\n", b.TimeoutMinutes, b.LeaderMaxTurns)
	} else {
		fmt.Fprintf(&sb, "当前运行上限：单个任务最多 %d 回合；队长/指挥最多 %d 回合；单次运行最多 %d 分钟\n",
			b.MaxTurns, b.LeaderMaxTurns, b.TimeoutMinutes)
	}
	if len(b.Tools) > 0 {
		fmt.Fprintf(&sb, "你现在可用的工具（本轮不要调用）：%s\n", strings.Join(b.Tools, "、"))
	}
	sb.WriteString("\n请用一句话向用户汇报这次启动。")
	return sb.String()
}

// StartupNote asks the Commander's model once for that one-line report. It
// opens no conversation and runs no tools; the caller stores the text on the
// startup notice. The Commander model is resolved by the caller.
func (r *Runner) StartupNote(ctx context.Context, cm core.CommanderModel, b StartupBrief) (string, core.Usage, float64, error) {
	s, err := r.resolve(core.AgentConfig{Name: "主智能体", Endpoint: cm.Endpoint, Model: cm.Model}, "commander", core.RoleCommander)
	if err != nil {
		return "", core.Usage{}, 0, err
	}
	model := s.model
	model.MaxTokens = 2000 // room for a reasoning model's thinking
	if model.Effort != "" {
		model.Effort = "low"
	}
	if len(b.Tools) == 0 {
		b.Tools = r.startupToolNames()
	}
	sess, err := r.newSess(s.ep, provider.SessionConfig{Model: model, System: startupBriefSystem})
	if err != nil {
		return "", core.Usage{}, 0, err
	}
	sess.AddUserText(b.prompt())
	callCtx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	release, err := r.endpoints.Acquire(callCtx, s.ep.ID)
	if err != nil {
		return "", core.Usage{}, 0, err
	}
	turn, err := sess.Next(callCtx, func(provider.Delta) {})
	release()
	if err != nil {
		return "", core.Usage{}, 0, fmt.Errorf("startup brief: %w", err)
	}
	return oneLineText(turn.Text), turn.Usage, provider.Cost(model.Price, turn.Usage), nil
}

// startupToolNames lists the tools the Commander has right now.
func (r *Runner) startupToolNames() []string {
	kit, err := r.research()
	if err != nil {
		return nil
	}
	names := make([]string, 0, len(kit.Tools))
	for _, t := range kit.Tools {
		if n := t.Spec().Name; n != "" {
			names = append(names, n)
		}
	}
	sort.Strings(names)
	return names
}

// oneLineText keeps the Commander's answer to a single short line: the notice
// is a bell entry, not a report.
func oneLineText(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	s = strings.Trim(s, "\"'“”「」")
	const max = 200
	if r := []rune(s); len(r) > max {
		s = string(r[:max]) + "…"
	}
	return s
}
