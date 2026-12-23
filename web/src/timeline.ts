// Turns a run's event log into things placed in time: what each agent was
// doing (spans), what happened at a moment (marks), messages between agents
// (arrows) and the few things a person should look at (alerts). The swimlane
// page and the sandbox map both read this.
import type * as core from "./gen/core";
import { noteKindLabel } from "./format";
import { tr } from "./i18n";

/** The Commander's id in a run's messages (internal/orchestrator/ask.go). */
export const COMMANDER = "commander";

export type SpanKind = "think" | "tool" | "computer" | "wait";

export interface Span {
  agent: string;
  kind: SpanKind;
  t0: number;
  t1: number;
  open: boolean; // still going (live)
  label: string;
  turn?: number;
  callId?: string;
  error?: boolean;
  tool?: string; // tool name, for tool spans
}

export type MarkKind = "note" | "review" | "plan" | "progress" | "report" | "error" | "memo" | "refusal" | "resume" | "replace" | "ask";

export interface Mark {
  id: number;
  agent: string;
  kind: MarkKind;
  t: number;
  label: string;
  tone?: "ok" | "warn" | "bad" | "info";
  note?: core.Note;
  milestone?: core.Milestone;
  milestones?: core.Milestone[];
  text?: string;
}

export interface Arrow {
  id: number;
  t: number;
  from: string;
  to: string;
  kind: string;
  text: string;
  cross: boolean; // to or from another team of the mission
  fromOther: boolean; // the sender is in another run
  toOther: boolean; // the recipient is in another run
  fromLabel?: string;
  toLabel?: string;
  milestone?: string;
}

export type AgentStatus = "off" | "idle" | "work" | "computer" | "wait" | "stuck" | "silent" | "done";

export interface Alert {
  key: string;
  t: number;
  sev: "crit" | "warn";
  agent?: string;
  text: string;
  solvedAt?: number;
  solved?: string;
}

export interface LaneAgent {
  id: string;
  name: string;
  role: string;
  model: string;
}

export interface Timeline {
  start: number;
  end: number; // last event, or now while live
  finished: boolean;
  status: string;
  agents: LaneAgent[];
  spans: Span[];
  marks: Mark[];
  arrows: Arrow[];
  alerts: Alert[];
  states: { agent: string; t: number; state: string }[];
  usage: { agent: string; t: number; tokens: number }[];
  /**
   * The Commander's own words in this run: a steer (a direction change) or
   * an answer to a leader's request. It has no turns here, so it is not in
   * agents; a lane is shown only when it spoke (>= 1). Platform notices are
   * not counted: they are the platform's, not the Commander's.
   */
  commander: number;
}

export const toolLabel: Record<string, string> = {
  web_search: tr("搜索"),
  web_fetch: tr("读取网页"),
  note_add: tr("记录笔记"),
  note_list: tr("查看笔记板"),
  send_message: tr("发消息给队长"),
  message_participant: tr("发消息给参与者"),
  mission_directory: tr("查看参与者"),
  mission_boards: tr("查看其他团队的白板"),
  wait_for_mission: tr("等待整个任务"),
  get_mission: tr("查看任务过程"),
  plan_milestones: tr("拆解里程碑"),
  assign_task: tr("分配任务"),
  wait_for_messages: tr("等待汇报"),
  report_progress: tr("更新进度"),
  submit_report: tr("提交报告"),
  memo_write: tr("写备忘"),
  memo_read: tr("看备忘"),
  nas_list: tr("查看 NAS"),
  nas_read: tr("读 NAS 文件"),
  install_tools: tr("安装工具"),
  project_files: tr("查看项目里其他团队的文件"),
  project_read_file: tr("读其他团队的文件"),
  project_import: tr("引进其他团队的文件"),
  kb_search: tr("查知识库"),
  sandbox_run: tr("在电脑上运行"),
  sandbox_read_file: tr("读文件"),
  sandbox_write_file: tr("写文件"),
  sandbox_list_files: tr("列文件"),
  sandbox_download: tr("下载到电脑"),
  sandbox_import: tr("导入文件"),
  remote_run: tr("在远程电脑上运行"),
  remote_read_file: tr("读远程文件"),
  remote_write_file: tr("写远程文件"),
  remote_list_files: tr("列远程文件"),
  remote_download: tr("下载到远程电脑"),
  wallet_info: tr("查看钱包"),
  wallet_history: tr("查看流水"),
  wallet_transfer: tr("申请转账"),
  list_teams: tr("查看团队"),
  list_models: tr("查看模型"),
  create_team: tr("创建团队"),
  update_team: tr("修改团队"),
  delete_team: tr("删除团队"),
  start_run: tr("派出团队"),
  start_solo_run: tr("派单个智能体"),
  list_runs: tr("查看任务列表"),
  get_run: tr("查看任务进度"),
  wait_for_runs: tr("等待任务完成"),
  cancel_run: tr("停止任务"),
};

export function toolArg(name: string, input: unknown): string {
  const i = (input ?? {}) as Record<string, unknown>;
  switch (name) {
    case "web_search":
      return String(i.query ?? "");
    case "web_fetch":
    case "sandbox_download":
      return String(i.url ?? "");
    case "assign_task":
      return `${i.member ?? ""}${i.milestone_id ? tr("（{milestone_id}）", { milestone_id: String(i.milestone_id) }) : ""}`;
    case "report_progress":
      return `${i.milestone_id ?? ""} → ${i.status ?? ""}`;
    case "sandbox_run":
    case "remote_run":
      return String(i.command ?? "").slice(0, 120);
    case "sandbox_read_file":
    case "sandbox_write_file":
    case "remote_read_file":
    case "remote_write_file":
    case "nas_read":
      return String(i.path ?? "");
    case "install_tools":
      return ((i.packages as string[] | undefined) ?? []).join(" ");
    case "project_files":
      return String(i.query ?? i.run_id ?? "");
    case "project_read_file":
    case "project_import":
      return String(i.ref ?? "");
    case "kb_search":
      return String(i.query ?? "");
    case "start_run":
      return ((i.teams as string[] | undefined) ?? []).join(tr("、"));
    case "create_team":
    case "delete_team":
      return String(i.name ?? i.team ?? "");
    case "update_team":
      return String(i.team ?? "");
    case "start_solo_run":
      return String(i.model ?? "");
    case "send_message":
    case "note_add":
      return String((i.text ?? i.content ?? "") as string).slice(0, 80);
    default:
      return "";
  }
}

const WAIT_TOOLS = new Set(["wait_for_messages", "wait_for_runs", "wait_for_mission"]);
const isComputer = (name: string) => name.startsWith("sandbox_") || name.startsWith("remote_");

/** How long a member may work without posting or reporting before it counts as silent. */
export const SILENT_AFTER = 180_000;
/** Consecutive failed tool calls that count as stuck. */
export const STUCK_AFTER = 3;

const ts = (e: core.Event) => Date.parse(e.ts);

export function buildTimeline(events: core.Event[], runID: string, now: number): Timeline {
  const tl: Timeline = { start: 0, end: 0, finished: false, status: "running", agents: [], spans: [], marks: [], arrows: [], alerts: [], states: [], usage: [], commander: 0 };
  if (!events.length) return tl;
  tl.start = ts(events[0]);
  const think = new Map<string, number>(); // agent:turn → start
  const calls = new Map<string, { t: number; name: string; input: unknown; agent: string }>();
  const fails = new Map<string, { n: number; alert?: Alert }>();
  const tokens = new Map<string, number>();
  const unbacked = new Map<string, Alert>(); // milestone → alert
  const seen = new Set<string>();
  const addAgent = (a: core.TeamAgent) => {
    if (seen.has(a.id)) return;
    seen.add(a.id);
    tl.agents.push({ id: a.id, name: a.name || a.id, role: a.role, model: a.model });
  };

  for (const e of events) {
    const t = ts(e);
    const agent = e.agent_id ?? "";
    const p = e.payload as never;
    switch (e.type) {
      case "run.created": {
        tl.start = t;
        for (const a of (p as core.RunCreatedPayload).agents ?? []) addAgent(a);
        break;
      }
      case "agent.started": {
        const a = (p as core.AgentStartedPayload).agent;
        if (a?.id) addAgent(a);
        break;
      }
      case "agent.status":
        tl.states.push({ agent, t, state: (p as core.AgentStatusPayload).state });
        break;
      case "llm.requested":
        think.set(`${agent}:${(p as core.LLMRequestedPayload).turn}`, t);
        break;
      case "llm.completed": {
        const c = p as core.LLMCompletedPayload;
        const k = `${agent}:${c.turn}`;
        const t0 = think.get(k) ?? t - (c.duration_ms || 0);
        think.delete(k);
        const said = c.text.trim().replace(/\s+/g, " ");
        tl.spans.push({ agent, kind: "think", t0, t1: t, open: false, label: said ? said.slice(0, 60) : tr("思考"), turn: c.turn });
        const u = c.usage;
        const sum = (tokens.get(agent) ?? 0) + (u ? u.input_tokens + u.output_tokens : 0);
        tokens.set(agent, sum);
        tl.usage.push({ agent, t, tokens: sum });
        if (c.stop === "refusal" || c.stop === "max_tokens") {
          tl.marks.push({ id: e.id, agent, kind: "refusal", t, label: c.stop === "refusal" ? tr("模型拒答") : tr("输出被截断"), tone: "warn", text: c.stop_detail });
        }
        break;
      }
      case "tool.called": {
        const c = p as core.ToolCalledPayload;
        calls.set(c.call_id, { t, name: c.name, input: c.input, agent });
        break;
      }
      case "tool.result": {
        const r = p as core.ToolResultPayload;
        const c = calls.get(r.call_id);
        calls.delete(r.call_id);
        const name = c?.name ?? r.name;
        const t0 = c?.t ?? t - (r.duration_ms || 0);
        const kind: SpanKind = WAIT_TOOLS.has(name) ? "wait" : isComputer(name) ? "computer" : "tool";
        const arg = toolArg(name, c?.input);
        const label = `${toolLabel[name] ?? name}${arg ? tr("：") + arg : ""}`;
        tl.spans.push({ agent, kind, t0, t1: t, open: false, label, callId: r.call_id, error: r.is_error, tool: name });
        // stuck: several failures in a row
        const f = fails.get(agent) ?? { n: 0 };
        if (r.is_error) {
          f.n++;
          if (f.n === STUCK_AFTER) {
            f.alert = { key: `stuck-${agent}-${e.id}`, t, sev: "crit", agent, text: tr("连续 {STUCK_AFTER} 次工具调用失败（最近：{slice}）", { STUCK_AFTER, slice: label.slice(0, 40) }) };
            tl.alerts.push(f.alert);
          }
        } else {
          if (f.alert && !f.alert.solvedAt) {
            f.alert.solvedAt = t;
            f.alert.solved = tr("之后的调用成功了");
          }
          f.n = 0;
          f.alert = undefined;
        }
        fails.set(agent, f);
        break;
      }
      case "message.sent": {
        const m = p as core.MessageSentPayload;
        if (m.from === "platform") {
          // The platform has no lane: what it told someone (a handover, a
          // replacement notice) shows on the recipient's lane.
          const handover = m.text.startsWith("【交接】");
          tl.marks.push({ id: e.id, agent: m.to, kind: "replace", t, label: handover ? tr("收到交接材料") : tr("平台通知：{slice}", { slice: m.text.slice(0, 60) }), tone: "info", text: m.text });
          break;
        }
        if (m.to === "commander") {
          // A leader asking for a decision is the leader's own action: it
          // stays a mark on the leader's lane. The answer is the Commander's
          // (below), so the two do not get mixed up.
          tl.marks.push({ id: e.id, agent: m.from, kind: "ask", t, label: tr("请示主智能体：{text}", { text: m.text.replace(/^【[^】]*】/, "").slice(0, 60) }), tone: "warn", text: m.text });
          break;
        }
        if (m.from === "commander") {
          // The Commander's own words get a lane of their own: a steer
          // (kind "message", a changed direction) and an answer to a
          // request (kind "answer"). Platform notices never arrive as
          // "commander" - they are "platform" and handled above - so they
          // can never pass for something the Commander said.
          //
          // The recipient still gets a mark at that moment: the sandbox map
          // reads marks (not arrows) for a seat's history, so without it the
          // Commander's words would vanish from that view.
          const answering = m.kind === "answer";
          const said = m.text.replace(/^【[^】]*】/, "").slice(0, 60);
          tl.marks.push({ id: e.id, agent: m.to, kind: "ask", t, label: (answering ? tr("主智能体答复：{said}", { said }) : tr("主智能体改方向：{said}", { said })), tone: answering ? "ok" : "info", text: m.text });
          tl.commander++;
          tl.arrows.push({
            id: e.id,
            t,
            from: COMMANDER,
            to: m.to,
            kind: m.kind === "answer" ? "answer" : "steer",
            text: m.text,
            cross: false,
            fromOther: false,
            toOther: false,
            fromLabel: tr("主智能体"),
            toLabel: m.to_label,
            milestone: m.milestone_id,
          });
          break;
        }
        if (m.kind === "blocker") {
          tl.alerts.push({ key: `blocker-${e.id}`, t, sev: "warn", agent: m.from, text: tr("报告阻碍：{text}", { text: m.text.replace(/^【阻碍】/, "").slice(0, 60) }) });
        }
        const fromOther = !!(m.from_run && m.from_run !== runID), toOther = !!(m.to_run && m.to_run !== runID);
        tl.arrows.push({ id: e.id, t, from: m.from, to: m.to, kind: m.kind, text: m.text, cross: fromOther || toOther, fromOther, toOther, fromLabel: m.from_label, toLabel: m.to_label, milestone: m.milestone_id });
        break;
      }
      case "note.added": {
        const n = (p as core.NoteAddedPayload).note;
        tl.marks.push({ id: e.id, agent: agent || n.author, kind: "note", t, label: tr("{kind} {ref}：{text}", { kind: noteKindLabel[n.kind] ?? tr("笔记"), ref: n.ref, text: n.content.slice(0, 60) }), note: n });
        break;
      }
      case "note.reviewed": {
        const n = (p as core.NoteReviewedPayload).note;
        const tone = n.status === "verified" ? "ok" : n.status === "disputed" ? "warn" : n.status === "rejected" ? "bad" : "info";
        tl.marks.push({ id: e.id, agent, kind: "review", t, label: tr("审核 {ref}", { ref: n.ref }), tone, note: n });
        if (n.status === "rejected" && !n.review_note?.trim()) {
          tl.alerts.push({ key: `reject-${e.id}`, t, sev: "warn", agent, text: tr("排除了{kind} {ref}，没有写理由", { kind: noteKindLabel[n.kind] ?? tr("笔记"), ref: n.ref }) });
        }
        break;
      }
      case "memo.written":
        tl.marks.push({ id: e.id, agent, kind: "memo", t, label: tr("写了私人备忘"), text: (p as core.MemoWrittenPayload).memo.content });
        break;
      case "milestones.planned": {
        const ms = (p as core.MilestonesPlannedPayload).milestones;
        tl.marks.push({ id: e.id, agent, kind: "plan", t, label: tr("拆解为 {length} 个里程碑", { length: ms.length }), milestones: ms });
        break;
      }
      case "progress.updated": {
        const m = (p as core.ProgressUpdatedPayload).milestone;
        const by = (p as core.ProgressUpdatedPayload).by || agent;
        const tone = m.status === "done" ? (m.evidenced ? "ok" : "warn") : m.status === "blocked" ? "bad" : "info";
        const what = m.status === "done" ? (m.evidenced ? tr("完成（有证据）") : tr("完成（没有证据）")) : m.status === "blocked" ? tr("受阻") : tr("进行中");
        tl.marks.push({ id: e.id, agent: by, kind: "progress", t, label: `${m.id} ${what}`, tone, milestone: m });
        const prev = unbacked.get(m.id);
        if (m.claimed && !m.evidenced && !prev) {
          const a: Alert = { key: `unbacked-${m.id}`, t, sev: "warn", agent: by, text: tr("{id}「{title}」标为完成，但没有带来源的笔记支撑", { id: m.id, title: m.title.replace(new RegExp(`^${m.id}\\s*[:：]\\s*`), "") }) };
          unbacked.set(m.id, a);
          tl.alerts.push(a);
        } else if (prev && m.evidenced && !prev.solvedAt) {
          prev.solvedAt = t;
          prev.solved = tr("补上了证据");
        }
        break;
      }
      case "report.submitted":
        tl.marks.push({ id: e.id, agent: (p as core.ReportSubmittedPayload).by || agent, kind: "report", t, label: tr("提交了团队报告"), tone: "ok" });
        break;
      case "agent.error": {
        const ap = p as core.AgentErrorPayload;
        const msg = ap.message;
        if (ap.retrying) {
          // A stalled call that is being tried again: worth seeing, not a failure.
          tl.marks.push({ id: e.id, agent, kind: "error", t, label: tr("卡住，已重试"), tone: "warn", text: msg });
          break;
        }
        tl.marks.push({ id: e.id, agent, kind: "error", t, label: tr("出错"), tone: "bad", text: msg });
        tl.alerts.push({ key: `err-${e.id}`, t, sev: "crit", agent, text: tr("出错：{slice}", { slice: msg.slice(0, 80) }) });
        break;
      }
      case "agent.replaced": {
        // A member's seat went to another model.
        const rp = p as core.AgentReplacedPayload;
        const lane = tl.agents.find((a) => a.id === rp.agent);
        if (lane) lane.model = rp.to.model;
        tl.marks.push({ id: e.id, agent: rp.agent, kind: "replace", t, label: tr("换人：{model} → {model2}（{by}）", { model: rp.from.model, model2: rp.to.model, by: rp.by }), tone: "warn", text: rp.reason });
        break;
      }
      case "run.resumed": {
        // Reopened: it is going again; what ended it before is dealt with.
        const rp = p as core.RunResumedPayload;
        tl.finished = false;
        tl.status = "running";
        for (const a of tl.alerts) if ((a.key.startsWith("fail-") || a.key.startsWith("exh-")) && !a.solvedAt) Object.assign(a, { solvedAt: t, solved: tr("已继续") });
        tl.marks.push({ id: e.id, agent: tl.agents.find((a) => a.role === "leader")?.id ?? "leader", kind: "resume", t, label: (rp.note ? tr("继续（{by}）：{note}", { by: rp.by, note: rp.note.slice(0, 60) }) : tr("继续（{by}）", { by: rp.by })), tone: "info", text: rp.note });
        break;
      }
      case "run.finished": {
        const f = p as core.RunFinishedPayload;
        tl.finished = true;
        tl.status = f.status;
        tl.end = t;
        if (f.status === "failed") tl.alerts.push({ key: `fail-${e.id}`, t, sev: "crit", text: (f.error ? tr("任务失败：{error}", { error: f.error.slice(0, 80) }) : tr("任务失败")) });
        if (f.status === "exhausted") tl.alerts.push({ key: `exh-${e.id}`, t, sev: "warn", text: tr("调用次数用完，任务提前结束") });
        break;
      }
    }
    if (!tl.finished) tl.end = t;
  }

  // Whatever is still going ends at the run's end, or runs on to now while live.
  const stop = tl.finished ? tl.end : Math.max(now, tl.end);
  for (const [k, t0] of think) {
    const [agent, turn] = k.split(":");
    tl.spans.push({ agent, kind: "think", t0, t1: stop, open: !tl.finished, label: tr("思考中"), turn: Number(turn) });
  }
  for (const [callId, c] of calls) {
    const kind: SpanKind = WAIT_TOOLS.has(c.name) ? "wait" : isComputer(c.name) ? "computer" : "tool";
    const arg = toolArg(c.name, c.input);
    tl.spans.push({ agent: c.agent, kind, t0: c.t, t1: stop, open: !tl.finished, label: `${toolLabel[c.name] ?? c.name}${arg ? tr("：") + arg : ""}`, callId, tool: c.name });
  }
  if (!tl.finished) tl.end = stop;
  tl.spans.sort((a, b) => a.t0 - b.t0);

  // Agents seen only through their events (older runs).
  for (const s of tl.spans) if (!seen.has(s.agent) && s.agent) addAgent({ id: s.agent, name: s.agent, role: "member", endpoint: "", model: "" });
  const rank = (r: string) => (r === "leader" ? 0 : r === "member" ? 1 : 2);
  tl.agents.sort((a, b) => rank(a.role) - rank(b.role));

  silence(tl);
  tl.alerts.sort((a, b) => a.t - b.t);
  return tl;
}

// A member who keeps working without posting to the board or messaging
// anyone. Speaking, being idle (task handed back) or finishing resets it.
function silence(tl: Timeline) {
  for (const a of tl.agents) {
    if (a.role !== "member") continue;
    const evs: { t: number; k: "work" | "rest" | "spoke" }[] = [];
    for (const s of tl.states) if (s.agent === a.id) evs.push({ t: s.t, k: s.state === "working" ? "work" : "rest" });
    for (const m of tl.marks) if (m.agent === a.id && (m.kind === "note" || m.kind === "report")) evs.push({ t: m.t, k: "spoke" });
    for (const r of tl.arrows) if (r.from === a.id) evs.push({ t: r.t, k: "spoke" });
    evs.sort((x, y) => x.t - y.t);
    let since: number | null = null; // working and quiet since
    let working = false;
    let open: Alert | null = null;
    const check = (until: number) => {
      if (since !== null && !open && until - since >= SILENT_AFTER) {
        open = { key: `silent-${a.id}-${since}`, t: since + SILENT_AFTER, sev: "warn", agent: a.id, text: tr("工作了 {round} 分钟，没有贴白板，也没有汇报", { round: Math.round(SILENT_AFTER / 60000) }) };
        tl.alerts.push(open);
      }
    };
    const close = (t: number, why: string) => {
      if (open) {
        open.solvedAt = t;
        open.solved = why;
      }
      open = null;
    };
    for (const e of evs) {
      check(e.t);
      if (e.k === "work") {
        working = true;
        since ??= e.t;
      } else if (e.k === "rest") {
        working = false;
        close(e.t, tr("交还了任务"));
        since = null;
      } else {
        close(e.t, tr("开始汇报了"));
        since = working ? e.t : null;
      }
    }
    check(tl.end);
  }
}

/** What an agent is doing at time t. */
export function statusAt(tl: Timeline, agent: string, t: number): { st: AgentStatus; text: string; since: number } {
  if (!tl.start || t < tl.start) return { st: "off", text: tr("未开始"), since: 0 };
  const stuck = tl.alerts.find((a) => a.agent === agent && a.key.startsWith("stuck-") && a.t <= t && !(a.solvedAt && a.solvedAt <= t));
  const silent = tl.alerts.find((a) => a.agent === agent && a.key.startsWith("silent-") && a.t <= t && !(a.solvedAt && a.solvedAt <= t));
  let span: Span | null = null;
  for (const s of tl.spans) {
    if (s.t0 > t) break;
    if (s.agent === agent && s.t0 <= t && t < s.t1 + (s.open ? 1e12 : 0)) span = s;
  }
  if (stuck) return { st: "stuck", text: stuck.text, since: stuck.t };
  if (span) {
    if (span.kind === "wait") return { st: "wait", text: span.label, since: span.t0 };
    const st: AgentStatus = silent ? "silent" : span.kind === "computer" ? "computer" : "work";
    return { st, text: span.kind === "think" ? tr("思考中") : span.label, since: silent ? silent.t - SILENT_AFTER : span.t0 };
  }
  let state = "";
  let since = tl.start;
  for (const s of tl.states) {
    if (s.t > t) break;
    if (s.agent === agent) {
      state = s.state;
      since = s.t;
    }
  }
  if (tl.finished && t >= tl.end) return { st: "done", text: tr("已结束"), since: tl.end };
  switch (state) {
    case "working":
      return { st: silent ? "silent" : "work", text: tr("思考中"), since };
    case "waiting":
      return { st: "wait", text: tr("等待汇报"), since };
    case "done":
      return { st: "done", text: tr("已交付"), since };
    case "idle":
      return { st: "idle", text: tr("空闲"), since };
  }
  return { st: "idle", text: tr("空闲"), since };
}

export function tokensAt(tl: Timeline, agent: string, t: number): number {
  let n = 0;
  for (const u of tl.usage) {
    if (u.t > t) break;
    if (u.agent === agent) n = u.tokens;
  }
  return n;
}

/** The milestones as they stood at time t. */
export function milestonesAt(tl: Timeline, t: number): core.Milestone[] {
  let ms: core.Milestone[] = [];
  for (const m of tl.marks) {
    if (m.t > t) break;
    if (m.kind === "plan" && m.milestones) ms = m.milestones.map((x) => ({ ...x }));
    if (m.kind === "progress" && m.milestone) {
      const i = ms.findIndex((x) => x.id === m.milestone!.id);
      if (i >= 0) ms[i] = m.milestone;
      else ms.push(m.milestone);
    }
  }
  return ms;
}

/** Board notes as they stood at time t (latest review wins). */
export function notesAt(tl: Timeline, t: number): core.Note[] {
  const out = new Map<string, core.Note>();
  for (const m of tl.marks) {
    if (m.t > t) break;
    if ((m.kind === "note" || m.kind === "review") && m.note) out.set(m.note.id, { ...(out.get(m.note.id) ?? {}), ...m.note });
  }
  return [...out.values()];
}

export const fmtClock = (ms: number) => {
  const s = Math.max(0, Math.floor(ms / 1000));
  const h = Math.floor(s / 3600);
  const m = Math.floor((s % 3600) / 60);
  const ss = String(s % 60).padStart(2, "0");
  return h ? `${h}:${String(m).padStart(2, "0")}:${ss}` : `${m}:${ss}`;
};
