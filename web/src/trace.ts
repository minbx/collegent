// Folds a run's event stream into a view model: agents, their turns, and a
// chronological timeline that interleaves turns with team activity.
import type * as core from "./gen/core";
import { tr } from "./i18n";

export interface ToolView {
  callId: string;
  name: string;
  input: unknown;
  result?: core.ToolResultPayload;
  /** When the tool.called event arrived (ms since epoch), if it did. */
  calledAt?: number;
}

export interface TurnView {
  key: string;
  agent: string;
  turn: number;
  thinking: string;
  text: string;
  streaming: boolean;
  tools: ToolView[];
  completed?: core.LLMCompletedPayload;
  /** When the model call started, and when output last arrived (ms since epoch). */
  startedAt?: number;
  lastAt?: number;
}

export interface AgentView extends core.TeamAgent {
  state: core.AgentState | "";
}

export type Item = (
  | { kind: "turn"; key: string; agent: string }
  | { kind: "message"; id: number; agent: string; msg: core.MessageSentPayload }
  | { kind: "note"; id: number; agent: string; note: core.Note }
  | { kind: "review"; id: number; agent: string; note: core.Note }
  | { kind: "memo"; id: number; agent: string; memo: core.Memo }
  | { kind: "plan"; id: number; agent: string; milestones: core.Milestone[] }
  | { kind: "progress"; id: number; agent: string; milestone: core.Milestone }
  | { kind: "report"; id: number; agent: string }
  | { kind: "error"; id: number; agent: string; message: string }
  | { kind: "user"; id: number; agent: string; text: string; by: string; attachments: core.Attachment[]; notice?: boolean }
  | { kind: "approval"; id: number; agent: string; approvalId: string }
  | { kind: "turn_end"; id: number; agent: string; error: string }
) & { ts?: number };

export interface ApprovalView {
  request: core.ApprovalRequestedPayload;
  resolution?: core.ApprovalResolvedPayload;
}

export interface TraceState {
  lastId: number;
  created?: core.RunCreatedPayload;
  agents: Record<string, AgentView>;
  order: string[];
  turns: Record<string, TurnView>;
  latestTurn: Record<string, string>; // agent → key of its latest turn
  items: Item[];
  milestones: core.Milestone[];
  notes: core.Note[];
  report?: core.TeamReport;
  finished?: core.RunFinishedPayload;
  /** When the run was last reopened to carry on (0: never). */
  resumedAt?: number;
  approvals: Record<string, ApprovalView>;
  /** Conversations: a reply is in progress (a user message without turn end). */
  replying: boolean;
  /** Conversations: the latest title the model wrote, and what titling cost. */
  title?: string;
  titleCost: number;
  titleUsage: core.Usage;
}

export const emptyTrace: TraceState = {
  lastId: 0,
  agents: {},
  order: [],
  turns: {},
  latestTurn: {},
  items: [],
  milestones: [],
  notes: [],
  approvals: {},
  replying: false,
  titleCost: 0,
  titleUsage: { input_tokens: 0, output_tokens: 0, cache_read_tokens: 0, cache_write_tokens: 0 },
};

function ensureAgent(s: TraceState, id: string): TraceState {
  if (!id || s.agents[id]) return s;
  const names: Record<string, string> = { researcher: tr("单智能体"), commander: tr("主智能体") };
  const fallback: AgentView = { id, name: names[id] ?? id, role: "solo", endpoint: "", model: "", state: "" };
  return { ...s, agents: { ...s.agents, [id]: fallback }, order: [...s.order, id] };
}

/** turnKey finds the row of an agent's turn: its latest one when the number
 *  matches (a repeated number after a resume has its own key). */
function turnKey(s: TraceState, agent: string, n: number): string {
  const latest = s.latestTurn[agent];
  if (latest && s.turns[latest]?.turn === n) return latest;
  return `${agent}:${n}`;
}

function withTurn(s: TraceState, key: string, f: (t: TurnView) => void): TraceState {
  const t = s.turns[key];
  if (!t) return s;
  const copy = { ...t, tools: [...t.tools] };
  f(copy);
  return { ...s, turns: { ...s.turns, [key]: copy } };
}

export function applyEvent(prev: TraceState, ev: core.Event): TraceState {
  if (ev.id && ev.id <= prev.lastId) return prev; // duplicate after reconnect
  let s: TraceState = { ...prev, lastId: ev.id ? ev.id : prev.lastId };
  const agent = ev.agent_id ?? "";
  const p = ev.payload as never;

  switch (ev.type) {
    case "run.created": {
      const c = p as core.RunCreatedPayload;
      s.created = c;
      for (const a of c.agents ?? []) {
        if (!s.agents[a.id]) {
          s = { ...s, agents: { ...s.agents, [a.id]: { ...a, state: "" } }, order: [...s.order, a.id] };
        }
      }
      break;
    }
    case "agent.started": {
      const a = (p as core.AgentStartedPayload).agent;
      s = ensureAgent(s, agent);
      if (a) s = { ...s, agents: { ...s.agents, [agent]: { ...a, state: s.agents[agent].state } } };
      break;
    }
    case "agent.status": {
      s = ensureAgent(s, agent);
      s = { ...s, agents: { ...s.agents, [agent]: { ...s.agents[agent], state: (p as core.AgentStatusPayload).state } } };
      break;
    }
    case "agent.error":
      s = ensureAgent(s, agent);
      s.items = [...s.items, { kind: "error", id: ev.id, agent, message: (p as core.AgentErrorPayload).message }];
      break;
    case "llm.requested": {
      s = ensureAgent(s, agent);
      const n = (p as core.LLMRequestedPayload).turn;
      let key = `${agent}:${n}`;
      // A run resumed before the server kept turn numbers going started its
      // agents at turn 1 again: a finished turn with this number is an
      // earlier one, so this is a new row (else it was merged into the old
      // one and the page showed nothing new after the restart).
      if (s.turns[key] && !s.turns[key].streaming && ev.id) key = `${agent}:${n}@${ev.id}`;
      if (!s.turns[key]) {
        const at = Date.parse(ev.ts) || Date.now();
        s.turns = { ...s.turns, [key]: { key, agent, turn: n, thinking: "", text: "", streaming: true, tools: [], startedAt: at, lastAt: at } };
        s.items = [...s.items, { kind: "turn", key, agent }];
      }
      s.latestTurn = { ...s.latestTurn, [agent]: key };
      break;
    }
    case "llm.delta": {
      const d = p as core.LLMDeltaPayload;
      const key = turnKey(s, agent, d.turn);
      if (!s.turns[key]?.streaming) return prev; // unknown or completed turn
      s = withTurn(s, key, (t) => {
        if (d.kind === "thinking") t.thinking += d.text;
        else t.text += d.text;
        t.lastAt = Date.parse(ev.ts) || Date.now();
      });
      break;
    }
    case "llm.completed": {
      const c = p as core.LLMCompletedPayload;
      let key = turnKey(s, agent, c.turn);
      if (!s.turns[key]) {
        s = applyEvent(s, { ...ev, id: 0, type: "llm.requested", payload: { turn: c.turn } });
        key = turnKey(s, agent, c.turn);
      }
      s = withTurn(s, key, (t) => {
        t.completed = c;
        t.streaming = false;
        t.text = c.text;
        t.thinking = c.thinking ?? "";
        for (const call of c.tool_calls ?? []) {
          if (!t.tools.some((x) => x.callId === call.id)) t.tools.push({ callId: call.id, name: call.name, input: call.input });
        }
      });
      break;
    }
    case "tool.called":
    case "tool.result": {
      const key = s.latestTurn[agent];
      if (!key) return s;
      const id = (p as core.ToolCalledPayload).call_id;
      s = withTurn(s, key, (t) => {
        let i = t.tools.findIndex((x) => x.callId === id);
        if (i < 0) {
          t.tools.push({ callId: id, name: (p as core.ToolCalledPayload).name, input: null });
          i = t.tools.length - 1;
        }
        if (ev.type === "tool.called") t.tools[i] = { ...t.tools[i], input: (p as core.ToolCalledPayload).input, calledAt: Date.parse(ev.ts) || undefined };
        else t.tools[i] = { ...t.tools[i], result: p as core.ToolResultPayload };
      });
      break;
    }
    case "message.sent":
      s.items = [...s.items, { kind: "message", id: ev.id, agent, msg: p }];
      break;
    case "note.added": {
      const note = normNote((p as core.NoteAddedPayload).note);
      s.notes = [...s.notes, note];
      s.items = [...s.items, { kind: "note", id: ev.id, agent, note }];
      break;
    }
    case "note.reviewed": {
      const note = normNote((p as core.NoteReviewedPayload).note);
      s.notes = s.notes.map((n) => (n.id === note.id ? note : n));
      s.items = [...s.items, { kind: "review", id: ev.id, agent, note }];
      break;
    }
    case "memo.written": {
      const memo = (p as core.MemoWrittenPayload).memo;
      s.items = [...s.items, { kind: "memo", id: ev.id, agent, memo }];
      break;
    }
    case "milestones.planned": {
      const ms = (p as core.MilestonesPlannedPayload).milestones;
      s.milestones = ms;
      s.items = [...s.items, { kind: "plan", id: ev.id, agent, milestones: ms }];
      break;
    }
    case "progress.updated": {
      const m = (p as core.ProgressUpdatedPayload).milestone;
      s.milestones = s.milestones.map((x) => (x.id === m.id ? m : x));
      s.items = [...s.items, { kind: "progress", id: ev.id, agent, milestone: m }];
      break;
    }
    case "report.submitted":
      s.report = (p as core.ReportSubmittedPayload).report;
      s.items = [...s.items, { kind: "report", id: ev.id, agent }];
      break;
    case "chat.user": {
      const u = p as core.ChatUserPayload;
      s.items = [...s.items, { kind: "user", id: ev.id, agent: "", text: u.text, by: u.by, attachments: u.attachments ?? [], notice: !!u.notice }];
      // A platform notice (a mission ended, the server came back...) starts no
      // turn, so no chat.turn_finished will ever clear it: leave replying alone.
      if (!u.notice) s.replying = true;
      break;
    }
    case "chat.turn_finished": {
      const f = p as core.ChatTurnFinishedPayload;
      s.replying = false;
      if (f.error) s.items = [...s.items, { kind: "turn_end", id: ev.id, agent: "", error: f.error }];
      const turns: Record<string, TurnView> = {};
      for (const [k, t] of Object.entries(s.turns)) turns[k] = t.streaming ? { ...t, streaming: false } : t;
      s.turns = turns;
      break;
    }
    case "chat.titled": {
      const t = p as core.ChatTitledPayload;
      const u = s.titleUsage;
      if (!t.mission) s.title = t.title; // otherwise a mission's label
      s.titleCost += t.cost_usd;
      s.titleUsage = {
        input_tokens: u.input_tokens + t.usage.input_tokens,
        output_tokens: u.output_tokens + t.usage.output_tokens,
        cache_read_tokens: u.cache_read_tokens + t.usage.cache_read_tokens,
        cache_write_tokens: u.cache_write_tokens + t.usage.cache_write_tokens,
      };
      break;
    }
    case "approval.requested": {
      const a = p as core.ApprovalRequestedPayload;
      s.approvals = { ...s.approvals, [a.approval_id]: { request: a } };
      s.items = [...s.items, { kind: "approval", id: ev.id, agent, approvalId: a.approval_id }];
      break;
    }
    case "approval.resolved": {
      const r = p as core.ApprovalResolvedPayload;
      const cur = s.approvals[r.approval_id];
      if (cur) s.approvals = { ...s.approvals, [r.approval_id]: { ...cur, resolution: r } };
      break;
    }
    case "run.resumed":
      s.finished = undefined;
      s.resumedAt = Date.parse(ev.ts) || Date.now();
      break;
    case "run.finished": {
      s.finished = p;
      const turns: Record<string, TurnView> = {};
      for (const [k, t] of Object.entries(s.turns)) turns[k] = t.streaming ? { ...t, streaming: false } : t;
      s.turns = turns;
      break;
    }
  }
  return stampNewItem(prev, s, ev);
}

/** eventMs parses an event's timestamp; 0 when it is missing or invalid. */
function eventMs(ev: core.Event): number {
  const ms = Date.parse(ev.ts);
  return Number.isFinite(ms) ? ms : 0;
}

/** stampNewItem records on the item this event just appended when it happened,
 *  so the full-log tab can show a time on every line. It only fills the new
 *  item's ts; the fold itself is untouched. */
function stampNewItem(prev: TraceState, s: TraceState, ev: core.Event): TraceState {
  if (s.items === prev.items || s.items.length !== prev.items.length + 1) return s;
  const ts = eventMs(ev);
  if (!ts) return s;
  const items = s.items.slice();
  items[items.length - 1] = { ...items[items.length - 1], ts };
  return { ...s, items };
}

/** Items involving agent of run runID (as actor, sender or recipient). A
 *  message between teams carries the other run's agent ID for the other
 *  end, so that end only counts when it is in this run. */
export function involves(item: Item, agent: string, runID: string): boolean {
  if (item.kind === "message") {
    const m = item.msg;
    const here = (run?: string) => !run || run === runID;
    return (m.from === agent && here(m.from_run)) || (m.to === agent && here(m.to_run));
  }
  return item.agent === agent;
}

// normNote fills fields that events recorded before the whiteboard existed
// (kind, ref, links, review status) do not have.
export function normNote(n: Partial<core.Note> & { id: string }): core.Note {
  return {
    run_id: "",
    author: "",
    content: "",
    created_at: "",
    updated_at: "",
    ...n,
    ref: n.ref ?? "",
    kind: n.kind || "clue",
    source_ids: n.source_ids ?? [],
    based_on: n.based_on ?? [],
    // evidence and labels the whiteboard gained in 00042
    commands: n.commands ?? [],
    files: n.files ?? [],
    tags: n.tags ?? [],
    status: n.status || "open",
  };
}
