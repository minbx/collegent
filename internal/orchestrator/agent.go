package orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"golang.org/x/sync/errgroup"

	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/provider"
	"github.com/minbx/collegent/internal/runrec"
	"github.com/minbx/collegent/internal/tools"
)

// agent is one model-driven participant of a run. runTask feeds it an input
// and loops model turns + tool calls until the model stops calling tools.
type agent struct {
	rs    *runState
	seat  seat
	tools *tools.Registry
	sess  provider.Session
	turn  int
	// stopAfterTools, when it returns true after a tool round, ends the
	// task without another model call (e.g. the leader submitted the report).
	stopAfterTools func() bool
	// mail, when set, returns news (messages from other participants) to
	// show the model after its tool calls.
	mail func() string
	// mailAtRoundStart also takes mail at the start of every round and
	// shows it as the user's next message, before the model call. Solo
	// runs set it (their only correspondent is the Commander); teams do
	// not, so their mail keeps arriving with tool results only.
	mailAtRoundStart bool
	// wrapUp, when set, is shown with the tool results once only wrapUpAt
	// turns are left (%d is the number left), so the agent can finish in time.
	wrapUp   string
	wrapUpAt int
	// clock, when set, returns a line with the time used, shown after tool
	// results (empty when it has not changed since the last one).
	clock func() string
	// persist, when set, saves the model context after each round so the
	// run can be resumed later with the agent remembering its work.
	persist func()
	// watch, when set, sees every tool call with its result and the ID of
	// the recorded result event; what it returns is appended to the result
	// the model sees (e.g. a command's number).
	watch func(c core.ToolCall, content string, isErr bool, eventID int64) string
	// trail collects what the agent does during its current task.
	trail atomic.Pointer[trail]
	// ctxTokens is the conversation's size at the last model call, and
	// ctxTold the size last reported to the agent (see contextLine).
	ctxTokens, ctxTold int64
}

// contextStep: the agent hears its conversation's size each time it grows by
// this much; contextWarn: past this share of a known window, every round.
const (
	contextStep = 50_000
	contextWarn = 0.8
)

// contextLine tells the agent how big its conversation is ("" when there is
// nothing new). Run 01a250a5…ad4e: the leader, at 300 thousand tokens and not
// knowing the model's window, ended the run with 29 tasks in progress "while
// I can still write a good report", in a mission without a time limit.
func (a *agent) contextLine() string {
	n, limit := a.ctxTokens, a.seat.model.ContextTokens
	near := limit > 0 && float64(n) >= contextWarn*float64(limit)
	if n/contextStep <= a.ctxTold/contextStep && !near {
		return ""
	}
	a.ctxTold = n
	switch {
	case near:
		return fmt.Sprintf("【上下文：你的对话约 %s token，已到这个模型上限 %s 的 %d%%。把还要用的结论写进白板或 NAS，少读大段内容、回复写短；超出上限后模型调用会失败。】",
			wan(n), wan(limit), n*100/limit)
	case limit > 0:
		return fmt.Sprintf("【上下文：你的对话约 %s token，这个模型上限 %s，还远。上下文不是提前结束任务的理由。】", wan(n), wan(limit))
	}
	return fmt.Sprintf("【上下文：你的对话约 %s token。上下文不是提前结束任务的理由：任务按要求做完。】", wan(n))
}

// wan writes a token count in units of 10 000 (万).
func wan(n int64) string {
	return strconv.FormatFloat(float64(n)/10000, 'f', 1, 64) + " 万"
}

// currentTrail is the record of the agent's current task (nil: none kept).
func (a *agent) currentTrail() *trail { return a.trail.Load() }

type outcome struct {
	text      string
	stop      core.StopReason
	detail    string
	exhausted bool
}

func (r *Runner) newAgent(rs *runState, s seat, sys sysPrompt, reg *tools.Registry) (*agent, error) {
	sess, err := r.newSess(s.ep, provider.SessionConfig{
		Model: s.model, System: sys.text, Tools: reg.Specs(), SessionID: rs.id + "/" + s.info.ID,
	})
	if err != nil {
		rs.emit(s.info.ID, 0, core.EvAgentError, core.AgentErrorPayload{Message: err.Error()})
		return nil, err
	}
	rs.emit(s.info.ID, 0, core.EvAgentStarted, core.AgentStartedPayload{Agent: s.info, Tools: reg.Names(), System: sys.text, PromptVariant: sys.variant})
	// A resumed run's agent goes on from its last turn: turn numbers key the
	// run page's rows, and ones starting again at 1 were merged into the old
	// rows (run 01a250a5…ad4e showed nothing after its restart at 22:31).
	return &agent{rs: rs, seat: s, tools: reg, sess: sess, turn: rs.pastTurns[s.info.ID]}, nil
}

func (a *agent) id() string { return a.seat.info.ID }

// forget clears the conversation (the system prompt stays): the next task
// starts clean. Members carrying one long conversation across many unrelated
// tasks reached 150-230 thousand tokens of earlier output, and every model
// call slowed down and wandered.
func (a *agent) forget() {
	if err := a.sess.Restore(json.RawMessage("[]")); err != nil {
		a.rs.r.log.Warn("clear an agent's conversation", "agent", a.id(), "err", err)
		return
	}
	a.rs.emit(a.id(), 0, core.EvMessageSent, core.MessageSentPayload{From: "platform", To: a.id(), Kind: core.MsgSystem,
		Text: "（平台：这个任务从干净的对话开始，之前任务的过程不在你的记忆里；需要时看白板和 NAS。）"})
	if a.persist != nil {
		a.persist()
	}
}

func (a *agent) setStatus(s core.AgentState) {
	a.rs.emit(a.id(), 0, core.EvAgentStatus, core.AgentStatusPayload{State: s})
}

func (a *agent) runTask(ctx context.Context, input string) (outcome, error) {
	return a.runTaskN(ctx, input, nil, 0)
}

// runTaskWith is runTask with images attached to the input.
func (a *agent) runTaskWith(ctx context.Context, input string, images []provider.Image) (outcome, error) {
	return a.runTaskN(ctx, input, images, 0)
}

// runTaskN is runTask with at most turns model calls (0: the usual limit).
func (a *agent) runTaskN(ctx context.Context, input string, images []provider.Image, turns int) (outcome, error) {
	if len(images) > 0 {
		a.sess.AddUserContent(input, images)
	} else {
		a.sess.AddUserText(input)
	}
	// The run took its limits when it started; a conversation (no launch)
	// reads the current ones.
	maxTurns, leaderMaxTurns := a.rs.maxTurns, a.rs.leaderMaxTurns
	if maxTurns <= 0 {
		maxTurns, leaderMaxTurns, _ = a.rs.r.savedLimits()
	}
	if a.seat.info.Role == core.RoleLeader || a.seat.info.Role == core.RoleCommander {
		// Leaders and commanders have their own turn budget, set separately in
		// the web UI; it is no longer a multiplication of the member value.
		if leaderMaxTurns > 0 {
			maxTurns = leaderMaxTurns
		}
	}
	if turns > 0 {
		maxTurns = turns
	}
	if a.persist != nil {
		defer a.persist()
	}
	bogus := 0 // consecutive turns that called only tools that do not exist
	for i := 0; i < maxTurns; i++ {
		// Steering for a solo run arrives here: take it without blocking and
		// show it as the user's next message before this round's model call,
		// so the changed instruction applies from this round on.
		if a.mailAtRoundStart && a.mail != nil {
			if news := strings.TrimSpace(a.mail()); news != "" {
				a.sess.AddUserText(news)
			}
		}
		a.turn++
		turn := a.turn
		a.rs.emit(a.id(), 0, core.EvLLMRequested, core.LLMRequestedPayload{Turn: turn})

		start := time.Now()
		res, err := a.call(ctx, turn)
		if err != nil {
			if ctx.Err() != nil {
				return outcome{}, ctx.Err()
			}
			a.rs.emit(a.id(), 0, core.EvAgentError, core.AgentErrorPayload{Message: err.Error()})
			return outcome{}, err
		}
		cost := provider.Cost(a.seat.model.Price, res.Usage)
		a.rs.add(res.Usage, cost)
		a.ctxTokens = res.Usage.InputTokens + res.Usage.CacheReadTokens + res.Usage.CacheWriteTokens
		if res.ToolCalls == nil {
			res.ToolCalls = []core.ToolCall{}
		}
		completedID := a.rs.emit(a.id(), 0, core.EvLLMCompleted, core.LLMCompletedPayload{
			Turn: turn, Endpoint: a.seat.ep.ID, Model: a.seat.model.ID, Text: res.Text, Thinking: res.Thinking, ToolCalls: res.ToolCalls,
			Stop: res.Stop, StopDetail: res.StopDetail, Usage: res.Usage, CostUSD: cost,
			DurationMS: time.Since(start).Milliseconds(),
		})
		if res.Stop == core.StopRefusal {
			return outcome{text: res.Text, stop: res.Stop, detail: res.StopDetail}, nil
		}
		if len(res.ToolCalls) == 0 {
			return outcome{text: res.Text, stop: res.Stop, detail: res.StopDetail}, nil
		}
		results := a.runTools(ctx, completedID, res.ToolCalls)
		if a.allUnknown(res.ToolCalls) {
			bogus++
		} else {
			bogus = 0
		}
		if bogus >= maxBogusTurns {
			msg := fmt.Sprintf("模型连续 %d 轮只调用不存在的工具（比如 %q），这个任务已停止。", bogus, clipLine(res.ToolCalls[0].Name, 60))
			a.rs.emit(a.id(), 0, core.EvAgentError, core.AgentErrorPayload{Message: msg})
			return outcome{}, errors.New(msg)
		}
		if a.mail != nil && len(results) > 0 {
			if news := a.mail(); news != "" {
				results[len(results)-1].Content += "\n" + news
			}
		}
		if a.clock != nil && len(results) > 0 {
			if line := a.clock(); line != "" {
				results[len(results)-1].Content += "\n" + line
			}
		}
		if line := a.contextLine(); line != "" && len(results) > 0 {
			results[len(results)-1].Content += "\n" + line
		}
		if left := maxTurns - i - 1; a.wrapUp != "" && turns == 0 && left == a.wrapUpAt && len(results) > 0 {
			results[len(results)-1].Content += "\n" + fmt.Sprintf(a.wrapUp, left)
		}
		a.sess.AddToolResults(results)
		if a.persist != nil {
			a.persist()
		}
		if ctx.Err() != nil {
			return outcome{}, ctx.Err()
		}
		if a.stopAfterTools != nil && a.stopAfterTools() {
			return outcome{text: res.Text, stop: core.StopEndTurn}, nil
		}
	}
	return outcome{exhausted: true}, nil
}

func (a *agent) call(ctx context.Context, turn int) (*provider.Turn, error) {
	release, err := a.rs.r.endpoints.Acquire(ctx, a.seat.ep.ID)
	if err != nil {
		return nil, err
	}
	defer release()
	for attempt := 1; ; attempt++ {
		res, err := a.sess.Next(ctx, func(d provider.Delta) {
			a.rs.ephemeral(a.id(), core.EvLLMDelta, core.LLMDeltaPayload{Turn: turn, Kind: d.Kind, Text: d.Text})
		})
		// A stalled stream left the history untouched: ask again.
		if err == nil || !errors.Is(err, provider.ErrStalled) || attempt > maxStallRetries || ctx.Err() != nil {
			return res, err
		}
		a.rs.emit(a.id(), 0, core.EvAgentError, core.AgentErrorPayload{
			Message:  fmt.Sprintf("模型 %s 没有返回任何数据，已断开重试（第 %d 次）", provider.StallTimeout.Round(time.Second), attempt),
			Retrying: true,
		})
	}
}

// maxBogusTurns: a model that calls only tools that do not exist this many
// turns in a row is stuck (run 01a1d0f4: codestral echoed an error text as
// the tool name 120 times), and its task ends.
const maxBogusTurns = 3

func (a *agent) allUnknown(calls []core.ToolCall) bool {
	for _, c := range calls {
		if _, ok := a.tools.Get(c.Name); ok {
			return false
		}
	}
	return len(calls) > 0
}

// maxStallRetries: how many times a stalled model call is tried again.
const maxStallRetries = 2

// runTools executes one turn's tool calls concurrently and returns results
// in call order.
func (a *agent) runTools(ctx context.Context, parent int64, calls []core.ToolCall) []provider.ToolResult {
	results := make([]provider.ToolResult, len(calls))
	var g errgroup.Group
	for i, c := range calls {
		g.Go(func() error {
			calledID := a.rs.emit(a.id(), parent, core.EvToolCalled, core.ToolCalledPayload{CallID: c.ID, Name: c.Name, Input: c.Input})
			start := time.Now()
			callCtx, meta := tools.WithMeta(ctx)
			content, isErr := a.callTool(callCtx, c)
			results[i] = provider.ToolResult{CallID: c.ID, Content: content, IsError: isErr}
			if a.seat.model.Vision {
				results[i].Images = meta.Images()
			}
			resultID := a.rs.emit(a.id(), calledID, core.EvToolResult, core.ToolResultPayload{
				CallID: c.ID, Name: c.Name, Content: content, IsError: isErr, DurationMS: time.Since(start).Milliseconds(),
				Meta: meta.Map(),
			})
			if a.watch != nil {
				results[i].Content += a.watch(c, content, isErr, resultID)
			}
			return nil
		})
	}
	_ = g.Wait()
	return results
}

func (a *agent) callTool(ctx context.Context, c core.ToolCall) (content string, isErr bool) {
	t, ok := a.tools.Get(c.Name)
	if !ok {
		names := a.tools.Names()
		slices.Sort(names)
		return fmt.Sprintf(runrec.UnknownTool,
			clipLine(c.Name, 80), strings.Join(names, ", ")), true
	}
	defer func() {
		if p := recover(); p != nil {
			a.rs.r.log.Error("tool panic", "tool", c.Name, "panic", p)
			content, isErr = "internal tool error", true
		}
	}()
	env := tools.Env{AgentID: a.id()}
	if a.rs.conv {
		env.ConversationID = a.rs.id
	} else {
		env.RunID = a.rs.id
	}
	out, err := t.Call(ctx, env, c.Input)
	if err != nil {
		return err.Error(), true
	}
	return out, false
}
