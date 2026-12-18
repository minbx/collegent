import { useEffect, useRef, useState } from "react";
import type * as core from "./gen/core";
import { listRunApprovals, startupNotices, type StartupNotice } from "./api";
import { count } from "./format";
import { tr } from "./i18n";

const readKey = "startupNotice.read";
const toastKey = (id: string) => `startupNotice.toast.${id}`;

function fmtWhen(iso: string): string {
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return iso;
  const p = (n: number) => String(n).padStart(2, "0");
  return `${p(d.getMonth() + 1)}-${p(d.getDate())} ${p(d.getHours())}:${p(d.getMinutes())}:${p(d.getSeconds())}`;
}

const reasonLabel = (n: StartupNotice) => (n.reason === "restart" ? tr("重启") : tr("冷启动"));

function detail(n: StartupNotice): string {
  const recovered =
    n.recovered > 0 ? tr("，恢复了 {recovered} 个被中断的任务", { recovered: n.recovered }) : tr("，没有被中断的任务");
  const base = tr("{reasonLabel} · 启动时间 {fmtWhen} · PID {pid}{recovered}", { reasonLabel: reasonLabel(n), fmtWhen: fmtWhen(n.started_at), pid: n.pid, recovered });
  return n.commander_note ? tr("主智能体：{commander_note}（{base}）", { commander_note: n.commander_note, base }) : base;
}

// StartupNoticeBell is the global, process-level notice channel. A notice is
// shown as a one-time toast per browser (keyed by notice id) and stays in the
// bell list; older notices are never replayed.
export function StartupNoticeBell() {
  const [notices, setNotices] = useState<StartupNotice[]>([]);
  const [open, setOpen] = useState(false);
  const [toast, setToast] = useState<StartupNotice | null>(null);
  const [unread, setUnread] = useState(false);
  // Plugin calls on runs waiting for a person: shown first, with a dot while any wait.
  const [waiting, setWaiting] = useState<core.PendingApproval[]>([]);
  const box = useRef<HTMLDivElement | null>(null);

  useEffect(() => {
    let live = true;
    const load = () =>
      listRunApprovals()
        .then((a) => live && setWaiting(a))
        .catch(() => undefined);
    load();
    const t = window.setInterval(load, 10000);
    return () => {
      live = false;
      window.clearInterval(t);
    };
  }, []);

  useEffect(() => {
    let live = true;
    const load = () => {
      startupNotices()
        .then((list) => {
          if (!live) return;
          setNotices(list);
          const latest = list[0];
          if (!latest) return;
          let read = "";
          try {
            read = localStorage.getItem(readKey) ?? "";
          } catch {
            /* not remembered */
          }
          setUnread(latest.id !== read);
          let shown = "";
          try {
            shown = localStorage.getItem(toastKey(latest.id)) ?? "";
          } catch {
            /* not remembered */
          }
          if (!shown) {
            try {
              localStorage.setItem(toastKey(latest.id), "1");
            } catch {
              /* not remembered */
            }
            setToast(latest);
          }
        })
        .catch(() => undefined);
    };
    load();
    const t = window.setInterval(load, 60000);
    return () => {
      live = false;
      window.clearInterval(t);
    };
  }, []);

  useEffect(() => {
    if (!toast) return;
    const t = window.setTimeout(() => setToast(null), 15000);
    return () => window.clearTimeout(t);
  }, [toast]);

  useEffect(() => {
    if (!open) return;
    const onDown = (e: MouseEvent) => {
      if (box.current && !box.current.contains(e.target as Node)) setOpen(false);
    };
    window.addEventListener("mousedown", onDown);
    return () => window.removeEventListener("mousedown", onDown);
  }, [open]);

  const toggle = () => {
    setOpen(!open);
    if (!open && notices[0]) {
      try {
        localStorage.setItem(readKey, notices[0].id);
      } catch {
        /* not remembered */
      }
      setUnread(false);
    }
  };

  return (
    <div className="startup-notice" ref={box}>
      <button
        className="icon-btn"
        onClick={toggle}
        title={waiting.length ? tr("平台通知（{length} 项等你批准）", { length: waiting.length }) : tr("平台通知")}
        aria-label={waiting.length ? tr("平台通知（{length} 项等你批准）", { length: waiting.length }) : unread ? tr("平台通知（有新通知）") : tr("平台通知")}
        aria-expanded={open}
      >
        <svg
          className="icon"
          width={18}
          height={18}
          viewBox="0 0 24 24"
          fill="none"
          stroke="currentColor"
          strokeWidth={1.7}
          strokeLinecap="round"
          strokeLinejoin="round"
          aria-hidden="true"
        >
          <path d="M18 9a6 6 0 0 0-12 0c0 5-2 6-2 6h16s-2-1-2-6" />
          <path d="M10 20a2.2 2.2 0 0 0 4 0" />
        </svg>
        {(unread || waiting.length > 0) && <span className="startup-dot" />}
      </button>
      {open && (
        <div className="startup-pop" role="dialog" aria-label={tr("平台通知")}>
          {waiting.length > 0 && (
            <>
              <div className="startup-pop-title">{tr("等你批准（{length}）", { length: waiting.length })}</div>
              <ul className="startup-list">
                {waiting.map((a) => (
                  <li key={a.ask.approval_id} className="is-latest">
                    <a className="startup-line" href={`#/runs/${a.run_id}`} onClick={() => setOpen(false)}>
                      {a.ask.title}
                    </a>
                    {a.ask.reason && <div className="startup-meta">{tr("理由：{reason}", { reason: a.ask.reason })}</div>}
                    <div className="startup-meta">{tr("在执行页批准或拒绝；30 分钟没人处理就不执行")}</div>
                  </li>
                ))}
              </ul>
            </>
          )}
          <div className="startup-pop-title">{tr("平台通知")}</div>
          {notices.length === 0 ? (
            <p className="startup-empty">{tr("还没有启动通知。")}</p>
          ) : (
            <ul className="startup-list">
              {notices.map((n) => (
                <li key={n.id} className={n.id === notices[0].id ? "is-latest" : ""}>
                  <div className="startup-line">
                    {tr("启动完成")} <span className="startup-tag">{reasonLabel(n)}</span>
                  </div>
                  <div className="startup-meta">
                    {tr("启动时间 {fmtWhen} · PID {pid}", { fmtWhen: fmtWhen(n.started_at), pid: n.pid })}
                  </div>
                  <div className="startup-meta">{tr("恢复了 {recovered} 个被中断的任务", { recovered: n.recovered })}</div>
                  {n.commander_note && (
                    <div className="startup-meta">
                      <strong>{tr("主智能体")}</strong>{tr("：{commander_note}", { commander_note: n.commander_note })}
                    </div>
                  )}
                  {!n.commander_note && n.commander_error && (
                    <div className="startup-meta">{tr("主智能体这次没有汇报（失败已记入日志）")}</div>
                  )}
                  {(n.commander_tokens ?? 0) > 0 && (
                    <div className="startup-meta">
                      {tr("本次汇报 {count} token {p}", { count: count(n.commander_tokens ?? 0), p: (n.commander_cost_usd ?? 0) > 0 ? ` · $${(n.commander_cost_usd ?? 0).toFixed(4)}` : "" })}
                    </div>
                  )}
                </li>
              ))}
            </ul>
          )}
        </div>
      )}
      {toast && (
        <div className="startup-toast" role="status">
          <div className="startup-toast-body">
            <strong>{tr("启动完成")}</strong>
            <span>{detail(toast)}</span>
          </div>
          <button className="startup-toast-close" onClick={() => setToast(null)} aria-label={tr("关闭通知")}>
            ×
          </button>
        </div>
      )}
    </div>
  );
}
