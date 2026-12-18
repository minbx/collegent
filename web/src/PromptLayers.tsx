import { useEffect, useState } from "react";
import { getPromptLayer, promptLayerVersions, savePromptLayer } from "./api";
import { ago } from "./format";
import type * as api from "./gen/api";
import type * as core from "./gen/core";
import { Icon } from "./ui";
import { tr } from "./i18n";

const fromLabel: Record<string, string> = {
  project: tr("本项目的提示词"),
  default: tr("所有项目的默认提示词"),
  builtin: tr("内置默认提示词"),
};

/** Who made a change, as people read it. */
export function authorLabel(a: string) {
  if (a.startsWith("commander:")) return <a href={`#/chat/${a.slice(10)}`}>{tr("主智能体")}</a>;
  if (a.startsWith("user:")) return <>{a.slice(5)}</>;
  return <>{a || "—"}</>;
}

/**
 * The prompt templates of a project (team unset) or a team: each role shows
 * whether this layer has its own text or inherits, with editing and history.
 */
export function PromptLayerEditor({ project, team, editable }: { project: string; team?: string; editable: boolean }) {
  const [roles, setRoles] = useState<api.PromptLayerRole[] | null>(null);
  const [error, setError] = useState("");
  useEffect(() => {
    setRoles(null);
    getPromptLayer(project, team)
      .then(setRoles)
      .catch((e: Error) => setError(e.message));
  }, [project, team]);
  if (error) return <p className="form-error">{error}</p>;
  if (!roles) return <p className="muted small">{tr("加载中…")}</p>;
  return (
    <div className="layer-roles">
      {roles.map((r) => (
        <LayerRole key={r.role} r={r} project={project} team={team} editable={editable} onSaved={setRoles} />
      ))}
    </div>
  );
}

function LayerRole({
  r,
  project,
  team,
  editable,
  onSaved,
}: {
  r: api.PromptLayerRole;
  project: string;
  team?: string;
  editable: boolean;
  onSaved: (rs: api.PromptLayerRole[]) => void;
}) {
  const own = r.override?.text;
  const [draft, setDraft] = useState<string | null>(null); // null = not editing
  const [reason, setReason] = useState("");
  const [busy, setBusy] = useState(false);
  const [msg, setMsg] = useState<{ ok: boolean; text: string } | null>(null);
  const [history, setHistory] = useState(false);
  const [open, setOpen] = useState(false);

  const save = async (body: Partial<api.SavePromptLayerRequest>, done: string) => {
    setBusy(true);
    setMsg(null);
    try {
      onSaved(await savePromptLayer({ project_id: project, team_id: team, role: r.role, text: "", reason, ...body }));
      setDraft(null);
      setReason("");
      setMsg({ ok: true, text: done });
    } catch (e) {
      setMsg({ ok: false, text: (e as Error).message });
    } finally {
      setBusy(false);
    }
  };
  const unknown = draft
    ? [...draft.matchAll(/\{\{\s*([a-z_]+)\s*\}\}/g)].map((m) => m[1]).filter((k, i, a) => a.indexOf(k) === i && !r.placeholders?.some((p) => p.key === k))
    : [];

  return (
    <details className="layer-role" open={open} onToggle={(e) => setOpen(e.currentTarget.open)}>
      <summary>
        <span className="tool-chevron" aria-hidden="true">
          <Icon name="chevron" size={12} />
        </span>
        <strong>{r.label}</strong>
        {own !== undefined ? (
          <span className="badge badge-info-static">{team ? tr("本团队自定义") : tr("本项目自定义")}</span>
        ) : (
          <span className="muted small">{tr("使用{p}", { p: fromLabel[r.inherited_from] ?? r.inherited_from })}</span>
        )}
        {r.override && (
          <span className="muted small layer-meta">
            {authorLabel(r.override.updated_by)} · {ago(r.override.updated_at)}
          </span>
        )}
      </summary>
      <div className="layer-body stack">
        <p className="muted small">{r.description}</p>
        {draft === null ? (
          <>
            <pre className="prompt-view">{own ?? r.inherited}</pre>
            {own === undefined && r.inherited_from !== "project" && r.default_variants > 0 && (
              <p className="muted small">{tr("所有项目的默认提示词里还有 {default_variants} 个按模型匹配的版本，会按智能体用的模型自动选用。", { default_variants: r.default_variants })}</p>
            )}
          </>
        ) : (
          <>
            <textarea className="prompt-edit" rows={16} value={draft} onChange={(e) => setDraft(e.target.value)} spellCheck={false} />
            <p className="muted small">
              {tr("可用的占位符：")}
              {r.placeholders?.map((p) => (
                <code key={p.key} title={p.desc}>{`{{${p.key}}}`}</code>
              ))}
            </p>
            {unknown.length > 0 && <p className="form-error small">{tr("这个角色用不上：")}{unknown.map((k) => `{{${k}}}`).join(tr("、"))}{tr("，会原样出现在提示词里。")}</p>}
            <input value={reason} onChange={(e) => setReason(e.target.value)} placeholder={tr("改动说明（可选，记在历史里）")} maxLength={500} />
          </>
        )}
        {msg && <p className={msg.ok ? "form-ok" : "form-error"}>{msg.text}</p>}
        {editable && (
          <div className="actions">
            {draft === null ? (
              <>
                <button type="button" className="btn small" onClick={() => setDraft(own ?? r.inherited)}>
                  {own !== undefined ? tr("编辑") : team ? tr("为本团队单独设置") : tr("为本项目单独设置")}
                </button>
                {own !== undefined && (
                  <button
                    type="button"
                    className="link small"
                    disabled={busy}
                    onClick={() =>
                      confirm(team ? tr("删除本团队自己的{label}提示词，改回使用本项目的设置？", { label: r.label }) : tr("删除本项目自己的{label}提示词，改回使用所有项目的默认提示词？", { label: r.label })) &&
                      save({ reset: true }, tr("已恢复继承"))
                    }
                  >
                    {tr("恢复继承")}
                  </button>
                )}
              </>
            ) : (
              <>
                <button type="button" className="primary small" disabled={busy || !draft.trim() || draft.trim() === own} onClick={() => save({ text: draft }, tr("已保存，之后开始的任务生效"))}>
                  {tr("保存")}
                </button>
                <button type="button" className="link small" onClick={() => setDraft(null)}>
                  {tr("取消")}
                </button>
              </>
            )}
            <button type="button" className="link small" onClick={() => setHistory(!history)}>
              {history ? tr("收起历史") : tr("历史版本")}
            </button>
          </div>
        )}
        {history && (
          <VersionList
            project={project}
            team={team}
            role={r.role}
            onRestore={
              editable
                ? (v) =>
                    v.text
                      ? save({ text: v.text, reason: tr("恢复到 {toLocaleString} 的版本", { toLocaleString: new Date(v.created_at).toLocaleString() }) }, tr("已恢复到这一版"))
                      : save({ reset: true, reason: tr("恢复到继承") }, tr("已恢复继承"))
                : undefined
            }
          />
        )}
      </div>
    </details>
  );
}

/** The saved versions of a template (seat unset) or of a member's duty. */
export function VersionList({
  project,
  team,
  role,
  seat,
  onRestore,
}: {
  project: string;
  team?: string;
  role: string;
  seat?: string;
  onRestore?: (v: core.PromptVersion) => void;
}) {
  const [vs, setVs] = useState<core.PromptVersion[] | null>(null);
  const [open, setOpen] = useState<string | null>(null);
  useEffect(() => {
    promptLayerVersions({ project, team, role, seat })
      .then(setVs)
      .catch(() => setVs([]));
  }, [project, team, role, seat]);
  if (!vs) return <p className="muted small">{tr("加载中…")}</p>;
  if (vs.length === 0) return <p className="muted small">{tr("还没有修改记录。")}</p>;
  return (
    <ol className="version-list">
      {vs.map((v, i) => (
        <li key={v.id}>
          <button type="button" className="version-head" onClick={() => setOpen(open === v.id ? null : v.id)}>
            <span>{ago(v.created_at)}</span>
            <span>{authorLabel(v.author)}</span>
            <span className="muted">{v.text ? (i === 0 ? tr("当前") : "") : seat ? tr("清空了职责") : tr("恢复继承")}</span>
            {v.reason && <span className="muted version-reason">{v.reason}</span>}
          </button>
          {open === v.id && (
            <div className="stack">
              {v.text && <pre className="prompt-view">{v.text}</pre>}
              {onRestore && i > 0 && (
                <div className="actions">
                  <button type="button" className="btn small" onClick={() => onRestore(v)}>
                    {tr("恢复这一版")}
                  </button>
                </div>
              )}
            </div>
          )}
        </li>
      ))}
      {vs.length >= 30 && <li className="muted small">{tr("只保留最近 30 次修改。")}</li>}
    </ol>
  );
}
