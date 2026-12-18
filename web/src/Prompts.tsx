import { useEffect, useRef, useState } from "react";
import { listEndpoints, listPrompts, previewPrompt, promptVersions, savePrompt } from "./api";
import { ago } from "./format";
import type * as api from "./gen/api";
import type * as core from "./gen/core";
import { authorLabel } from "./PromptLayers";
import { ModelSelect } from "./ModelSelect";
import { PageHeader } from "./ui";
import { tr } from "./i18n";

// Roles in sidebar order; labels must match the server's.
export const promptRoles: { id: string; label: string }[] = [
  { id: "commander", label: tr("主智能体") },
  { id: "leader", label: tr("队长") },
  { id: "member", label: tr("队员") },
  { id: "researcher", label: tr("单智能体") },
];

type Draft = { text: string; variants: api.PromptVariant[] };

const effective = (r: api.PromptRole): Draft => ({ text: r.text || r.builtin, variants: r.variants });
const same = (a: Draft, b: Draft) => JSON.stringify(a) === JSON.stringify(b);

function variantLabel(v: string): string {
  if (v === "builtin") return tr("内置提示词");
  if (v === "default") return tr("默认提示词（已修改）");
  return tr("变体「{v}」", { v });
}

export function Prompts({ role }: { role: string }) {
  const [info, setInfo] = useState<api.PromptRole | null>(null);
  const [draft, setDraft] = useState<Draft | null>(null);
  const [msg, setMsg] = useState<{ ok: boolean; text: string } | null>(null);
  const [reason, setReason] = useState("");
  const [historyKey, setHistoryKey] = useState(0); // bumps to reload the history

  // 每个角色的未保存草稿与改动说明：切走再回来不丢（只在本次页面会话内保留）。
  const drafts = useRef<Record<string, Draft>>({});
  const reasons = useRef<Record<string, string>>({});
  const update = (d: Draft) => {
    drafts.current[role] = d;
    setDraft(d);
  };
  const updateReason = (r: string) => {
    reasons.current[role] = r;
    setReason(r);
  };

  useEffect(() => {
    setInfo(null);
    setMsg(null);
    // 切角色也等于切标签：把这一角色上次没保存的草稿与改动说明放回去。
    setReason(reasons.current[role] ?? "");
    listPrompts()
      .then((all) => {
        const r = all.find((x) => x.role === role) ?? all[0];
        setInfo(r);
        setDraft(drafts.current[role] ?? effective(r));
      })
      .catch((e: Error) => setMsg({ ok: false, text: e.message }));
  }, [role]);

  if (!info || !draft) return msg ? <p className="form-error">{msg.text}</p> : <p className="muted">{tr("加载中…")}</p>;
  const dirty = !same(draft, effective(info));
  const customized = draft.text.trim() !== info.builtin.trim();

  const save = async () => {
    setMsg(null);
    try {
      const r = await savePrompt(role, { text: customized ? draft.text : "", variants: draft.variants, reason });
      setInfo(r);
      update(effective(r));
      updateReason("");
      setHistoryKey((k) => k + 1);
      setMsg({
        ok: true,
        text: role === "commander" ? tr("已保存。主智能体从下一条消息起使用新提示词，对话历史保留。") : tr("已保存，之后开始的任务会使用新提示词。"),
      });
    } catch (e) {
      setMsg({ ok: false, text: (e as Error).message });
    }
  };

  const setVariant = (i: number, patch: Partial<api.PromptVariant>) =>
    update({ ...draft, variants: draft.variants.map((v, j) => (j === i ? { ...v, ...patch } : v)) });
  const move = (i: number, d: number) => {
    const vs = [...draft.variants];
    [vs[i], vs[i + d]] = [vs[i + d], vs[i]];
    update({ ...draft, variants: vs });
  };

  return (
    <section className="page prompts-page">
      <PageHeader title={info.label} description={info.description + tr("这里是所有项目的默认模板：项目（项目页 › 提示词）和团队（团队页）可以单独设置，覆盖这里。改动会记录在每个智能体的启动事件里（用了哪一版提示词），方便对照实验结果。")} crumbs={[{ label: tr("提示词") }, { label: info.label }]} />

      <div className="card card-pad stack">
        <div className="prompt-head">
          <h2>{tr("默认提示词")}</h2>
          {customized ? <span className="badge badge-info">{tr("已修改")}</span> : <span className="badge">{tr("内置")}</span>}
          {customized && (
            <button type="button" className="link" onClick={() => update({ ...draft, text: info.builtin })}>
              {tr("恢复内置")}
            </button>
          )}
        </div>
        <p className="muted small">{tr("没有匹配下面任何变体的模型使用这一份。")}</p>
        <PromptEditor value={draft.text} onChange={(text) => update({ ...draft, text })} placeholders={info.placeholders} rows={20} />
      </div>

      <div className="card card-pad stack">
        <div className="prompt-head">
          <h2>{tr("按模型使用不同的提示词")}</h2>
        </div>
        <p className="muted small">
          {tr("按模型 ID 匹配，")}<code>*</code> {tr("表示任意字符，不区分大小写，例如")} <code>claude-*</code>{tr("、")}<code>*deepseek*</code>{tr("；也可以写成")} <code>{tr("端点ID/模型")}</code>{tr("，例如{p}", { p: " " })}
          <code>opencode-go/kimi-*</code>{tr("。从上到下第一个匹配的生效。")}
        </p>
        {draft.variants.length === 0 && <p className="muted small">{tr("还没有变体，所有模型都用默认提示词。")}</p>}
        {draft.variants.map((v, i) => (
          <fieldset key={i} className="variant-box">
            <legend>{tr("变体 {p}", { p: i + 1 })}</legend>
            <div className="variant-head">
              <label>
                <span>{tr("匹配的模型")}</span>
                <input value={v.match} onChange={(e) => setVariant(i, { match: e.target.value })} placeholder={tr("例如 claude-*")} spellCheck={false} />
              </label>
              <div className="actions">
                <button type="button" className="link" disabled={i === 0} onClick={() => move(i, -1)}>
                  {tr("上移")}
                </button>
                <button type="button" className="link" disabled={i === draft.variants.length - 1} onClick={() => move(i, 1)}>
                  {tr("下移")}
                </button>
                <button type="button" className="link danger-link" onClick={() => update({ ...draft, variants: draft.variants.filter((_, j) => j !== i) })}>
                  {tr("删除")}
                </button>
              </div>
            </div>
            <PromptEditor value={v.text} onChange={(text) => setVariant(i, { text })} placeholders={info.placeholders} rows={12} />
          </fieldset>
        ))}
        <button type="button" className="btn self-start" onClick={() => update({ ...draft, variants: [...draft.variants, { match: "", text: draft.text }] })}>
          {tr("添加变体（从默认提示词复制）")}
        </button>
      </div>

      <Preview role={role} draft={draft} builtin={info.builtin} />

      <History
        key={`${role}-${historyKey}`}
        role={role}
        onLoad={(v) => {
          update({ text: v.text || info.builtin, variants: v.variants.map((x) => ({ match: x.match, text: x.text })) });
          setMsg({ ok: true, text: tr("已把这一版载入编辑区，检查无误后点「保存」。") });
          window.scrollTo({ top: 0, behavior: "smooth" });
        }}
      />

      <div className="save-bar">
        {msg && (
          <span className={msg.ok ? "form-ok" : "form-error"} role="status">
            {msg.text}
          </span>
        )}
        {dirty && !msg && <span className="muted small">{tr("有未保存的修改")}</span>}
        {dirty && <input className="save-reason" value={reason} onChange={(e) => updateReason(e.target.value)} placeholder={tr("改动说明（可选，记在历史里）")} maxLength={500} />}
        <button type="button" className="link" disabled={!dirty} onClick={() => update(effective(info))}>
          {tr("撤销修改")}
        </button>
        <button type="button" className="primary" disabled={!dirty} onClick={save}>
          {tr("保存")}
        </button>
      </div>
    </section>
  );
}

function PromptEditor({ value, onChange, placeholders, rows }: { value: string; onChange: (v: string) => void; placeholders: api.PromptPlaceholder[]; rows: number }) {
  const ref = useRef<HTMLTextAreaElement>(null);
  const insert = (key: string) => {
    const el = ref.current;
    const token = `{{${key}}}`;
    if (!el) return onChange(value + token);
    const at = el.selectionStart ?? value.length;
    onChange(value.slice(0, at) + token + value.slice(el.selectionEnd ?? at));
    requestAnimationFrame(() => {
      el.focus();
      el.setSelectionRange(at + token.length, at + token.length);
    });
  };
  return (
    <>
      <textarea ref={ref} className="code-input prompt-text" rows={rows} value={value} onChange={(e) => onChange(e.target.value)} spellCheck={false} />
      {placeholders.length > 0 && (
        <div className="placeholders">
          <span className="muted small">{tr("点击插入：")}</span>
          {placeholders.map((p) => (
            <button key={p.key} type="button" className="ref-chip" title={p.desc} onClick={() => insert(p.key)}>
              {`{{${p.key}}}`}
            </button>
          ))}
        </div>
      )}
    </>
  );
}

function Preview({ role, draft }: { role: string; draft: Draft; builtin: string }) {
  const [eps, setEps] = useState<api.EndpointInfo[]>([]);
  const [endpoint, setEndpoint] = useState("");
  const [model, setModel] = useState("");
  const [out, setOut] = useState<api.PromptPreview | null>(null);

  useEffect(() => {
    listEndpoints()
      .then((l) => {
        setEps(l);
        const ep = l.find((e) => e.available && e.models.length) ?? l[0];
        if (ep) {
          setEndpoint(ep.id);
          setModel(ep.models[0]?.id ?? "");
        }
      })
      .catch(() => undefined);
  }, []);

  useEffect(() => {
    const t = window.setTimeout(() => {
      previewPrompt(role, { text: draft.text, variants: draft.variants, endpoint, model })
        .then(setOut)
        .catch(() => setOut(null));
    }, 300);
    return () => window.clearTimeout(t);
  }, [role, draft, endpoint, model]);

  const ep = eps.find((e) => e.id === endpoint);
  return (
    <div className="card card-pad stack">
      <div className="prompt-head">
        <h2>{tr("预览")}</h2>
      </div>
      <p className="muted small">{tr("选一个模型，看它实际会收到的提示词（尚未保存的修改也会体现）。名字、问题等用示例值代替，功能说明按全部开启显示。")}</p>
      <div className="row">
        <label>
          <span>{tr("模型端点")}</span>
          <select value={endpoint} onChange={(e) => setEndpoint(e.target.value)}>
            {eps.map((e) => (
              <option key={e.id} value={e.id}>
                {e.name}
              </option>
            ))}
          </select>
        </label>
        <label>
          <span>{tr("模型")}</span>
          <ModelSelect models={ep?.models.map((m) => m.id) ?? []} value={model} onChange={setModel} label="" />
        </label>
      </div>
      {out && (
        <>
          <p className="small">
            {tr("这个模型会使用：")}<strong>{variantLabel(out.variant)}</strong>
          </p>
          {out.unknown.length > 0 && (
            <p className="form-error small">
              {out.unknown.map((u) => `{{${u}}}`).join(tr("、"))} {tr("不是这个角色能用的占位符，会原样保留在提示词里。")}
            </p>
          )}
          <pre className="prompt-preview">{out.text}</pre>
        </>
      )}
    </div>
  );
}

/** The saved states of this role's defaults, newest first (30 kept). */
function History({ role, onLoad }: { role: string; onLoad: (v: core.DefaultPromptVersion) => void }) {
  const [vs, setVs] = useState<core.DefaultPromptVersion[] | null>(null);
  const [open, setOpen] = useState<string | null>(null);
  useEffect(() => {
    promptVersions(role)
      .then(setVs)
      .catch(() => setVs([]));
  }, [role]);
  return (
    <div className="card card-pad stack">
      <div className="prompt-head">
        <h2>{tr("历史版本")}</h2>
      </div>
      <p className="muted small">{tr("每次保存（包括主智能体经你确认后的修改）都会记下整份设置：默认提示词和所有变体。只保留最近 30 次。")}</p>
      {!vs ? (
        <p className="muted small">{tr("加载中…")}</p>
      ) : vs.length === 0 ? (
        <p className="muted small">{tr("还没有修改记录（这个功能上线之前的修改没有记录）。")}</p>
      ) : (
        <ol className="version-list">
          {vs.map((v, i) => (
            <li key={v.id}>
              <button type="button" className="version-head" onClick={() => setOpen(open === v.id ? null : v.id)}>
                <span>{ago(v.created_at)}</span>
                <span>{authorLabel(v.author)}</span>
                <span className="muted">
                  {i === 0 ? tr("当前 · ") : ""}
                  {v.text ? tr("自定义默认") : tr("内置默认")}
                  {v.variants.length > 0 && tr("，{n} 个变体（{list}）", { n: v.variants.length, list: v.variants.map((x) => x.match).join(tr("、")) })}
                </span>
                {v.reason && <span className="muted version-reason">{v.reason}</span>}
              </button>
              {open === v.id && (
                <div className="stack">
                  <pre className="prompt-view">{v.text || tr("（内置默认提示词）")}</pre>
                  {v.variants.map((x) => (
                    <div key={x.match} className="stack">
                      <span className="small muted">{tr("变体「{match}」", { match: x.match })}</span>
                      <pre className="prompt-view">{x.text}</pre>
                    </div>
                  ))}
                  {i > 0 && (
                    <div className="actions">
                      <button type="button" className="btn small" onClick={() => onLoad(v)}>
                        {tr("载入到编辑区")}
                      </button>
                    </div>
                  )}
                </div>
              )}
            </li>
          ))}
        </ol>
      )}
    </div>
  );
}
