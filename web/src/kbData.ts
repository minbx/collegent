import { tr } from "./i18n";
// 知识库的取数层：只用两个只读 GET，自己写 fetch。
//
// 为什么不用 web/src/api.ts：那个文件正被别的任务改（git status 里是 M），
// 本任务对它一个字节都不动；这里自己拼请求，行为与它一致（credentials: same-origin
// + X-Requested-With: fetch —— 后者是后端 CSRF 中间件要求的）。
//
// 接口事实（internal/api/kb.go，只读，未改）：
//   GET /api/kb/entries?kind=…&scope=…&q=…&limit=…&offset=…
//       limit 默认 200、上限 500（:35-36），超出静默夹到 500；
//       kind 不传时只给 lesson,summary,progress,note；detail / conv_summary 要显式指定。
//       响应外壳 {entries,total,truncated,limit,offset}，truncated = offset+len < total。
//       列表行**没有** mission_id / agent_id / run_id（只有 detail 有）。
//       archived=active|only|all，默认只给 active；页面请求 all 后自行分区。
//       meta 含触发器保存的归档来历；只用于显示，不是当前团队关联。
//   GET /api/kb/entries/{ref}
//       {entry:{…,mission_id,agent_id,owner_user_id,run_id,body,…}, sources:[{kind,ref,live}], degraded}
//
// 验收钩子 window.__KB_FIXTURE__：只用于离线回放历史数据（例如 133 条的备份快照）。
// 普通用户不会设置它，页面走真实网络请求；设置了就完全不发请求、直接用注入的数据
// 渲染，这样验收方可以在不改库、不改后端的前提下核对分组与可达性。

export type KBKind = "lesson" | "summary" | "progress" | "note" | "detail" | "conv_summary";

export { isArchived } from "./kbArchive";

/** 全部条目类型都取回，包含必须显式指定的 detail / conv_summary。 */
export const ALL_KINDS: KBKind[] = ["lesson", "summary", "progress", "note", "detail", "conv_summary"];

/** 列表接口的硬上限（kbListMaxLimit）。 */
export const PAGE_LIMIT = 500;

export class KBHttpError extends Error {
  constructor(
    message: string,
    public status: number,
  ) {
    super(message);
  }
}

/** How often agents met an entry (kb_access_log): in kb_search results, read with kb_read, read from another project. */
export type KBUsage = { search_hits: number; reads: number; cross_project_reads: number };

export type KBListRow = {
  ref: string;
  title: string;
  kind: string;
  scope: string;
  project_id: string;
  team_id?: string;
  /** 原始 JSON 元数据；使用归档来历前须校验字段类型。 */
  meta?: unknown;
  token_count: number;
  status: string;
  source_count: number;
  created_at: string;
  /** 智能体用过它几次；没人用过时没有这个字段。 */
  usage?: KBUsage;
  /** 有人审核过（共享或留在本项目）的时间；待审核的教训没有这个字段。 */
  reviewed_at?: string;
  /** 主题标签：MITRE CWE View-699 的分类编号（如 CWE-411），或 ACM CCS 2012 的概念编号（如 ACM-10003123）。 */
  topics?: string[];
  /** 归档标记：新接口可能给 archived_at；旧接口只有 status（archived / superseded）。 */
  archived_at?: string;
  /** 后端将来若把结构字段放进列表，这两个会直接有值（本任务不依赖它）。 */
  mission_id?: string;
  agent_id?: string;
  run_id?: string;
  owner_user_id?: string;
};

export type KBListPage = { offset: number; requested: number; got: number; total: number };

export type KBListAll = { rows: KBListRow[]; total: number; pages: KBListPage[] };

export type KBSourceRef = { kind: string; ref: string; live: boolean };

export type KBEntryFull = {
  ref: string;
  id: string;
  title: string;
  kind: string;
  scope: string;
  project_id: string;
  team_id?: string;
  agent_id?: string;
  owner_user_id?: string;
  run_id?: string;
  mission_id?: string;
  body: string;
  token_count: number;
  status: string;
  searchable: boolean;
  meta?: unknown;
  /** 归档标记（新接口）；旧接口用 status 判断。 */
  archived_at?: string;
  created_at: string;
  updated_at: string;
  /** 管理员共享到全平台的时间（只有项目级条目可以共享）。 */
  shared_at?: string;
  /** 有人审核过（共享或留在本项目）的时间。 */
  reviewed_at?: string;
  /** 主题标签：CWE View-699 或 ACM CCS 2012 的编号。 */
  topics?: string[];
};

export type KBEntryDetail = { entry: KBEntryFull; sources: KBSourceRef[]; degraded: boolean; usage?: KBUsage };

export type KBNamesRaw = {
  projects: { id: string; name: string }[];
  teams: { id: string; name: string }[];
  /** /api/missions 的形状是 [{mission:{…},runs:[…],notes:N}]，这里只要 mission 段。 */
  missions: { mission: { id: string; label?: string; title?: string } }[];
};

type Fixture = {
  entries: KBListRow[];
  details?: Record<string, KBEntryDetail>;
  missions?: { mission: { id: string; label?: string; title?: string } }[];
  teams?: { id: string; name: string }[];
  projects?: { id: string; name: string }[];
};

function fixture(): Fixture | null {
  const f = (window as unknown as { __KB_FIXTURE__?: Fixture }).__KB_FIXTURE__;
  return f && Array.isArray(f.entries) ? f : null;
}

async function getJSON<T>(url: string): Promise<T> {
  const res = await fetch(url, {
    credentials: "same-origin",
    headers: { "X-Requested-With": "fetch" },
  });
  if (res.status === 204) return undefined as T;
  const body = (await res.json().catch(() => null)) as { error?: string } | null;
  if (!res.ok) {
    const msg = body?.error ?? `HTTP ${res.status}`;
    throw new KBHttpError(msg, res.status);
  }
  return body as T;
}

function query(params: Record<string, string | number | undefined>): string {
  const q = new URLSearchParams();
  for (const [k, v] of Object.entries(params)) {
    if (v === undefined || v === "") continue;
    q.set(k, String(v));
  }
  const s = q.toString();
  return s ? `?${s}` : "";
}

/**
 * 拉全量：按 offset 翻页直到 truncated=false（或拿满 total）。
 * limit 上限 500，所以 500 条以内只要一次；再多就多页。
 */
export async function fetchAllEntries(): Promise<KBListAll> {
  const f = fixture();
  if (f) {
    const total = f.entries.length;
    return { rows: f.entries.slice(), total, pages: [{ offset: 0, requested: total, got: total, total }] };
  }
  const rows: KBListRow[] = [];
  const pages: KBListPage[] = [];
  let offset = 0;
  let total = 0;
  for (let i = 0; i < 40; i += 1) {
    const res = await getJSON<KBListRow[] & { entries: KBListRow[]; total: number; truncated: boolean }>(
      // archived=all：后端支持时（需要更新后端）连归档条目一起取回，前端自己分区；
      // 不支持时该参数被忽略、只回 active，行为仍然正确（归档区为空而不是报错）。
      `/api/kb/entries${query({ kind: ALL_KINDS.join(","), archived: "all", limit: PAGE_LIMIT, offset })}`,
    );
    const got = res.entries ?? [];
    total = res.total ?? 0;
    pages.push({ offset, requested: PAGE_LIMIT, got: got.length, total });
    for (const e of got) rows.push({ ...e, source_count: e.source_count ?? 0 });
    if (!res.truncated || got.length === 0) break;
    offset += got.length;
  }
  return { rows, total, pages };
}

/** 一条条目的详情（正文 + 来源）。 */
export async function getEntry(ref: string): Promise<KBEntryDetail> {
  const f = fixture();
  if (f) {
    const d = f.details?.[ref];
    if (d) return d;
    throw new KBHttpError(tr("fixture 里没有这条的详情"), 404);
  }
  return getJSON<KBEntryDetail>(`/api/kb/entries/${encodeURIComponent(ref)}`);
}

/**
 * 名称表。任何一个接口不可用都只是退化成 id 前 8 位，不影响结构。
 * /api/missions 默认只回 100 条（internal/api/missions.go:16-19），所以显式要 200。
 */
export async function loadNames(): Promise<KBNamesRaw> {
  const f = fixture();
  if (f) {
    return { projects: f.projects ?? [], teams: f.teams ?? [], missions: f.missions ?? [] };
  }
  const [teams, projects, missions] = await Promise.all([
    getJSON<{ id: string; name: string }[]>("/api/teams").catch(() => []),
    getJSON<{ id: string; name: string }[]>("/api/projects").catch(() => []),
    getJSON<{ mission: { id: string; label?: string; title?: string } }[]>("/api/missions?limit=200").catch(() => []),
  ]);
  return { projects, teams, missions };
}

/** 只读地告诉页面：当前是不是 fixture 回放模式（用于页面上明示，避免误判成真实数据）。 */
export function fixtureMode(): boolean {
  return fixture() !== null;
}
