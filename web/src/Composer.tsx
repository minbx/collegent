// The chat composer: a box with attachments, the message, a model picker
// and the send button, in the style of ChatGPT / Claude.
import { useEffect, useMemo, useRef, useState, type ClipboardEvent, type DragEvent } from "react";
import { attachmentURL, deleteAttachment, getAttachmentTTL, uploadAttachment } from "./api";
import { clearDraft, draftKey, loadDraft, saveDraft } from "./draft";
import { attachmentDraftKey, clearAttachmentDraft, loadAttachmentDraft, saveAttachmentDraft, setAttachmentTTLHours, type AttachmentDraft } from "./draftAttachments";
import type * as api from "./gen/api";
import type * as core from "./gen/core";
import { Icon, useDismiss } from "./ui";
import { tr } from "./i18n";

export interface ModelRef {
  endpoint: string;
  model: string;
}

// ---- model picker ----

export function ModelPicker({
  endpoints,
  value,
  defaultModel,
  admin,
  disabled,
  onPick,
  onSetDefault,
}: {
  endpoints: api.EndpointInfo[];
  value: ModelRef | null;
  defaultModel: ModelRef | null;
  admin: boolean;
  disabled?: boolean;
  onPick: (m: ModelRef) => void;
  onSetDefault: (m: ModelRef) => void;
}) {
  const [open, setOpen] = useState(false);
  const [q, setQ] = useState("");
  const box = useRef<HTMLDivElement>(null);
  const search = useRef<HTMLInputElement>(null);

  useDismiss(open, box, () => setOpen(false));
  useEffect(() => {
    if (open) search.current?.focus();
  }, [open]);

  const usable = endpoints.filter((e) => e.protocol !== "mock" || e.available);
  const needle = q.trim().toLowerCase();
  const groups = useMemo(
    () =>
      usable
        .map((e) => ({ ep: e, models: e.models.filter((m) => !needle || m.id.toLowerCase().includes(needle) || e.name.toLowerCase().includes(needle)) }))
        .filter((g) => g.models.length > 0 || (needle && g.ep.available)),
    [usable, needle],
  );
  const cur = value ? endpoints.find((e) => e.id === value.endpoint) : undefined;
  const curInfo = cur?.models.find((m) => m.id === value?.model);
  const isDefault = (m: ModelRef) => defaultModel?.endpoint === m.endpoint && defaultModel?.model === m.model;

  const pick = (m: ModelRef) => {
    onPick(m);
    setOpen(false);
    setQ("");
  };

  return (
    <div className="model-picker" ref={box}>
      <button
        type="button"
        className="mp-button"
        onClick={() => setOpen(!open)}
        disabled={disabled}
        aria-haspopup="listbox"
        aria-expanded={open}
        title={cur ? `${cur.name} / ${value?.model}` : tr("选择模型")}
      >
        <span className="mp-name">{value?.model || tr("选择模型")}</span>
        {curInfo?.vision && (
          <span className="mp-badge" title={tr("可以识别图片")}>
            <Icon name="image" size={13} />
          </span>
        )}
        <Icon name="chevronDown" size={14} />
      </button>
      {open && (
        <div className="mp-menu" role="listbox" aria-label={tr("模型")}>
          <div className="mp-search">
            <Icon name="search" size={15} />
            <input ref={search} value={q} onChange={(e) => setQ(e.target.value)} placeholder={tr("搜索模型，或输入模型 ID")} spellCheck={false} />
          </div>
          <div className="mp-list">
            {groups.length === 0 && <p className="mp-empty">{tr("没有匹配的模型")}</p>}
            {groups.map(({ ep, models }) => (
              <div key={ep.id} className="mp-group">
                <div className="mp-group-name">
                  {ep.name}
                  {!ep.available && <span className="muted">{tr("（未设置 Key）")}</span>}
                </div>
                {models.map((m) => {
                  const ref = { endpoint: ep.id, model: m.id };
                  const on = value?.endpoint === ep.id && value?.model === m.id;
                  return (
                    <button
                      key={m.id}
                      type="button"
                      role="option"
                      aria-selected={on}
                      className={`mp-item ${on ? "on" : ""}`}
                      disabled={!ep.available}
                      onClick={() => pick(ref)}
                    >
                      <span className="mp-item-main">
                        <span className="mp-item-id">{m.id}</span>
                        <span className="mp-item-meta">
                          {m.price_input || m.price_output ? `$${m.price_input} / $${m.price_output}` : tr("未填价格")}
                          {m.vision && tr(" · 识图")}
                          {isDefault(ref) && tr(" · 默认")}
                        </span>
                      </span>
                      {on && <Icon name="check" size={16} />}
                    </button>
                  );
                })}
                {needle && ep.available && !ep.models.some((m) => m.id.toLowerCase() === needle) && (
                  <button type="button" className="mp-item mp-custom" onClick={() => pick({ endpoint: ep.id, model: q.trim() })}>
                    <span className="mp-item-main">
                      <span className="mp-item-id">{tr("使用「{trim}」", { trim: q.trim() })}</span>
                      <span className="mp-item-meta">{tr("没有列在这个端点里的模型 ID")}</span>
                    </span>
                  </button>
                )}
              </div>
            ))}
          </div>
          {admin && value && (
            <div className="mp-foot">
              {isDefault(value) ? (
                <span className="muted small">{tr("当前模型就是新对话的默认模型")}</span>
              ) : (
                <button type="button" className="link small" onClick={() => onSetDefault(value)}>
                  {tr("把 {model} 设为新对话的默认模型", { model: value.model })}
                </button>
              )}
            </div>
          )}
          {!admin && <div className="mp-foot muted small">{tr("只影响这个对话。新对话默认使用管理员设置的模型。")}</div>}
        </div>
      )}
    </div>
  );
}

// ---- effort picker ----

const EFFORT_NAMES: Record<string, string> = {
  none: tr("不思考"),
  minimal: tr("极少"),
  low: tr("低"),
  medium: tr("中"),
  high: tr("高"),
  xhigh: tr("很高"),
  max: tr("最高"),
};

export const effortName = (e: string) => EFFORT_NAMES[e] ?? e;

/** How hard the Commander thinks in this conversation. "" = the model's own
 *  setting (endpoint settings), shown with its level when it has one. The
 *  levels come from the model's protocol; a model without any hides it. */
export function EffortPicker({
  levels,
  value,
  modelDefault,
  onPick,
}: {
  levels: string[];
  value: string;
  modelDefault: string;
  onPick: (effort: string) => void;
}) {
  if (levels.length === 0) return null;
  // 收起时只显示短标签（手机上一行放得下）；透明的原生下拉框盖在上面，
  // 点开是系统的选择器，里面是完整的选项
  return (
    <label className="effort-picker" title={tr("主智能体在这个话题里的思考强度，从下一条消息起生效。越高越慢、用的 token 越多")}>
      <span className="ep-text">{tr("思考")} {value ? effortName(value) : tr("默认")}</span>
      <Icon name="chevronDown" size={14} />
      <select value={value} onChange={(e) => onPick(e.target.value)} aria-label={tr("思考强度")}>
        <option value="">{modelDefault ? tr("默认（{effortName}）", { effortName: effortName(modelDefault) }) : tr("默认")}</option>
        {levels.map((l) => (
          <option key={l} value={l}>
            {effortName(l)}
          </option>
        ))}
      </select>
    </label>
  );
}

// ---- attachments ----

interface Pending {
  key: string;
  name: string;
  kind: "image" | "file";
  preview?: string; // object URL for images
  progress: number;
  att?: core.Attachment;
  error?: string;
}

const imageTypes = ["image/png", "image/jpeg", "image/gif", "image/webp"];
const maxImageSide = 2000;

/** Shrinks large photos before upload (models downscale them anyway). */
async function prepareImage(file: File): Promise<{ blob: Blob; name: string }> {
  if (file.type === "image/gif" || (file.size < 1.5 * 1024 * 1024 && file.type !== "image/webp")) return { blob: file, name: file.name };
  try {
    const bmp = await createImageBitmap(file);
    const scale = Math.min(1, maxImageSide / Math.max(bmp.width, bmp.height));
    if (scale === 1 && file.size <= 4.5 * 1024 * 1024) return { blob: file, name: file.name };
    const canvas = document.createElement("canvas");
    canvas.width = Math.round(bmp.width * scale);
    canvas.height = Math.round(bmp.height * scale);
    canvas.getContext("2d")!.drawImage(bmp, 0, 0, canvas.width, canvas.height);
    const blob = await new Promise<Blob | null>((r) => canvas.toBlob(r, "image/jpeg", 0.88));
    if (!blob) return { blob: file, name: file.name };
    return { blob, name: file.name.replace(/\.[^.]+$/, "") + ".jpg" };
  } catch {
    return { blob: file, name: file.name };
  }
}

export function humanSize(n: number): string {
  if (n >= 1 << 20) return `${(n / (1 << 20)).toFixed(1)} MB`;
  if (n >= 1 << 10) return `${Math.round(n / 1024)} KB`;
  return `${n} B`;
}

export function AttachmentChip({ a }: { a: core.Attachment }) {
  if (a.kind === "image") {
    return (
      <a className="att-thumb" href={attachmentURL(a.id)} target="_blank" rel="noreferrer" title={a.name}>
        <img src={attachmentURL(a.id)} alt={a.name} loading="lazy" />
      </a>
    );
  }
  return (
    <a className="att-chip" href={attachmentURL(a.id)} title={tr("{name}（{info}）", { name: a.name, info: a.info })}>
      <span className="att-icon">
        <Icon name="file" size={16} />
      </span>
      <span className="att-text">
        <span className="att-name">{a.name}</span>
        <span className="att-info">
          {a.info} · {humanSize(a.size)}
        </span>
      </span>
    </a>
  );
}

/** The keys of chips whose upload the server no longer has (404). Network errors count as present. */
async function missingAttachments(files: Pending[]): Promise<string[]> {
  const checks = files
    .filter((f) => f.att)
    .map(async (f) => {
      try {
        const r = await fetch(attachmentURL(f.att!.id), { method: "HEAD", cache: "no-store", credentials: "same-origin" });
        return r.status === 404 ? f.key : null;
      } catch {
        return null;
      }
    });
  return (await Promise.all(checks)).filter((k): k is string => k !== null);
}

/** A restored attachment is already on the server: rebuild the chip from its descriptor. */
function restoredPending(convID: string, a: AttachmentDraft): Pending {
  return {
    key: `r${a.id}`,
    name: a.name,
    kind: a.kind,
    // No local object URL survives a reload, but the server still serves the bytes.
    preview: a.kind === "image" ? attachmentURL(a.id) : undefined,
    progress: 1,
    att: {
      id: a.id,
      conversation_id: convID,
      name: a.name,
      mime: a.mime ?? "",
      size: a.size,
      kind: a.kind,
      info: a.info ?? "",
      text_chars: 0,
      created_at: a.at ? new Date(a.at).toISOString() : "",
    },
  };
}

/** Only finished uploads are worth persisting; a local File or a running XHR cannot be restored. */
function attachmentDraftItems(files: Pending[]): AttachmentDraft[] {
  return files
    .filter((f) => f.att)
    .map((f) => {
      const at = Date.parse(f.att!.created_at);
      return {
        id: f.att!.id,
        name: f.att!.name || f.name,
        size: f.att!.size,
        kind: f.kind,
        mime: f.att!.mime,
        info: f.att!.info,
        at: Number.isFinite(at) ? at : undefined,
      };
    });
}

function attachmentSignature(files: Pending[]): string {
  return JSON.stringify(attachmentDraftItems(files));
}

// ---- composer ----

export function Composer({
  convID,
  ready,
  busy,
  placeholder,
  vision,
  picker,
  onSend,
  onCancel,
  inputRef,
  fill,
}: {
  convID: string;
  ready: boolean;
  busy: boolean;
  placeholder: string;
  vision: boolean;
  picker: React.ReactNode;
  onSend: (text: string, attachments: string[]) => Promise<boolean>;
  onCancel: () => void;
  inputRef: React.RefObject<HTMLTextAreaElement | null>;
  fill?: { text: string; n: number } | null; // put an example into the box
}) {
  // 草稿按会话存 localStorage；父组件用 key={convID} 重挂载，所以初始值就够。
  const draft = draftKey(convID);
  const draftAtt = attachmentDraftKey(convID);
  const [text, setText] = useState(() => loadDraft(draft) ?? "");
  const lastSaved = useRef(text);
  const pending = useRef<{ key: string; text: string } | null>(null);
  useEffect(() => {
    // 回填后把光标放到末尾（不抢焦点）。
    const el = inputRef.current;
    if (el && el.value) el.setSelectionRange(el.value.length, el.value.length);
  }, [inputRef]);
  // 输入防抖 300ms 写入；挂载时的回填不刷新时间戳。
  useEffect(() => {
    if (text === lastSaved.current) {
      pending.current = null;
      return;
    }
    pending.current = { key: draft, text };
    const t = window.setTimeout(() => {
      saveDraft(draft, text);
      lastSaved.current = text;
      pending.current = null;
    }, 300);
    return () => window.clearTimeout(t);
  }, [text, draft]);
  // 切会话、卸载，或者直接刷新 / 关掉标签页（这时组件不会卸载）时，把还没到点的
  // 草稿立刻落盘，别丢最后几百毫秒的输入。
  useEffect(() => {
    const flush = () => {
      const p = pending.current;
      if (p && p.text !== lastSaved.current) {
        saveDraft(p.key, p.text);
        lastSaved.current = p.text;
        pending.current = null;
      }
    };
    window.addEventListener("pagehide", flush);
    return () => {
      window.removeEventListener("pagehide", flush);
      flush();
    };
  }, []);
  // 示例或撤回的消息放进输入框：已经写了东西就接在后面，不覆盖草稿。
  // Each fill is applied once (an effect that re-runs must not append it twice).
  const appliedFill = useRef<number | null>(null);
  useEffect(() => {
    if (fill && appliedFill.current !== fill.n) {
      appliedFill.current = fill.n;
      setText((cur) => (cur.trim() === "" ? fill.text : `${cur.replace(/\s+$/, "")}\n\n${fill.text}`));
      inputRef.current?.focus();
    }
  }, [fill, inputRef]);
  // Grow with the text, up to a limit.
  useEffect(() => {
    const el = inputRef.current;
    if (!el) return;
    el.style.height = "auto";
    el.style.height = Math.min(el.scrollHeight, 240) + "px";
  }, [text, inputRef]);
  const [files, setFiles] = useState<Pending[]>([]);
  // The backend deletes unsent uploads after `attachment_ttl_hours`, so read
  // that setting first and restore only drafts that still exist server-side.
  // The 24h default (matching the backend) applies if the request fails.
  useEffect(() => {
    let alive = true;
    getAttachmentTTL()
      .then((hours) => {
        if (!alive) return;
        setAttachmentTTLHours(hours);
      })
      .catch(() => {
        /* keep the default; it matches the backend default */
      })
      .then(() => {
        if (!alive) return;
        const restored = loadAttachmentDraft(draftAtt);
        if (restored) setFiles((cur) => (cur.length > 0 ? cur : restored.map((a) => restoredPending(convID, a))));
      });
    return () => {
      alive = false;
    };
  }, [draftAtt, convID]);
  // Uploads finish with an id and the descriptor is tiny, so no debounce here: save whenever the set changes.
  const lastAttSaved = useRef(attachmentSignature(files));
  useEffect(() => {
    const sig = attachmentSignature(files);
    if (sig === lastAttSaved.current) return;
    lastAttSaved.current = sig;
    saveAttachmentDraft(draftAtt, attachmentDraftItems(files));
  }, [files, draftAtt]);
  const [drag, setDrag] = useState(false);
  const [error, setError] = useState("");
  const fileInput = useRef<HTMLInputElement>(null);
  const seq = useRef(0);

  // Free image previews when the component goes away.
  const previews = useRef<string[]>([]);
  useEffect(() => () => previews.current.forEach((u) => URL.revokeObjectURL(u)), []);

  const update = (key: string, patch: Partial<Pending>) => setFiles((fs) => fs.map((f) => (f.key === key ? { ...f, ...patch } : f)));

  const add = async (list: FileList | File[]) => {
    setError("");
    const arr = Array.from(list);
    if (files.length + arr.length > 10) {
      setError(tr("一条消息最多 10 个附件"));
      return;
    }
    for (const file of arr) {
      const key = `f${++seq.current}`;
      const isImage = imageTypes.includes(file.type);
      const preview = isImage ? URL.createObjectURL(file) : undefined;
      if (preview) previews.current.push(preview);
      setFiles((fs) => [...fs, { key, name: file.name || tr("粘贴的图片.png"), kind: isImage ? "image" : "file", preview, progress: 0 }]);
      try {
        const { blob, name } = isImage ? await prepareImage(file) : { blob: file, name: file.name };
        const att = await uploadAttachment(convID, blob, name || "image.png", (p) => update(key, { progress: p }));
        update(key, { att, progress: 1 });
      } catch (e) {
        update(key, { error: (e as Error).message });
      }
    }
  };

  const remove = (f: Pending) => {
    setFiles((fs) => fs.filter((x) => x.key !== f.key));
    if (f.att) deleteAttachment(f.att.id).catch(() => undefined);
  };

  const uploading = files.some((f) => !f.att && !f.error);
  // 回复进行中也可以发送：消息会排队，等这一轮结束再交给主智能体。
  const ready2send = ready && !uploading && (text.trim() !== "" || files.some((f) => f.att));

  const send = async () => {
    if (!ready2send) return;
    const ids = files.filter((f) => f.att).map((f) => f.att!.id);
    const ok = await onSend(text.trim(), ids);
    if (!ok && ids.length > 0) {
      // An attachment kept in a draft may have been cleaned up on the server
      // meanwhile (unsent uploads expire). Find which, drop them and say so,
      // instead of leaving a send that keeps failing for an unnamed file.
      const gone = await missingAttachments(files);
      if (gone.length > 0) {
        setFiles((fs) => fs.filter((f) => !gone.includes(f.key)));
        const names = files.filter((f) => gone.includes(f.key)).map((f) => tr("「{name}」", { name: f.name }));
        setError(tr("附件{join}在服务器上已过期清理，已从输入框移除；需要的话请重新添加", { join: names.join("") }));
      }
      return;
    }
    if (ok) {
      setText("");
      clearDraft(draft);
      clearAttachmentDraft(draftAtt);
      lastAttSaved.current = "[]";
      lastSaved.current = "";
      pending.current = null;
      setFiles([]);
    }
  };

  const onPaste = (e: ClipboardEvent) => {
    const imgs = Array.from(e.clipboardData.files).filter((f) => f.type.startsWith("image/"));
    if (imgs.length) {
      e.preventDefault();
      add(imgs);
    }
  };
  const onDrop = (e: DragEvent) => {
    e.preventDefault();
    setDrag(false);
    if (e.dataTransfer.files.length) add(e.dataTransfer.files);
  };

  const hasImage = files.some((f) => f.kind === "image");

  return (
    <form
      className={`composer-box ${drag ? "dragging" : ""}`}
      onSubmit={(e) => {
        e.preventDefault();
        send();
      }}
      onDragOver={(e) => {
        if (e.dataTransfer.types.includes("Files")) {
          e.preventDefault();
          setDrag(true);
        }
      }}
      onDragLeave={(e) => !e.currentTarget.contains(e.relatedTarget as Node) && setDrag(false)}
      onDrop={onDrop}
    >
      {drag && <div className="drop-hint">{tr("松开即可添加附件")}</div>}
      {files.length > 0 && (
        <ul className="att-pending">
          {files.map((f) => (
            <li key={f.key} className={`att-p ${f.error ? "is-error" : ""}`} title={f.error || f.att?.info || f.name}>
              {f.preview ? (
                <img src={f.preview} alt={f.name} />
              ) : (
                <span className="att-icon">
                  <Icon name="file" size={16} />
                </span>
              )}
              <span className="att-text">
                <span className="att-name">{f.name}</span>
                <span className="att-info">
                  {f.error ? f.error : f.att ? [f.att.info, humanSize(f.att.size)].filter(Boolean).join(" · ") : f.progress < 1 ? tr("上传中 {round}%", { round: Math.round(f.progress * 100) }) : tr("正在读取文件…")}
                </span>
              </span>
              <button type="button" className="att-remove" onClick={() => remove(f)} aria-label={tr("移除 {name}", { name: f.name })}>
                <Icon name="close" size={13} />
              </button>
            </li>
          ))}
        </ul>
      )}
      <textarea
        ref={inputRef}
        value={text}
        onChange={(e) => setText(e.target.value)}
        onPaste={onPaste}
        onKeyDown={(e) => {
          if (e.key === "Enter" && !e.shiftKey && !e.nativeEvent.isComposing) {
            e.preventDefault();
            send();
          }
        }}
        rows={1}
        disabled={!ready}
        placeholder={placeholder}
        aria-label={tr("消息")}
      />
      <div className="composer-bar">
        <button type="button" className="icon-btn" onClick={() => fileInput.current?.click()} disabled={!ready} aria-label={tr("添加文件或图片")} title={tr("添加文件或图片（也可以拖进来或粘贴图片）")}>
          <Icon name="clip" size={18} />
        </button>
        <input
          ref={fileInput}
          type="file"
          multiple
          hidden
          accept="image/png,image/jpeg,image/gif,image/webp,.pdf,.docx,.xlsx,.xlsm,.xls,.csv,.tsv,.txt,.md,.json,.html,.htm,.xml,.yaml,.yml,.log"
          onChange={(e) => {
            if (e.target.files) add(e.target.files);
            e.target.value = "";
          }}
        />
        {picker}
        {hasImage && !vision && <span className="composer-warn small">{tr("当前模型不能识图，图片不会发给它")}</span>}
        {error && <span className="form-error small">{error}</span>}
        <span className="composer-spacer" />
        {busy && (
          <button type="button" className="send-btn stop" onClick={onCancel} aria-label={tr("停止")} title={tr("停止")}>
            <Icon name="stop" size={16} />
          </button>
        )}
        {(!busy || ready2send) && (
          <button
            type="submit"
            className="send-btn"
            disabled={!ready2send}
            aria-label={tr("发送")}
            title={busy ? tr("排队发送（等这一轮回复结束）") : tr("发送（Enter）")}
          >
            <Icon name="arrowUp" size={18} />
          </button>
        )}
      </div>
    </form>
  );
}
