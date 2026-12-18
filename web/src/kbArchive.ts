// 归档来历只用于历史显示，不回填 team_id，也不参与读取权限判断。
export type KBArchiveFields = {
  status?: string;
  team_id?: string | null;
  archived_at?: string;
  meta?: unknown;
};

export type ArchivedTeam = { id: string; name?: string };

function metaOf(e: KBArchiveFields): Record<string, unknown> {
  return e.meta !== null && typeof e.meta === "object" && !Array.isArray(e.meta)
    ? (e.meta as Record<string, unknown>)
    : {};
}

function text(value: unknown): string | undefined {
  return typeof value === "string" && value.trim() ? value.trim() : undefined;
}

/** 只有明确归档且没有当前团队的条目，才可用触发器保存的原团队作历史分组。 */
export function archivedTeamOf(e: KBArchiveFields): ArchivedTeam | null {
  if (e.status !== "archived" || e.team_id) return null;
  const meta = metaOf(e);
  const id = text(meta.archived_from_team_id);
  if (!id || !/^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i.test(id)) return null;
  return { id: id.toLowerCase(), name: text(meta.archived_from_team) };
}

/** 缺失或无效时间不猜测；当前数据库把归档时间写在 meta 中。 */
export function archiveTimeOf(e: KBArchiveFields): string | undefined {
  if (e.status !== "archived") return undefined;
  for (const value of [e.archived_at, metaOf(e).archived_at]) {
    const time = text(value);
    if (
      time &&
      /^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:Z|[+-]\d{2}:\d{2})$/i.test(time) &&
      Number.isFinite(Date.parse(time))
    ) return time;
  }
  return undefined;
}

/** 保持页面已有的分区规则：非 active 状态也留在历史视图中。 */
export function isArchived(e: { status?: string; archived_at?: string }): boolean {
  if (e.archived_at) return true;
  if (!e.status) return false;
  return e.status !== "active";
}
