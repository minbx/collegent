import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import {
  cancelReply,
  createConversation,
  currentConversation,
  deleteConversation,
  getCommander,
  listConversations,
  listEndpoints,
  resolveApproval,
  sendMessage,
  setCommander,
  updateConversation,
} from "./api";
import { go } from "./App";
import type * as api from "./gen/api";
import type * as auth from "./gen/auth";
import type * as core from "./gen/core";
import { AttachmentChip, Composer, EffortPicker, ModelPicker, type ModelRef } from "./Composer";
import { QueueStrip } from "./QueueStrip";
import { clearDraft, draftKey } from "./draft";
import { attachmentDraftKey, clearAttachmentDraft } from "./draftAttachments";
import { ago, can, parseJSON, tokens, usd } from "./format";
import { LiveDots, Markdown, QUIET_WARN, Tool, fmtSecs, useElapsed, type Ctx } from "./RunView";
import type { Item, TraceState, TurnView } from "./trace";
import { useRunTrace } from "./useRunTrace";
import { SharedFilesCard } from "./RunFiles";
import { ContextMenu, Crumbs, Icon, useContextMenu } from "./ui";
import { useProject } from "./project";
import { tr } from "./i18n";

const examples = [
  tr("建一个三人团队，队长和队员都用 glm-5.3-flash"),
  tr("派红队完成任务：整理 2026 年固态电池量产的进展和瓶颈"),
  tr("让红队和蓝队分工：一队写方案，另一队挑错"),
  tr("现在有哪些任务在进行？"),
];

export function ChatPage({ user, selected }: { user: auth.User; selected?: string }) {
  const [convs, setConvs] = useState<core.Conversation[] | null>(null); // null until loaded
  const [commander, setCommanderState] = useState<api.CommanderStatus | null>(null);
  const [endpoints, setEndpoints] = useState<api.EndpointInfo[]>([]);
  // The history panel stays as the user left it (open by default on wide screens).
  // On a phone it is a drawer over the conversation, so it always starts closed.
  const [showHistory, setShowHistoryState] = useState(() => {
    if (window.innerWidth <= 860) return false;
    try {
      const v = localStorage.getItem("chat.history");
      if (v !== null) return v === "1";
    } catch {
      /* storage unavailable */
    }
    return window.innerWidth > 900;
  });
  const setShowHistory = (v: boolean) => {
    setShowHistoryState(v);
    if (window.innerWidth <= 860) return; // 手机上的抽屉开合不记
    try {
      localStorage.setItem("chat.history", v ? "1" : "0");
    } catch {
      /* storage unavailable */
    }
  };
  const narrow = () => window.innerWidth <= 860;
  // 手机上的抽屉：Esc 收起
  useEffect(() => {
    if (!showHistory || !narrow()) return;
    const esc = (e: KeyboardEvent) => e.key === "Escape" && setShowHistoryState(false);
    document.addEventListener("keydown", esc);
    return () => document.removeEventListener("keydown", esc);
  }, [showHistory]);
  const ctx = useContextMenu<core.Conversation>();
  const [renamingID, setRenamingID] = useState<string | null>(null);
  const [error, setError] = useState("");

  const { current: project, name: projectName } = useProject();
  const loadConvs = useCallback(() => {
    listConversations(project)
      .then(setConvs)
      .catch(() => undefined);
  }, [project]);

  // Switching projects opens that project's latest conversation.
  const lastProject = useRef(project);
  useEffect(() => {
    if (lastProject.current !== project) {
      lastProject.current = project;
      location.replace("#/");
    }
  }, [project]);

  useEffect(() => {
    getCommander()
      .then(setCommanderState)
      .catch((e: Error) => setError(e.message));
    listEndpoints()
      .then(setEndpoints)
      .catch(() => undefined);
    loadConvs();
  }, [loadConvs]);

  // Open straight into the latest conversation.
  useEffect(() => {
    if (selected) return;
    currentConversation(project)
      .then((c) => location.replace(`#/chat/${c.id}`))
      .catch((e: Error) => setError(e.message));
  }, [selected, project]);

  const newTopic = async () => {
    try {
      const c = await createConversation({ title: "", project_id: project });
      setConvs((cs) => [c, ...(cs ?? [])]);
      go(`/chat/${c.id}`);
      if (narrow()) setShowHistory(false);
    } catch (e) {
      setError((e as Error).message);
    }
  };


  const removeConv = async (c: core.Conversation) => {
    if (!confirm(tr("删除话题「{title}」的对话记录？派出的任务和创建的团队都会保留。", { title: c.title || tr("新话题") }))) return;
    try {
      await deleteConversation(c.id);
    } catch (e) {
      setError((e as Error).message);
      return;
    }
    clearDraft(draftKey(c.id));
    clearAttachmentDraft(attachmentDraftKey(c.id));
    const rest = (convs ?? []).filter((x) => x.id !== c.id);
    setConvs(rest);
    if (c.id === selected) location.replace(rest.length ? `#/chat/${rest[0].id}` : "#/");
  };

  const renameConv = async (c: core.Conversation, title: string) => {
    setRenamingID(null);
    if (title.trim() === c.title) return;
    try {
      await updateConversation(c.id, { title: title.trim() });
      loadConvs();
    } catch (e) {
      setError((e as Error).message);
    }
  };

  // In the conversation's title bar: the history toggle before the title,
  // a new topic after the rename button.
  const historyToggle = (
    <button
      className="icon-btn panel-toggle"
      onClick={() => setShowHistory(!showHistory)}
      aria-expanded={showHistory}
      aria-controls="chat-history"
      aria-label={showHistory ? tr("收起历史对话") : tr("展开历史对话")}
      title={showHistory ? tr("收起历史对话") : tr("展开历史对话（{p}）", { p: convs?.length ?? 0 })}
    >
      <Icon name="sidebar" size={18} />
    </button>
  );
  const newTopicButton = (
    <button className="icon-btn title-new" onClick={newTopic} aria-label={tr("新话题")} title={tr("新话题")}>
      <Icon name="newChat" size={16} />
    </button>
  );

  return (
    <section className="chat-page">
      <Crumbs items={[{ label: tr("主智能体") }]} />
      {error && <p className="form-error">{error}</p>}
      <div className={`chat-body ${showHistory ? "with-history" : ""}`}>
        {showHistory && (
          <button type="button" className="chat-scrim" aria-label={tr("收起历史对话")} tabIndex={-1} onClick={() => setShowHistory(false)} />
        )}
        {showHistory && (
          <nav className="chat-list" id="chat-history" aria-label={tr("历史对话")}>
            <div className="chat-list-head">
              <button className="new-topic" onClick={newTopic}>
                <Icon name="newChat" size={17} />
                {tr("新话题")}
              </button>
              <button type="button" className="icon-btn chat-list-close" onClick={() => setShowHistory(false)} aria-label={tr("收起历史对话")} title={tr("收起")}>
                <Icon name="close" size={16} />
              </button>
            </div>
            <ul className="pick-list">
              {convs === null && <ListSkeleton />}
              {(convs ?? []).map((c) =>
                renamingID === c.id ? (
                  <li key={c.id}>
                    <input
                      className="conv-rename"
                      autoFocus
                      defaultValue={c.title}
                      maxLength={80}
                      aria-label={tr("话题标题")}
                      onBlur={(e) => renameConv(c, e.target.value)}
                      onKeyDown={(e) => {
                        if (e.key === "Enter") e.currentTarget.blur();
                        if (e.key === "Escape") setRenamingID(null);
                      }}
                    />
                  </li>
                ) : (
                  <li key={c.id} className="conv-item">
                    <a
                      href={`#/chat/${c.id}`}
                      className={`${c.id === selected ? "active" : ""} ${ctx.menu?.item.id === c.id ? "menu-open" : ""}`}
                      onClick={() => narrow() && setShowHistory(false)}
                      onContextMenu={(e) => ctx.open(e, c)}
                      title={tr("右键可以重命名或删除")}
                    >
                      <span className="run-prompt">{c.title || tr("新话题")}</span>
                      <span className="muted small">
                        {!project && `${projectName(c.project_id)} · `}
                        {ago(c.updated_at)}
                      </span>
                    </a>
                    {/* 手机上没有右键：用这个按钮打开同一个菜单 */}
                    <button
                      type="button"
                      className="conv-more"
                      aria-label={tr("「{title}」的更多操作", { title: c.title || tr("新话题") })}
                      title={tr("重命名或删除")}
                      onClick={(e) => {
                        const r = e.currentTarget.getBoundingClientRect();
                        ctx.open({ preventDefault: () => undefined, clientX: r.right - 180, clientY: r.bottom + 4 } as unknown as Parameters<typeof ctx.open>[0], c);
                      }}
                    >
                      <Icon name="more" size={16} />
                    </button>
                  </li>
                ),
              )}
            </ul>
          </nav>
        )}
        {selected ? (
          <Conversation
            key={selected}
            convID={selected}
            conv={convs?.find((c) => c.id === selected)}
            endpoints={endpoints}
            defaultModel={commander?.configured ? { endpoint: commander.endpoint, model: commander.model } : null}
            admin={can(user, "admin")}
            onDefaultChanged={setCommanderState}
            onActivity={loadConvs}
            lead={historyToggle}
            trail={newTopicButton}
          />
        ) : (
          <div className="chat-pane" aria-busy="true">
            <div className="chat-title">
              {historyToggle}
              <span className="skel skel-title" />
            </div>
            <div className="chat-scroll">
              <ChatSkeleton />
            </div>
            <div className="composer-wrap">
              <div className="composer-box skel-composer" />
            </div>
            <div className="chat-foot">
              <span className="muted small">&nbsp;</span>
            </div>
          </div>
        )}
      </div>
      <ContextMenu
        at={ctx.menu}
        onClose={ctx.close}
        items={
          ctx.menu
            ? [
                { label: tr("重命名"), icon: "edit", onSelect: () => setRenamingID(ctx.menu!.item.id) },
                { label: tr("删除"), icon: "trash", danger: true, onSelect: () => removeConv(ctx.menu!.item) },
              ]
            : []
        }
      />
    </section>
  );
}

/** Placeholder messages while a conversation's history loads. */
function ChatSkeleton() {
  return (
    <div className="chat-skeleton" aria-label={tr("正在载入对话")} role="status">
      <span className="skel skel-user" style={{ width: "min(18rem, 60%)" }} />
      <div className="skel-reply">
        <span className="skel skel-line" style={{ width: "92%" }} />
        <span className="skel skel-line" style={{ width: "84%" }} />
        <span className="skel skel-line" style={{ width: "56%" }} />
      </div>
      <span className="skel skel-user" style={{ width: "min(12rem, 45%)" }} />
      <div className="skel-reply">
        <span className="skel skel-line" style={{ width: "88%" }} />
        <span className="skel skel-line" style={{ width: "40%" }} />
      </div>
    </div>
  );
}

function ListSkeleton() {
  return (
    <>
      {[72, 55, 64, 48].map((w, i) => (
        <li key={i} className="skel-row" aria-hidden="true">
          <span className="skel skel-line" style={{ width: `${w}%` }} />
          <span className="skel skel-line skel-small" />
        </li>
      ))}
    </>
  );
}

function Conversation({
  convID,
  conv,
  endpoints,
  defaultModel,
  admin,
  onDefaultChanged,
  onActivity,
  lead,
  trail,
}: {
  convID: string;
  conv?: core.Conversation;
  endpoints: api.EndpointInfo[];
  defaultModel: ModelRef | null;
  admin: boolean;
  onDefaultChanged: (s: api.CommanderStatus) => void;
  onActivity: () => void;
  lead: React.ReactNode;
  trail: React.ReactNode;
}) {
  const { trace, link, synced, more, loadingOlder, loadOlder } = useRunTrace(convID, "conversation");
  const [sending, setSending] = useState(false);
  // The model this conversation runs on: its own choice, else the default.
  const [picked, setPicked] = useState<ModelRef | null>(null);
  const model: ModelRef | null = picked ?? (conv?.endpoint && conv.model ? { endpoint: conv.endpoint, model: conv.model } : defaultModel);
  const modelEp = endpoints.find((e) => e.id === model?.endpoint);
  const ready = !!model && (endpoints.length === 0 || !!modelEp?.available);
  const modelInfo = modelEp?.models.find((m) => m.id === model?.model);
  const vision = !!modelInfo?.vision;
  // The conversation's thinking level: its own choice, '' = the model's.
  const [effort, setEffort] = useState<string | null>(null);
  const effortNow = effort ?? conv?.effort ?? "";
  const effortLevels = modelInfo?.effort_levels ?? modelEp?.effort_levels ?? [];
  const [error, setError] = useState("");
  const scroller = useRef<HTMLDivElement>(null);
  const input = useRef<HTMLTextAreaElement>(null);
  const stick = useRef(true);
  // After a send is accepted, stay busy until the message shows up in the
  // event stream; otherwise there is a gap where the composer looks idle.
  const userCount = trace.items.filter((i) => i.kind === "user").length;
  const [awaitingEcho, setAwaitingEcho] = useState<number | null>(null);
  useEffect(() => {
    if (awaitingEcho !== null && userCount > awaitingEcho) setAwaitingEcho(null);
  }, [userCount, awaitingEcho]);
  // 排队中的消息要等轮到它才写进记录；万一被删掉了就永远不会回显，
  // 这里的兜底避免输入框一直卡在「发送中」。
  useEffect(() => {
    if (awaitingEcho === null) return;
    const t = window.setTimeout(() => setAwaitingEcho(null), 4000);
    return () => window.clearTimeout(t);
  }, [awaitingEcho]);
  const busy = trace.replying || sending || awaitingEcho !== null;

  const sources = useMemo(() => {
    const out: { id: string; n: number; title: string; url: string }[] = [];
    for (const it of trace.items) {
      if (it.kind !== "turn") continue;
      for (const tool of trace.turns[it.key]?.tools ?? []) {
        if (tool.name !== "web_fetch" || !tool.result || tool.result.is_error) continue;
        const f = parseJSON<{ source_id: string; title: string; url: string }>(tool.result.content);
        if (f && !out.some((s) => s.id === f.source_id)) out.push({ id: f.source_id, n: out.length + 1, title: f.title, url: f.url });
      }
    }
    return out;
  }, [trace.items, trace.turns]);

  const ctx: Ctx = {
    trace,
    sources,
    srcNum: (id) => sources.find((s) => s.id === id)?.n,
    agentName: (id) => trace.agents[id]?.name ?? id,
    agentClass: () => "ag ag-0",
    noteOf: (id) => trace.notes.find((n) => n.id === id),
  };

  // Older messages put in front keep what is on screen where it was.
  const firstItem = trace.items[0];
  const firstKey = firstItem ? (firstItem.kind === "turn" ? firstItem.key : `${firstItem.kind}-${firstItem.id}`) : "";
  const prevFirst = useRef("");
  const prevHeight = useRef(0);
  useLayoutEffect(() => {
    const el = scroller.current;
    if (!el) return;
    if (stick.current) el.scrollTop = el.scrollHeight;
    else if (prevFirst.current && firstKey !== prevFirst.current) el.scrollTop += el.scrollHeight - prevHeight.current;
    prevFirst.current = firstKey;
    prevHeight.current = el.scrollHeight;
  });

  // Scrolling near the top fetches the exchanges before.
  const sentinel = useRef<HTMLDivElement>(null);
  useEffect(() => {
    const el = sentinel.current;
    if (!el || !synced || !more || loadingOlder) return;
    const io = new IntersectionObserver((es) => es.some((e) => e.isIntersecting) && loadOlder(), { root: scroller.current, rootMargin: "600px 0px 0px 0px" });
    io.observe(el);
    return () => io.disconnect();
  }, [synced, more, loadingOlder, loadOlder]);

  useEffect(() => input.current?.focus(), [convID, ready]);

  const prevReplying = useRef(trace.replying);
  useEffect(() => {
    if (prevReplying.current && !trace.replying) onActivity();
    prevReplying.current = trace.replying;
  }, [trace.replying, onActivity]);

  const send = async (t: string, attachments: string[]): Promise<boolean> => {
    // 回复中也能发：平台会把它排队，等这一轮结束再交给主智能体。
    setSending(true);
    setError("");
    stick.current = true;
    try {
      const before = userCount;
      await sendMessage(convID, t, attachments);
      setAwaitingEcho(before);
      onActivity();
      return true;
    } catch (e) {
      setError((e as Error).message);
      return false;
    } finally {
      setSending(false);
    }
  };

  const pickModel = async (m: ModelRef) => {
    setError("");
    try {
      const c = await updateConversation(convID, { endpoint: m.endpoint, model: m.model });
      setPicked(m);
      // A level the new model does not take is dropped by the server.
      setEffort(c.effort);
      onActivity();
    } catch (e) {
      setError((e as Error).message);
    }
  };
  const pickEffort = async (e: string) => {
    setError("");
    try {
      setEffort((await updateConversation(convID, { effort: e })).effort);
    } catch (err) {
      setError((err as Error).message);
    }
  };
  const setDefault = async (m: ModelRef) => {
    try {
      onDefaultChanged(await setCommander({ endpoint: m.endpoint, model: m.model }));
    } catch (e) {
      setError((e as Error).message);
    }
  };

  const [fill, setFill] = useState<{ text: string; n: number } | null>(null);

  // A new title from the model refreshes the list.
  const lastTitle = useRef(trace.title);
  useEffect(() => {
    if (trace.title !== lastTitle.current) onActivity();
    lastTitle.current = trace.title;
  }, [trace.title, onActivity]);

  const [renaming, setRenaming] = useState<string | null>(null);
  const rename = async () => {
    if (renaming === null) return;
    try {
      await updateConversation(convID, { title: renaming.trim() });
      setRenaming(null);
      onActivity();
    } catch (e) {
      setError((e as Error).message);
    }
  };

  const turns = Object.values(trace.turns);
  // Titling is billed to the conversation too.
  const cost = turns.reduce((a, t) => a + (t.completed?.cost_usd ?? 0), trace.titleCost);
  const usage = turns.reduce(
    (u, t) => {
      const x = t.completed?.usage;
      if (x) {
        u.input_tokens += x.input_tokens;
        u.output_tokens += x.output_tokens;
        u.cache_read_tokens += x.cache_read_tokens;
        u.cache_write_tokens += x.cache_write_tokens;
      }
      return u;
    },
    { ...trace.titleUsage } as core.Usage,
  );
  // Until the history has arrived the conversation is neither empty nor
  // shown: an existing one would otherwise flash the welcome screen.
  const empty = synced && trace.items.length === 0;
  const title = conv?.title || trace.title || "";
  // A conversation the list says has never had a message skips the placeholder.
  const loading = !synced && !(conv && !conv.title_source);

  return (
    <div className="chat-pane" aria-busy={!synced}>
      <div className="chat-title">
          {lead}
          {renaming === null ? (
            <>
              {!synced && !title ? (
                loading ? <span className="skel skel-title" /> : <h2 className="muted">{tr("新话题")}</h2>
              ) : empty && !title ? (
                <h2 className="muted">{tr("新话题")}</h2>
              ) : (
                <>
                  <h2 title={title}>{title || tr("新话题")}</h2>
                  <button
                    className="icon-btn title-edit"
                    onClick={() => setRenaming(title)}
                    aria-label={tr("重命名")}
                    title={tr("重命名（标题只在第一次回复后自动起一次；清空则让模型按目前的对话重新起）")}
                  >
                    <Icon name="edit" size={16} />
                  </button>
                </>
              )}
              {trail}
            </>
          ) : (
            <form
              className="chat-rename"
              onSubmit={(e) => {
                e.preventDefault();
                rename();
              }}
            >
              <input
                autoFocus
                value={renaming}
                maxLength={80}
                onChange={(e) => setRenaming(e.target.value)}
                onKeyDown={(e) => e.key === "Escape" && setRenaming(null)}
                placeholder={tr("留空则由模型根据对话内容命名")}
                aria-label={tr("话题标题")}
              />
              <button type="submit" className="primary small">
                {tr("保存")}
              </button>
              <button type="button" className="link small" onClick={() => setRenaming(null)}>
                {tr("取消")}
              </button>
            </form>
          )}
        </div>
      <div
        className="chat-scroll"
        ref={scroller}
        onScroll={(e) => {
          const el = e.currentTarget;
          stick.current = el.scrollHeight - el.scrollTop - el.clientHeight < 80;
        }}
      >
        {loading && trace.items.length === 0 && <ChatSkeleton />}
        {synced && more && (
          <div className="chat-older" ref={sentinel}>
            {loadingOlder ? (
              <span className="muted small">
                <LiveDots />
                {tr("正在加载更早的消息")}
              </span>
            ) : (
              <button type="button" className="link small" onClick={loadOlder}>
                {tr("加载更早的消息")}
              </button>
            )}
          </div>
        )}
        {empty && (
          <div className="chat-intro">
            <p>{tr("直接告诉主智能体你要做什么，它会替你操作平台：建团队、给团队派任务、让几个团队竞赛、协作或分工、查进度、停止任务，或者直接回答问题。")}</p>
            <p className="muted small">{tr("你明确说的事它直接去做；它自己想到的、或者要删除东西时，会先问你。")}</p>
            <ul className="examples">
              {examples.map((x) => (
                <li key={x}>
                  <button className="example" onClick={() => setFill({ text: x, n: (fill?.n ?? 0) + 1 })}>
                    {x}
                  </button>
                </li>
              ))}
            </ul>
          </div>
        )}
        {trace.items.map((it) => (
          <ChatItem key={it.kind === "turn" ? it.key : `${it.kind}-${it.id}`} item={it} ctx={ctx} trace={trace} convID={convID} />
        ))}
        {busy && !turns.some((t) => t.streaming) && (
          <p className="turn-status chat-thinking">
            <LiveDots />
            {tr("主智能体正在处理")}
          </p>
        )}
      </div>

      <div className="composer-wrap">
        <QueueStrip convID={convID} busy={busy} onWithdraw={(text) => setFill((f) => ({ text, n: (f?.n ?? 0) + 1 }))} />
        <Composer
          key={convID}
          convID={convID}
          ready={ready}
          busy={busy}
          vision={vision}
          fill={fill}
          inputRef={input}
          placeholder={!model ? tr("先在下面选择主智能体使用的模型") : !ready ? tr("这个模型的端点没有设置 Key，请换一个模型") : busy ? tr("主智能体正在处理…") : tr("告诉主智能体要做什么，可以附上文件或图片")}
          onSend={send}
          onCancel={() => cancelReply(convID).catch(() => undefined)}
          picker={
            <>
              <ModelPicker endpoints={endpoints} value={model} defaultModel={defaultModel} admin={admin} disabled={busy} onPick={pickModel} onSetDefault={setDefault} />
              <EffortPicker levels={effortLevels} value={effortNow} modelDefault={modelInfo?.effort ?? ""} onPick={pickEffort} />
            </>
          }
        />
      </div>
      <div className="chat-foot">
        {error ? (
          <span className="form-error" role="alert">
            {error}
          </span>
        ) : (
          <span className="muted small">
            {/* Until the whole history is loaded, the totals come from the list. */}
            {tr("本话题 {tokens} token ｜ {usd}", { tokens: tokens((synced && !more) || !conv ? usage : conv.usage), usd: usd((synced && !more) || !conv ? cost : conv.cost_usd) })}
            {link === "retrying" && tr(" ｜ 重新连接中")}
          </span>
        )}
      </div>
    </div>
  );
}

// The problems a platform notice reports, by the fixed wording the platform
// writes (internal/orchestrator/notify.go and acceptance.go).
function noticeProblems(text: string): string[] {
  const out: string[] = [];
  // One numbered line per criterion: "1. <criterion>：<label>".
  const notMet = (text.match(/^\s*\d+\. .*：(未达到|声称达到，未证实|报告没有回应)/gm) ?? []).length;
  if (notMet > 0) out.push(tr("验收有 {notMet} 条没有证实达到", { notMet }));
  if (/：失败|没有完成（|模型拒绝执行/.test(text)) out.push(tr("有团队没正常结束"));
  if (/队长没收到/.test(text)) out.push(tr("有调整要求没送到队长"));
  if (/现在已暂停，等你确认后再继续/.test(text)) out.push(tr("有任务等你确认后继续"));
  // "发现 6 条：看到的 4，推断的 2；2 条核对出问题（平台核对）"
  const unchecked = [...text.matchAll(/；(\d+) 条核对出问题（平台核对）/g)].reduce((n, m) => n + Number(m[1]), 0);
  if (unchecked > 0) out.push(tr("有 {unchecked} 条发现核对出问题", { unchecked }));
  const decide = [...text.matchAll(/需要你决定 (\d+) 件事/g)].reduce((n, m) => n + Number(m[1]), 0);
  if (decide > 0) out.push(tr("有 {decide} 件事要你决定", { decide }));
  return out;
}

function ChatItem({ item, ctx, trace, convID }: { item: Item; ctx: Ctx; trace: TraceState; convID: string }) {
  switch (item.kind) {
    case "user":
      if (item.notice) {
        // A platform notice: show what happened, not the instructions for the model.
        const shown = item.text.split("\n\n")[0].replace(/^【平台通知】/, "");
        // A notice that carries a problem must look like one: an unmet or
        // unproven criterion, a run that failed or ran out, a steer the
        // leader never got. Otherwise it reads as "all done" at a glance.
        const problems = noticeProblems(shown);
        return (
          <div className={`msg-notice${problems.length > 0 ? " is-warn" : ""}`} role="status">
            <span className="msg-notice-label">{tr("平台通知")}</span>
            <div className="msg-notice-body">
              {problems.length > 0 && (
                <div className="msg-notice-flags">
                  {problems.map((p) => (
                    <span key={p} className="badge badge-warning">
                      {p}
                    </span>
                  ))}
                </div>
              )}
              <p>{shown}</p>
            </div>
          </div>
        );
      }
      return (
        <div className="msg msg-user">
          {item.attachments.length > 0 && (
            <div className="msg-atts">
              {item.attachments.map((a) => (
                <AttachmentChip key={a.id} a={a} />
              ))}
            </div>
          )}
          <p>{item.text}</p>
        </div>
      );
    case "turn": {
      const t = trace.turns[item.key];
      return t ? <AssistantTurn turn={t} ctx={ctx} /> : null;
    }
    case "approval":
      return <ApprovalCard view={trace.approvals[item.approvalId]} convID={convID} />;
    case "turn_end":
      return <p className="msg-note form-error small">{item.error}</p>;
    case "error":
      return <p className="msg-note form-error small">{tr("出错：{message}", { message: item.message })}</p>;
    default:
      return null;
  }
}

function AssistantTurn({ turn, ctx }: { turn: TurnView; ctx: Ctx }) {
  const live = turn.streaming;
  const elapsed = useElapsed(turn.startedAt, live);
  const quiet = useElapsed(turn.lastAt, live);
  const thinkingNow = live && !turn.text;
  const doneSecs = turn.completed?.duration_ms ? Math.round(turn.completed.duration_ms / 1000) : undefined;
  return (
    <div className={`msg msg-assistant ${turn.streaming ? "is-streaming" : ""}`}>
      {turn.thinking ? (
        // 思考过程默认收起，正在思考时标题上照样显示用时；想看再点开
        <details className="thinking">
          <summary>
            {thinkingNow ? (
              <span className="turn-status inline">
                <LiveDots />
                {tr("正在思考 · {fmtSecs}", { fmtSecs: fmtSecs(elapsed) })}
              </span>
            ) : doneSecs !== undefined ? (
              tr("思考（本轮用时 {fmtSecs}）", { fmtSecs: fmtSecs(doneSecs) })
            ) : (
              tr("思考")
            )}
          </summary>
          <p>{turn.thinking}</p>
        </details>
      ) : (
        thinkingNow && (
          <p className="turn-status">
            <LiveDots />
            {elapsed < 3 ? tr("正在请求模型") : tr("等待模型输出")} · {fmtSecs(elapsed)}
          </p>
        )
      )}
      {live && quiet >= QUIET_WARN && (
        <p className="turn-stall" role="status">
          {tr("已经 {fmtSecs}没有新的输出。模型可能在长时间思考（有的模型不显示思考过程），也可能卡住了；可以继续等，或点「停止」后重试。", { fmtSecs: fmtSecs(quiet) })}
        </p>
      )}
      {turn.text && <Markdown text={turn.text} ctx={ctx} />}
      {turn.tools.map((t) => (
        <Tool key={t.callId} tool={t} ctx={ctx} />
      ))}
      {turn.tools.map((t) =>
        t.name === "share_files" && t.result && !t.result.is_error ? <SharedFilesCard key={`f-${t.callId}`} content={t.result.content} /> : null,
      )}
      {turn.completed?.stop === "max_tokens" && <p className="small form-error">{tr("输出达到长度上限，被截断。")}</p>}
    </div>
  );
}

function ApprovalCard({ view, convID }: { view?: { request: core.ApprovalRequestedPayload; resolution?: core.ApprovalResolvedPayload }; convID: string }) {
  const [comment, setComment] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  if (!view) return null;
  const { request: req, resolution: res } = view;
  const title = req.title || (req.team_name ? tr("派出团队「{team_name}」", { team_name: req.team_name }) : req.action);
  const detail = req.detail || req.prompt;
  const runs = res?.run_ids?.length ? res.run_ids : res?.run_id ? [res.run_id] : [];
  const deleting = req.action === "delete_team";

  const decide = async (approve: boolean) => {
    setBusy(true);
    setError("");
    try {
      await resolveApproval(convID, req.approval_id, { approve, comment });
    } catch (e) {
      setError((e as Error).message);
    } finally {
      setBusy(false);
    }
  };

  let state: React.ReactNode;
  if (!res) {
    state = (
      <>
        <input
          value={comment}
          onChange={(e) => setComment(e.target.value)}
          placeholder={req.action.startsWith("start_") ? tr("补充要求（可选）：同意时加进任务说明，不同意时作为理由告诉主智能体") : tr("说明（可选）")}
          aria-label={tr("补充说明")}
        />
        <div className="actions">
          <button className={deleting ? "danger" : "primary"} disabled={busy} onClick={() => decide(true)}>
            {deleting ? tr("确认删除") : tr("同意")}
          </button>
          <button className="secondary-neutral" disabled={busy} onClick={() => decide(false)}>
            {deleting ? tr("不删除") : tr("不同意")}
          </button>
        </div>
        {error && <p className="form-error small">{error}</p>}
      </>
    );
  } else if (res.expired) {
    state = <p className="muted small">{tr("已失效：{comment}", { comment: res.comment })}</p>;
  } else if (res.approved) {
    state = (
      <p className="small">
        <span className="key-ok">{tr("{by} 已同意", { by: res.by })}</span>
        {res.comment && tr("：{comment}", { comment: res.comment })}
        {runs.map((id, i) => (
          <span key={id}>
            {tr(" ｜ ")}
            <a href={`#/runs/${id}`}>{runs.length > 1 ? tr("任务 {p}", { p: i + 1 }) : tr("查看执行过程")}</a>
          </span>
        ))}
      </p>
    );
  } else {
    state = (
      <p className="small">
        <span className="form-error">{tr("{by} 没有同意", { by: res.by })}</span>
        {res.comment && tr("：{comment}", { comment: res.comment })}
      </p>
    );
  }

  return (
    <div className={`approval ${res ? "resolved" : "pending"}`} role="group" aria-label={tr("需要确认的操作")}>
      <div className="approval-head">
        <span className="approval-tag">{req.initiative ? tr("主智能体提议") : tr("需要确认")}</span>
        {title}
      </div>
      {req.reason && <p className="approval-reason">{req.reason}</p>}
      {detail && <blockquote>{detail}</blockquote>}
      {state}
    </div>
  );
}
