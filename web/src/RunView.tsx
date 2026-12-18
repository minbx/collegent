import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { RunApprovals } from "./RunApprovals";
import ReactMarkdown from "react-markdown";
import remarkGfm from "remark-gfm";
import { cancelRun, getRun, listEndpoints, pauseRun, replaceMember, resumeRun } from "./api";
import type * as api from "./gen/api";
import type * as auth from "./gen/auth";
import type * as core from "./gen/core";
import { agentStateLabel, ago, can, host, ms, noteKindLabel, noteStatusBadge, noteStatusLabel, parseJSON, statusLabel, tokens, usd, taskLabel } from "./format";
import { FilesCard } from "./Boards";
import { AuditPanel } from "./Audits";
import { ScorePanel } from "./Dossier";
import { Swimlane, type LaneSel } from "./Swimlane";
import { buildTimeline, COMMANDER, fmtClock, toolArg as argOf, toolLabel, type Timeline } from "./timeline";
import { flattenSummary, formatTs, type ThinkingRow as ThinkingSummaryRow, type ToolCallRow } from "./toolCalls";
import { involves, type AgentView, type Item, type ToolView, type TraceState, type TurnView } from "./trace";
import { Crumbs, Icon, RunDuration } from "./ui";
import { useRunTrace, type Link } from "./useRunTrace";
import { tr } from "./i18n";

interface SourceRef {
  id: string;
  n: number;
  title: string;
  url: string;
}

interface SearchOut {
  query: string;
  results: { title: string; url: string; snippet: string }[];
}
interface FetchOut {
  source_id: string;
  title: string;
  url: string;
  truncated: boolean;
  content: string;
}

export interface Ctx {
  trace: TraceState;
  sources: SourceRef[];
  srcNum: (id: string) => number | undefined;
  agentName: (id: string) => string;
  agentClass: (id: string) => string;
  noteOf: (id: string) => core.Note | undefined;
}

export function RunView({ runID, user, onFinished }: { runID: string; user: auth.User; onFinished: () => void }) {
  const { trace, events, link, synced } = useRunTrace(runID);
  const [detail, setDetail] = useState<api.RunDetail | null>(null);
  const [cancelling, setCancelling] = useState(false);
  const [focus, setFocus] = useState<string | null>(null);
  // The summary is the default view: read one line per call, open only what matters.
  const [view, setView] = useState<"report" | "summary" | "talk" | "lanes" | "log" | "scores" | "files" | "board">("summary");
  // 点过标签之后就不再自动跳到报告
  const [picked, setPicked] = useState(false);
  const pick = (v: typeof view) => {
    setPicked(true);
    setView(v);
  };
  // The files card loads on mount and polls while the run is live; its tab only
  // toggles visibility, so switching tabs never refetches the file listing.
  const [fileCount, setFileCount] = useState<number | null>(null);
  const [laneSel, setLaneSel] = useState<LaneSel>(null);
  // While running, the open bars grow with the clock.
  const [now, setNow] = useState(Date.now());
  const live = !trace.finished && (detail?.run.status ?? "running") === "running";
  useEffect(() => {
    if (!live) return;
    const t = window.setInterval(() => setNow(Date.now()), 1000);
    return () => window.clearInterval(t);
  }, [live]);
  const tl = useMemo(() => buildTimeline(events, runID, now), [events, runID, now]);

  useEffect(() => {
    getRun(runID).then(setDetail).catch(() => setDetail(null));
  }, [runID]);

  useEffect(() => {
    if (!trace.finished) return;
    getRun(runID).then(setDetail).catch(() => undefined);
    onFinished();
  }, [trace.finished, runID, onFinished]);
  // Reopened (here or elsewhere): the stored state is running again.
  useEffect(() => {
    if (!trace.resumedAt) return;
    getRun(runID).then(setDetail).catch(() => undefined);
    onFinished();
  }, [trace.resumedAt, runID, onFinished]);

  // Sources in the order they were fetched; numbers are citation indices.
  const sources = useMemo(() => {
    const out: SourceRef[] = [];
    const add = (id: string, title: string, url: string) => {
      if (!out.some((s) => s.id === id)) out.push({ id, n: out.length + 1, title, url });
    };
    for (const it of trace.items) {
      if (it.kind !== "turn") continue;
      for (const tool of trace.turns[it.key]?.tools ?? []) {
        if (tool.name !== "web_fetch" || !tool.result || tool.result.is_error) continue;
        const f = parseJSON<FetchOut>(tool.result.content);
        if (f) add(f.source_id, f.title, f.url);
      }
    }
    for (const s of detail?.sources ?? []) add(s.id, s.title, s.url);
    return out;
  }, [trace.items, trace.turns, detail?.sources]);

  const dbNotes = new Map((detail?.notes ?? []).map((n) => [n.id, n]));
  const noteOf = (id: string) => {
    const n = trace.notes.find((x) => x.id === id);
    return n?.ref ? n : (dbNotes.get(id) ?? n);
  };
  const ctx: Ctx = {
    trace,
    noteOf,
    sources,
    srcNum: (id) => sources.find((s) => s.id === id)?.n,
    agentName: (id) => trace.agents[id]?.name ?? (id === COMMANDER ? tr("主智能体") : id),
    agentClass: (id) => `ag ag-${Math.max(0, trace.order.indexOf(id)) % 6}`,
  };

  const run = detail?.run;
  const isTeam = (trace.created?.kind ?? run?.kind) === "team";
  const prompt = trace.created?.prompt ?? run?.prompt ?? "";
  const status = trace.finished?.status ?? run?.status ?? "running";
  const running = status === "running";
  const turnsTotal = Object.keys(trace.turns).length;
  const usage = trace.finished?.usage ?? sumUsage(Object.values(trace.turns));
  const cost = trace.finished?.cost_usd ?? Object.values(trace.turns).reduce((a, t) => a + (t.completed?.cost_usd ?? 0), 0);
  const report = trace.report ?? run?.report ?? undefined;
  const milestones = trace.milestones.length ? trace.milestones : (detail?.milestones ?? []);
  // Events of older runs lack whiteboard fields; the stored notes have them.
  const notes = trace.notes.length ? trace.notes.map((n) => (n.ref ? n : (dbNotes.get(n.id) ?? n))) : (detail?.notes ?? []);
  const finalText = !isTeam ? (trace.finished?.final_text ?? (run && !running ? run.final_text : "")) : "";
  // A paused run's "error" is its pause reason; that is shown next to the status instead.
  const error = status === "paused" ? "" : (trace.finished?.error || run?.error || "");
  const claimed = milestones.filter((m) => m.claimed).length;
  const evidenced = milestones.filter((m) => m.evidenced).length;

  const items = focus ? trace.items.filter((it) => involves(it, focus, runID)) : trace.items;
  // One row per thinking block or tool call; newest first (reversed copy, source arrays untouched).
  const rows = useMemo(() => [...flattenSummary(trace.items, trace.turns, argOf)].reverse(), [trace.items, trace.turns]);
  // 团队交了报告（或执行结束）后，打开页面先看报告；用户自己点过标签就不再跳
  const teamDone = isTeam && (!!report || (!running && !!error));
  useEffect(() => {
    if (teamDone && !picked) setView("report");
  }, [teamDone, picked]);
  // 团队对话那一页的条数：队员之间的往来，不算平台通知
  const talkCount = trace.items.filter((it) => it.kind === "message" && it.msg.kind !== "system").length;
  // 列表先只画最新的一页，「加载更多」再往回翻；换了要看的人就从最新的一页重新开始
  const [sumN, moreSum] = usePage();
  const [logN, moreLog, resetLog] = usePage();
  useEffect(resetLog, [focus, resetLog]);
  const lastSoloTurn = !isTeam ? trace.items.filter((i) => i.kind === "turn").at(-1) : undefined;

  const [resumeNote, setResumeNote] = useState("");
  const [resuming, setResuming] = useState(false);
  const [resumeError, setResumeError] = useState("");
  const resume = async () => {
    setResuming(true);
    setResumeError("");
    try {
      await resumeRun(runID, resumeNote.trim());
      setResumeNote("");
      getRun(runID).then(setDetail).catch(() => undefined);
    } catch (e) {
      setResumeError((e as Error).message);
    } finally {
      setResuming(false);
    }
  };

  const cancel = async () => {
    setCancelling(true);
    try {
      await cancelRun(runID);
    } catch {
      /* already finished */
    } finally {
      setCancelling(false);
    }
  };

  // Pausing asks for a reason first: a paused run records why it stopped.
  const [pauseOpen, setPauseOpen] = useState(false);
  const [pauseReason, setPauseReason] = useState("");
  const [pausing, setPausing] = useState(false);
  const [pauseError, setPauseError] = useState("");
  const pause = async () => {
    setPausing(true);
    setPauseError("");
    try {
      await pauseRun(runID, pauseReason.trim());
      setPauseOpen(false);
      setPauseReason("");
      getRun(runID).then(setDetail).catch(() => undefined);
    } catch (e) {
      setPauseError((e as Error).message);
    } finally {
      setPausing(false);
    }
  };

  return (
    <article className="run-view">
      <header className="run-head">
        <Crumbs items={[{ label: tr("任务列表"), href: "#/runs" }, { label: isTeam ? tr("团队执行") : tr("单智能体执行") }]} />
        <h1>{prompt ? taskLabel(run?.label, prompt) : "…"}</h1>
        {prompt && <TaskText text={prompt} />}
        <dl className="metrics">
          <div>
            <dt>{tr("状态")}</dt>
            <dd>
              <span className={`status status-${status}`}>{statusLabel[status] ?? status}</span>
              <LinkBadge link={link} running={running} />
            </dd>
          </div>
          <div>
            <dt>{isTeam ? tr("团队") : tr("模型")}</dt>
            <dd className="mono-ish">{isTeam ? (trace.created?.team_name ?? run?.team_name) : (trace.created?.model ?? run?.model)}</dd>
          </div>
          {isTeam && (
            <div>
              <dt>{tr("证据进度")}</dt>
              <dd className="num">
                {evidenced}/{milestones.length}
              </dd>
            </div>
          )}
          {run && (
            <div>
              <dt>{tr("用时")}</dt>
              <dd className="num">
                <RunDuration run={run} status={status} />
              </dd>
            </div>
          )}
          <div>
            <dt>{tr("模型调用")}</dt>
            <dd className="num">{turnsTotal}</dd>
          </div>
          <div>
            <dt>Token</dt>
            <dd className="num">{tokens(usage)}</dd>
          </div>
          <div>
            <dt>{tr("费用")}</dt>
            <dd className="num">{usd(cost)}</dd>
          </div>
          <div>
            <dt>{tr("来源")}</dt>
            <dd className="num">{sources.length}</dd>
          </div>
        </dl>
        {run?.tools && <p className="run-tools">{tr("工具：{describeTools}", { describeTools: describeTools(run.tools) })}</p>}
        {status === "paused" && run?.pause_reason && <p className="muted small">{tr("暂停原因：{pause_reason}", { pause_reason: run.pause_reason })}</p>}
        {running && can(user, "operator") && (
          <button className="secondary" onClick={() => setPauseOpen((open) => !open)} disabled={pausing}>
            {tr("暂停任务")}
          </button>
        )}
        {running && can(user, "operator") && (
          <button className="secondary" onClick={cancel} disabled={cancelling}>
            {cancelling ? tr("正在停止…") : tr("停止任务")}
          </button>
        )}
        {running && pauseOpen && can(user, "operator") && (
          <form
            className="resume-form"
            onSubmit={(e) => {
              e.preventDefault();
              if (pauseReason.trim()) pause();
            }}
          >
            <input
              id="pause-reason"
              value={pauseReason}
              onChange={(e) => setPauseReason(e.target.value)}
              placeholder={tr("暂停原因（必填）")}
              aria-label={tr("暂停原因")}
              maxLength={500}
            />
            <button type="submit" className="primary" disabled={pausing || !pauseReason.trim()}>
              {pausing ? tr("正在暂停…") : tr("确认暂停")}
            </button>
            <span className="muted small">{tr("暂停会记录原因；文件、白板、里程碑与会话上下文都保留，之后可以继续。")}</span>
            {pauseError && <p className="form-error small">{pauseError}</p>}
          </form>
        )}
        {!running && (isTeam || run?.kind === "solo") && can(user, "operator") && (
          <form
            className="resume-form"
            onSubmit={(e) => {
              e.preventDefault();
              resume();
            }}
          >
            <input
              id="resume-note"
              value={resumeNote}
              onChange={(e) => setResumeNote(e.target.value)}
              placeholder={status === "succeeded" ? tr("要团队接着改什么？") : tr("补充要求（可选）")}
              aria-label={tr("补充要求")}
              maxLength={2000}
            />
            <button type="submit" className="primary" disabled={resuming || (status === "succeeded" && !resumeNote.trim())}>
              {resuming ? tr("正在打开…") : isTeam ? tr("让团队接着做") : tr("继续运行")}
            </button>
            <span className="muted small">
              {isTeam
                ? tr("同一批成员接着做：文件、白板、里程碑都在，成员记得之前的工作，队长重新获得一批回合。")
                : tr("接着做：文件与上下文都在，模型从上次停下的地方继续。")}
            </span>
            {resumeError && <p className="form-error small">{resumeError}</p>}
          </form>
        )}
        {isTeam && can(user, "operator") && (run?.team?.members?.length ?? 0) > 0 && (
          <ReplaceMember
            runID={runID}
            members={run?.team?.members ?? []}
            running={running}
            onDone={() => getRun(runID).then(setDetail).catch(() => undefined)}
          />
        )}
      </header>

      {/* 上次做到哪: the platform assembled this when the run was cut off, from
          its own event log, so nobody has to work it out from file times. */}
      {run?.progress_snapshot && <ProgressCard p={run.progress_snapshot} />}

      <RunApprovals runID={runID} live={running} agentName={ctx.agentName} />

      <nav className="seg-tabs run-tabs" aria-label={tr("查看方式")}>
        {isTeam && (
          <button type="button" className={view === "report" ? "on" : ""} aria-pressed={view === "report"} onClick={() => pick("report")}>
            {tr("团队报告")}
          </button>
        )}
        <button type="button" className={view === "summary" ? "on" : ""} aria-pressed={view === "summary"} onClick={() => pick("summary")}>
          {tr("调用摘要")}
        </button>
        {isTeam && (
          <button type="button" className={view === "talk" ? "on" : ""} aria-pressed={view === "talk"} onClick={() => pick("talk")}>
            {tr("团队对话{p}", { p: talkCount > 0 ? ` · ${talkCount}` : "" })}
          </button>
        )}
        <button type="button" className={view === "lanes" ? "on" : ""} aria-pressed={view === "lanes"} onClick={() => pick("lanes")}>
          {tr("泳道")}
        </button>
        <button type="button" className={view === "log" ? "on" : ""} aria-pressed={view === "log"} onClick={() => pick("log")}>
          {tr("完整记录")}
        </button>
        {isTeam && run?.kind === "team" && !running && (
          <button type="button" className={view === "scores" ? "on" : ""} aria-pressed={view === "scores"} onClick={() => pick("scores")}>
            {tr("评分")}
          </button>
        )}
        <button type="button" className={view === "files" ? "on" : ""} aria-pressed={view === "files"} onClick={() => pick("files")}>
          {tr("文件")}
        </button>
        {isTeam && (
          <button type="button" className={view === "board" ? "on" : ""} aria-pressed={view === "board"} onClick={() => pick("board")}>
            {tr("白板与里程碑")}
          </button>
        )}
      </nav>

      {view === "summary" && (
        <div className="run-body">
          <section className="trace" aria-label={tr("调用摘要")}>
            <h2>{tr("调用摘要")}</h2>
            <p className="muted small">{tr("一行一次思考或工具调用；点开可以看完整思考、返回内容与原始参数。")}</p>
            {rows.length === 0 && <p className="waiting">{synced ? tr("还没有思考或工具调用…") : tr("正在加载记录…")}</p>}
            <ol className="list-plain">
              {rows.slice(0, sumN).map((r) => (
                <li key={r.key}>
                  {r.kind === "thinking" ? <ThinkingLine row={r} ctx={ctx} /> : <CallRow row={r} ctx={ctx} />}
                </li>
              ))}
            </ol>
            <LoadMore left={rows.length - sumN} onMore={moreSum} />
          </section>
          {sidePanels()}
        </div>
      )}

      {view === "report" && isTeam && (
        <div className="run-body">
          {report ? (
            <ReportPanel report={report} ctx={ctx} />
          ) : !running && error ? (
            <section className="answer is-failed" aria-label={tr("结果")}>
              <h2>{tr("结果")}</h2>
              <p className="trace-error">{error}</p>
            </section>
          ) : (
            <section className="answer" aria-label={tr("团队报告")}>
              <h2>{tr("团队报告")}</h2>
              <p className="waiting">{running ? tr("团队还在做，队长交了报告后显示在这里。") : tr("这次执行没有交报告。")}</p>
            </section>
          )}
          {sidePanels()}
        </div>
      )}

      {view === "talk" && isTeam && (
        <div className="run-body">
          <TeamTalk items={trace.items} ctx={ctx} synced={synced} />
          {sidePanels()}
        </div>
      )}

      {view === "scores" && <ScorePanel runID={runID} />}

      {view === "lanes" && (
        <>
          <section className="card lanes-card" aria-label={tr("泳道")}>
            {tl.agents.length === 0 ? (
              <p className="waiting">{tr("等待智能体开始…")}</p>
            ) : (
              <Swimlane tl={tl} now={now} live={live} sel={laneSel} onSelect={setLaneSel} names={ctx.agentName} />
            )}
          </section>
          <div className="run-body">
            <section className="trace lane-detail" aria-label={tr("详情")}>
              <LaneDetail sel={laneSel} tl={tl} ctx={ctx} onClose={() => setLaneSel(null)} />
            </section>
            {sidePanels()}
          </div>
        </>
      )}

      {view === "log" && isTeam && trace.order.length > 0 && (
        <TeamStrip trace={trace} focus={focus} setFocus={setFocus} agentClass={ctx.agentClass} />
      )}

      {view === "log" && (
      <div className="run-body">
        <section className="trace" aria-label={tr("调用过程")}>
          <h2>{focus ? tr("{agentName} 的过程", { agentName: ctx.agentName(focus) }) : tr("调用过程")}</h2>
          {items.length === 0 && !trace.finished && <p className="waiting">{synced ? tr("等待智能体开始…") : tr("正在加载记录…")}</p>}
          <ol className="spine">
            {items
              .slice(Math.max(0, items.length - logN))
              .reverse()
              .map((it) => (
                <TimelineItem key={it.kind === "turn" ? it.key : `${it.kind}-${it.id}`} item={it} ctx={ctx} isFinal={!!finalText && it === lastSoloTurn} />
              ))}
          </ol>
          <LoadMore left={items.length - logN} onMore={moreLog} />
        </section>

        {sidePanels()}
      </div>
      )}
      {view === "board" && isTeam && (
        <div className="run-body">
          <div className="tab-split">
            {milestones.length > 0 && <Milestones milestones={milestones} claimed={claimed} evidenced={evidenced} />}
            <NotesPanel notes={notes} ctx={ctx} missionID={run?.mission_id} />
          </div>
          {sidePanels()}
        </div>
      )}

      {run && (
        <div className="tab-pane" hidden={view !== "files"}>
          <FilesCard run={run} name={ctx.agentName} live={running} onCount={setFileCount} />
          {view === "files" && fileCount === 0 && (
            <p className="muted">{tr("这个任务还没有产出文件。团队 NAS 和每个智能体电脑里的文件会出现在这里。")}</p>
          )}
        </div>
      )}
    </article>
  );

  function sidePanels() {
    return (
        <aside className="side">
        {run && run.kind !== "audit" && <AuditPanel runID={runID} running={running} user={user} />}
        {!isTeam && (finalText || (!running && error)) && (
          <section className="answer" aria-label={tr("结论")}>
            <h2>{tr("结论")}</h2>
            {error && status !== "succeeded" && <p className="trace-error">{error}</p>}
            {finalText && <Markdown text={finalText} ctx={ctx} />}
          </section>
        )}
        <SourcesPanel sources={sources} />
      </aside>
    );
  }
}

function sumUsage(turns: TurnView[]): core.Usage {
  const u: core.Usage = { input_tokens: 0, output_tokens: 0, cache_read_tokens: 0, cache_write_tokens: 0 };
  for (const t of turns) {
    const x = t.completed?.usage;
    if (!x) continue;
    u.input_tokens += x.input_tokens;
    u.output_tokens += x.output_tokens;
    u.cache_read_tokens += x.cache_read_tokens;
    u.cache_write_tokens += x.cache_write_tokens;
  }
  return u;
}

function LinkBadge({ link, running }: { link: Link; running: boolean }) {
  if (!running) return null;
  const text = { connecting: tr("连接中"), live: tr("实时"), retrying: tr("重新连接中"), closed: "" }[link];
  return text ? <span className={`link-badge link-${link}`}>{text}</span> : null;
}

// ---- team strip ----

function TeamStrip({
  trace,
  focus,
  setFocus,
  agentClass,
}: {
  trace: TraceState;
  focus: string | null;
  setFocus: (id: string | null) => void;
  agentClass: (id: string) => string;
}) {
  const leader = trace.order.find((id) => trace.agents[id]?.role === "leader");
  const members = trace.order.filter((id) => id !== leader);
  const card = (a: AgentView) => (
    <button key={a.id} className={`agent-card ${focus === a.id ? "on" : ""}`} onClick={() => setFocus(focus === a.id ? null : a.id)} aria-pressed={focus === a.id}>
      <span className={agentClass(a.id)} aria-hidden="true">
        {a.name.slice(0, 1)}
      </span>
      <span className="agent-main">
        <span className="agent-name">{a.name}</span>
        <span className="agent-model">{a.model}</span>
      </span>
      <span className={`agent-state state-${a.state || "none"}`}>{agentStateLabel[a.state] ?? a.state}</span>
    </button>
  );
  return (
    <section className="team-strip" aria-label={tr("团队成员")}>
      <div className="team-tier">
        {leader && card(trace.agents[leader])}
        {focus && (
          <button className="link" onClick={() => setFocus(null)}>
            {tr("显示全部成员的过程")}
          </button>
        )}
      </div>
      <div className="team-tier members">{members.map((id) => card(trace.agents[id]))}</div>
    </section>
  );
}

// ---- timeline ----

export function AgentTag({ id, ctx }: { id: string; ctx: Ctx }) {
  return (
    <span className="agent-tag">
      <span className={ctx.agentClass(id)} aria-hidden="true">
        {ctx.agentName(id).slice(0, 1)}
      </span>
      {ctx.agentName(id)}
    </span>
  );
}

/** A participant of a multi-team mission: real name for people, the handle agents use. */
function CrossTag({ label, handle }: { label?: string; handle: string }) {
  return (
    <span className="cross-tag" title={tr("智能体之间只看得到代号")}>
      {label} <code>{handle}</code>
    </span>
  );
}

const msgKind: Record<string, string> = { task: tr("分配任务"), report: tr("汇报"), message: tr("消息"), system: tr("系统通知"), blocker: tr("阻碍"), ask: tr("请示主智能体"), answer: tr("主智能体答复") };

type MessageItem = Extract<Item, { kind: "message" }>;

/** 列表一页多少条。 */
const PAGE = 50;
/** 列表显示多少条：先一页，more() 再加一页，reset() 回到一页。 */
function usePage(): [number, () => void, () => void] {
  const [n, setN] = useState(PAGE);
  const more = useCallback(() => setN((x) => x + PAGE), []);
  const reset = useCallback(() => setN(PAGE), []);
  return [n, more, reset];
}
/** 「加载更多」：left 是还没显示的条数。older：在列表上方，往前翻更早的（团队对话）。 */
function LoadMore({ left, onMore, older }: { left: number; onMore: () => void; older?: boolean }) {
  if (left <= 0) return null;
  return (
    <div className={`load-more${older ? " older" : ""}`}>
      <button type="button" className="btn small" onClick={onMore}>
        {older ? tr("加载更早的消息") : tr("加载更多")}
      </button>
      <span className="muted small">{tr("还有 {left} 条更早的", { left })}</span>
    </div>
  );
}

/** 团队里谁跟谁说了什么：队长派的活、队员的汇报、向主智能体的请示和答复、主智能体中途的指示。
    像企业沟通软件的群聊一样：一个聊天窗口，打开时停在最新的消息（最底下），往上翻到顶自动加载更早的；
    队长说的在右边，其他人在左边；平台发给他们的通知像群里的系统提示一样居中显示，默认收起。
    可以只看某个人的往来。 */
function TeamTalk({ items, ctx, synced }: { items: Item[]; ctx: Ctx; synced: boolean }) {
  const msgs = items.filter((it): it is MessageItem => it.kind === "message");
  const [who, setWho] = useState("");
  const [system, setSystem] = useState(false);
  const [n, more, reset] = usePage();
  useEffect(reset, [who, system, reset]);
  // 聊天窗口：stick = 正停在最底下（新消息来了跟到底）；keep = 刚加载了更早的，记下离底部多远，画完放回原处，画面不跳
  const win = useRef<HTMLDivElement>(null);
  const stick = useRef(true);
  const keep = useRef<number | null>(null);
  const toBottom = () => {
    stick.current = true;
  };
  useLayoutEffect(() => {
    const el = win.current;
    if (!el) return;
    if (keep.current !== null) {
      el.scrollTop = el.scrollHeight - keep.current;
      keep.current = null;
    } else if (stick.current) el.scrollTop = el.scrollHeight;
  });
  // 打开这一页时把标签栏滚到顶上，聊天窗口正好占满下面
  useEffect(() => {
    document.querySelector(".run-tabs")?.scrollIntoView({ block: "start" });
  }, []);
  const nSystem = msgs.filter((it) => it.msg.kind === "system").length;
  const people = ctx.trace.order.filter((id) => msgs.some((it) => it.msg.from === id || it.msg.to === id));
  const shown = msgs.filter((it) => (!who || it.msg.from === who || it.msg.to === who) && (system || it.msg.kind !== "system"));
  const leader = (id: string) => id === "leader" || ctx.trace.agents[id]?.role === "leader";
  const rows: ReactNode[] = [];
  let day = "";
  const older = Math.max(0, shown.length - n);
  const loadOlder = () => {
    const el = win.current;
    if (!el || older <= 0 || keep.current !== null) return;
    keep.current = el.scrollHeight - el.scrollTop;
    more();
  };
  for (const it of shown.slice(older)) {
    const d = dayOf(it.ts);
    if (d && d !== day) {
      day = d;
      rows.push(
        <li key={`day-${it.id}`} className="chat-day">
          <span>{d}</span>
        </li>,
      );
    }
    rows.push(it.msg.kind === "system" ? <ChatNotice key={it.id} item={it} ctx={ctx} /> : <ChatBubble key={it.id} item={it} ctx={ctx} mine={!it.msg.from_handle && leader(it.msg.from)} />);
  }
  return (
    <section className="trace talk" aria-label={tr("团队对话")}>
      <h2>{tr("团队对话")}</h2>
      <p className="muted small">{tr("队长派的活、队员的汇报、向主智能体的请示和答复。最新的在最下面，往上翻看更早的；队长说的在右边，其他人在左边。")}</p>
      {msgs.length > 0 && (
        <div className="talk-filters">
          <label>
            {tr("只看")}
            <select value={who} onChange={(e) => (toBottom(), setWho(e.target.value))}>
              <option value="">{tr("所有人")}</option>
              {people.map((id) => (
                <option key={id} value={id}>
                  {ctx.agentName(id)}
                </option>
              ))}
            </select>
          </label>
          {nSystem > 0 && (
            <label className="talk-check">
              <input type="checkbox" checked={system} onChange={(e) => (toBottom(), setSystem(e.target.checked))} />
              {tr("也显示平台发给他们的通知（{nSystem} 条）", { nSystem })}
            </label>
          )}
        </div>
      )}
      {shown.length === 0 && <p className="waiting">{msgs.length ? tr("没有符合条件的消息。") : synced ? tr("还没有人发过消息。") : tr("正在加载记录…")}</p>}
      {shown.length > 0 && (
        <div
          className="chat-window"
          ref={win}
          onScroll={(e) => {
            const el = e.currentTarget;
            stick.current = el.scrollHeight - el.scrollTop - el.clientHeight < 80;
            if (el.scrollTop < 150) loadOlder();
          }}
        >
          {older > 0 ? <LoadMore left={older} onMore={loadOlder} older /> : <p className="chat-start muted small">{tr("这是第一条消息")}</p>}
          <ol className="chat">{rows}</ol>
        </div>
      )}
    </section>
  );
}

// 「11月27日」：气泡之间按天分隔
function dayOf(ts?: number): string {
  if (!ts) return "";
  const d = new Date(ts);
  return Number.isFinite(d.getTime()) ? tr("{p}月{getDate}日", { p: d.getMonth() + 1, getDate: d.getDate() }) : "";
}
function clockOf(ts?: number): string {
  if (!ts) return "";
  const d = new Date(ts);
  return Number.isFinite(d.getTime()) ? `${String(d.getHours()).padStart(2, "0")}:${String(d.getMinutes()).padStart(2, "0")}` : "";
}
// 消息是模型写的纯文本，单个换行就是换行（平台回执、命令清单都靠它分行）；Markdown 默认把它当空格，这里改成硬换行。代码块里不动。
function hardBreaks(text: string): string {
  return text
    .split(/(```[\s\S]*?```)/)
    .map((part, i) => (i % 2 ? part : part.replace(/([^\n])\n(?=[^\n])/g, "$1  \n")))
    .join("");
}

function ChatBubble({ item, ctx, mine }: { item: MessageItem; ctx: Ctx; mine: boolean }) {
  const m = item.msg;
  const long = m.text.length > 600;
  const [open, setOpen] = useState(false);
  const fromName = m.from_handle ? (m.from_label ?? m.from_handle) : ctx.agentName(m.from);
  const toName = m.to_handle ? (m.to_label ?? m.to_handle) : ctx.agentName(m.to);
  return (
    <li className={`chat-row${mine ? " mine" : ""} kind-${m.kind}`}>
      <span className={`${m.from_handle ? "ag ag-5" : ctx.agentClass(m.from)} chat-avatar`} aria-hidden="true">
        {fromName.slice(0, 1)}
      </span>
      <div className="chat-col">
        <div className="chat-meta">
          <b>{fromName}</b>
          <span className="muted">→ {toName}</span>
          <span className={`chat-kind kind-${m.kind}`}>{m.from_handle ? tr("跨团队") : (msgKind[m.kind] ?? m.kind)}</span>
          {m.milestone_id && <span className="ms-tag">{m.milestone_id}</span>}
          <time className="muted" title={formatTs(item.ts)}>
            {clockOf(item.ts)}
          </time>
        </div>
        <div className={`chat-bubble${long && !open ? " clamp" : ""}`}>
          <Markdown text={hardBreaks(m.text)} ctx={ctx} />
        </div>
        {long && (
          <button type="button" className="link small chat-more" onClick={() => setOpen(!open)}>
            {open ? tr("收起") : tr("展开全文")}
          </button>
        )}
      </div>
    </li>
  );
}

// 平台发给某人的通知：像群里的系统提示，居中的一行小字，点开看全文
function ChatNotice({ item, ctx }: { item: MessageItem; ctx: Ctx }) {
  const [open, setOpen] = useState(false);
  return (
    <li className="chat-notice">
      <button type="button" aria-expanded={open} onClick={() => setOpen(!open)} title={formatTs(item.ts)}>
        {tr("平台 → {agentName} · {clockOf}：{p} {p2}", { agentName: ctx.agentName(item.msg.to), clockOf: clockOf(item.ts), p: open ? "" : item.msg.text.replace(/\s+/g, " ").slice(0, 60), p2: !open && item.msg.text.length > 60 ? "…" : "" })}
      </button>
      {open && <div className="chat-notice-body">{item.msg.text}</div>}
    </li>
  );
}

function TimelineItem({ item, ctx, isFinal }: { item: Item; ctx: Ctx; isFinal: boolean }) {
  const when = formatTs(item.ts);
  const multi = ctx.trace.order.length > 1;
  switch (item.kind) {
    case "turn": {
      const t = ctx.trace.turns[item.key];
      return t ? <Turn turn={t} ctx={ctx} isFinal={isFinal} showAgent={multi} ts={when} /> : null;
    }
    case "message": {
      const m = item.msg;
      return (
        <li className={`event event-message kind-${m.kind}`}>
          <div className="event-head">{when && <span className="tool-ms">{when}</span>}
            {m.from_handle ? <CrossTag label={m.from_label} handle={m.from_handle} /> : <AgentTag id={m.from} ctx={ctx} />}
            <span className="arrow" aria-label={tr("发给")}>
              →
            </span>
            {m.to_handle ? <CrossTag label={m.to_label} handle={m.to_handle} /> : <AgentTag id={m.to} ctx={ctx} />}
            <span className="event-kind">{m.from_handle ? tr("参与者之间的消息") : (msgKind[m.kind] ?? m.kind)}</span>
            {m.milestone_id && <span className="ms-tag">{m.milestone_id}</span>}
          </div>
          <Collapsible text={m.text} />
        </li>
      );
    }
    case "note":
      return (
        <li className="event event-note">
          <div className="event-head">{when && <span className="tool-ms">{when}</span>}
            <AgentTag id={item.agent} ctx={ctx} />
            <span className="event-kind">
              {tr("贴到白板 · {p} {p2}", { p: noteKindLabel[item.note.kind] ?? item.note.kind, p2: ctx.noteOf(item.note.id)?.ref || item.note.ref })}
            </span>
            {item.note.milestone_id && <span className="ms-tag">{item.note.milestone_id}</span>}
          </div>
          <p className="event-text">
            {item.note.content}
            <Cites ids={item.note.source_ids} ctx={ctx} />
            {item.note.kind === "clue" && !(item.note.source_ids ?? []).length && <span className="muted small">{tr("（无来源）")}</span>}
            {(item.note.based_on ?? []).length > 0 && <span className="muted small">{tr("（依据 {refsOf}）", { refsOf: refsOf(item.note.based_on, ctx) })}</span>}
          </p>
        </li>
      );
    case "review":
      return (
        <li className="event event-note">
          <div className="event-head">{when && <span className="tool-ms">{when}</span>}
            <AgentTag id={item.agent} ctx={ctx} />
            <span className="event-kind">{tr("审核白板 {ref}", { ref: item.note.ref })}</span>
            <span className={`badge ${noteStatusBadge[item.note.status] ?? ""}`}>{noteStatusLabel[item.note.status] ?? item.note.status}</span>
          </div>
          {item.note.review_note && <p className="event-text">{item.note.review_note}</p>}
        </li>
      );
    case "memo":
      return (
        <li className="event event-memo">
          <div className="event-head">{when && <span className="tool-ms">{when}</span>}
            <AgentTag id={item.agent} ctx={ctx} />
            <span className="event-kind">{tr("私人备忘")}</span>
            <span className="muted small">{tr("只有它自己能看到")}</span>
          </div>
          <p className="event-text">{item.memo.content}</p>
        </li>
      );
    case "plan":
      return (
        <li className="event event-plan">
          <div className="event-head">{when && <span className="tool-ms">{when}</span>}
            <AgentTag id={item.agent} ctx={ctx} />
            <span className="event-kind">{tr("拆解为 {length} 个里程碑", { length: item.milestones.length })}</span>
          </div>
          <ol className="plan-list">
            {item.milestones.map((m) => (
              <li key={m.id}>
                <span className="ms-tag">{m.id}</span> {m.title}
              </li>
            ))}
          </ol>
        </li>
      );
    case "progress": {
      const m = item.milestone;
      const label =
        m.status === "done" ? (m.evidenced ? tr("标记完成（有证据）") : tr("标记完成（无证据）")) : m.status === "blocked" ? tr("标记受阻") : tr("标记进行中");
      return (
        <li className={`event event-progress ${m.claimed && !m.evidenced ? "unbacked" : ""}`}>
          <div className="event-head">{when && <span className="tool-ms">{when}</span>}
            <AgentTag id={item.agent} ctx={ctx} />
            <span className="ms-tag">{m.id}</span>
            <span className="event-kind">{label}</span>
          </div>
          {m.comment && <p className="event-text muted">{m.comment}</p>}
        </li>
      );
    }
    case "report":
      return (
        <li className="event event-report">
          <div className="event-head">{when && <span className="tool-ms">{when}</span>}
            <AgentTag id={item.agent} ctx={ctx} />
            <span className="event-kind">{tr("提交了最终报告")}</span>
          </div>
        </li>
      );
    case "error":
      return (
        <li className="event event-error">
          <div className="event-head">{when && <span className="tool-ms">{when}</span>}
            <AgentTag id={item.agent} ctx={ctx} />
            <span className="event-kind">{tr("出错")}</span>
          </div>
          <p className="event-text trace-error">{item.message}</p>
        </li>
      );
  }
}

function Collapsible({ text }: { text: string }) {
  const long = text.length > 280;
  const [open, setOpen] = useState(false);
  return (
    <div className="event-text">
      <p className={long && !open ? "clamped" : ""}>{text}</p>
      {long && (
        <button className="link small" onClick={() => setOpen(!open)}>
          {open ? tr("收起") : tr("展开全文")}
        </button>
      )}
    </div>
  );
}

function Cites({ ids, ctx }: { ids: string[] | null | undefined; ctx: Ctx }) {
  return (
    <>
      {(ids ?? []).map((id) => {
        const n = ctx.srcNum(id);
        return n ? (
          <a key={id} className="cite" href={`#src-${id}`} onClick={(e) => scrollToSource(e, id)}>
            [{n}]
          </a>
        ) : null;
      })}
    </>
  );
}

function scrollToSource(e: React.MouseEvent, id: string) {
  // Keep the router's hash intact; just bring the source into view.
  e.preventDefault();
  const go = () => {
    const el = document.getElementById(`src-${id}`);
    el?.scrollIntoView({ behavior: "smooth", block: "center" });
    el?.classList.add("flash");
    window.setTimeout(() => el?.classList.remove("flash"), 1200);
  };
  if (document.getElementById(`src-${id}`)) return go();
  // 来源列表收着、这条没画出来：先让它展开，画好再跳过去
  window.dispatchEvent(new Event(SHOW_SOURCES));
  requestAnimationFrame(() => requestAnimationFrame(go));
}

const SHOW_SOURCES = "run:show-sources";
/** 来源列表先列 10 条：几百个来源全列出来，右栏会比正文还长好几倍。点引用编号时自动展开。 */
const SOURCES_SHOWN = 10;
function SourcesPanel({ sources }: { sources: SourceRef[] }) {
  const [all, setAll] = useState(false);
  useEffect(() => {
    const show = () => setAll(true);
    window.addEventListener(SHOW_SOURCES, show);
    return () => window.removeEventListener(SHOW_SOURCES, show);
  }, []);
  const shown = all ? sources : sources.slice(0, SOURCES_SHOWN);
  return (
    <section className="sources" aria-label={tr("来源")}>
      <h2>{tr("来源{p}", { p: sources.length > 0 ? ` · ${sources.length}` : "" })}</h2>
      {sources.length === 0 ? (
        <p className="muted">{tr("智能体读取的网页会列在这里，引用编号对应这里的序号。")}</p>
      ) : (
        <ol>
          {shown.map((s) => (
            <li key={s.id} id={`src-${s.id}`}>
              <span className="src-n num">{s.n}</span>
              <a href={s.url} target="_blank" rel="noreferrer noopener">
                {s.title || host(s.url)}
              </a>
              <span className="src-host">{host(s.url)}</span>
            </li>
          ))}
        </ol>
      )}
      {sources.length > SOURCES_SHOWN && (
        <button type="button" className="link small" onClick={() => setAll(!all)}>
          {all ? tr("只看前 10 个") : tr("显示全部 {length} 个", { length: sources.length })}
        </button>
      )}
    </section>
  );
}

function citeText(text: string, ctx: Ctx): string {
  return text.replace(/\[source:([0-9a-z-]{4,})\]/gi, (m, id: string) => {
    const n = ctx.srcNum(id);
    return n ? `[${n}]` : m;
  });
}

/** Seconds since a time, ticking once a second. */
export function useElapsed(since: number | undefined, live: boolean): number {
  const [now, setNow] = useState(Date.now());
  useEffect(() => {
    if (!live) return;
    const t = window.setInterval(() => setNow(Date.now()), 1000);
    return () => window.clearInterval(t);
  }, [live]);
  return since ? Math.max(0, Math.floor((now - since) / 1000)) : 0;
}

export const fmtSecs = (s: number) => (s < 60 ? tr("{s} 秒", { s }) : tr("{floor} 分 {p} 秒", { floor: Math.floor(s / 60), p: s % 60 }));

/** How long nothing new may arrive before the turn is flagged as possibly stuck. */
export const QUIET_WARN = 45;

export function LiveDots() {
  return (
    <span className="turn-dots" aria-hidden="true">
      <i />
      <i />
      <i />
    </span>
  );
}

export function Turn({ turn, ctx, isFinal, showAgent, ts }: { turn: TurnView; ctx: Ctx; isFinal: boolean; showAgent: boolean; ts?: string }) {
  const c = turn.completed;
  const elapsed = useElapsed(turn.startedAt, turn.streaming);
  const quiet = useElapsed(turn.lastAt, turn.streaming);
  return (
    <li className={`turn ${turn.streaming ? "is-streaming" : ""}`}>
      <div className="turn-head">
        {ts && <span className="tool-ms">{ts}</span>}
        {showAgent && <AgentTag id={turn.agent} ctx={ctx} />}
        <span className="turn-n num">{tr("第 {turn} 轮", { turn: turn.turn })}</span>
        {c && (
          <span className="turn-meta">
            {tr("{ms} ｜ {tokens} token", { ms: ms(c.duration_ms), tokens: tokens(c.usage) })}{c.cost_usd > 0 && <> {tr("｜ {usd}", { usd: usd(c.cost_usd) })}</>}
            {c.stop === "max_tokens" && <> {tr("｜ 输出被截断")}</>}
            {c.stop === "refusal" && <> {tr("｜ 模型拒答 {stop_detail}", { stop_detail: c.stop_detail })}</>}
          </span>
        )}
      </div>
      {turn.thinking && (
        <details className="thinking" open={turn.streaming}>
          <summary>
            {turn.streaming && !turn.text ? (
              <span className="turn-status inline">
                <LiveDots />
                {tr("正在思考 · {fmtSecs}", { fmtSecs: fmtSecs(elapsed) })}
              </span>
            ) : (
              tr("思考")
            )}
          </summary>
          <p>{turn.thinking}</p>
        </details>
      )}
      {turn.text &&
        (isFinal ? (
          <p className="turn-text muted">{tr("给出了结论，全文见「结论」。")}</p>
        ) : (
          <p className="turn-text">{citeText(turn.text, ctx)}</p>
        ))}
      {turn.streaming && !turn.text && !turn.thinking && (
        <p className="turn-status">
          <LiveDots />
          {elapsed < 3 ? tr("正在请求模型") : tr("等待模型输出")} · {fmtSecs(elapsed)}
        </p>
      )}
      {turn.streaming && quiet >= QUIET_WARN && (
        <p className="turn-stall" role="status">
          {tr("已经 {fmtSecs}没有新的输出：可能在长时间思考，也可能卡住了。", { fmtSecs: fmtSecs(quiet) })}
        </p>
      )}
      {turn.tools.map((tool) => (
        <Tool key={tool.callId} tool={tool} ctx={ctx} />
      ))}
    </li>
  );
}

// Team tools whose effect already appears as its own timeline event.
const quietTools = new Set([
  "note_add", "send_message", "plan_milestones", "assign_task", "report_progress", "submit_report",
  "list_teams", "list_models", "list_runs", "create_team", "update_team", "delete_team", "cancel_run",
]);

// One summary line per turn's thinking: a short teaser, full text when opened.
function ThinkingLine({ row, ctx }: { row: ThinkingSummaryRow; ctx: Ctx }) {
  const when = formatTs(row.ts);
  return (
    <details className="tool is-thinking">
      <summary className="tool-head" title={tr("思考")}>
        {when && <span className="tool-ms">{when}</span>}
        <span className="tool-chevron" aria-hidden="true">
          <Icon name="chevron" size={12} />
        </span>
        <AgentTag id={row.agent} ctx={ctx} />
        <span className="tool-name">{tr("思考")}</span>
        <span className="tool-arg">{row.preview}</span>
      </summary>
      <div className="tool-body">
        <div className="raw">
          <div className="raw-label">{tr("思考")}</div>
          <pre>{row.text}</pre>
        </div>
        <p className="muted small">{tr("完整上下文见「完整记录」标签")}</p>
      </div>
    </details>
  );
}

// One summary line per tool call: agent, tool, key argument, status, duration.
// Collapsed by default; opening it shows the result and the raw call.
function CallRow({ row, ctx }: { row: ToolCallRow; ctx: Ctx }) {
  const when = formatTs(row.ts);
  const pending = row.name === "wait_for_messages" ? tr("等待队员汇报…") : row.name === "wait_for_runs" ? tr("等待任务完成…") : tr("执行中…");
  return (
    <details className={`tool ${row.status === "error" ? "is-error" : ""} ${row.status === "running" ? "is-running" : ""}`}>
      <summary className="tool-head" title={row.name}>
        {when && <span className="tool-ms">{when}</span>}
        <span className="tool-chevron" aria-hidden="true">
          <Icon name="chevron" size={12} />
        </span>
        <AgentTag id={row.agent} ctx={ctx} />
        <span className="tool-name">{toolLabel[row.name] ?? row.name}</span>
        <span className="tool-arg">{row.argSummary}</span>
        {row.status === "running" && <span className="tool-state">{pending}</span>}
        {row.status === "error" && <span className="tool-state is-error">{tr("失败")}</span>}
        {row.status === "ok" && <span className="tool-state">{tr("成功")}</span>}
        {row.durationMs !== undefined && <span className="tool-ms">{ms(row.durationMs)}</span>}
      </summary>
      <div className="tool-body">
        <div className="raw">
          <div className="raw-label">{tr("返回")}</div>
          <pre>{row.content || tr("（还没有返回内容）")}</pre>
          <div className="raw-label">
            {tr("调用")} <code>{row.name}</code>
          </div>
          <pre>{JSON.stringify(row.input, null, 2)}</pre>
        </div>
      </div>
    </details>
  );
}

export function Tool({ tool, ctx, open }: { tool: ToolView; ctx: Ctx; open?: boolean }) {
  const r = tool.result;
  let body: React.ReactNode = null;
  if (!r) {
    body = null;
  } else if (r.is_error) {
    body = <p className="tool-error">{r.content}</p>;
  } else if (tool.name === "web_search") {
    const out = parseJSON<SearchOut>(r.content);
    body = out?.results.length ? (
      <ul className="search-results">
        {out.results.map((x) => (
          <li key={x.url}>
            <a href={x.url} target="_blank" rel="noreferrer noopener">
              {x.title || x.url}
            </a>
            <span className="src-host">{host(x.url)}</span>
          </li>
        ))}
      </ul>
    ) : (
      <p className="muted">{tr("没有搜索结果")}</p>
    );
  } else if (tool.name === "web_fetch") {
    const out = parseJSON<FetchOut>(r.content);
    const n = out ? ctx.srcNum(out.source_id) : undefined;
    body = out && (
      <p className="fetch-out">
        {n && <span className="src-n num">{n}</span>}
        {out.title}
        <span className="muted">
          {tr("{p} {toLocaleString} 字", { p: " ", toLocaleString: out.content.length.toLocaleString() })}{out.truncated ? tr("（已截断）") : ""}
        </span>
      </p>
    );
  } else if (tool.name === "wait_for_runs" || tool.name === "get_run") {
    type Sum = { run_id: string; team?: string; status: string; progress?: string };
    const parsed = parseJSON<Sum | Sum[]>(r.content);
    const list = parsed ? (Array.isArray(parsed) ? parsed : [parsed]) : [];
    body = (
      <ul className="run-links">
        {list.map((x) => (
          <li key={x.run_id}>
            <a href={`#/runs/${x.run_id}`}>{x.team || tr("单智能体")}</a> {tr("｜ {p}", { p: statusLabel[x.status] ?? x.status })}
            {x.progress ? tr(" ｜ {progress}", { progress: x.progress }) : ""}
          </li>
        ))}
      </ul>
    );
  } else if (tool.name === "start_run" || tool.name === "start_solo_run") {
    const out = parseJSON<{ runs?: { team: string; run_id?: string; error?: string }[]; run_id?: string; contest_id?: string }>(r.content);
    const runs = out?.runs ?? (out?.run_id ? [{ team: tr("单个智能体"), run_id: out.run_id }] : []);
    body = runs.length ? (
      <ul className="run-links">
        {out?.contest_id && <li className="muted small">{tr("同题竞赛")}</li>}
        {runs.map((x, i) => (
          <li key={i}>
            {x.run_id ? <a href={`#/runs/${x.run_id}`}>{tr("{team}：查看执行过程", { team: x.team })}</a> : <span className="form-error">{tr("{team}：{error}", { team: x.team, error: x.error })}</span>}
          </li>
        ))}
      </ul>
    ) : (
      <p className="muted small">{r.content}</p>
    );
  } else if (tool.name === "wait_for_messages") {
    const out = parseJSON<{ messages: unknown[] }>(r.content.slice(Math.max(0, r.content.indexOf("{"))));
    body = <p className="tool-pending">{out?.messages.length ? tr("收到 {length} 条消息", { length: out.messages.length }) : r.content.split("{")[0] || tr("没有新消息")}</p>;
  } else if (quietTools.has(tool.name)) {
    body = null;
  }

  const pending = tool.name === "wait_for_messages" ? tr("等待队员汇报…") : tool.name === "wait_for_runs" ? tr("等待任务完成…") : tr("执行中…");
  // One line, collapsed: "› 工具 参数"; opening it shows the result and the raw call.
  return (
    <details className={`tool ${r?.is_error ? "is-error" : ""} ${!r ? "is-running" : ""}`} open={open}>
      <summary className="tool-head" title={tool.name}>
        <span className="tool-chevron" aria-hidden="true">
          <Icon name="chevron" size={12} />
        </span>
        <span className="tool-name">
          {tool.name === "send_message" && (tool.input as { to?: string })?.to
            ? tr("发消息给 {to}", { to: (tool.input as { to: string }).to })
            : (toolLabel[tool.name] ?? tool.name)}
        </span>
        <span className="tool-arg">{argOf(tool.name, tool.input)}</span>
        {!r && <span className="tool-state">{pending}</span>}
        {r?.is_error && <span className="tool-state is-error">{tr("失败")}</span>}
        {r && <span className="tool-ms">{ms(r.duration_ms)}</span>}
      </summary>
      <div className="tool-body">
        {body}
        <div className="raw">
          <div className="raw-label">
            {tr("调用")} <code>{tool.name}</code>
          </div>
          <pre>{JSON.stringify(tool.input, null, 2)}</pre>
          {r && (
            <>
              <div className="raw-label">{tr("返回")}</div>
              <pre>{r.content}</pre>
            </>
          )}
        </div>
      </div>
    </details>
  );
}

// ---- swimlane detail ----

const laneMsgKind: Record<string, string> = { task: tr("分配任务"), report: tr("汇报"), message: tr("消息"), system: tr("系统通知"), blocker: tr("阻碍"), ask: tr("请示主智能体"), answer: tr("主智能体答复"), steer: tr("方向调整（主智能体）") };

export function LaneDetail({ sel, tl, ctx, onClose }: { sel: LaneSel; tl: Timeline; ctx: Ctx; onClose: () => void }) {
  if (!sel)
    return (
      <>
        <h2>{tr("详情")}</h2>
        <p className="muted">{tr("点泳道里的色块、上方的小图标或竖线，这里会显示那一步的完整内容：思考、工具的输入和返回、白板条目、成员之间的消息。")}</p>
      </>
    );
  const at = (t: number) => <span className="muted small num">{tr("第 {fmtClock}", { fmtClock: fmtClock(t - tl.start) })}</span>;
  const head = (agent: string, title: string, t: number) => (
    <div className="detail-head">
      <h2>
        <AgentTag id={agent} ctx={ctx} /> {title}
      </h2>
      {at(t)}
      <button className="icon-btn" onClick={onClose} aria-label={tr("关闭详情")}>
        <Icon name="close" size={16} />
      </button>
    </div>
  );
  if (sel.kind === "span") {
    const s = sel.span;
    if (s.kind === "think") {
      const turn = ctx.trace.turns[`${s.agent}:${s.turn}`];
      return (
        <>
          {head(s.agent, tr("第 {turn} 轮思考", { turn: s.turn }), s.t0)}
          {turn ? (
            <ol className="spine">
              <Turn turn={turn} ctx={ctx} isFinal={false} showAgent={false} />
            </ol>
          ) : (
            <p className="muted">{tr("这一轮的内容还没有加载。")}</p>
          )}
        </>
      );
    }
    let tool: ToolView | undefined;
    for (const t of Object.values(ctx.trace.turns)) {
      if (t.agent !== s.agent) continue;
      tool = t.tools.find((x) => x.callId === s.callId);
      if (tool) break;
    }
    return (
      <>
        {head(s.agent, s.kind === "wait" ? tr("等待") : s.kind === "computer" ? tr("用电脑") : tr("调用工具"), s.t0)}
        <p className="small muted">{tr("用时 {fmtClock}", { fmtClock: fmtClock(s.t1 - s.t0) })}{s.open ? tr("，还在进行") : ""}</p>
        {tool ? <Tool tool={tool} ctx={ctx} open /> : <p>{s.label}</p>}
      </>
    );
  }
  if (sel.kind === "arrow") {
    const a = sel.arrow;
    return (
      <>
        <div className="detail-head">
          <h2>
            {a.fromOther ? <CrossTag label={a.fromLabel} handle="" /> : <AgentTag id={a.from} ctx={ctx} />}
            <span className="arrow"> → </span>
            {a.toOther ? <CrossTag label={a.toLabel} handle="" /> : <AgentTag id={a.to} ctx={ctx} />}
            <span className="event-kind">{laneMsgKind[a.kind] ?? a.kind}</span>
          </h2>
          {at(a.t)}
          <button className="icon-btn" onClick={onClose} aria-label={tr("关闭详情")}>
            <Icon name="close" size={16} />
          </button>
        </div>
        {a.milestone && <span className="ms-tag">{a.milestone}</span>}
        <Collapsible text={a.text} />
      </>
    );
  }
  const m = sel.mark;
  return (
    <>
      {head(m.agent, m.label, m.t)}
      {m.note && (
        <div className="detail-note">
          <div className="note-meta">
            <span className="note-ref">{m.note.ref}</span>
            <span className="tag tag-plain">{noteKindLabel[m.note.kind] ?? m.note.kind}</span>
            {m.note.status !== "open" && <span className={`badge ${noteStatusBadge[m.note.status] ?? ""}`}>{noteStatusLabel[m.note.status] ?? m.note.status}</span>}
          </div>
          <p className="detail-text">
            {m.note.content}
            <Cites ids={m.note.source_ids ?? []} ctx={ctx} />
          </p>
          {m.kind === "review" && m.note.review_note && <p className="detail-text muted">{tr("审核意见：{review_note}", { review_note: m.note.review_note })}</p>}
        </div>
      )}
      {m.milestones && (
        <ol className="plan-list">
          {m.milestones.map((x) => (
            <li key={x.id}>
              <span className="ms-tag">{x.id}</span> {x.title}
            </li>
          ))}
        </ol>
      )}
      {m.milestone && (
        <p className="detail-text">
          <span className="ms-tag">{m.milestone.id}</span> {m.milestone.title}
          {m.milestone.comment && <span className="muted">{tr("：{comment}", { comment: m.milestone.comment })}</span>}
        </p>
      )}
      {m.kind === "report" && <p className="muted">{tr("报告全文在右侧「团队报告」。")}</p>}
      {m.text && <p className={`detail-text ${m.kind === "error" ? "trace-error" : ""}`}>{m.text}</p>}
    </>
  );
}

// ---- side panels ----

const msStatus: Record<string, string> = { pending: tr("未开始"), in_progress: tr("进行中"), done: tr("完成"), blocked: tr("受阻") };

function Milestones({ milestones, claimed, evidenced }: { milestones: core.Milestone[]; claimed: number; evidenced: number }) {
  const total = milestones.length;
  return (
    <section className="milestones" aria-label={tr("里程碑")}>
      <h2>{tr("里程碑")}</h2>
      <div className="bars">
        <Bar label={tr("声称完成")} value={claimed} total={total} kind="claimed" />
        <Bar label={tr("有证据")} value={evidenced} total={total} kind="evidenced" />
      </div>
      {claimed > evidenced && <p className="small muted">{tr("有 {p} 个里程碑被标记完成，但没有引用来源的笔记支撑。", { p: claimed - evidenced })}</p>}
      <ol>
        {milestones.map((m) => (
          <li key={m.id} className={`ms ms-${m.status} ${m.claimed && !m.evidenced ? "unbacked" : ""}`}>
            <span className="ms-tag">{m.id}</span>
            <span className="ms-title">{m.title}</span>
            <span className="ms-status">
              {msStatus[m.status] ?? m.status}
              {m.claimed && (m.evidenced ? tr("（有证据）") : tr("（无证据）"))}
            </span>
          </li>
        ))}
      </ol>
    </section>
  );
}

function Bar({ label, value, total, kind }: { label: string; value: number; total: number; kind: string }) {
  const pct = total ? Math.round((value / total) * 100) : 0;
  return (
    <div className={`bar bar-${kind}`}>
      <div className="bar-label">
        <span>{label}</span>
        <span className="num">
          {value}/{total}
        </span>
      </div>
      <div className="bar-track" role="progressbar" aria-valuenow={value} aria-valuemin={0} aria-valuemax={total} aria-label={label}>
        <div className="bar-fill" style={{ width: `${pct}%` }} />
      </div>
    </div>
  );
}

const confidenceLabel: Record<string, string> = { low: tr("低"), medium: tr("中"), high: tr("高") };

const criterionLabel: Record<string, string> = {
  met: tr("达到"),
  claimed: tr("声称达到，未证实"),
  unmet: tr("未达到"),
  unanswered: tr("报告没有回应"),
};

// The mission's acceptance criteria as the report answered them, after the
// platform checked the cited evidence.
function CriteriaList({ criteria }: { criteria: core.CriterionResult[] }) {
  const met = criteria.filter((c) => c.status === "met").length;
  return (
    <>
      <h3>
        {tr("验收标准")} <span className="muted small">{tr("平台核对：{met}/{length} 条有证据证明达到", { met, length: criteria.length })}</span>
      </h3>
      <ol className="criteria">
        {criteria.map((c, i) => (
          <li key={i}>
            <span className={`crit-status crit-${c.status}`}>{criterionLabel[c.status] ?? c.status}</span>
            <span>{c.text}</span>
            {c.note && <span className="muted small">{c.note}</span>}
            {(c.evidence ?? []).length > 0 && <span className="muted small">{tr("证据：")}{(c.evidence ?? []).join(tr("、"))}</span>}
            {(c.problems ?? []).map((p, j) => (
              <span key={j} className="crit-problem small">
                {p}
              </span>
            ))}
          </li>
        ))}
      </ol>
    </>
  );
}

function ReportPanel({ report, ctx }: { report: core.TeamReport; ctx: Ctx }) {
  return (
    <section className="answer" aria-label={tr("团队报告")}>
      <h2>
        {tr("团队报告")} <span className={`confidence c-${report.confidence}`}>{tr("置信度 {p}", { p: confidenceLabel[report.confidence] ?? report.confidence })}</span>
      </h2>
      <Markdown text={report.summary} ctx={ctx} />
      {(report.next_steps ?? []).length > 0 && (
        <>
          <h3>
            {tr("需要你决定")} <span className="muted small">{tr("团队权限以外的事，选项和代价由团队给出")}</span>
          </h3>
          <ul className="next-steps">
            {(report.next_steps ?? []).map((n, i) => (
              <li key={i}>
                {n.recommended && <span className="finding-basis basis-observed">{tr("推荐")}</span>}
                {n.option}
                {n.cost && <span className="muted small">{tr("代价：{cost}", { cost: n.cost })}</span>}
              </li>
            ))}
          </ul>
        </>
      )}
      {(report.criteria ?? []).length > 0 && <CriteriaList criteria={report.criteria ?? []} />}
      {(report.blockers ?? []).length > 0 && (
        <>
          <h3>
            {tr("队员报告过的阻碍")} <span className="muted small">{tr("平台记录，不是队长的转述")}</span>
          </h3>
          <ul>
            {(report.blockers ?? []).map((b, i) => (
              <li key={i}>
                <strong>{b.by}</strong>{tr("：{text}", { text: b.text })}
              </li>
            ))}
          </ul>
        </>
      )}
      {(report.unanswered_notes ?? []).length > 0 && (
        <>
          <h3>
            {tr("白板上没人回答的疑点")} <span className="muted small">{tr("平台记录")}</span>
          </h3>
          <ul>
            {(report.unanswered_notes ?? []).map((q, i) => (
              <li key={i}>{q}</li>
            ))}
          </ul>
        </>
      )}
      {report.findings.length > 0 && (
        <>
          <h3>{tr("主要发现")}</h3>
          <ul className="findings">
            {report.findings.map((f, i) => {
              const refs = [...(f.commands ?? []), ...(f.files ?? [])];
              const none = !(f.source_ids ?? []).length && !(f.note_refs ?? []).length && !refs.length;
              return (
                <li key={i}>
                  {f.basis && (
                    <span
                      className={`finding-basis basis-${f.basis}`}
                      title={f.basis === "observed" ? tr("在命令输出、文件或来源里直接看到的") : tr("从别的发现推出来的")}
                    >
                      {f.basis === "observed" ? tr("看到的") : tr("推断")}
                    </span>
                  )}
                  {f.negative && (
                    <span className="finding-basis basis-negative" title={tr("「没找到、做不到、不存在」这类结论")}>
                      {tr("否定结论")}
                    </span>
                  )}
                  {f.text}
                  <Cites ids={f.source_ids} ctx={ctx} />
                  {(f.note_refs ?? []).length > 0 && (
                    <span className="muted small" title={tr("依据的白板条目：命令、测试、文件检查等结果")}>
                      {tr("{p} 白板", { p: " " })} {(f.note_refs ?? []).join(tr("、"))}
                    </span>
                  )}
                  {refs.length > 0 && (
                    <span className="muted small" title={tr("依据的命令（平台回执里的编号）和 NAS 文件")}>
                      {" "}
                      {refs.join(tr("、"))}
                    </span>
                  )}
                  {none && <span className="muted small">{tr("（无来源）")}</span>}
                  {f.assumption && <span className="finding-detail muted small">{tr("假设：{assumption}", { assumption: f.assumption })}</span>}
                  {f.tried && <span className="finding-detail muted small">{tr("试过：{tried}", { tried: f.tried })}</span>}
                  {(f.problems ?? []).map((p, j) => (
                    <span key={j} className="finding-detail crit-problem small">
                      {tr("平台核对：{p}", { p })}
                    </span>
                  ))}
                </li>
              );
            })}
          </ul>
        </>
      )}
      {report.dissent.length > 0 && (
        <>
          <h3>{tr("分歧")}</h3>
          <ul>
            {report.dissent.map((d, i) => (
              <li key={i}>{d}</li>
            ))}
          </ul>
        </>
      )}
      {report.open_questions.length > 0 && (
        <>
          <h3>{tr("不确定 / 未能核实")}</h3>
          <ul>
            {report.open_questions.map((q, i) => (
              <li key={i}>{q}</li>
            ))}
          </ul>
        </>
      )}
    </section>
  );
}

function refsOf(ids: string[], ctx: Ctx): string {
  return ids.map((id) => ctx.noteOf(id)?.ref || "?").join(tr("、"));
}

function NotesPanel({ notes, ctx, missionID }: { notes: core.Note[]; ctx: Ctx; missionID?: string }) {
  return (
    <details className="notes-panel" open={notes.length > 0 && notes.length <= 8}>
      <summary>
        <h2>{tr("白板（{length}）", { length: notes.length })}</h2>
        {missionID && (
          <a href={`#/boards/${missionID}`} className="small" onClick={(e) => e.stopPropagation()}>
            {tr("打开白板")}
          </a>
        )}
      </summary>
      {notes.length === 0 ? (
        <p className="muted">{tr("队员贴到白板上的线索、推断和疑点会出现在这里。")}</p>
      ) : (
        <ul>
          {notes.map((n) => (
            <li key={n.id} className={n.status === "rejected" ? "rejected" : ""}>
              <div className="note-meta">
                <span className="note-ref">{n.ref}</span>
                <span className="tag tag-plain">{noteKindLabel[n.kind] ?? n.kind}</span>
                <AgentTag id={n.author} ctx={ctx} />
                {n.milestone_id && <span className="ms-tag">{n.milestone_id}</span>}
                {n.status !== "open" && <span className={`badge ${noteStatusBadge[n.status] ?? ""}`}>{noteStatusLabel[n.status] ?? n.status}</span>}
              </div>
              <p>
                {n.content}
                <Cites ids={n.source_ids} ctx={ctx} />
              </p>
            </li>
          ))}
        </ul>
      )}
    </details>
  );
}

// Renders Markdown (raw HTML is not rendered), turning [source:<id>]
// citations into numbered links to the source list.
export function Markdown({ text, ctx }: { text: string; ctx: Ctx }) {
  const md = text.replace(/\[source:([0-9a-z-]{4,})\]/gi, (_, id: string) => {
    const n = ctx.srcNum(id);
    return n ? `[[${n}]](#src-${id})` : "";
  });
  return (
    <div className="prose">
      <ReactMarkdown
        remarkPlugins={[remarkGfm]}
        components={{
          a: ({ href = "", children }) =>
            href.startsWith("#src-") ? (
              <a className="cite" href={href} onClick={(e) => scrollToSource(e, href.slice(5))}>
                {children}
              </a>
            ) : (
              <a href={href} target="_blank" rel="noreferrer noopener">
                {children}
              </a>
            ),
        }}
      >
        {md}
      </ReactMarkdown>
    </div>
  );
}


// describeTools summarises the tool configuration a run started with.
function describeTools(t: core.ToolSnapshot): string {
  const s = t.settings;
  const parts: string[] = [];
  if (s.search_enabled) parts.push(tr("搜索 {p}（每次 {search_max_results} 条）", { p: t.backend?.name ?? s.search_backend, search_max_results: s.search_max_results }));
  if (s.fetch_enabled) parts.push(tr("读取网页（最多 {fetch_max_chars} 字）", { fetch_max_chars: s.fetch_max_chars }));
  if (parts.length === 0) parts.push(tr("无（未开启搜索和读取网页）"));
  if (s.max_calls_per_run > 0) parts.push(tr("最多调用 {max_calls_per_run} 次", { max_calls_per_run: s.max_calls_per_run }));
  if (t.sandbox_runtime) {
    const how = t.sandbox_runtime === "runsc" ? "gVisor" : tr("标准容器");
    parts.push(tr("沙箱（{how}）", { how }));
  }
  if (t.remote?.length) parts.push(tr("远程电脑：{list}", { list: t.remote.map((r) => r.name).join(tr("、")) }));
  if (s.allowed_domains?.length) parts.push(tr("仅限 {list}", { list: s.allowed_domains.join(tr("、")) }));
  if (s.blocked_domains?.length) parts.push(tr("屏蔽 {length} 个网站", { length: s.blocked_domains.length }));
  if (s.blocked_search_terms?.length) parts.push(tr("屏蔽 {length} 个搜索词", { length: s.blocked_search_terms.length }));
  return parts.join(" · ");
}

/** The full task as dispatched, folded to a few lines when long. */
export function TaskText({ text }: { text: string }) {
  const [open, setOpen] = useState(false);
  const long = text.length > 160 || text.split("\n").length > 3;
  return (
    <div className={`task-text ${long && !open ? "folded" : ""}`}>
      <span className="task-text-label">{tr("任务说明")}</span>
      <p>{text}</p>
      {long && (
        <button className="link small" onClick={() => setOpen(!open)} aria-expanded={open}>
          {open ? tr("收起") : tr("展开全文")}
        </button>
      )}
    </div>
  );
}

/** Give a member's seat to another model: a running task restarts with the
 * newcomer; an ended run carries on with it. */
function ReplaceMember({ runID, members, running, onDone }: { runID: string; members: core.AgentConfig[]; running: boolean; onDone: () => void }) {
  const [open, setOpen] = useState(false);
  const [endpoints, setEndpoints] = useState<api.EndpointInfo[]>([]);
  const [member, setMember] = useState(members[0]?.name ?? "");
  const [choice, setChoice] = useState("");
  const [reason, setReason] = useState("");
  const [alsoTeam, setAlsoTeam] = useState(true);
  const [busy, setBusy] = useState(false);
  const [msg, setMsg] = useState<{ ok: boolean; text: string } | null>(null);
  useEffect(() => {
    if (open && endpoints.length === 0) listEndpoints().then(setEndpoints).catch(() => undefined);
  }, [open, endpoints.length]);
  const cur = members.find((m) => m.name === member);
  const submit = async () => {
    const [endpoint, model] = choice.split("\u0000");
    if (!member || !model) return;
    setBusy(true);
    setMsg(null);
    try {
      const r = await replaceMember(runID, { member, endpoint, model, reason: reason.trim(), also_team: alsoTeam });
      setMsg({
        ok: true,
        text: tr("已把「{member}」从 {from} 换成 {to}。", { member: r.member, from: r.from.model, to: r.to.model }) + (r.live ? tr("它手上的任务由新模型重做。") : tr("团队带着新成员接着做了。")) + (r.team_updated ? tr("团队以后也用这个模型。") : ""),
      });
      setReason("");
      onDone();
    } catch (e) {
      setMsg({ ok: false, text: (e as Error).message });
    } finally {
      setBusy(false);
    }
  };
  return (
    <details className="replace-member" open={open} onToggle={(e) => setOpen((e.currentTarget as HTMLDetailsElement).open)}>
      <summary className="link small">{tr("换人")}</summary>
      <form
        onSubmit={(e) => {
          e.preventDefault();
          submit();
        }}
      >
        <select value={member} onChange={(e) => setMember(e.target.value)} aria-label={tr("要换的队员")}>
          {members.map((m) => (
            <option key={m.name} value={m.name}>
              {tr("{name}（{model}）", { name: m.name, model: m.model })}
            </option>
          ))}
        </select>
        <select value={choice} onChange={(e) => setChoice(e.target.value)} aria-label={tr("新模型")}>
          <option value="">{tr("选择新模型…")}</option>
          {endpoints
            .filter((ep) => ep.available && ep.protocol !== "mock")
            .map((ep) => (
              <optgroup key={ep.id} label={ep.name}>
                {ep.models.map((m) => (
                  <option key={m.id} value={`${ep.id}\u0000${m.id}`} disabled={cur?.endpoint === ep.id && cur?.model === m.id}>
                    {m.id}
                  </option>
                ))}
              </optgroup>
            ))}
        </select>
        <input type="text" value={reason} onChange={(e) => setReason(e.target.value)} placeholder={tr("为什么换（会告诉新成员和队长）")} aria-label={tr("换人原因")} maxLength={500} />
        <label className="small">
          <input type="checkbox" checked={alsoTeam} onChange={(e) => setAlsoTeam(e.target.checked)} /> {tr("团队以后也用这个模型")}
        </label>
        <button type="submit" className="primary" disabled={busy || !choice}>
          {busy ? tr("正在换…") : tr("换人")}
        </button>
        <span className="muted small">
          {tr("新模型带着交接材料上岗：岗位职责、前任的汇报和写过的文件、换人原因，不继承前任的记忆；文件、白板、里程碑都还在。")}
          {running ? tr("执行进行中：这名队员手上的任务会由新模型重做。") : tr("执行已结束：换完团队会接着做。")}
        </span>
        {msg && <p className={`${msg.ok ? "form-ok" : "form-error"} small`}>{msg.text}</p>}
      </form>
    </details>
  );
}

// ProgressCard is "上次做到哪": the snapshot the platform assembled when a run
// was cut off (out of turns, out of time, cancelled, broken or paused). It is
// built from the run's own event log by rules, so it is there the moment the
// run stops and costs nothing. A run that succeeded has its report instead.
function ProgressCard({ p }: { p: core.ProgressSnapshot }) {
  const rows: { label: string; items: string[] }[] = [
    { label: tr("已完成"), items: p.done },
    { label: tr("中断时正在做"), items: p.in_progress },
    { label: tr("卡在"), items: p.blocked },
    { label: tr("下一步建议"), items: p.next_steps },
    { label: tr("产出/修改的文件"), items: p.artifacts },
  ];
  return (
    <details className="progress-card">
      <summary>
        <h2>{tr("上次做到哪")}</h2>
        <span className="muted small">
          {tr("{p} · 已运行 {turns_used} 回合 · 中断于 {ago}", { p: statusLabel[p.status] ?? p.status, turns_used: p.turns_used, ago: ago(p.interrupted_at) })}
        </span>
      </summary>
      {p.summary && <p className="muted small">{p.summary}</p>}
      <dl>
        {rows
          .filter((r) => r.items.length > 0)
          .map((r) => (
            <div key={r.label} style={{ display: "contents" }}>
              <dt>{r.label}</dt>
              <dd>
                <ul>
                  {r.items.map((it, i) => (
                    <li key={i}>{it}</li>
                  ))}
                </ul>
              </dd>
            </div>
          ))}
      </dl>
      {!p.assembled && (
        <p className="muted small">{tr("这次执行没有留下工具调用记录，快照只到状态和错误为止；继续时请按现有文件核对进度。")}</p>
      )}
    </details>
  );
}
