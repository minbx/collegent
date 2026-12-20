import { Fragment, useEffect, useMemo, useState } from "react";
import { fileURL, getMission, listMissions, runFiles, searchKB, zipURL } from "./api";
import { HtmlPreview, htmlExt } from "./RunFiles";
import type * as api from "./gen/api";
import type * as core from "./gen/core";
import type * as kb from "./gen/kb";
import { useProject } from "./project";
import { TaskText } from "./RunView";
import { ago, host, missionType, noteHasEvidence, noteKindLabel, noteStatusBadge, noteStatusLabel, stageLabel, statusLabel, taskLabel } from "./format";
import { PageHeader } from "./ui";
import { tr } from "./i18n";
import { trNode } from "./i18n/node";

const kinds: { id: string; label: string; help: string }[] = [
  { id: "clue", label: tr("线索"), help: tr("看到的事实：网页、命令输出或文件") },
  { id: "inference", label: tr("推断"), help: tr("从其他条目得出的结论") },
  { id: "question", label: tr("疑点"), help: tr("存疑或待核查") },
  { id: "decision", label: tr("决定"), help: tr("团队拍板的选择") },
];

function MissionState({ m }: { m: core.Mission }) {
  return m.finished_at ? (
    <span className="badge badge-success" title={tr("任务已完成，各团队的白板可以被之后的任务通过 kb_search 查到")}>
      {tr("已进入知识库")}
    </span>
  ) : (
    <span className="badge badge-info" title={tr("任务进行中，每个团队只能看到自己的白板")}>
      {tr("进行中 · 仅本队可见")}
    </span>
  );
}

// ---- list + knowledge-base search ----

export function BoardsPage() {
  const [list, setList] = useState<api.MissionSummary[] | null>(null);
  const [error, setError] = useState("");
  const { current: project, name: projectName } = useProject();

  useEffect(() => {
    setList(null);
    const load = () =>
      listMissions(project)
        .then(setList)
        .catch((e: Error) => setError(e.message));
    load();
    const t = window.setInterval(load, 10000);
    return () => window.clearInterval(t);
  }, [project]);

  return (
    <section className="page boards-page">
      <PageHeader
        crumbs={[{ label: tr("白板") }]}
        title={tr("白板")}
        description={tr("每个团队执行任务时共用一块白板，贴线索、推断和疑点，队长审核。任务进行中只有本团队能看到；整个任务完成后，白板进入知识库，之后的任务可以查到。")}
      />
      <KBSearch />
      {error && <p className="form-error">{error}</p>}
      <div className="card table-card">
        <div className="card-header">
          <h2>{tr("任务")}</h2>
        </div>
        {!list ? (
          <p className="muted card-body">{tr("加载中…")}</p>
        ) : list.length === 0 ? (
          <p className="empty">{tr("还没有任务。在「主智能体」里给团队派任务后，白板会出现在这里。")}</p>
        ) : (
          <div className="table-wrap">
            <table className="table">
              <thead>
                <tr>
                  <th>{tr("任务")}</th>
                  <th>{tr("类型")}</th>
                  <th>{tr("团队")}</th>
                  <th className="num-col">{tr("白板条目")}</th>
                  <th>{tr("状态")}</th>
                  <th>{tr("开始")}</th>
                </tr>
              </thead>
              <tbody>
                {list.map(({ mission: m, runs, notes }) => (
                  <tr key={m.id} className="clickable" onClick={() => (location.hash = `#/boards/${m.id}`)}>
                    <td className="question">
                      <a href={`#/boards/${m.id}`} onClick={(e) => e.stopPropagation()}>
                        {taskLabel(m.label, m.title)}
                      </a>
                      {!project && <span className="tag">{projectName(m.project_id)}</span>}
                    </td>
                    <td className="nowrap">{missionType(m)}</td>
                    <td>{runs.map((r) => r.team_name || r.model).join(tr("、")) || <span className="muted">—</span>}</td>
                    <td className="num-col">{notes}</td>
                    <td className="nowrap">
                      <MissionState m={m} />
                    </td>
                    <td className="muted nowrap">{ago(m.created_at)}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </div>
    </section>
  );
}

function KBSearch() {
  const { current: project } = useProject();
  const [q, setQ] = useState("");
  const [hits, setHits] = useState<kb.KBHit[] | null>(null);
  const [busy, setBusy] = useState(false);

  const run = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!q.trim()) return;
    setBusy(true);
    try {
      setHits(await searchKB(q, project));
    } finally {
      setBusy(false);
    }
  };

  return (
    <div className="card card-pad kb-search">
      <form className="kb-form" onSubmit={run} role="search">
        <input value={q} onChange={(e) => setQ(e.target.value)} placeholder={project ? tr("搜索本项目的知识库（已完成任务的白板），和智能体的 kb_search 结果一致") : tr("搜索所有项目的知识库（智能体只能查到自己项目的）")} aria-label={tr("搜索知识库")} />
        <button className="primary" disabled={busy || !q.trim()}>
          {busy ? tr("搜索中…") : tr("搜索")}
        </button>
      </form>
      {hits &&
        (hits.length === 0 ? (
          <p className="muted small">{tr("没有找到相关条目。进行中的任务不会出现在知识库里。")}</p>
        ) : (
          <ul className="kb-hits">
            {hits.map(({ entry: e }) => (
              <li key={e.note.id}>
                <div className="note-meta">
                  <span className="tag tag-plain">{noteKindLabel[e.note.kind] ?? e.note.kind}</span>
                  {e.note.status !== "open" && <span className={`badge ${noteStatusBadge[e.note.status] ?? ""}`}>{noteStatusLabel[e.note.status]}</span>}
                  <span className="muted small">
                    {e.team_name} · <a href={`#/boards/${e.mission_id}`}>{e.mission_title}</a>
                  </span>
                </div>
                <p>{e.note.content}</p>
                {e.sources.length > 0 && (
                  <p className="small kb-sources">
                    {e.sources.map((s) => (
                      <a key={s.url} href={s.url} target="_blank" rel="noreferrer noopener">
                        {s.title || host(s.url)}
                      </a>
                    ))}
                  </p>
                )}
              </li>
            ))}
          </ul>
        ))}
    </div>
  );
}

// ---- one mission ----

export function MissionBoard({ id }: { id: string }) {
  const [d, setD] = useState<api.MissionDetail | null>(null);
  const [error, setError] = useState("");
  const [tab, setTab] = useState(0);

  useEffect(() => {
    let timer = 0;
    const load = () =>
      getMission(id)
        .then((x) => {
          setD(x);
          if (!x.mission.finished_at) timer = window.setTimeout(load, 4000);
        })
        .catch((e: Error) => setError(e.message));
    load();
    return () => window.clearTimeout(timer);
  }, [id]);

  if (error) return <p className="form-error">{error}</p>;
  if (!d) return <p className="muted">{tr("加载中…")}</p>;
  const m = d.mission;
  const board = d.boards[Math.min(tab, d.boards.length - 1)];

  return (
    <section className="page board-page">
      <PageHeader
        crumbs={[{ label: tr("白板"), href: "#/boards" }, { label: missionType(m) }]}
        title={<span className="board-title">{taskLabel(m.label, m.title)}</span>}
        meta={
          <span className="board-sub">
            <MissionState m={m} />
            {!m.use_kb && <span className="muted">{tr("本任务的智能体不能查知识库")}</span>}
            <span className="muted">{tr("开始于 {ago}", { ago: ago(m.created_at) })}</span>
          </span>
        }
      />
      <TaskText text={m.title} />
      {d.boards.length > 1 && (
        <div className="seg-tabs" role="tablist" aria-label={tr("团队")}>
          {d.boards.map((b, i) => (
            <button key={b.run.id} role="tab" aria-selected={i === tab} className={i === tab ? "on" : ""} onClick={() => setTab(i)}>
              {b.run.team_name || b.run.model}
              {b.run.stage && <span className="stage">{stageLabel[b.run.stage] ?? b.run.stage}</span>}
              <span className="count">{b.notes.length}</span>
            </button>
          ))}
        </div>
      )}
      {board ? <BoardView key={board.run.id} b={board} /> : <p className="muted">{tr("这个任务没有成功开始的团队。")}</p>}
      {d.messages.length > 0 && <MissionMessages messages={d.messages} />}
    </section>
  );
}

/** Messages between participants: people see who is behind each handle. */
function MissionMessages({ messages }: { messages: core.MissionMessage[] }) {
  return (
    <section className="card card-pad mission-msgs">
      <h2>{tr("团队之间的消息（{length}）", { length: messages.length })}</h2>
      <p className="muted small">{tr("智能体之间只看得到代号；这里显示代号背后的团队和成员。")}</p>
      <ul>
        {messages.map(({ id, ts, message: m }) => (
          <li key={id}>
            <div className="mm-head">
              <span className="mm-who">
                {m.from_label} <code>{m.from_handle}</code>
              </span>
              <span className="arrow" aria-label={tr("发给")}>
                →
              </span>
              <span className="mm-who">
                {m.to_label} <code>{m.to_handle}</code>
              </span>
              <span className="muted small">{ago(ts)}</span>
            </div>
            <p>{m.text}</p>
          </li>
        ))}
      </ul>
    </section>
  );
}

function BoardView({ b }: { b: api.Board }) {
  const [focus, setFocus] = useState<string | null>(null);
  const byID = useMemo(() => new Map(b.notes.map((n) => [n.id, n])), [b.notes]);
  const srcNum = useMemo(() => new Map(b.sources.map((s, i) => [s.id, i + 1])), [b.sources]);
  const name = (agent: string) => b.agents[agent] ?? agent;
  const isTeam = b.run.kind === "team";

  // Notes that a focused note builds on (and that build on it) are highlighted.
  const related = useMemo(() => {
    const out = new Set<string>();
    if (!focus) return out;
    out.add(focus);
    const f = byID.get(focus);
    for (const id of [...(f?.based_on ?? []), f?.answers, f?.supersedes, f?.superseded_by]) if (id) out.add(id);
    for (const n of b.notes) if (n.based_on.includes(focus) || n.answers === focus || n.supersedes === focus) out.add(n.id);
    return out;
  }, [focus, byID, b.notes]);
  // Which notes answer each question (a question may be answered more than once).
  const answeredBy = useMemo(() => {
    const m = new Map<string, core.Note[]>();
    for (const n of b.notes) if (n.answers && n.status !== "rejected") m.set(n.answers, [...(m.get(n.answers) ?? []), n]);
    return m;
  }, [b.notes]);
  const chip = (id: string) => (
    <button key={id} type="button" className="ref-chip" onFocus={() => setFocus(id)} onBlur={() => setFocus(null)}>
      {byID.get(id)?.ref ?? "?"}
    </button>
  );

  const memosBy = useMemo(() => {
    const m = new Map<string, core.Memo[]>();
    for (const x of b.memos) m.set(x.agent_id, [...(m.get(x.agent_id) ?? []), x]);
    return m;
  }, [b.memos]);

  return (
    <>
      <div className="board-bar">
        <span>
          {b.run.team_name ? tr("团队「{team_name}」", { team_name: b.run.team_name }) : tr("单智能体")} · {statusLabel[b.run.status] ?? b.run.status}
        </span>
        <a href={`#/runs/${b.run.id}`}>{tr("查看执行过程")}</a>
      </div>

      {isTeam ? (
        <div className="board">
          {kinds.map((k) => {
            const items = b.notes.filter((n) => n.kind === k.id);
            if (k.id === "decision" && items.length === 0) return null;
            return (
              <section key={k.id} className={`board-col col-${k.id}`} aria-label={k.label}>
                <header>
                  <h2>{k.label}</h2>
                  <span className="muted small">{k.help}</span>
                  <span className="count">{items.length}</span>
                </header>
                {items.length === 0 ? (
                  <p className="muted small board-empty">{tr("还没有{label}", { label: k.label })}</p>
                ) : (
                  items.map((n) => {
                    // Verified on the leader's word only: nothing the platform could check.
                    const unbacked = n.status === "verified" && !noteHasEvidence(n, byID);
                    const answers = answeredBy.get(n.id) ?? [];
                    return (
                    <article
                      key={n.id}
                      id={`note-${n.id}`}
                      className={`board-card status-${n.status} ${unbacked ? "unbacked" : ""} ${n.superseded_by ? "superseded" : ""} ${focus && !related.has(n.id) ? "dim" : ""} ${focus === n.id ? "focus" : ""}`}
                      onMouseEnter={() => setFocus(n.id)}
                      onMouseLeave={() => setFocus(null)}
                    >
                      <div className="board-card-head">
                        <span className="note-ref">{n.ref}</span>
                        {n.milestone_id && <span className="ms-tag">{n.milestone_id}</span>}
                        {unbacked ? (
                          <span className="badge badge-warning" title={tr("队长标为已核实，但条目没有挂平台能核对的证据（网页来源、命令或 NAS 文件），不算里程碑证据")}>
                            {tr("核实（无证据）")}
                          </span>
                        ) : (
                          <span className={`badge ${noteStatusBadge[n.status] ?? ""}`}>{noteStatusLabel[n.status] ?? n.status}</span>
                        )}
                      </div>
                      {n.superseded_by && <p className="small superseded-by">{trNode("已被 {chip} 取代", { chip: chip(n.superseded_by) })}</p>}
                      <p>{n.content}</p>
                      {Object.keys(n.fields ?? {}).length > 0 && (
                        <dl className="note-fields small">
                          {Object.entries(n.fields ?? {}).map(([k, v]) => (
                            <div key={k}>
                              <dt>{k}</dt>
                              <dd>{v}</dd>
                            </div>
                          ))}
                        </dl>
                      )}
                      {(n.answers || n.supersedes) && (
                        <p className="small based-on">
                          {n.answers && <>{trNode("回答 {chip}", { chip: chip(n.answers) })}</>}
                          {n.supersedes && <>{trNode("取代 {chip}", { chip: chip(n.supersedes) })}</>}
                        </p>
                      )}
                      {n.kind === "question" &&
                        (answers.length > 0 ? (
                          <p className="small based-on">{trNode("已回答 {map}", { map: answers.map((a) => <Fragment key={a.id}>{chip(a.id)}</Fragment>) })}</p>
                        ) : (
                          !n.superseded_by && n.status !== "rejected" && <p className="small muted">{tr("还没人回答")}</p>
                        ))}
                      {n.based_on.length > 0 && (
                        <p className="small based-on">
                          {trNode("依据 {map}", { map: n.based_on.map((id) => <Fragment key={id}>{chip(id)}</Fragment>) })}
                        </p>
                      )}
                      {((n.commands ?? []).length > 0 || (n.files ?? []).length > 0) && (
                        <p className="small note-evidence" title={tr("平台在贴条目时核对过：命令是这次任务里跑过的，文件在团队 NAS 上")}>
                          {(n.commands ?? []).map((c) => (
                            <code key={c}>{c}</code>
                          ))}
                          {(n.files ?? []).map((f) => (
                            <code key={f}>{f}</code>
                          ))}
                        </p>
                      )}
                      {(n.source_ids ?? []).length > 0 && (
                        <p className="small board-sources">
                          {(n.source_ids ?? []).map((sid) => {
                            const s = b.sources.find((x) => x.id === sid);
                            return s ? (
                              <a key={sid} href={s.url} target="_blank" rel="noreferrer noopener" title={s.title}>
                                [{srcNum.get(sid)}] {s.title ? s.title.slice(0, 28) : host(s.url)}
                              </a>
                            ) : null;
                          })}
                        </p>
                      )}
                      {n.review_note && <p className="small review-note">{tr("队长：{review_note}", { review_note: n.review_note })}</p>}
                      {(n.tags ?? []).length > 0 && (
                        <p className="note-tags">
                          {(n.tags ?? []).map((t) => (
                            <span key={t} className="tag tag-plain">
                              {t}
                            </span>
                          ))}
                        </p>
                      )}
                      <footer className="small muted">
                        {name(n.author)} · {ago(n.created_at)}
                      </footer>
                    </article>
                    );
                  })
                )}
              </section>
            );
          })}
        </div>
      ) : (
        <p className="notice small">{tr("单智能体任务没有团队白板，下面只有它的私人备忘。")}</p>
      )}

      <FilesCard run={b.run} name={name} live={!b.run.finished_at} />

      <div className="card memos">
        <div className="card-header">
          <div>
            <h2>{tr("私人备忘")}</h2>
            <p>{tr("每个智能体只能看到自己的备忘，队友和其他团队都看不到。这里只给人看，可以和白板对照：记在备忘里却没贴上白板的信息。")}</p>
          </div>
        </div>
        {b.memos.length === 0 ? (
          <p className="empty">{tr("没有备忘。")}</p>
        ) : (
          <div className="memo-groups">
            {[...memosBy.entries()].map(([agent, ms]) => (
              <section key={agent}>
                <h3>
                  {name(agent)} <span className="muted small">{tr("{length} 条", { length: ms.length })}</span>
                </h3>
                <ul>
                  {ms.map((x) => (
                    <li key={x.id}>
                      <span className="muted small">{ago(x.created_at)}</span>
                      <p>{x.content}</p>
                    </li>
                  ))}
                </ul>
              </section>
            ))}
          </div>
        )}
      </div>
    </>
  );
}

// ---- files in the run's sandboxes ----

const textExt = /\.(txt|md|csv|tsv|json|py|r|sql|log|ya?ml|xml|html?|js|ts|sh|ipynb)$/i;
const imageExt = /\.(png|jpe?g|gif|webp)$/i;

function size(n: number): string {
  if (n < 1024) return `${n} B`;
  if (n < 1 << 20) return `${(n / 1024).toFixed(1)} KB`;
  return `${(n / (1 << 20)).toFixed(1)} MB`;
}

export function FilesCard({ run, name, live, onCount }: { run: core.Run; name: (id: string) => string; live: boolean; onCount?: (n: number) => void }) {
  const [files, setFiles] = useState<api.FileEntry[] | null>(null);
  const [open, setOpen] = useState<api.FileEntry | null>(null);
  const [text, setText] = useState<string | null>(null);
  const [preview, setPreview] = useState<string | null>(null);

  useEffect(() => {
    let timer = 0;
    const load = () =>
      runFiles(run.id)
        .then((f) => {
          setFiles(f);
          onCount?.(f.length);
          if (live) timer = window.setTimeout(load, 5000);
        })
        .catch(() => {
          setFiles([]);
          onCount?.(0);
        });
    load();
    return () => window.clearTimeout(timer);
  }, [run.id, live, onCount]);

  const groups = useMemo(() => {
    const g = new Map<string, api.FileEntry[]>();
    for (const f of files ?? []) {
      if (f.dir) continue;
      const parts = f.path.split("/");
      const key = parts[0] === "nas" ? "nas" : parts[0] === "agents" ? `agents/${parts[1]}` : parts[0];
      g.set(key, [...(g.get(key) ?? []), f]);
    }
    return [...g.entries()].sort(([a], [b]) => (a === "nas" ? -1 : b === "nas" ? 1 : a.localeCompare(b)));
  }, [files]);

  const show = async (f: api.FileEntry) => {
    setOpen(f);
    setText(null);
    if (textExt.test(f.path) && f.size <= 300 << 10) {
      const r = await fetch(fileURL(run.id, f.path, true), { credentials: "same-origin" });
      setText(r.ok ? await r.text() : tr("（读取失败）"));
    }
  };

  if (!files || files.length === 0) return null;
  return (
    <div className="card files-card">
      <div className="card-header">
        <div>
          <h2>{tr("文件")}</h2>
          <p>{tr("团队 NAS 和每个智能体电脑里的文件。个人目录只有它自己能看到，这里只给人看。")}</p>
        </div>
        <span className="card-actions">
          <a className="btn small" href={zipURL(run.id, ["nas"])} download>
            {tr("打包下载 NAS")}
          </a>
          <a className="btn small" href={zipURL(run.id, groups.map(([k]) => k))} download>
            {tr("全部打包")}
          </a>
        </span>
      </div>
      <div className="files-body">
        <div className="file-groups">
          {groups.map(([key, fs]) => (
            <section key={key}>
              <h3>
                {key === "nas" ? tr("团队 NAS（/nas）") : tr("{name} 的电脑（/workspace）", { name: name(key.split("/")[1]) })}
                <span className="count">{fs.length}</span>
              </h3>
              <ul>
                {fs.map((f) => {
                  const shown = key === "nas" ? f.path.slice(4) : f.path.split("/").slice(2).join("/");
                  return (
                    <li key={f.path}>
                      <button type="button" className={`file-btn ${open?.path === f.path ? "on" : ""}`} onClick={() => show(f)}>
                        <span className="file-name">{shown}</span>
                        <span className="muted small">{size(f.size)}</span>
                      </button>
                    </li>
                  );
                })}
              </ul>
            </section>
          ))}
        </div>
        {open && (
          <div className="file-view">
            <div className="file-view-head">
              <code>{open.path}</code>
              {htmlExt.test(open.path) && (
                <button type="button" className="link" onClick={() => setPreview(open.path)}>
                  {tr("预览运行")}
                </button>
              )}
              <a href={fileURL(run.id, open.path)} download>
                {tr("下载")}
              </a>
            </div>
            {imageExt.test(open.path) ? (
              <img src={fileURL(run.id, open.path)} alt={open.path} />
            ) : text !== null ? (
              <pre>{text}</pre>
            ) : textExt.test(open.path) ? (
              <p className="muted small">{open.size > 300 << 10 ? tr("文件较大，请下载查看。") : tr("加载中…")}</p>
            ) : (
              <p className="muted small">{tr("这个文件不能在页面上预览，请下载查看。")}</p>
            )}
          </div>
        )}
      </div>
      {preview && <HtmlPreview runID={run.id} path={preview} onClose={() => setPreview(null)} />}
    </div>
  );
}
