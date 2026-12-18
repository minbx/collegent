import { useEffect, useState } from "react";
import { fileURL, zipURL } from "./api";
import { parseJSON } from "./format";
import { Icon } from "./ui";
import { tr } from "./i18n";

export function fmtSize(n: number): string {
  if (n < 1024) return `${n} B`;
  if (n < 1 << 20) return `${(n / 1024).toFixed(1)} KB`;
  return `${(n / (1 << 20)).toFixed(1)} MB`;
}

export const htmlExt = /\.html?$/i;
const imageExt = /\.(png|jpe?g|gif|webp)$/i;

/**
 * Runs an HTML file a team made, in a frame with its own blank origin:
 * its scripts work, but it cannot reach this site, its cookies or the API.
 */
export function HtmlPreview({ runID, path, onClose }: { runID: string; path: string; onClose: () => void }) {
  const [html, setHtml] = useState<string | null>(null);
  const [error, setError] = useState("");
  useEffect(() => {
    fetch(fileURL(runID, path, true), { credentials: "same-origin" })
      .then((r) => (r.ok ? r.text() : Promise.reject(new Error(tr("读取失败（{status}）", { status: r.status })))))
      .then(setHtml)
      .catch((e: Error) => setError(e.message));
  }, [runID, path]);
  useEffect(() => {
    const esc = (e: KeyboardEvent) => e.key === "Escape" && onClose();
    document.addEventListener("keydown", esc);
    return () => document.removeEventListener("keydown", esc);
  }, [onClose]);
  return (
    <div className="preview-backdrop" onClick={onClose}>
      <div className="preview-box" role="dialog" aria-label={tr("预览 {path}", { path })} onClick={(e) => e.stopPropagation()}>
        <div className="preview-head">
          <code>{path}</code>
          <span className="muted small">{tr("在隔离的环境里运行，访问不到平台和你的登录。引用的其他文件不会加载。")}</span>
          <a className="btn small" href={fileURL(runID, path)} download>
            {tr("下载")}
          </a>
          <button className="icon-btn" onClick={onClose} aria-label={tr("关闭预览")}>
            <Icon name="close" size={16} />
          </button>
        </div>
        {error ? (
          <p className="form-error">{error}</p>
        ) : html === null ? (
          <p className="muted">{tr("加载中…")}</p>
        ) : (
          <iframe className="preview-frame" title={path} sandbox="allow-scripts allow-pointer-lock" srcDoc={html} />
        )}
      </div>
    </div>
  );
}

interface Shared {
  shared: boolean;
  run_id: string;
  team: string;
  files: { path: string; name: string; size: number }[];
  note?: string;
}

/** Files the Commander handed over in a conversation (share_files). */
export function SharedFilesCard({ content }: { content: string }) {
  const s = parseJSON<Shared>(content);
  const [preview, setPreview] = useState<string | null>(null);
  if (!s?.shared || !s.files?.length) return null;
  // Zip by the files themselves, or by their folders when there are many.
  const zipPaths = s.files.length <= 40 ? s.files.map((f) => f.path) : [...new Set(s.files.map((f) => f.path.split("/").slice(0, f.path.startsWith("agents/") ? 2 : 1).join("/")))];
  const total = s.files.reduce((a, f) => a + f.size, 0);
  const firstHTML = s.files.find((f) => /(^|\/)index\.html?$/i.test(f.path)) ?? s.files.find((f) => htmlExt.test(f.path));
  return (
    <div className="shared-files">
      <div className="shared-head">
        <Icon name="file" size={16} />
        <b>{s.team ? tr("{team}的文件", { team: s.team }) : tr("文件")}</b>
        <span className="muted small">
          {tr("{length} 个 · {fmtSize}", { length: s.files.length, fmtSize: fmtSize(total) })}
        </span>
        <span className="shared-actions">
          {firstHTML && (
            <button type="button" className="btn small" onClick={() => setPreview(firstHTML.path)}>
              {tr("预览 {name}", { name: firstHTML.name })}
            </button>
          )}
          <a className="btn small primary" href={zipURL(s.run_id, zipPaths)} download>
            {tr("打包下载")}
          </a>
        </span>
      </div>
      {s.note && <p className="shared-note">{s.note}</p>}
      <ul className="shared-list">
        {s.files.map((f) => (
          <li key={f.path}>
            {imageExt.test(f.path) ? <img src={fileURL(s.run_id, f.path)} alt="" className="shared-thumb" /> : <Icon name="file" size={14} />}
            <span className="shared-name" title={f.path}>
              {f.path.replace(/^nas\//, "").replace(/^agents\//, "")}
            </span>
            <span className="muted small">{fmtSize(f.size)}</span>
            {htmlExt.test(f.path) && (
              <button type="button" className="link small" onClick={() => setPreview(f.path)}>
                {tr("预览")}
              </button>
            )}
            <a className="small" href={fileURL(s.run_id, f.path)} download>
              {tr("下载")}
            </a>
          </li>
        ))}
      </ul>
      {preview && <HtmlPreview runID={s.run_id} path={preview} onClose={() => setPreview(null)} />}
    </div>
  );
}
