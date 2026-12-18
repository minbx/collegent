// 知识库，当作一个可以走进去的地方：项目 → 团队 → 任务 → 成员 → 条目。
//
// 每一级显示的数字是**该子树里真实条目数**（不是子节点个数），「未归属」桶
// （team_id 为 NULL / mission_id 为 NULL / agent_id 为空）永远排在最后但不隐藏。
//
// 取数全部在 ./kbData.ts（自己写 fetch；不 import 正在被别的任务改的 api.ts）：
//   GET /api/kb/entries?limit=500&offset=…   列表（分页拉全，看 truncated）
//   GET /api/kb/entries/{ref}               详情（正文、来源、mission_id/agent_id）
//
// 为什么每条还要再打一次详情：**列表响应里没有 mission_id / agent_id / run_id**
// （只有详情有）。所以这里对每条条目补一次详情，只留下结构字段，body 立刻丢弃
// （树/列表阶段不渲染也不保留正文；打开条目时才重新取详情，那时才用正文）。
// 把字段加到列表 DTO 上是后端改动、要重新部署后端才生效——本次**不做、也不依赖**：
// 后端将来若真的把 mission_id/agent_id 放进列表，下面的 toRow() 会自动识别并
// 跳过补全（双路径保留，成本几乎为零），但今天的页面完全跑在 detail 补齐这条路。
//
// 命名导出 KBPanel、props 仍是 { onClose?: () => void }：App.tsx:429 与
// Diorama.tsx:1545 两处 <KBPanel /> 不用改就能编译；浮层模式下不写 location.hash
// （否则 App 的 hashchange 会把整页切走、浮层消失），只在本地状态里下钻。
import { useCallback, useEffect, useMemo, useState } from "react";
import type { MouseEvent as ReactMouseEvent } from "react";
import { Crumbs, Icon } from "./ui";
import { TopicChip, useTopics } from "./topics";
import { reviewKBEntry, shareKBEntry } from "./api";
import { KBHttpError, fetchAllEntries, fixtureMode, getEntry, isArchived, loadNames } from "./kbData";
import type { KBEntryDetail, KBListRow } from "./kbData";
import { archivedTeamOf, archiveTimeOf } from "./kbArchive";
import {
  LEVEL_LABEL,
  buildKBTree,
  archivedTeamLabel,
  currentNode,
  emptyNames,
  entryHash,
  hashFor,
  matches,
  measure,
  nodeOnPath,
  parseHash,
  selOf,
  shortId,
  trailFor,
} from "./kbTree";
import type { Crumb, Dim, KBNode, KBNames, KBRow, Selection } from "./kbTree";
import "./kb.css";
import { tr } from "./i18n";

/** 详情补全的并发上限。 */
const ENRICH_CONCURRENCY = 6;
/** 正文：首屏只渲染前 300 字（真实条目 body ≤500 字，所以「默认不渲染全文」也成立），
 *  点「展开全文」后按 4000 字一页。 */
const BODY_FOLD = 300;
const BODY_PAGE = 4000;
/** 详情缓存条数（只看打开过的）。 */
const DETAIL_CACHE_MAX = 8;

const KIND_LABEL: Record<string, string> = {
  lesson: tr("教训"),
  note: tr("白板条目"),
  summary: tr("项目总摘要"),
  progress: tr("进度"),
  detail: tr("明细"),
  conv_summary: tr("对话压缩"),
};

const SCOPE_LABEL: Record<string, string> = {
  project: tr("项目"),
  team: tr("团队"),
  agent: tr("个人"),
  commander: tr("主智能体"),
};

const SOURCE_KIND_LABEL: Record<string, string> = {
  note: tr("白板条目"),
  memo: tr("备忘"),
  run: tr("任务执行"),
  mission: tr("任务"),
  entry: tr("知识条目"),
  file: tr("文件"),
  url: tr("网页"),
};

type Struct = {
  mission_id?: string;
  agent_id?: string;
  owner_user_id?: string;
  run_id?: string;
  status?: string;
  archived_at?: string;
  meta?: unknown;
  source_kinds: string[];
};

const structCache = new Map<string, Struct>();
const detailCache = new Map<string, KBEntryDetail>();

function rememberDetail(ref: string, d: KBEntryDetail): void {
  detailCache.set(ref, d);
  while (detailCache.size > DETAIL_CACHE_MAX) {
    const first = detailCache.keys().next().value;
    if (first === undefined) break;
    detailCache.delete(first);
  }
}

/** 补一条的结构字段；失败返回 null（那条留在「未归属」桶里，不阻塞整页）。 */
async function loadStruct(ref: string): Promise<Struct | null> {
  const hit = structCache.get(ref);
  if (hit) return hit;
  try {
    const d = await getEntry(ref);
    const s: Struct = {
      mission_id: d.entry.mission_id,
      agent_id: d.entry.agent_id,
      owner_user_id: d.entry.owner_user_id,
      run_id: d.entry.run_id,
      status: d.entry.status,
      archived_at: d.entry.archived_at,
      meta: d.entry.meta,
      // 来源类型给「横向维度」用；正文这里不保留。
      source_kinds: (d.sources ?? []).map((x) => x.kind),
    };
    structCache.set(ref, s);
    return s;
  } catch {
    return null;
  }
}

/** 固定并发的小池子：11 条两轮，141 条也不会一次打出上百个请求。 */
async function runPool<T>(items: T[], limit: number, fn: (item: T) => Promise<void>): Promise<void> {
  let next = 0;
  const workers = Array.from({ length: Math.min(limit, items.length) }, async () => {
    for (;;) {
      const i = next++;
      if (i >= items.length) return;
      await fn(items[i]);
    }
  });
  await Promise.all(workers);
}

function fmtWhen(iso: string): string {
  // 接口给的是 UTC（…Z），这里按浏览器本地时区格式化 —— 不能按字符串切前 10 位，
  // 否则晚上 8 点（+08）的条目会被算到当天中午之前。
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return iso;
  const p = (n: number): string => String(n).padStart(2, "0");
  return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())} ${p(d.getHours())}:${p(d.getMinutes())}`;
}

function fmtMs(ms: number): string {
  return ms > 0 ? fmtWhen(new Date(ms).toISOString()) : "—";
}

function errText(err: unknown): string {
  return err instanceof Error ? err.message : String(err);
}

/** 接口缺失（旧二进制）时说人话，而不是白屏。 */
function degradeReason(err: unknown): string | null {
  if (!(err instanceof KBHttpError)) return null;
  if (err.status === 404 || err.status === 405 || err.status === 501) {
    return tr("知识库接口未上线（需要更新后端）");
  }
  return null;
}

function detailError(err: unknown): string {
  if (err instanceof KBHttpError) {
    if (err.status === 400) return tr("ref 格式不合法");
    if (err.status === 403) return tr("无权查看该条目");
    if (err.status === 404) return tr("条目不存在（或接口未上线，需要更新后端）");
  }
  return errText(err);
}

/** 智能体用过它几次：被搜到 / 被读（其中跨项目）。 */
function usageText(u?: { search_hits: number; reads: number; cross_project_reads: number }): string {
  if (!u || (u.search_hits === 0 && u.reads === 0)) return tr("还没有智能体用过");
  const cross = u.cross_project_reads > 0 ? tr("（跨项目 {cross_project_reads}）", { cross_project_reads: u.cross_project_reads }) : "";
  return tr("被搜到 {search_hits} 次 · 被读 {reads} 次{cross}", { search_hits: u.search_hits, reads: u.reads, cross });
}

/** 列表行 → 树需要的行。将来后端把 mission_id/agent_id 放进列表后，这里自动省掉补全。 */
function toRow(e: KBListRow): KBRow {
  const hasStruct =
    Object.prototype.hasOwnProperty.call(e, "mission_id") || Object.prototype.hasOwnProperty.call(e, "agent_id");
  return {
    ref: e.ref,
    title: e.title,
    kind: e.kind,
    scope: e.scope,
    project_id: e.project_id,
    team_id: e.team_id,
    meta: e.meta,
    mission_id: e.mission_id,
    agent_id: e.agent_id,
    owner_user_id: e.owner_user_id,
    run_id: e.run_id,
    token_count: e.token_count,
    status: e.status,
    archived_at: e.archived_at,
    source_count: e.source_count ?? 0,
    usage: e.usage,
    reviewed_at: e.reviewed_at,
    topics: e.topics,
    created_at: e.created_at,
    structLoaded: hasStruct,
  };
}

/** 递归的一支：展开规则 = 在选中路径上，或总览时把项目层展开露出团队。 */
function NodeBranch({
  node,
  sel,
  onPick,
}: {
  node: KBNode;
  sel: Selection;
  /** 沙盘浮层里点节点只改本地状态、不写 hash，所以把点击交回去 */
  onPick?: (next: Selection, ev: ReactMouseEvent) => void;
}) {
  const open = nodeOnPath(node, sel) || (node.level === "project" && !sel.p);
  // 高亮「当前选中的目录节点」：只有 e（打开条目）时，目录部分仍算选中。
  const active = node.path === hashFor({ p: sel.p, t: sel.t, m: sel.m, a: sel.a, arch: sel.arch });
  return (
    <li className="kb-branch">
      <div
        className={`kb-node${active ? " on" : ""}`}
        data-kb-level={node.level}
        data-kb-key={node.key}
        data-kb-count={node.count}
      >
        <a
          className="kb-node-link"
          href={node.path}
          onClick={onPick ? (ev) => onPick(node.selection, ev) : undefined}
          title={tr("{p}：{label}（{count} 条）{p2}", { p: LEVEL_LABEL[node.level], label: node.label, count: node.count, p2: node.key === "_" ? "" : `\nid ${node.key}` })}
        >
          <span className="kb-caret">{node.children.length > 0 ? (open ? "▾" : "▸") : "·"}</span>
          <span className="kb-node-label">{node.label}</span>
          <span className="kb-node-count">{node.count}</span>
        </a>
        <span className="kb-node-chips">
          {node.kinds.slice(0, 3).map((k) => (
            <span key={k.key} className={`kb-chip k-${k.key}`}>
              {KIND_LABEL[k.key] ?? k.key} {k.n}
            </span>
          ))}
          {node.kinds.length > 3 && <span className="kb-chip">+{node.kinds.length - 3}</span>}
        </span>
      </div>
      {open && node.children.length > 0 && (
        <ul className="kb-tree-list">
          {node.children.map((c) => (
            <NodeBranch key={`${c.level}:${c.key}`} node={c} sel={sel} onPick={onPick} />
          ))}
        </ul>
      )}
    </li>
  );
}

function DimBlock({
  title,
  items,
  total,
  label,
  unit,
}: {
  title: string;
  items: Dim[];
  total: number;
  label: (key: string) => string;
  unit?: string;
}) {
  const max = Math.max(1, total);
  return (
    <div className="kb-dim">
      <h3>{title}</h3>
      {items.length === 0 ? (
        <p className="muted small">—</p>
      ) : (
        <ul>
          {items.map((d) => (
            <li key={d.key}>
              <span className="kb-dim-key">{label(d.key)}</span>
              <span className="kb-dim-bar" aria-hidden="true">
                <span style={{ width: `${Math.max(2, Math.round((d.n / max) * 100))}%` }} />
              </span>
              <span className="kb-dim-n">
                {d.n}
                {unit ? ` ${unit}` : ""}
              </span>
            </li>
          ))}
        </ul>
      )}
    </div>
  );
}

export function KBPanel({ onClose, canShare = false }: { onClose?: () => void; canShare?: boolean }) {
  const topics = useTopics();
  const compact = !!onClose;
  const [shareBusy, setShareBusy] = useState(false);
  const [shareErr, setShareErr] = useState<string | null>(null);
  const [rows, setRows] = useState<KBRow[]>([]);
  const [total, setTotal] = useState(0);
  const [pages, setPages] = useState<{ offset: number; requested: number; got: number; total: number }[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const [offline, setOffline] = useState(false);
  const [progress, setProgress] = useState<{ done: number; total: number }>({ done: 0, total: 0 });
  const [names, setNames] = useState<KBNames>(() => emptyNames());
  const [sel, setSel] = useState<Selection>(() => parseHash(typeof location === "undefined" ? "" : location.hash));
  // 沙盘里的知识库浮层（onClose 有值）不写 location.hash：点节点只改本地状态。否则
  // App.tsx 的 hashchange 会把整页切到 /kb，浮层就消失了。整页模式才用 hash（可深链接）。
  const [localSel, setLocalSel] = useState<Selection>({});
  const [reloadKey, setReloadKey] = useState(0);
  const [frozen] = useState(() => fixtureMode());

  const [detail, setDetail] = useState<KBEntryDetail | null>(null);
  const [detailLoading, setDetailLoading] = useState(false);
  const [detailErr, setDetailErr] = useState<string | null>(null);
  const [expanded, setExpanded] = useState(false);
  const [bodyPage, setBodyPage] = useState(0);

  const reload = useCallback(() => setReloadKey((k) => k + 1), []);

  const effSel: Selection = compact ? localSel : sel;
  // arch=1 → 已归档视图；缺省 = 活跃视图。放在 hash 里，刷新/分享都能保持。
  const view: "active" | "archived" = effSel.arch === "1" ? "archived" : "active";
  const pick = compact
    ? (next: Selection, ev: ReactMouseEvent): void => {
        ev.preventDefault();
        setLocalSel(next);
      }
    : undefined;

  // 名称表：一次就好（失败也只是退化成 id 前 8 位）。
  useEffect(() => {
    let alive = true;
    loadNames()
      .then((raw) => {
        if (!alive) return;
        const n = emptyNames();
        for (const t of raw.teams) n.teams.set(t.id, t.name);
        for (const p of raw.projects) n.projects.set(p.id, p.name);
        for (const m of raw.missions) {
          const mm = m?.mission;
          if (mm?.id) n.missions.set(mm.id, mm.label || mm.title || shortId(mm.id));
        }
        setNames(n);
      })
      .catch(() => undefined);
    return () => {
      alive = false;
    };
  }, []);

  // 列表：分页拉全 → 逐条补结构字段（并发 6，结果缓存）。
  useEffect(() => {
    let alive = true;
    (async () => {
      setLoading(true);
      setError(null);
      setOffline(false);
      setProgress({ done: 0, total: 0 });
      try {
        const all = await fetchAllEntries();
        if (!alive) return;
        const mapped = all.rows.map(toRow);
        setRows(mapped);
        setTotal(all.total);
        setPages(all.pages);
        setLoading(false);

        const need = mapped.filter((e) => !e.structLoaded).map((e) => e.ref);
        if (need.length === 0) return;
        setProgress({ done: 0, total: need.length });
        const byRef = new Map(mapped.map((e) => [e.ref, e]));
        let done = 0;
        await runPool(need, ENRICH_CONCURRENCY, async (ref) => {
          const s = await loadStruct(ref);
          done += 1;
          if (!alive) return;
          const row = byRef.get(ref);
          if (row && s) {
            byRef.set(ref, {
              ...row,
              mission_id: s.mission_id,
              agent_id: s.agent_id,
              owner_user_id: s.owner_user_id,
              run_id: s.run_id,
              status: s.status ?? row.status,
              archived_at: s.archived_at ?? row.archived_at,
              meta: s.meta ?? row.meta,
              source_kinds: s.source_kinds,
              structLoaded: true,
            });
            setRows(Array.from(byRef.values()));
          }
          setProgress({ done, total: need.length });
        });
      } catch (err) {
        if (!alive) return;
        setLoading(false);
        const why = degradeReason(err);
        setOffline(!!why);
        setError(why ?? errText(err));
        setRows([]);
        setTotal(0);
      }
    })();
    return () => {
      alive = false;
    };
  }, [reloadKey]);

  // 深链接：自己听 hashchange（App.tsx 的 /kb 是前缀匹配，查询参数不会被吃掉）。
  useEffect(() => {
    const onHash = (): void => setSel(parseHash(location.hash));
    window.addEventListener("hashchange", onHash);
    onHash();
    return () => window.removeEventListener("hashchange", onHash);
  }, []);

  const openRef = effSel.e;

  // 详情：只在 &e=<ref> 时取；取到才渲染正文。缓存少量最近打开的条目。
  useEffect(() => {
    setExpanded(false);
    setBodyPage(0);
    setDetailErr(null);
    if (!openRef) {
      setDetail(null);
      setDetailLoading(false);
      return;
    }
    const cached = detailCache.get(openRef);
    if (cached) {
      setDetail(cached);
      setDetailLoading(false);
      return;
    }
    setDetail(null);
    setDetailLoading(true);
    let alive = true;
    getEntry(openRef)
      .then((d) => {
        if (!alive) return;
        rememberDetail(openRef, d);
        setDetail(d);
      })
      .catch((err) => {
        if (!alive) return;
        setDetailErr(detailError(err));
      })
      .finally(() => {
        if (alive) setDetailLoading(false);
      });
    return () => {
      alive = false;
    };
  }, [openRef]);

  // 归档 / 活跃分区（用户要求：团队删了就归档，默认不在 active 里，减少翻阅的数据量）。
  // 判断走 kbData.isArchived()：有 archived_at 就算归档，否则看 status（非 active = 归档）。
  // 列表请求带 archived=all：后端支持时归档条目也会回来；不支持时只回 active，
  // 这时归档区就是空的（空状态），不会混进默认视图、也不会报错。
  const activeRows = useMemo(() => rows.filter((e) => !isArchived(e)), [rows]);
  const archivedRows = useMemo(() => rows.filter((e) => isArchived(e)), [rows]);
  const viewRows = view === "archived" ? archivedRows : activeRows;
  // 待审核的教训：任务结束时由模型写出、还没有人决定共享还是留在本项目的（00034）。
  const pendingLessons = useMemo(
    () => activeRows.filter((e) => e.kind === "lesson" && e.scope === "project" && !e.reviewed_at),
    [activeRows],
  );

  // 树/计数/横向维度都只用「当前视图」的条目 —— 默认视图里绝不出现归档条目。
  const tree = useMemo(() => buildKBTree(viewRows, names, view === "archived"), [viewRows, names, view]);
  const dims = useMemo(() => measure(viewRows), [viewRows]);
  const crumbs = useMemo(() => trailFor(tree, effSel, names), [tree, effSel, names]);
  const node = useMemo(() => currentNode(tree, effSel), [tree, effSel]);
  const visible = useMemo(
    () =>
      viewRows
        .filter((e) => matches(e, effSel))
        .sort((a, b) => (a.created_at < b.created_at ? 1 : a.created_at > b.created_at ? -1 : 0)),
    [viewRows, effSel],
  );
  // 未归类：没有任何可归路径（project_id 为空）的条目，正常应为 0。
  const unclassified = useMemo(() => rows.filter((e) => !e.project_id).length, [rows]);

  // 给外部核对脚本的钩子：入口条数、接口 total、分页、所有节点、每条条目的深链接、未归类数。
  useEffect(() => {
    (window as unknown as { __KB_TREE__?: unknown }).__KB_TREE__ = {
      // entryCount / nodes / entries 都是**当前视图**（默认活跃）的数字
      entryCount: tree.total,
      totalFromApi: total,
      pages: pages.length,
      pagesDetail: pages,
      nodes: tree.flat.map((n) => ({ level: n.level, key: n.key, label: n.label, path: n.path, count: n.count })),
      entries: tree.paths,
      // 下面三个是**全量**（活跃 + 归档）的核对数字
      unclassified,
      activeCount: activeRows.length,
      archivedCount: archivedRows.length,
      view,
      archived: archivedRows.map((e) => e.ref),
      struct: { done: progress.done, total: progress.total },
      hash: hashFor(effSel),
      fixture: frozen,
    };
  }, [tree, total, pages, progress, effSel, frozen, unclassified, activeRows, archivedRows, view]);

  // 切视图：整页模式写 hash（arch=1，可刷新/可分享），沙盘浮层只改本地状态。
  const goView = (next: "active" | "archived"): void => {
    const target: Selection = {
      p: effSel.p,
      t: effSel.t,
      m: effSel.m,
      a: effSel.a,
      e: effSel.e,
      arch: next === "archived" ? "1" : undefined,
    };
    if (pick) {
      setLocalSel(target);
      return;
    }
    const h = hashFor(target);
    if (location.hash !== h) location.hash = h;
    setSel(target);
  };

  const dirSel: Selection = { p: effSel.p, t: effSel.t, m: effSel.m, a: effSel.a, arch: effSel.arch };
  const dirHash = hashFor(dirSel);

  const body = detail?.entry.body ?? "";
  const originalTeam = detail ? archivedTeamOf(detail.entry) : null;
  const archivedAt = detail ? archiveTimeOf(detail.entry) : undefined;
  const bodyLen = body.length;
  const bodyPages = Math.max(1, Math.ceil(bodyLen / BODY_PAGE));
  const shownBody = expanded ? body.slice(bodyPage * BODY_PAGE, (bodyPage + 1) * BODY_PAGE) : body.slice(0, BODY_FOLD);

  const showDims = !error && !effSel.p && !effSel.e && viewRows.length > 0;

  const pickCrumb = pick
    ? (c: Crumb, ev: ReactMouseEvent): void => {
        pick(parseHash(c.href ?? ""), ev);
      }
    : undefined;

  return (
    <div className={`kb-page${compact ? " kb-page-compact" : ""}`} data-kb-panel="1">
      <header className="kb-head">
        {compact ? (
          // 沙盘里的浮层：顶栏属于沙盘页，路径留在面板里，点击在面板内跳转
          <nav className="crumbs" aria-label={tr("位置")}>
            {crumbs.map((c, i) => (
              <span key={`${c.label}:${i}`}>
                {c.href ? (
                  <a href={c.href} onClick={pickCrumb ? (ev) => pickCrumb(c, ev) : undefined}>
                    {c.label}
                  </a>
                ) : (
                  c.label
                )}
                {i < crumbs.length - 1 && <Icon name="chevron" size={12} />}
              </span>
            ))}
          </nav>
        ) : (
          // 知识库页：和其他页面一样，路径放在顶栏；最后一级是当前位置，不做成链接
          <Crumbs items={crumbs.map((c, i) => (i === crumbs.length - 1 ? { label: c.label } : c))} />
        )}
        <div className="kb-head-row">
          <div>
            <h1 className="kb-h1">{tr("知识库")}</h1>
            <p className="kb-sub muted small">
              {loading
                ? tr("读取中…")
                : offline
                  ? tr("接口未上线")
                  : tr("共 {total} 条：活跃 {length} · 已归档 {length2}；本次加载 {length3} 条（{length4} 页）", { total, length: activeRows.length, length2: archivedRows.length, length3: rows.length, length4: pages.length })}
              {!offline && progress.total > 0 ? tr(" · 结构补全 {done}/{total}", { done: progress.done, total: progress.total }) : ""}
              {!offline && !loading && tree.flat.length > 0 ? tr(" · {length} 个层级节点", { length: tree.flat.length }) : ""}
              {frozen ? tr(" · 离线回放（fixture）") : ""}
            </p>
          </div>
          <div className="kb-head-actions">
            <button type="button" className="btn small" onClick={reload}>
              {tr("刷新")}
            </button>
            {onClose && (
              <button className="icon-btn" onClick={onClose} aria-label={tr("关闭")}>
                <Icon name="close" size={16} />
              </button>
            )}
          </div>
        </div>
      </header>

      {/* 活跃 / 已归档：默认只看活跃，归档条目不在默认视图里（用户要求：减少翻阅的数据量）。 */}
      {!error && (
        <div className="kb-tabs" role="tablist" aria-label={tr("知识库视图")}>
          <button
            type="button"
            role="tab"
            aria-selected={view === "active"}
            className={`kb-tab${view === "active" ? " on" : ""}`}
            data-kb-view="active"
            onClick={() => goView("active")}
          >
            {tr("活跃")}<span className="kb-tab-n">{activeRows.length}</span>
          </button>
          <button
            type="button"
            role="tab"
            aria-selected={view === "archived"}
            className={`kb-tab${view === "archived" ? " on" : ""}`}
            data-kb-view="archived"
            onClick={() => goView("archived")}
          >
            {tr("已归档")}<span className="kb-tab-n">{archivedRows.length}</span>
          </button>
          <span className="muted small kb-tab-note">
            {tr("已归档条目不出现在活跃视图里，但仍可按同样层级查阅正文。")}
          </span>
        </div>
      )}

      {canShare && !error && pendingLessons.length > 0 && (
        <div className="kb-note kb-pending" data-kb-pending="1">
          <b>{tr("待审核的教训 {length} 条", { length: pendingLessons.length })}</b>
          <span className="muted small">
            {tr("任务结束时由模型读平台记录写成，只在本项目里能查到。看过之后决定共享到全平台，或者留在本项目。")}
          </span>
          <ul className="kb-pending-list">
            {pendingLessons.slice(0, 8).map((e) => (
              <li key={e.ref}>
                <a href={entryHash(e)} onClick={pick ? (ev) => pick({ ...selOf(e), e: e.ref }, ev) : undefined}>
                  {e.title || tr("（无标题）")}
                </a>
                <span className="muted small"> {fmtWhen(e.created_at)}</span>
              </li>
            ))}
            {pendingLessons.length > 8 && <li className="muted small">{tr("另有 {p} 条", { p: pendingLessons.length - 8 })}</li>}
          </ul>
        </div>
      )}

      {error && (
        <p className={offline ? "kb-note" : "kb-error"} role={offline ? undefined : "alert"}>
          {offline ? error : tr("读取失败：{error}", { error })}
          <button type="button" className="btn small kb-retry" onClick={reload}>
            {tr("重试")}
          </button>
        </p>
      )}

      {!error && (
        <div className="kb-split">
          <aside className="kb-tree" aria-label={tr("知识库结构")}>
            <div className="kb-tree-head">
              <span>{tr("结构")}</span>
              <span className="muted small">
                {tr("{length} 条 · {length2} 节点", { length: rows.length, length2: tree.flat.length })}
              </span>
            </div>
            {loading && rows.length === 0 && <p className="muted small kb-pad">{tr("读取中…")}</p>}
            {!loading && rows.length === 0 && <p className="muted small kb-pad">{tr("库里现在还没有条目。")}</p>}
            {!loading && rows.length > 0 && viewRows.length === 0 && (
              <p className="muted small kb-pad" data-kb-empty={view}>
                {view === "archived" ? tr("暂无已归档条目。") : tr("当前没有活跃条目。")}
              </p>
            )}
            <ul className="kb-tree-list">
              {tree.projects.map((n) => (
                <NodeBranch key={`${n.level}:${n.key}`} node={n} sel={effSel} onPick={pick} />
              ))}
            </ul>
          </aside>

          <section className="kb-main">
            {effSel.e ? (
              <div className="kb-detail-wrap" data-kb-detail-ref={detail?.entry.ref ?? effSel.e}>
                {detailLoading && <p className="muted small">{tr("读取正文…")}</p>}
                {detailErr && <p className="kb-error">{tr("正文读取失败：{detailErr}", { detailErr })}</p>}
                {detail && (
                  <>
                    <div className="kb-node-head">
                      <h2 className="kb-detail-title">{detail.entry.title || tr("（无标题）")}</h2>
                      <a className="small" href={dirHash} onClick={pick ? (ev) => pick(dirSel, ev) : undefined}>
                        {tr("回到目录")}
                      </a>
                    </div>
                    <div className="kb-chips">
                      <span className={`kb-chip k-${detail.entry.kind}`}>
                        {KIND_LABEL[detail.entry.kind] ?? detail.entry.kind}
                      </span>
                      <span className={`kb-chip s-${detail.entry.scope}`}>
                        {SCOPE_LABEL[detail.entry.scope] ?? detail.entry.scope}
                      </span>
                      <span className={`badge ${detail.entry.status === "active" ? "badge-success" : "badge-warning"}`}>
                        {detail.entry.status}
                      </span>
                      {isArchived(detail.entry) && <span className="kb-chip kb-chip-archived">{tr("已归档")}</span>}
                      {detail.entry.shared_at && (
                        <span className="badge badge-info" title={tr("共享于 {fmtWhen}，所有项目都能查到和读取", { fmtWhen: fmtWhen(detail.entry.shared_at) })}>
                          {tr("已共享到全平台")}
                        </span>
                      )}
                      {detail.entry.kind === "lesson" && !detail.entry.reviewed_at && (
                        <span className="badge badge-warning" title={tr("还没有人审核：只在本项目里能查到")}>
                          {tr("待审核")}
                        </span>
                      )}
                      {canShare &&
                        detail.entry.kind === "lesson" &&
                        !detail.entry.reviewed_at &&
                        !detail.entry.shared_at &&
                        detail.entry.status === "active" && (
                          <button
                            type="button"
                            className="btn btn-sm"
                            disabled={shareBusy}
                            title={tr("看过了，只留在本项目：其他项目查不到，也不再出现在待审核里")}
                            onClick={async () => {
                              setShareBusy(true);
                              setShareErr(null);
                              try {
                                const r = await reviewKBEntry(detail.entry.ref);
                                setDetail({ ...detail, entry: { ...detail.entry, reviewed_at: r.reviewed_at ?? undefined } });
                                setRows((cur) =>
                                  cur.map((x) => (x.ref === detail.entry.ref ? { ...x, reviewed_at: r.reviewed_at ?? undefined } : x)),
                                );
                              } catch (err) {
                                setShareErr(errText(err));
                              } finally {
                                setShareBusy(false);
                              }
                            }}
                          >
                            {tr("留在本项目")}
                          </button>
                        )}
                      {canShare && detail.entry.scope === "project" && detail.entry.status === "active" && (
                        <button
                          type="button"
                          className="btn btn-sm"
                          disabled={shareBusy}
                          title={
                            detail.entry.shared_at
                              ? tr("取消共享：其他项目从此查不到这条")
                              : tr("共享到全平台：所有项目的智能体和人都能查到、读到这条。共享前先看一遍，去掉只属于这个项目的敏感内容")
                          }
                          onClick={async () => {
                            setShareBusy(true);
                            setShareErr(null);
                            try {
                              const r = await shareKBEntry(detail.entry.ref, !detail.entry.shared_at);
                              const reviewed = detail.entry.reviewed_at ?? new Date().toISOString();
                              setDetail({ ...detail, entry: { ...detail.entry, shared_at: r.shared_at ?? undefined, reviewed_at: reviewed } });
                              setRows((cur) => cur.map((x) => (x.ref === detail.entry.ref ? { ...x, reviewed_at: reviewed } : x)));
                            } catch (err) {
                              setShareErr(errText(err));
                            } finally {
                              setShareBusy(false);
                            }
                          }}
                        >
                          {detail.entry.shared_at ? tr("取消共享") : tr("共享到全平台")}
                        </button>
                      )}
                      {shareErr && <span className="kb-error small">{shareErr}</span>}
                      <span className="muted small">{fmtWhen(detail.entry.created_at)}</span>
                      {(detail.entry.topics ?? []).map((t) => (
                        <TopicChip key={t} id={t} m={topics} />
                      ))}
                      <span className="muted small">{detail.entry.token_count} tok</span>
                      <span className="muted small" title={tr("自使用留痕上线以来，智能体在 kb_search 结果里见到它、用 kb_read 读它的次数")}>
                        {usageText(detail.usage)}
                      </span>
                      <span className="muted small">
                        {tr("正文 {bodyLen} 字", { bodyLen })}{bodyLen > BODY_FOLD ? tr("（默认显示前 {BODY_FOLD} 字）", { BODY_FOLD }) : ""}
                      </span>
                      <code className="kb-ref">{detail.entry.ref}</code>
                    </div>
                    <dl className="kb-facts">
                      <dt>{tr("项目")}</dt>
                      <dd>
                        {tree.projects.find((p) => p.key === (detail.entry.project_id || "_"))?.label ??
                          shortId(detail.entry.project_id)}
                        <code title={detail.entry.project_id}>{shortId(detail.entry.project_id)}</code>
                      </dd>
                      <dt>{originalTeam ? tr("原团队") : tr("团队")}</dt>
                      <dd>
                        {detail.entry.team_id ? (
                          <>
                            {names.teams.get(detail.entry.team_id) ?? shortId(detail.entry.team_id)}
                            <code title={detail.entry.team_id}>{shortId(detail.entry.team_id)}</code>
                          </>
                        ) : originalTeam ? (
                          <>
                            {archivedTeamLabel(originalTeam)}
                            <code title={originalTeam.id}>{shortId(originalTeam.id)}</code>
                          </>
                        ) : (
                          <span className="muted">{tr("未归属团队")}</span>
                        )}
                      </dd>
                      {detail.entry.status === "archived" && (
                        <>
                          <dt>{tr("归档时间")}</dt>
                          <dd>{archivedAt ? fmtWhen(archivedAt) : <span className="muted">{tr("未记录")}</span>}</dd>
                        </>
                      )}
                      <dt>{tr("任务")}</dt>
                      <dd>
                        {detail.entry.mission_id ? (
                          <>
                            {names.missions.get(detail.entry.mission_id) ?? shortId(detail.entry.mission_id)}
                            <code title={detail.entry.mission_id}>{shortId(detail.entry.mission_id)}</code>
                          </>
                        ) : (
                          <span className="muted">{tr("未归属任务")}</span>
                        )}
                      </dd>
                      <dt>{tr("成员")}</dt>
                      <dd>
                        {detail.entry.agent_id ? (
                          <>
                            {detail.entry.agent_id}
                            <code>agent_id</code>
                          </>
                        ) : detail.entry.owner_user_id ? (
                          <>
                            {tr("用户 {shortId}", { shortId: shortId(detail.entry.owner_user_id) })}
                            <code>owner_user_id</code>
                          </>
                        ) : (
                          <span className="muted">{tr("未归属成员")}</span>
                        )}
                        {detail.entry.run_id && <code title={detail.entry.run_id}>run {shortId(detail.entry.run_id)}</code>}
                      </dd>
                    </dl>
                    {detail.degraded && (
                      <p className="kb-note">
                        {tr("这条已不是当前版本（status={status}，或有来源原文已删），内容仅供追溯。", { status: detail.entry.status })}
                      </p>
                    )}
                    <pre className="kb-body kb-body-detail">{shownBody}</pre>
                    <div className="kb-body-actions">
                      {!expanded && bodyLen > BODY_FOLD && (
                        <button type="button" className="btn small" onClick={() => setExpanded(true)}>
                          {tr("展开全文（共 {bodyLen} 字）", { bodyLen })}
                        </button>
                      )}
                      {expanded && (
                        <>
                          {bodyPages > 1 && (
                            <>
                              <button
                                type="button"
                                className="btn small"
                                disabled={bodyPage <= 0}
                                onClick={() => setBodyPage((p) => Math.max(0, p - 1))}
                              >
                                {tr("上一页")}
                              </button>
                              <span className="muted small">
                                {tr("第 {p}/{bodyPages} 页（每页 {BODY_PAGE} 字）", { p: bodyPage + 1, bodyPages, BODY_PAGE })}
                              </span>
                              <button
                                type="button"
                                className="btn small"
                                disabled={bodyPage >= bodyPages - 1}
                                onClick={() => setBodyPage((p) => Math.min(bodyPages - 1, p + 1))}
                              >
                                {tr("下一页")}
                              </button>
                            </>
                          )}
                          <button type="button" className="btn small" onClick={() => setExpanded(false)}>
                            {tr("收起")}
                          </button>
                        </>
                      )}
                    </div>
                    <div className="kb-src-list">
                      <strong className="small">{tr("来源（{length}）", { length: detail.sources.length })}</strong>
                      {detail.sources.length === 0 && <span className="muted small">{tr("这条没有记录来源。")}</span>}
                      {detail.sources.map((s) => (
                        <div key={`${s.kind}:${s.ref}`} className="kb-src-row">
                          <span className="kb-chip">{SOURCE_KIND_LABEL[s.kind] ?? s.kind}</span>
                          {/^https?:\/\//.test(s.ref) ? (
                            <a href={s.ref} target="_blank" rel="noopener noreferrer">
                              {s.ref}
                            </a>
                          ) : (
                            <code className="kb-src">{s.ref}</code>
                          )}
                          {!s.live && <span className="kb-src-dead">{tr("原文已删")}</span>}
                        </div>
                      ))}
                    </div>
                  </>
                )}
              </div>
            ) : (
              <>
                <div className="kb-node-head">
                  <h2>{node ? node.label : tr("全部条目")}</h2>
                  <span className="muted small">
                    {node ? tr("{p} · {count} 条", { p: LEVEL_LABEL[node.level], count: node.count }) : tr("{length} 条", { length: visible.length })}
                  </span>
                  {view === "archived" && <span className="kb-chip kb-chip-archived">{tr("已归档视图")}</span>}
                  {node && node.sources > 0 && <span className="muted small">{tr("来源合计 {sources}", { sources: node.sources })}</span>}
                  {node && node.lastAt > 0 && <span className="muted small">{tr("最近 {fmtMs}", { fmtMs: fmtMs(node.lastAt) })}</span>}
                </div>
                {node && (
                  <div className="kb-chips">
                    {node.scopes.map((s) => (
                      <span key={`s-${s.key}`} className={`kb-chip s-${s.key}`}>
                        {SCOPE_LABEL[s.key] ?? s.key} {s.n}
                      </span>
                    ))}
                    {node.kinds.map((k) => (
                      <span key={`k-${k.key}`} className={`kb-chip k-${k.key}`}>
                        {KIND_LABEL[k.key] ?? k.key} {k.n}
                      </span>
                    ))}
                  </div>
                )}
                {visible.length === 0 ? (
                  <p className="muted small kb-pad" data-kb-empty={view}>
                    {viewRows.length === 0
                      ? view === "archived"
                        ? tr("暂无已归档条目。团队被删除或条目被归档后会出现在这里，仍可查阅正文；它们不会再混进活跃视图。")
                        : tr("当前没有活跃条目。")
                      : tr("这个节点下还没有条目。")}
                  </p>
                ) : (
                  <ul className="kb-entries">
                    {visible.map((e) => (
                      <li
                        key={e.ref}
                        className={`kb-entry${isArchived(e) ? " kb-entry-archived" : ""}`}
                        data-kb-entry-ref={e.ref}
                        data-kb-archived={isArchived(e) ? "1" : undefined}
                      >
                        <a
                          className="kb-entry-title"
                          href={entryHash(e)}
                          onClick={pick ? (ev) => pick({ ...selOf(e), e: e.ref }, ev) : undefined}
                        >
                          {e.title || tr("（无标题）")}
                        </a>
                        <div className="kb-entry-meta">
                          <span className={`kb-chip k-${e.kind}`}>{KIND_LABEL[e.kind] ?? e.kind}</span>
                          <span className={`kb-chip s-${e.scope}`}>{SCOPE_LABEL[e.scope] ?? e.scope}</span>
                          {isArchived(e) && <span className="kb-chip kb-chip-archived">{tr("已归档")}</span>}
                          {e.kind === "lesson" && !e.reviewed_at && <span className="kb-chip kb-chip-pending">{tr("待审核")}</span>}
                          {(e.topics ?? []).map((t) => (
                            <TopicChip key={t} id={t} m={topics} />
                          ))}
                          <span className="muted small">{fmtWhen(e.created_at)}</span>
                          <span className="muted small">{e.token_count} tok</span>
                          <span className="muted small">{tr("来源 {source_count}", { source_count: e.source_count })}</span>
                          {e.usage && <span className="muted small">{usageText(e.usage)}</span>}
                          {e.mission_id && !effSel.m && (
                            <span className="muted small">
                              {tr("任务 {p}", { p: names.missions.get(e.mission_id) ?? shortId(e.mission_id) })}
                            </span>
                          )}
                          {e.agent_id && !effSel.a && <span className="muted small">{tr("成员 {agent_id}", { agent_id: e.agent_id })}</span>}
                        </div>
                      </li>
                    ))}
                  </ul>
                )}
              </>
            )}
          </section>
        </div>
      )}

      {showDims && (
        <section className="card kb-dims">
          <div className="card-header">
            <div>
              <h2>{tr("横向维度")}</h2>
              <p>
                {tr("这些数字都由当前视图（")}{view === "archived" ? tr("已归档") : tr("活跃")}{tr("）的 {length} 条条目算出来 （不是写死的常量）：scope、kind、来源类型、按天分布。已归档条目单独一个视图，不混进活跃的统计里。 已知限制：现役列表接口如果还不认", { length: viewRows.length })} <code>archived</code> {tr("参数（需要更新后端），归档视图会是空状态—— 归档条目按")} <code>status</code> / <code>archived_at</code> {tr("在前端分区，接口一旦返回它们就会自动出现。")}
              </p>
            </div>
          </div>
          <div className="card-body kb-dim-grid">
            <DimBlock title={tr("scope（范围）")} items={dims.scopes} total={rows.length} label={(k) => SCOPE_LABEL[k] ?? k} />
            <DimBlock title={tr("kind（类型）")} items={dims.kinds} total={rows.length} label={(k) => KIND_LABEL[k] ?? k} />
            <DimBlock
              title={tr("来源类型")}
              items={dims.sourceKinds}
              total={dims.sources}
              label={(k) => SOURCE_KIND_LABEL[k] ?? k}
              unit={tr("条")}
            />
            <DimBlock title={tr("按天分布（本地时区）")} items={dims.days} total={rows.length} label={(k) => k} unit={tr("条")} />
            <p className="kb-dim-note muted small">
              {tr("时间范围 {fmtMs} → {fmtMs2}（本地时区）；来源合计 {sources} 条； 已补全来源类型的条目 {withSourceKinds}/{length}；未归类（没有可归路径）{unclassified} 条。", { fmtMs: fmtMs(dims.firstAt), fmtMs2: fmtMs(dims.lastAt), sources: dims.sources, withSourceKinds: dims.withSourceKinds, length: rows.length, unclassified: tree.unclassified })}
            </p>
          </div>
        </section>
      )}
    </div>
  );
}
