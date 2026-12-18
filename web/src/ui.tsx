// Shared UI building blocks: icons, page header, cards, status badges.
import { Component, createContext, useContext, useEffect, useId, useRef, useState, type ErrorInfo, type MouseEvent, type ReactNode, type RefObject } from "react";
import { createPortal } from "react-dom";
import { duration, statusLabel } from "./format";
import type * as core from "./gen/core";
import { tr } from "./i18n";

const paths: Record<string, ReactNode> = {
  chat: <path d="M4 5.5A2.5 2.5 0 0 1 6.5 3h11A2.5 2.5 0 0 1 20 5.5v8a2.5 2.5 0 0 1-2.5 2.5H10l-4.5 4v-4h0A2.5 2.5 0 0 1 4 13.5z" />,
  list: (
    <>
      <path d="M9 6h11M9 12h11M9 18h11" />
      <circle cx="4.5" cy="6" r="1" />
      <circle cx="4.5" cy="12" r="1" />
      <circle cx="4.5" cy="18" r="1" />
    </>
  ),
  plus: (
    <>
      <circle cx="12" cy="12" r="8.5" />
      <path d="M12 8v8M8 12h8" />
    </>
  ),
  team: (
    <>
      <circle cx="9" cy="8" r="3" />
      <path d="M3.5 19a5.5 5.5 0 0 1 11 0" />
      <circle cx="17" cy="9" r="2.5" />
      <path d="M15.5 14.2A4.5 4.5 0 0 1 21 18.5" />
    </>
  ),
  server: (
    <>
      <rect x="4" y="4" width="16" height="6.5" rx="1.5" />
      <rect x="4" y="13.5" width="16" height="6.5" rx="1.5" />
      <path d="M8 7.25h.01M8 16.75h.01" />
    </>
  ),
  users: (
    <>
      <circle cx="12" cy="8" r="3.5" />
      <path d="M5 20a7 7 0 0 1 14 0" />
    </>
  ),
  logout: <path d="M15 4h3a2 2 0 0 1 2 2v12a2 2 0 0 1-2 2h-3M10 8l-4 4 4 4M6 12h10" />,
  menu: <path d="M4 7h16M4 12h16M4 17h16" />,
  prompt: (
    <>
      <path d="M5 4h14a1 1 0 0 1 1 1v11a1 1 0 0 1-1 1h-8l-4 3v-3H5a1 1 0 0 1-1-1V5a1 1 0 0 1 1-1z" />
      <path d="M8 9l2 1.5L8 12M12.5 12H16" />
    </>
  ),
  board: (
    <>
      <rect x="3.5" y="4" width="17" height="12" rx="1.5" />
      <path d="M8 20l2-4M16 20l-2-4M7.5 8h4M7.5 11h6M15.5 8.5h1.5v2h-1.5z" />
    </>
  ),
  book: (
    <>
      <path d="M4 5.5A2.5 2.5 0 0 1 6.5 3H20v15H6.5A2.5 2.5 0 0 0 4 20.5z" />
      <path d="M4 20.5A2.5 2.5 0 0 1 6.5 18H20" />
    </>
  ),
  tool: <path d="M14.7 6.3a4 4 0 0 0-5.4 5.1L4 16.7V20h3.3l5.3-5.3a4 4 0 0 0 5.1-5.4l-2.5 2.5-2.4-.6-.6-2.4z" />,
  sun: (
    <>
      <circle cx="12" cy="12" r="4" />
      <path d="M12 2.5v2M12 19.5v2M2.5 12h2M19.5 12h2M5.3 5.3l1.4 1.4M17.3 17.3l1.4 1.4M5.3 18.7l1.4-1.4M17.3 6.7l1.4-1.4" />
    </>
  ),
  eye: (
    <>
      <path d="M2.5 12S6 5.5 12 5.5 21.5 12 21.5 12 18 18.5 12 18.5 2.5 12 2.5 12z" />
      <circle cx="12" cy="12" r="3" />
    </>
  ),
  orbit: (
    <>
      <path d="M20 12a8 8 0 1 1-2.3-5.7" />
      <path d="M20 4v4h-4" />
      <circle cx="12" cy="12" r="2.5" />
    </>
  ),
  moon: <path d="M20 14.5A8 8 0 0 1 9.5 4a8 8 0 1 0 10.5 10.5z" />,
  monitor: (
    <>
      <rect x="3" y="4" width="18" height="12.5" rx="1.5" />
      <path d="M8.5 20h7M12 16.5V20" />
    </>
  ),
  chevron: <path d="M9 6l6 6-6 6" />,
  chevronDown: <path d="M6 9l6 6 6-6" />,
  help: (
    <>
      <circle cx="12" cy="12" r="8.5" />
      <path d="M9.6 9.4a2.5 2.5 0 0 1 4.8.9c0 1.6-2.4 2.1-2.4 3.4M12 16.6v.1" />
    </>
  ),
  sidebar: (
    <>
      <rect x="3" y="4" width="18" height="16" rx="2.5" />
      <path d="M9 4v16" />
    </>
  ),
  edit: <path d="M4 20h4L19 9l-4-4L4 16zM14 6l4 4" />,
  coin: (
    <>
      <circle cx="12" cy="12" r="8.5" />
      <path d="M14.8 9.2c-.5-.9-1.6-1.4-2.8-1.4-1.6 0-2.8.8-2.8 2.1 0 2.9 5.7 1.6 5.7 4.3 0 1.3-1.3 2.1-2.9 2.1-1.3 0-2.4-.6-2.9-1.5M12 6v1.8M12 16.3V18" />
    </>
  ),
  newChat: (
    <>
      <path d="M12 4H6.5A2.5 2.5 0 0 0 4 6.5v11A2.5 2.5 0 0 0 6.5 20h11a2.5 2.5 0 0 0 2.5-2.5V12" />
      <path d="M9 15h3l8-8-3-3-8 8z" />
    </>
  ),
  map: (
    <>
      <path d="M12 3.5 20.5 8 12 12.5 3.5 8z" />
      <path d="M3.5 12 12 16.5 20.5 12M3.5 16 12 20.5 20.5 16" />
    </>
  ),
  vault: (
    <>
      <rect x="3.5" y="5" width="17" height="14" rx="2" />
      <circle cx="12" cy="12" r="3" />
      <path d="M12 9v-.5M15 12h.5M7 19v1.5M17 19v1.5" />
    </>
  ),
  copy: (
    <>
      <rect x="8" y="8" width="12" height="12" rx="2" />
      <path d="M16 8V6a2 2 0 0 0-2-2H6a2 2 0 0 0-2 2v8a2 2 0 0 0 2 2h2" />
    </>
  ),
  trash: <path d="M4 7h16M9 7V4.5h6V7M6.5 7l1 13h9l1-13M10 11v6M14 11v6" />,
  clip: <path d="M20 11.5l-7.8 7.8a5 5 0 0 1-7.1-7.1l8.3-8.3a3.3 3.3 0 0 1 4.7 4.7l-8.3 8.3a1.7 1.7 0 0 1-2.4-2.4l7.6-7.6" />,
  arrowUp: <path d="M12 19V5M6 11l6-6 6 6" />,
  stop: <rect x="7" y="7" width="10" height="10" rx="1.5" />,
  close: <path d="M6 6l12 12M18 6L6 18" />,
  more: <path d="M5.5 12h.01M12 12h.01M18.5 12h.01" strokeWidth="3" />,
  check: <path d="M5 12.5l4.5 4.5L19 7" />,
  file: (
    <>
      <path d="M14 3H7a2 2 0 0 0-2 2v14a2 2 0 0 0 2 2h10a2 2 0 0 0 2-2V8z" />
      <path d="M14 3v5h5M9 13h6M9 17h4" />
    </>
  ),
  image: (
    <>
      <rect x="3" y="4" width="18" height="16" rx="2" />
      <circle cx="9" cy="10" r="1.75" />
      <path d="M21 16l-5-5-9 9" />
    </>
  ),
  search: (
    <>
      <circle cx="11" cy="11" r="6.5" />
      <path d="M16 16l4.5 4.5" />
    </>
  ),
  external: <path d="M14 4h6v6M20 4l-9 9M18 14v4a2 2 0 0 1-2 2H6a2 2 0 0 1-2-2V8a2 2 0 0 1 2-2h4" />,
  audit: (
    <>
      <path d="M12 3l7 3v5c0 4.5-3 8-7 10-4-2-7-5.5-7-10V6l7-3z" />
      <path d="M9 12l2 2 4-4" />
    </>
  ),
};

export function Icon({ name, size = 18 }: { name: keyof typeof paths | string; size?: number }) {
  return (
    <svg
      className="icon"
      width={size}
      height={size}
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      strokeWidth="1.75"
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden="true"
    >
      {paths[name]}
    </svg>
  );
}

/** A ? beside a heading; the explanation shows on hover, focus or tap. */
export function HelpTip({ children, label = tr("说明") }: { children: ReactNode; label?: string }) {
  const [open, setOpen] = useState(false);
  const id = useId();
  return (
    <span className={`help-tip ${open ? "open" : ""}`} onMouseLeave={() => setOpen(false)}>
      <button
        type="button"
        className="help-btn"
        aria-label={label}
        aria-describedby={id}
        aria-expanded={open}
        onClick={() => setOpen(!open)}
        onBlur={() => setOpen(false)}
        onKeyDown={(e) => e.key === "Escape" && setOpen(false)}
      >
        <Icon name="help" size={17} />
      </button>
      <span role="tooltip" id={id} className="help-pop">
        {children}
      </span>
    </span>
  );
}

// ---- right-click menus on list items ----

export interface MenuItem {
  label: string;
  icon?: string;
  danger?: boolean;
  onSelect: () => void;
}

/** Closes a popover while it is open: on a press outside `box` (pointer events,
    so a tap on a touch screen counts the same as a click) and on Esc; with
    `wheel`, also when the page or canvas is scrolled. The button that opens the
    popover belongs inside `box`, or pressing it would close and reopen it. */
export function useDismiss(open: boolean, box: RefObject<HTMLElement | null>, close: () => void, opts: { wheel?: boolean } = {}) {
  const closeRef = useRef(close);
  closeRef.current = close;
  const wheel = !!opts.wheel;
  useEffect(() => {
    if (!open) return;
    const off = (e: PointerEvent) => {
      if (!box.current?.contains(e.target as Node)) closeRef.current();
    };
    const esc = (e: KeyboardEvent) => {
      if (e.key === "Escape") closeRef.current();
    };
    const scrolled = () => closeRef.current();
    document.addEventListener("pointerdown", off);
    document.addEventListener("keydown", esc);
    if (wheel) document.addEventListener("wheel", scrolled, { passive: true });
    return () => {
      document.removeEventListener("pointerdown", off);
      document.removeEventListener("keydown", esc);
      document.removeEventListener("wheel", scrolled);
    };
  }, [open, box, wheel]);
}

/** State for a right-click menu: open(e, item) on contextmenu; closes on
    click elsewhere, Esc, scroll or resize. */
export function useContextMenu<T>() {
  const [menu, setMenu] = useState<{ x: number; y: number; item: T } | null>(null);
  useEffect(() => {
    if (!menu) return;
    const close = () => setMenu(null);
    const esc = (e: KeyboardEvent) => e.key === "Escape" && close();
    document.addEventListener("mousedown", close);
    document.addEventListener("keydown", esc);
    window.addEventListener("resize", close);
    document.addEventListener("scroll", close, true);
    return () => {
      document.removeEventListener("mousedown", close);
      document.removeEventListener("keydown", esc);
      window.removeEventListener("resize", close);
      document.removeEventListener("scroll", close, true);
    };
  }, [menu]);
  const open = (e: MouseEvent, item: T) => {
    e.preventDefault();
    setMenu({ x: Math.min(e.clientX, window.innerWidth - 190), y: Math.min(e.clientY, window.innerHeight - 110), item });
  };
  return { menu, open, close: () => setMenu(null) };
}

export function ContextMenu({ at, items, onClose }: { at: { x: number; y: number } | null; items: MenuItem[]; onClose: () => void }) {
  if (!at) return null;
  return createPortal(
    <div className="ctx-menu" role="menu" style={{ left: at.x, top: at.y }} onMouseDown={(e) => e.stopPropagation()}>
      {items.map((it) => (
        <button
          key={it.label}
          role="menuitem"
          className={it.danger ? "ctx-danger" : ""}
          onClick={() => {
            onClose();
            it.onSelect();
          }}
        >
          {it.icon && <Icon name={it.icon} size={15} />} {it.label}
        </button>
      ))}
    </div>,
    document.body,
  );
}

/** Where a page's breadcrumbs go: the top bar (set by the app shell). */
export const CrumbTarget = createContext<HTMLElement | null>(null);

/** A page's location ("金库 › 待批准"), shown in the top bar. */
export function Crumbs({ items }: { items: { label: string; href?: string }[] }) {
  const target = useContext(CrumbTarget);
  const nav = (
    <nav className="crumbs" aria-label={tr("位置")}>
      {items.map((c, i) => (
        <span key={i}>
          {c.href ? <a href={c.href}>{c.label}</a> : c.label}
          {i < items.length - 1 && <Icon name="chevron" size={12} />}
        </span>
      ))}
    </nav>
  );
  return target ? createPortal(nav, target) : nav;
}

export function PageHeader({
  title,
  description,
  meta,
  actions,
  crumbs,
}: {
  title: ReactNode;
  /** What the page is for: shown in a tooltip behind a ? beside the title. */
  description?: ReactNode;
  /** Always-visible line under the title (status, dates…). */
  meta?: ReactNode;
  actions?: ReactNode;
  crumbs?: { label: string; href?: string }[];
}) {
  return (
    <header className="page-header">
      {crumbs && <Crumbs items={crumbs} />}
      <div className="page-header-row">
        <div className="page-header-text">
          <div className="page-title">
            <h1>{title}</h1>
            {description && <HelpTip>{description}</HelpTip>}
          </div>
          {meta && <div className="page-meta">{meta}</div>}
        </div>
        {actions && <div className="page-actions">{actions}</div>}
      </div>
    </header>
  );
}

export function Card({
  title,
  description,
  actions,
  footer,
  children,
  className,
  flush,
}: {
  title?: ReactNode;
  description?: ReactNode;
  actions?: ReactNode;
  footer?: ReactNode;
  children?: ReactNode;
  className?: string;
  flush?: boolean;
}) {
  return (
    <section className={`card ${className ?? ""}`}>
      {(title || actions) && (
        <div className="card-header">
          <div>
            {title && <h2>{title}</h2>}
            {description && <p>{description}</p>}
          </div>
          {actions && <div className="card-actions">{actions}</div>}
        </div>
      )}
      <div className={flush ? "card-body flush" : "card-body"}>{children}</div>
      {footer && <div className="card-footer">{footer}</div>}
    </section>
  );
}

const tone: Record<string, string> = {
  running: "info",
  succeeded: "success",
  failed: "danger",
  refused: "danger",
  cancelled: "neutral",
  paused: "warning",
  exhausted: "warning",
};

/** How long a run has spent working, pauses and restarts left out; ticks while it runs. */
export function RunDuration({ run, status }: { run: core.Run; status?: string }) {
  const live = !!run.active_since && (status ?? run.status) === "running";
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    if (!live) return;
    const t = setInterval(() => setNow(Date.now()), 1000);
    return () => clearInterval(t);
  }, [live]);
  let n = run.active_ms ?? 0;
  if (run.active_since) {
    const end = live ? now : run.finished_at ? Date.parse(run.finished_at) : now;
    n += Math.max(0, end - Date.parse(run.active_since));
  }
  return <>{duration(n)}</>;
}

export function StatusBadge({ status }: { status: string }) {
  return <span className={`badge badge-${tone[status] ?? "neutral"}`}>{statusLabel[status] ?? status}</span>;
}

// ErrorBoundary keeps a rendering error in one page from blanking the app.
export class ErrorBoundary extends Component<{ children: ReactNode }, { error: Error | null }> {
  state = { error: null as Error | null };

  static getDerivedStateFromError(error: Error) {
    return { error };
  }

  componentDidCatch(error: Error, info: ErrorInfo) {
    console.error("page failed to render", error, info.componentStack);
  }

  render() {
    if (!this.state.error) return this.props.children;
    return (
      <div className="card card-pad page-error" role="alert">
        <h2>{tr("这个页面显示出错了")}</h2>
        <p className="muted">{tr("数据没有丢失。可以刷新重试；如果一直出错，请把下面的错误信息告诉开发者。")}</p>
        <pre className="cmd">{this.state.error.message}</pre>
        <div className="actions">
          <button className="primary" onClick={() => location.reload()}>
            {tr("刷新页面")}
          </button>
          <a href="#/runs">{tr("返回任务列表")}</a>
        </div>
      </div>
    );
  }
}
