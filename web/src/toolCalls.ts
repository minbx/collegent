// Flattens a run's trace into one summary row per tool call, plus one
// "thinking" row per turn that produced thinking text, for the summary tab.
// It only reads the view model built by trace.ts: every turn inserts a
// { kind: "turn" } item when it starts (where the TurnView is created), and
// its thinking / tool calls live on that TurnView, so walking the items in
// order gives thinking first, then that turn's calls — the same order as the
// "full log" tab. Other Item kinds (message/note/review/memo/plan/progress/
// report/error/user/approval/turn_end) carry neither and contribute no rows.
import type { Item, ToolView, TurnView } from "./trace";

export type ToolCallStatus = "ok" | "error" | "running";

/** One row of the summary list: a tool call or a turn's thinking. */
export type SummaryRow = ToolCallRow | ThinkingRow;

export interface ToolCallRow {
  kind: "tool";
  /** Stable React key: turn key plus call id. */
  key: string;
  agent: string;
  turn: number;
  callId: string;
  name: string;
  argSummary: string;
  status: ToolCallStatus;
  durationMs?: number;
  /** When the call was issued (ms since epoch), when known. */
  ts?: number;
  /** Result text, shown when the row is opened. */
  content: string;
  /** Raw call arguments, shown when the row is opened. */
  input: unknown;
}

/** A turn's reasoning: one line in the summary, full text when opened. */
export interface ThinkingRow {
  kind: "thinking";
  /** Stable React key: `<turn key>:thinking`. */
  key: string;
  agent: string;
  turn: number;
  /** One-line teaser: newlines collapsed, cut at ~100 chars plus an ellipsis. */
  preview: string;
  /** Full thinking text, newlines kept. */
  text: string;
  /** When the turn's model call started (ms since epoch), when known. */
  ts?: number;
}

/** How a call's one-line argument is shortened; pass timeline.toolArg. */
export type ArgFn = (name: string, input: unknown) => string;

const PREVIEW_MAX = 100;

export function flattenSummary(items: Item[], turns: Record<string, TurnView>, argOf: ArgFn): SummaryRow[] {
  const out: SummaryRow[] = [];
  for (const it of items) {
    if (it.kind !== "turn") continue;
    const turn = turns[it.key];
    if (!turn) continue;
    // Thinking comes before the turn's tool calls: think first, then act.
    if (turn.thinking.trim()) out.push(thinkingRow(turn));
    for (const tool of turn.tools) out.push(callRow(turn, tool, argOf));
  }
  return out;
}

/** Tool-call rows only, for callers that do not want thinking rows. */
export function flattenToolCalls(items: Item[], turns: Record<string, TurnView>, argOf: ArgFn): ToolCallRow[] {
  return flattenSummary(items, turns, argOf).filter((r): r is ToolCallRow => r.kind === "tool");
}

function thinkingRow(turn: TurnView): ThinkingRow {
  const oneLine = turn.thinking.replace(/\s+/g, " ").trim();
  return {
    kind: "thinking",
    key: `${turn.key}:thinking`,
    agent: turn.agent,
    turn: turn.turn,
    preview: oneLine.length > PREVIEW_MAX ? `${oneLine.slice(0, PREVIEW_MAX)}…` : oneLine,
    text: turn.thinking,
    ts: turn.startedAt,
  };
}

function callRow(turn: TurnView, tool: ToolView, argOf: ArgFn): ToolCallRow {
  const r = tool.result;
  return {
    kind: "tool",
    key: `${turn.key}:${tool.callId}`,
    agent: turn.agent,
    turn: turn.turn,
    callId: tool.callId,
    name: tool.name,
    argSummary: argOf(tool.name, tool.input),
    // A tool result event completes the call; no result yet means it is running.
    status: r ? (r.is_error ? "error" : "ok") : "running",
    durationMs: r?.duration_ms,
    // Prefer when the call was issued; older traces only know the turn's start.
    ts: tool.calledAt ?? turn.startedAt,
    content: r?.content ?? "",
    input: tool.input,
  };
}

/** Formats an epoch-ms timestamp as yyyy-MM-dd HH:mm:ss.SSS in local time.
 *  A missing or invalid value formats to "" so callers can skip it. */
export function formatTs(ms?: number | null): string {
  if (ms === undefined || ms === null || !Number.isFinite(ms)) return "";
  const d = new Date(ms);
  if (!Number.isFinite(d.getTime())) return "";
  const p = (n: number, w = 2) => String(n).padStart(w, "0");
  return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())} ${p(d.getHours())}:${p(d.getMinutes())}:${p(d.getSeconds())}.${p(d.getMilliseconds(), 3)}`;
}
