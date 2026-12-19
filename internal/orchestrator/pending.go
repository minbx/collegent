package orchestrator

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/store"
)

// An agent's context is saved after each round: its model reply plus the
// results of the tools it called. A run cut off in the middle of a round
// comes back with the context of the round before, so the calls of that last
// round are gone from the agent's memory, though the event log has them: a
// tool.called is written before a tool runs and a tool.result after it.
//
// Like a database replaying its write-ahead log, a resume reads those records
// and tells each agent what it no longer remembers, in three kinds:
//
//   - finished (there is a result): it happened; do not do it again;
//   - unsure (called, no result): it may or may not have happened; for one
//     with real consequences, check before doing it again;
//   - read-only: safe to repeat.
//
// Nothing extra is written while a run works; the records already exist.

// pendingOp is one tool call the resumed agent does not remember.
type pendingOp struct {
	Name   string
	Input  string
	Result string
	Done   bool // a result was logged
	IsErr  bool
	// readOnly / risky: the tool's traits, from the platform's lists and the
	// modules' (traitTable).
	readOnly, risky bool
}

// readOnlyTools can be repeated without consequences.
var readOnlyTools = map[string]bool{
	"web_search": true, "web_fetch": true, "memo_read": true, "kb_search": true, "kb_read": true, "view_image": true,
	"sandbox_read_file": true, "sandbox_list_files": true, "remote_read_file": true, "remote_list_files": true,
	"note_list": true, "nas_list": true, "nas_read": true, "mission_directory": true, "mission_boards": true,
	"wallet_info": true, "wallet_history": true, "get_prompt": true, "get_default_prompt": true,
	"list_wallets": true, "list_models": true, "list_teams": true, "get_dossier": true, "list_runs": true,
	"get_run": true, "get_whiteboard": true, "list_run_files": true, "read_run_file": true,
	"wait_for_runs": true, "wait_for_mission": true, "get_mission": true, "list_remote_computers": true, "list_plugins": true,
}

// riskyTools have consequences outside the platform that cannot be taken
// back: an unsure one holds the run for a person (see the restart policy).
var riskyTools = map[string]bool{"wallet_transfer": true, "remote_run": true, "remote_write_file": true}

// toolEventStore reads the tool calls logged after a time.
type toolEventStore interface {
	RunToolEventsSince(ctx context.Context, runID string, since time.Time) ([]core.Event, error)
}

// pendingOps lists, per agent, the tool calls logged after its context was
// last saved. Agents without a saved context are left out: they remember
// nothing, and the progress snapshot covers what they did.
func (r *Runner) pendingOps(ctx context.Context, runID string, hs map[string]store.AgentHistory) map[string][]pendingOp {
	src, ok := r.store.(toolEventStore)
	if !ok || len(hs) == 0 {
		return nil
	}
	out := map[string][]pendingOp{}
	for agentID, h := range hs {
		if h.SavedAt.IsZero() {
			continue
		}
		evs, err := src.RunToolEventsSince(ctx, runID, h.SavedAt)
		if err != nil {
			r.log.Warn("read the calls a resumed agent does not remember", "run", runID, "agent", agentID, "err", err)
			continue
		}
		if ops := pendingFrom(evs, agentID, r.traits); len(ops) > 0 {
			out[agentID] = ops
		}
	}
	return out
}

// pendingFrom pairs one agent's tool.called and tool.result events by call ID.
func pendingFrom(evs []core.Event, agentID string, tr traitTable) []pendingOp {
	var ops []pendingOp
	byCall := map[string]int{}
	for _, ev := range evs {
		if ev.AgentID != agentID {
			continue
		}
		switch ev.Type {
		case core.EvToolCalled:
			var p core.ToolCalledPayload
			if json.Unmarshal(ev.Payload, &p) != nil {
				continue
			}
			byCall[p.CallID] = len(ops)
			ops = append(ops, pendingOp{Name: p.Name, Input: clipLine(compactJSON(p.Input), 200), readOnly: tr.readOnly(p.Name), risky: tr.risky(p.Name)})
		case core.EvToolResult:
			var p core.ToolResultPayload
			if json.Unmarshal(ev.Payload, &p) != nil {
				continue
			}
			if i, ok := byCall[p.CallID]; ok {
				ops[i].Done, ops[i].IsErr, ops[i].Result = true, p.IsError, clipLine(p.Content, 400)
			}
		}
	}
	return ops
}

func compactJSON(raw json.RawMessage) string {
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return string(raw)
	}
	b, err := json.Marshal(v)
	if err != nil {
		return string(raw)
	}
	return string(b)
}

// riskyUnsure reports whether ops hold a call with outside consequences whose
// outcome is unknown: the run must not carry on until a person looks.
func riskyUnsure(ops map[string][]pendingOp) []string {
	var out []string
	for agent, list := range ops {
		for _, op := range list {
			if !op.Done && (op.risky || riskyTools[op.Name]) {
				out = append(out, fmt.Sprintf("%s 的 %s %s", agent, op.Name, op.Input))
			}
		}
	}
	return out
}

// pendingText is what an agent is told about the calls it does not remember.
func pendingText(ops []pendingOp) string {
	if len(ops) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("【平台记录：中断前这些操作没来得及存进你的记忆】\n")
	for _, op := range ops {
		switch {
		case (op.readOnly || readOnlyTools[op.Name]) && op.Done:
			fmt.Fprintf(&b, "- 已执行（只读，需要可以再查）：%s %s\n", op.Name, op.Input)
		case op.readOnly || readOnlyTools[op.Name]:
			fmt.Fprintf(&b, "- 没有返回结果（只读，可以放心重做）：%s %s\n", op.Name, op.Input)
		case op.Done:
			state := "已执行"
			if op.IsErr {
				state = "已执行但出错"
			}
			fmt.Fprintf(&b, "- %s，不要再做一遍：%s %s\n  结果：%s\n", state, op.Name, op.Input, op.Result)
		default:
			fmt.Fprintf(&b, "- 不确定是否执行（中断时还没有结果）：%s %s\n  它有实际后果，先核对（看文件、查状态、问清楚）确认没做过，再决定要不要重做。\n", op.Name, op.Input)
		}
	}
	return b.String()
}
