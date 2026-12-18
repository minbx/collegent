import type * as auth from "./gen/auth";
import type * as core from "./gen/core";
import { locale, tr } from "./i18n";

export const statusLabel: Record<string, string> = {
  running: tr("进行中"),
  succeeded: tr("已完成"),
  failed: tr("失败"),
  refused: tr("模型拒答"),
  cancelled: tr("已取消"),
  paused: tr("已暂停"),
  exhausted: tr("达到轮次上限"),
};

export function usd(n: number): string {
  if (!n) return "$0";
  if (n < 0.01) return `$${n.toFixed(4)}`;
  return `$${n.toFixed(2)}`;
}

/** 大数换单位：1 万以下照写（带千分位），往上依次 k、M、B。token 数和次数都用它。 */
export function count(n: number): string {
  if (n >= 1e9) return `${(n / 1e9).toFixed(2)}B`;
  if (n >= 1e6) return `${(n / 1e6).toFixed(2)}M`;
  if (n >= 1e4) return `${(n / 1e3).toFixed(1)}k`;
  return n.toLocaleString("en-US");
}

/** 一次用量的 token 总数（输入、输出、缓存读写加起来），换好单位。 */
export function tokens(u?: core.Usage): string {
  if (!u) return "0";
  return count(u.input_tokens + u.output_tokens + u.cache_read_tokens + u.cache_write_tokens);
}

export function ago(iso: string): string {
  const s = (Date.now() - new Date(iso).getTime()) / 1000;
  if (s < 60) return tr("刚刚");
  if (s < 3600) return tr("{floor} 分钟前", { floor: Math.floor(s / 60) });
  if (s < 86400) return tr("{floor} 小时前", { floor: Math.floor(s / 3600) });
  return new Date(iso).toLocaleDateString(locale);
}

/** A run's working time: seconds under a minute, minutes with one decimal under an hour, then hours and minutes. */
export function duration(n: number): string {
  if (n < 60_000) return tr("{n} 秒", { n: Math.round(n / 1000) });
  if (n < 3_600_000) return tr("{n} 分钟", { n: (n / 60_000).toFixed(1) });
  return tr("{h} 小时 {m} 分", { h: Math.floor(n / 3_600_000), m: Math.floor((n % 3_600_000) / 60_000) });
}

export function ms(n: number): string {
  return n < 1000 ? `${n} ms` : `${(n / 1000).toFixed(1)} s`;
}

export function host(url: string): string {
  try {
    return new URL(url).host.replace(/^www\./, "");
  } catch {
    return url;
  }
}

export function parseJSON<T>(s: string): T | null {
  try {
    return JSON.parse(s) as T;
  } catch {
    return null;
  }
}

/** Kinds of work (core.DutyKinds), in display order. */
export const dutyKinds = ["research", "code", "test", "review", "analysis", "writing", "other"] as const;
export const dutyKindLabel: Record<string, string> = {
  research: tr("检索调研"),
  code: tr("编码实现"),
  test: tr("测试复现"),
  review: tr("审查复核"),
  analysis: tr("数据分析"),
  writing: tr("写作整理"),
  other: tr("其他"),
};

export const roleLabel: Record<string, string> = {
  admin: tr("管理员"),
  operator: tr("操作员"),
  scorer: tr("评分员"),
  viewer: tr("只读"),
};

const rank: Record<string, number> = { viewer: 1, scorer: 1, operator: 2, admin: 3 };

/** Whether user has at least role need. */
export function can(user: auth.User, need: "viewer" | "operator" | "admin"): boolean {
  return (rank[user.role] ?? 0) >= rank[need];
}

export const agentStateLabel: Record<string, string> = {
  working: tr("工作中"),
  waiting: tr("等待汇报"),
  idle: tr("空闲"),
  done: tr("已结束"),
  "": tr("未开始"),
};

export const roleName: Record<string, string> = { leader: tr("队长"), member: tr("队员"), solo: tr("单智能体") };

export const noteKindLabel: Record<string, string> = { clue: tr("线索"), inference: tr("推断"), question: tr("疑点"), decision: tr("决定") };

/** Whether a note rests on something the platform checked: its own web
 *  sources, commands (c…) or NAS files, or — for an inference or decision —
 *  a live note that does. Mirrors noteIsEvidence on the server: a review
 *  alone does not give a note evidence. */
export function noteHasEvidence(n: core.Note, byID: Map<string, core.Note>): boolean {
  const live = (x: core.Note) => x.status !== "rejected" && !x.superseded_by;
  const direct = (x: core.Note) => (x.source_ids ?? []).length + (x.commands ?? []).length + (x.files ?? []).length > 0;
  if (!live(n)) return false;
  if (direct(n)) return true;
  if (n.kind === "inference" || n.kind === "decision") {
    return (n.based_on ?? []).some((id) => {
      const b = byID.get(id);
      return !!b && live(b) && direct(b);
    });
  }
  return false;
}
export const noteStatusLabel: Record<string, string> = { open: tr("待审核"), verified: tr("已核实"), disputed: tr("有争议"), rejected: tr("已排除") };
export const noteStatusBadge: Record<string, string> = { open: "", verified: "badge-success", disputed: "badge-warning", rejected: "badge-danger" };
export const missionKindLabel: Record<string, string> = { solo: tr("单智能体"), team: tr("单团队"), contest: tr("同题竞赛") };
export const missionModeLabel: Record<string, string> = { contest: tr("同题竞赛"), collab: tr("协作"), split: tr("分工"), review: tr("挑错") };
export const stageLabel: Record<string, string> = { target: tr("执行"), review: tr("核查"), response: tr("回应修订") };

/** What kind of mission this is: its collaboration mode, or solo / one team. */
export function missionType(m: { kind: string; mode: string }): string {
  return missionModeLabel[m.mode] ?? missionKindLabel[m.kind] ?? m.kind;
}

/**
 * A task's short title: the label written for it, or, until there is one,
 * the first sentence of the task text.
 */
export function taskLabel(label: string | undefined, text: string): string {
  if (label) return label;
  const t = text
    .replace(/^\s*【[^】]{1,8}】\s*/, "")
    .split(/\n|(?<=[。！？!?])/)[0]
    .trim();
  const r = Array.from(t || text.trim());
  return r.length > 40 ? r.slice(0, 40).join("") + "…" : r.join("");
}
