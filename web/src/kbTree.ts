// 知识库的结构：项目 → 团队 → 任务 → 成员 → 条目，全部由条目自身的列决定。
//
// 这是**纯函数**模块（不碰 React、不发请求），因为页面必须能证明两件事：
//   1. 每条条目恰好落在一条路径上（不重不漏）；
//   2. 每一级显示的数字是该子树里**真实条目数**，不是子节点个数。
// 抽出来后既能在页面里用，也能从控制台 / 验收脚本（window.__KB_TREE__）直接核对。
//
// 字段说明（为什么 KBRow 里会有 mission_id / agent_id）：
//   GET /api/kb/entries 的列表响应**没有** mission_id / agent_id / run_id
//   （只有 GET /api/kb/entries/{ref} 才有）。所以 KBPanel 会为每条条目补一次
//   详情请求，只留下这几个结构字段（body 丢弃）。把字段加到列表 DTO 上是后端
//   改动、要重新部署后端才生效，本任务只改前端，故不改后端。

import { archivedTeamOf, isArchived } from "./kbArchive";
import type { ArchivedTeam } from "./kbArchive";
import { tr } from "./i18n";

const DELETED_TEAM_SUFFIX = tr("（已删除）");

/** 一个条目在树里需要的全部结构字段。 */
export type KBRow = {
  ref: string;
  title: string;
  kind: string;
  scope: string;
  project_id: string;
  team_id?: string;
  /** 归档来源保留为历史信息，绝不冒充仍有效的 team_id。 */
  meta?: unknown;
  mission_id?: string;
  agent_id?: string;
  owner_user_id?: string;
  run_id?: string;
  token_count: number;
  status: string;
  /** 归档标记（契约里的 archived_at）；旧接口没有这个字段时靠 status 判断。 */
  archived_at?: string;
  source_count: number;
  /** 有人审核过的时间；待审核的教训为空 */
  reviewed_at?: string;
  /** 主题标签（CWE View-699 或 ACM CCS 2012 的编号） */
  topics?: string[];
  /** 智能体用过它几次（kb_access_log）；没人用过时为空 */
  usage?: { search_hits: number; reads: number; cross_project_reads: number };
  /** 来源类型（来自详情接口的 sources[].kind）；列表接口没有，未补全时为空 */
  source_kinds?: string[];
  created_at: string;
  /** true = 结构字段已从详情接口取到 */
  structLoaded?: boolean;
};

/** 名称表：解析不到名字时由 labelOf() 退化成 id 前 8 位，绝不显示空白。 */
export type KBNames = {
  projects: Map<string, string>;
  teams: Map<string, string>;
  missions: Map<string, string>;
};

export const emptyNames = (): KBNames => ({
  projects: new Map(),
  teams: new Map(),
  missions: new Map(),
});

/** 「未归属」桶的键：无当前/历史团队、无任务、或无成员标识。 */
export const UNASSIGNED = "_";
/** 本页的根 hash。 */
export const ROOT_HASH = "#/kb";

export type Level = "project" | "team" | "mission" | "agent";

/** 由上到下的层级顺序；长度即树的深度。 */
export const LEVELS: Level[] = ["project", "team", "mission", "agent"];

export const LEVEL_LABEL: Record<Level, string> = {
  project: tr("项目"),
  team: tr("团队"),
  mission: tr("任务"),
  agent: tr("成员"),
};

/** 层级 → hash 查询参数名：p / t / m / a（e 是条目）。 */
const PARAM: Record<Level, "p" | "t" | "m" | "a"> = {
  project: "p",
  team: "t",
  mission: "m",
  agent: "a",
};

/**
 * 当前选中的路径；e = 打开的那条条目。
 * arch = "1" 表示正在看「已归档」视图（缺省 = 活跃视图）。它只影响列哪些条目，
 * 不参与层级分组的键（分组永远只看 project/team/mission/agent）。
 */
export type Selection = { p?: string; t?: string; m?: string; a?: string; e?: string; arch?: string };

/** 名称解析不到时只显示前 8 位（uuid 前缀足够区分，且不会出现空白）。 */
export function shortId(id: string): string {
  return id.length > 8 ? id.slice(0, 8) : id;
}

export function teamKeyOf(e: KBRow): string {
  return e.team_id || archivedTeamOf(e)?.id || UNASSIGNED;
}

export function archivedTeamLabel(team: ArchivedTeam): string {
  return `${team.name || shortId(team.id)}${DELETED_TEAM_SUFFIX}`;
}

export function missionKeyOf(e: KBRow): string {
  return e.mission_id ? e.mission_id : UNASSIGNED;
}

/** agent_id 是 run 内的座位名（member-1 / commander …）；人类个人库退到 owner_user_id。 */
export function agentKeyOf(e: KBRow): string {
  if (e.agent_id) return e.agent_id;
  if (e.owner_user_id) return `u:${e.owner_user_id}`;
  return UNASSIGNED;
}

export function keyOf(level: Level, e: KBRow): string {
  switch (level) {
    case "project":
      return e.project_id ? e.project_id : UNASSIGNED;
    case "team":
      return teamKeyOf(e);
    case "mission":
      return missionKeyOf(e);
    case "agent":
      return agentKeyOf(e);
  }
}

/** 名称：先查表，查不到用 id 前 8 位；「未归属」桶有固定文案。 */
export function labelOf(level: Level, key: string, names: KBNames): string {
  if (key === UNASSIGNED) {
    switch (level) {
      case "project":
        return tr("未归属项目");
      case "team":
        return tr("未归属团队");
      case "mission":
        return tr("未归属任务");
      case "agent":
        return tr("未归属成员");
    }
  }
  const table =
    level === "project" ? names.projects : level === "team" ? names.teams : level === "mission" ? names.missions : null;
  const hit = table ? table.get(key) : undefined;
  if (hit) return hit;
  if (level === "agent" && key.startsWith("u:")) return tr("用户 {shortId}", { shortId: shortId(key.slice(2)) });
  return shortId(key);
}

/** 把选择变成一个 hash（只有目录部分，不含 e）。 */
export function hashFor(sel: Selection): string {
  const q = new URLSearchParams();
  if (sel.p) q.set("p", sel.p);
  if (sel.t) q.set("t", sel.t);
  if (sel.m) q.set("m", sel.m);
  if (sel.a) q.set("a", sel.a);
  if (sel.e) q.set("e", sel.e);
  if (sel.arch) q.set("arch", sel.arch);
  const tail = q.toString();
  return tail ? `${ROOT_HASH}?${tail}` : ROOT_HASH;
}

/** 一条条目所在的路径（不含 e）。 */
export function selOf(e: KBRow): Selection {
  return {
    p: e.project_id ? e.project_id : UNASSIGNED,
    t: teamKeyOf(e),
    m: missionKeyOf(e),
    a: agentKeyOf(e),
    arch: isArchived(e) ? "1" : undefined,
  };
}

/** 一条条目的完整深链接（末段 &e=<ref>）。 */
export function entryHash(e: KBRow): string {
  return hashFor({ ...selOf(e), e: e.ref });
}

/** 解析 location.hash（形如 ``#/kb?p=..&t=..&m=..&a=..&e=..``）。 */
export function parseHash(hash: string): Selection {
  const raw = hash || "";
  const i = raw.indexOf("?");
  if (i < 0) return {};
  const q = new URLSearchParams(raw.slice(i + 1));
  const out: Selection = {};
  const take = (name: keyof Selection): void => {
    const v = q.get(name);
    if (v) out[name] = v;
  };
  take("p");
  take("t");
  take("m");
  take("a");
  take("e");
  take("arch");
  return out;
}

/** 条目是否在所选路径下（只比较目录部分，e 不影响）。 */
export function matches(e: KBRow, sel: Selection): boolean {
  if (sel.p && keyOf("project", e) !== sel.p) return false;
  if (sel.t && teamKeyOf(e) !== sel.t) return false;
  if (sel.m && missionKeyOf(e) !== sel.m) return false;
  if (sel.a && agentKeyOf(e) !== sel.a) return false;
  return true;
}

/** 条目列表 → 树上的一段路径（面包屑最后一段之后的那些）。 */
export function stepsOf(sel: Selection): { level: Level; key: string }[] {
  const out: { level: Level; key: string }[] = [];
  if (sel.p) out.push({ level: "project", key: sel.p });
  if (sel.t) out.push({ level: "team", key: sel.t });
  if (sel.m) out.push({ level: "mission", key: sel.m });
  if (sel.a) out.push({ level: "agent", key: sel.a });
  return out;
}

export type Dim = { key: string; n: number };

export type KBNode = {
  level: Level;
  /** id 或 "_" */
  key: string;
  label: string;
  /** 仅历史显示节点，不表示团队仍存在，也不用于授权或团队操作。 */
  archivedTeam?: boolean;
  /** 选中这个节点用的 hash */
  path: string;
  /** 选中这个节点对应的选择（沙盘浮层里不写 hash，用它做本地导航） */
  selection: Selection;
  /** 该子树里的真实条目数（不是子节点数） */
  count: number;
  kinds: Dim[];
  scopes: Dim[];
  /** 子树里来源条数合计 */
  sources: number;
  /** 子树里最新一条的时间（ms） */
  lastAt: number;
  children: KBNode[];
};

/** 比较目录键而非 hash 前缀；arch/e 排在 hash 末尾，不能作为目录前缀判断。 */
export function nodeOnPath(node: KBNode, sel: Selection): boolean {
  return (["p", "t", "m", "a"] as const).every((key) => !node.selection[key] || node.selection[key] === sel[key]);
}

export type KBTree = {
  projects: KBNode[];
  /** 深度优先铺平的节点表（给 data-kb-* 与 window.__KB_TREE__ 用） */
  flat: KBNode[];
  /** 每条条目的完整深链接 */
  paths: { ref: string; path: string; title: string }[];
  /** project_id 为空的条目数（DB 里 NOT NULL，正常应为 0） */
  unclassified: number;
  total: number;
};

function tally(rows: KBRow[], pick: (e: KBRow) => string): Dim[] {
  const m = new Map<string, number>();
  for (const e of rows) {
    const k = pick(e);
    m.set(k, (m.get(k) ?? 0) + 1);
  }
  return [...m.entries()]
    .map(([key, n]) => ({ key, n }))
    .sort((a, b) => b.n - a.n || a.key.localeCompare(b.key));
}

function newest(rows: KBRow[]): number {
  let t = 0;
  for (const e of rows) {
    const v = Date.parse(e.created_at);
    if (!Number.isNaN(v) && v > t) t = v;
  }
  return t;
}

/** 加长前缀的上限（UUID 文本总长）。 */
const MAX_ID_LEN = 36;

/** 兄弟节点里 label 撞了（且都是 id 兜底名）时，逐步加长前缀直到互相区分。 */
function uniquifyLabels(nodes: KBNode[]): void {
  const byLabel = new Map<string, KBNode[]>();
  for (const n of nodes) {
    const suffix = n.archivedTeam ? DELETED_TEAM_SUFFIX : "";
    if (n.label !== shortId(n.key) + suffix) continue; // 有真名字的不动
    const list = byLabel.get(n.label);
    if (list) list.push(n);
    else byLabel.set(n.label, [n]);
  }
  for (const list of byLabel.values()) {
    if (list.length < 2) continue;
    for (let len = 10; len <= MAX_ID_LEN; len += 2) {
      const seen = new Set<string>();
      let unique = true;
      for (const n of list) {
        const s = n.key.slice(0, len);
        if (seen.has(s)) {
          unique = false;
          break;
        }
        seen.add(s);
      }
      if (unique) {
        for (const n of list) n.label = n.key.slice(0, len) + (n.archivedTeam ? DELETED_TEAM_SUFFIX : "");
        break;
      }
    }
  }
  // 团队可删除后重建同名，再次删除；同名历史节点用真实 ID 区分，不能按名字合并。
  const counts = new Map<string, number>();
  for (const n of nodes) counts.set(n.label, (counts.get(n.label) ?? 0) + 1);
  for (const n of nodes) {
    if (n.archivedTeam && (counts.get(n.label) ?? 0) > 1) n.label += ` · ${n.key}`;
  }
}

/**
 * 建树。分组键来自条目自身；归档且无当前团队时，团队层使用保留的原团队 ID。
 * 「未归属」桶永远排在最后，但**不会被隐藏**（回填后它会很大）。
 */
export function buildKBTree(rows: KBRow[], names: KBNames, archivedView = false): KBTree {
  const unclassified = rows.filter((e) => !e.project_id).length;

  const build = (subset: KBRow[], depth: number, sel: Selection): KBNode[] => {
    const level = LEVELS[depth];
    const groups = new Map<string, KBRow[]>();
    for (const e of subset) {
      const k = keyOf(level, e);
      const arr = groups.get(k);
      if (arr) arr.push(e);
      else groups.set(k, [e]);
    }
    const nodes: KBNode[] = [];
    for (const [key, group] of groups) {
      const mySel: Selection = { ...sel, [PARAM[level]]: key };
      const origin = level === "team" && group.every((e) => !e.team_id)
        ? group.map(archivedTeamOf).find((team) => team?.id === key)
        : undefined;
      nodes.push({
        level,
        key,
        label: origin ? archivedTeamLabel(origin) : labelOf(level, key, names),
        archivedTeam: origin ? true : undefined,
        path: hashFor(mySel),
        selection: mySel,
        count: group.length,
        kinds: tally(group, (e) => e.kind),
        scopes: tally(group, (e) => e.scope),
        sources: group.reduce((n, e) => n + (e.source_count || 0), 0),
        lastAt: newest(group),
        children: depth + 1 < LEVELS.length ? build(group, depth + 1, mySel) : [],
      });
    }
    // 名字解析不到时显示 id 前 8 位；uuidv7 同一毫秒生成的 id 前 8 位会相同
    // （真实数据里就有两个 team 都从 01a1de0d… 开始），那样会出现两个同名节点、
    // 用户分不清。这里只在「撞名且都是兜底 id」时把前缀加长到能区分。
    uniquifyLabels(nodes);
    // 「未归属」永远最后；其余按条目数从多到少，再按名字。
    nodes.sort((a, b) => {
      const ua = a.key === UNASSIGNED ? 1 : 0;
      const ub = b.key === UNASSIGNED ? 1 : 0;
      return ua - ub || b.count - a.count || a.label.localeCompare(b.label);
    });
    return nodes;
  };

  const projects = build(rows, 0, archivedView ? { arch: "1" } : {});
  const flat: KBNode[] = [];
  const walk = (ns: KBNode[]): void => {
    for (const n of ns) {
      flat.push(n);
      walk(n.children);
    }
  };
  walk(projects);

  const paths = rows.map((e) => ({ ref: e.ref, path: entryHash(e), title: e.title || tr("（无标题）") }));
  return { projects, flat, paths, unclassified, total: rows.length };
}

/** 沿选择走一遍，拿到当前节点（找不到返回 null，例如手改 hash 的失效 id）。 */
export function currentNode(tree: KBTree, sel: Selection): KBNode | null {
  const steps = stepsOf(sel);
  if (steps.length === 0) return null;
  let nodes = tree.projects;
  let found: KBNode | null = null;
  for (const step of steps) {
    const node = nodes.find((n) => n.key === step.key) ?? null;
    if (!node) return found;
    found = node;
    nodes = node.children;
  }
  return found;
}

export type Crumb = { label: string; href?: string };

/** 面包屑：每级可点；「未归属」段照样出现。 */
export function trailFor(tree: KBTree, sel: Selection, names: KBNames): Crumb[] {
  const out: Crumb[] = [{ label: tr("知识库"), href: hashFor({ arch: sel.arch }) }];
  const acc: Selection = { arch: sel.arch };
  let nodes = tree.projects;
  for (const step of stepsOf(sel)) {
    acc[PARAM[step.level]] = step.key;
    const node = nodes.find((n) => n.key === step.key);
    out.push({
      label: node ? node.label : labelOf(step.level, step.key, names),
      href: node ? node.path : hashFor({ ...acc }),
    });
    nodes = node ? node.children : [];
  }
  if (sel.e) out.push({ label: tr("条目 {shortId}", { shortId: shortId(sel.e) }) });
  return out;
}

/** 本地日期（YYYY-MM-DD）。注意：接口时间是 UTC 的 Z 串，必须走 Date 换算，不能切字符串。 */
export function localDay(iso: string): string {
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return tr("未知");
  const p = (n: number): string => String(n).padStart(2, "0");
  return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())}`;
}

export type Dimensions = {
  scopes: Dim[];
  kinds: Dim[];
  sourceKinds: Dim[];
  /** 按本地天分布，升序 */
  days: Dim[];
  sources: number;
  firstAt: number;
  lastAt: number;
  /** 已补全详情（= 有 source_kinds）的条目数 */
  withSourceKinds: number;
};

/**
 * 横向维度：scope / kind / 来源类型 / 按天分布。
 * 这些全部由条目算出来，不是写死的常量；时间按本地时区归天（见 localDay）。
 */
export function measure(rows: KBRow[]): Dimensions {
  const sourceKinds = new Map<string, number>();
  let withSourceKinds = 0;
  for (const e of rows) {
    if (!e.source_kinds) continue;
    withSourceKinds += 1;
    for (const k of e.source_kinds) sourceKinds.set(k, (sourceKinds.get(k) ?? 0) + 1);
  }
  const days = new Map<string, number>();
  for (const e of rows) {
    const d = localDay(e.created_at);
    days.set(d, (days.get(d) ?? 0) + 1);
  }
  return {
    scopes: tally(rows, (e) => e.scope),
    kinds: tally(rows, (e) => e.kind),
    sourceKinds: [...sourceKinds.entries()]
      .map(([key, n]) => ({ key, n }))
      .sort((a, b) => b.n - a.n || a.key.localeCompare(b.key)),
    days: [...days.entries()].map(([key, n]) => ({ key, n })).sort((a, b) => a.key.localeCompare(b.key)),
    sources: rows.reduce((n, e) => n + (e.source_count || 0), 0),
    firstAt: rows.length ? Math.min(...rows.map((e) => Date.parse(e.created_at)).filter((v) => !Number.isNaN(v))) : 0,
    lastAt: newest(rows),
    withSourceKinds,
  };
}

// （本文件被 KBPanel 与验收脚本共同使用；改完记得看一眼 dev server 是否重编译。）
