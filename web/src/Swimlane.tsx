import { useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import { StatusIcon, statusLabel } from "./StatusIcon";
import { COMMANDER, fmtClock, statusAt, type Arrow, type Mark, type Span, type Timeline } from "./timeline";
import { tr } from "./i18n";

export type LaneSel = { kind: "span"; span: Span } | { kind: "mark"; mark: Mark } | { kind: "arrow"; arrow: Arrow } | null;

const LANE_H = 48;
const AXIS_H = 28;
const PAD = 16;
const OTHERS = "__others";
const STEPS = [1, 2, 5, 10, 15, 30, 60, 120, 300, 600, 900, 1800, 3600, 7200].map((s) => s * 1000);

const msgLabel: Record<string, string> = { task: tr("分配任务"), report: tr("汇报"), message: tr("消息"), system: tr("系统通知"), blocker: tr("阻碍"), ask: tr("请示主智能体"), answer: tr("主智能体答复"), steer: tr("方向调整（主智能体）") };

/**
 * One lane per agent on a shared time axis: what each was doing (bars),
 * what happened at a moment (marks above the bars) and messages between
 * them (vertical arrows). Click anything to see it in full.
 */
export function Swimlane({
  tl,
  now,
  live,
  sel,
  onSelect,
  names,
}: {
  tl: Timeline;
  now: number;
  live: boolean;
  sel: LaneSel;
  onSelect: (s: LaneSel) => void;
  names: (id: string) => string;
}) {
  const scroller = useRef<HTMLDivElement>(null);
  const [width, setWidth] = useState(800);
  const [zoom, setZoom] = useState(1); // 1 = the whole run fits
  const follow = useRef(true);

  useLayoutEffect(() => {
    const el = scroller.current;
    if (!el) return;
    const ro = new ResizeObserver(() => setWidth(el.clientWidth));
    ro.observe(el);
    setWidth(el.clientWidth);
    return () => ro.disconnect();
  }, []);

  const lanes = useMemo(() => {
    const ids = tl.agents.map((a) => a.id);
    // The Commander runs outside this run's turns, so it is not one of its
    // agents: it gets a row of its own only when it actually spoke (a steer
    // or an answer), and then it sits at the top.
    if (tl.commander > 0) ids.unshift(COMMANDER);
    if (tl.arrows.some((a) => a.cross)) ids.push(OTHERS);
    return ids;
  }, [tl.agents, tl.arrows, tl.commander]);
  const laneOf = (id: string) => {
    const i = lanes.indexOf(id);
    return i >= 0 ? i : lanes.indexOf(OTHERS);
  };

  const start = tl.start;
  const end = live ? Math.max(tl.end, now) : tl.end;
  const dur = Math.max(end - start, 10_000);
  const fit = Math.max(40, width - PAD * 2) / dur;
  const pps = fit * zoom; // pixels per millisecond
  const W = Math.max(width, dur * pps + PAD * 2);
  const H = AXIS_H + lanes.length * LANE_H + 8;
  const x = (t: number) => PAD + (t - start) * pps;
  const yMid = (i: number) => AXIS_H + i * LANE_H + LANE_H / 2 + 6;

  const step = STEPS.find((s) => s * pps >= 90) ?? STEPS[STEPS.length - 1];
  const ticks: number[] = [];
  for (let t = 0; t <= dur; t += step) ticks.push(t);

  // Live and zoomed in: keep the present in view unless the reader scrolled back.
  useEffect(() => {
    const el = scroller.current;
    if (el && live && follow.current) el.scrollLeft = el.scrollWidth;
  });

  const zoomTo = (z: number, anchorPx?: number) => {
    const el = scroller.current;
    const nz = Math.min(400, Math.max(1, z));
    if (!el) return setZoom(nz);
    const ax = anchorPx ?? el.clientWidth / 2;
    const tAt = (el.scrollLeft + ax - PAD) / pps;
    setZoom(nz);
    requestAnimationFrame(() => {
      el.scrollLeft = tAt * fit * nz + PAD - ax;
    });
  };
  useEffect(() => {
    const el = scroller.current;
    if (!el) return;
    const onWheel = (e: WheelEvent) => {
      if (!e.ctrlKey && !e.metaKey) return; // plain wheel scrolls the page
      e.preventDefault();
      const r = el.getBoundingClientRect();
      zoomTo(zoom * Math.exp(-e.deltaY * 0.004), e.clientX - r.left);
    };
    el.addEventListener("wheel", onWheel, { passive: false });
    return () => el.removeEventListener("wheel", onWheel);
  });

  const isSel = (k: string, v: unknown) => sel?.kind === k && (sel as { span?: unknown; mark?: unknown; arrow?: unknown })[k as "span"] === v;

  return (
    <div className="swim">
      <div className="swim-bar">
        <span className="muted small">{live ? tr("实时") : tr("全程")} {fmtClock(dur)}</span>
        <span className="swim-hint muted small">{tr("按住 Ctrl（Mac 上 ⌘）滚动滚轮缩放时间轴，横向拖动滚动条查看")}</span>
        <div className="seg-btns" role="group" aria-label={tr("时间轴缩放")}>
          <button type="button" onClick={() => zoomTo(zoom / 2)} disabled={zoom <= 1} aria-label={tr("缩小")}>
            −
          </button>
          <button type="button" onClick={() => zoomTo(1)} aria-pressed={zoom === 1}>
            {tr("全程")}
          </button>
          <button type="button" onClick={() => zoomTo(zoom * 2)} aria-label={tr("放大")}>
            +
          </button>
        </div>
      </div>
      <div className="swim-grid">
        <div className="swim-labels" style={{ paddingTop: AXIS_H }}>
          {lanes.map((id) => {
            if (id === COMMANDER)
              return (
                <div key={id} className="swim-label swim-cmd" style={{ height: LANE_H }} title={tr("主智能体：派任务、改方向、答复请示（commander）")}>
                  <span className="swim-who">
                    <span className="swim-name">{tr("主智能体")}</span>
                    <span className="swim-model">commander</span>
                  </span>
                </div>
              );
            if (id === OTHERS)
              return (
                <div key={id} className="swim-label" style={{ height: LANE_H }}>
                  <span className="swim-name muted">{tr("其他团队")}</span>
                </div>
              );
            const a = tl.agents.find((x) => x.id === id)!;
            const s = statusAt(tl, id, live ? now : tl.end);
            return (
              <div key={id} className="swim-label" style={{ height: LANE_H }} title={tr("{name}：{p}", { name: a.name, p: statusLabel[s.st] })}>
                <StatusIcon st={s.st} />
                <span className="swim-who">
                  <span className="swim-name">{a.name}</span>
                  <span className="swim-model">{a.role === "leader" ? tr("队长") : a.role === "member" ? tr("队员") : ""}{a.model ? ` · ${a.model}` : ""}</span>
                </span>
              </div>
            );
          })}
        </div>
        <div
          className="swim-scroll"
          ref={scroller}
          onScroll={(e) => {
            const el = e.currentTarget;
            follow.current = el.scrollLeft + el.clientWidth >= el.scrollWidth - 8;
          }}
        >
          <svg width={W} height={H} className="swim-svg" role="img" aria-label={tr("各成员的时间线")}>
            <defs>
              <pattern id="sw-wait" width="5" height="5" patternUnits="userSpaceOnUse" patternTransform="rotate(45)">
                <rect width="5" height="5" className="sw-wait-bg" />
                <rect width="1.5" height="5" className="sw-wait-line" />
              </pattern>
              {["task", "report", "message", "system", "blocker", "steer", "answer"].map((k) => (
                <marker key={k} id={`sw-arrow-${k}`} viewBox="0 0 8 8" refX="7" refY="4" markerWidth="7" markerHeight="7" orient="auto-start-reverse">
                  <path d="M0,0 L8,4 L0,8 z" className={`sw-head k-${k}`} />
                </marker>
              ))}
            </defs>
            {/* axis and grid */}
            {ticks.map((t) => (
              <g key={t}>
                <line className="sw-grid" x1={x(start + t)} x2={x(start + t)} y1={AXIS_H - 6} y2={H} />
                <text className="sw-tick" x={x(start + t) + 3} y={AXIS_H - 10}>
                  {fmtClock(t)}
                </text>
              </g>
            ))}
            {lanes.map((id, i) => (
              <rect key={id} className={`sw-lane ${i % 2 ? "odd" : ""}`} x={0} y={AXIS_H + i * LANE_H} width={W} height={LANE_H} />
            ))}
            {/* bars */}
            {tl.spans.map((s, k) => {
              const i = laneOf(s.agent);
              if (i < 0) return null;
              const x0 = x(s.t0), x1 = x(Math.min(s.t1, end));
              const wait = s.kind === "wait";
              const h = wait ? 10 : 18;
              return (
                <rect
                  key={k}
                  className={`sw-span k-${s.kind}${s.error ? " err" : ""}${s.open ? " open" : ""}${isSel("span", s) ? " sel" : ""}`}
                  x={x0}
                  y={yMid(i) - h / 2}
                  width={Math.max(2, x1 - x0)}
                  height={h}
                  rx={3}
                  onClick={() => onSelect({ kind: "span", span: s })}
                >
                  <title>{`${s.label}\n` + tr("{start} 起，{dur}", { start: fmtClock(s.t0 - start), dur: fmtClock(s.t1 - s.t0) }) + (s.error ? tr("，失败") : "")}</title>
                </rect>
              );
            })}
            {/* messages */}
            {tl.arrows.map((a) => {
              const fi = laneOf(a.fromOther ? OTHERS : a.from), ti = laneOf(a.toOther ? OTHERS : a.to);
              if (fi < 0 || ti < 0 || fi === ti) return null;
              const ax = x(a.t), y0 = yMid(fi), y1 = yMid(ti);
              const dir = y1 > y0 ? 1 : -1;
              return (
                <g key={a.id} className={`sw-msg k-${a.kind}${isSel("arrow", a) ? " sel" : ""}`} onClick={() => onSelect({ kind: "arrow", arrow: a })}>
                  <line x1={ax} x2={ax} y1={y0 + dir * 10} y2={y1 - dir * 10} markerEnd={`url(#sw-arrow-${a.kind})`} />
                  <line className="hit" x1={ax} x2={ax} y1={y0} y2={y1} />
                  <title>{tr("{p} → {p2}：{p3}\n{slice}", { p: a.fromLabel || names(a.from), p2: a.toLabel || names(a.to), p3: msgLabel[a.kind] ?? a.kind, slice: a.text.slice(0, 200) })}</title>
                </g>
              );
            })}
            {/* marks above the bars */}
            {tl.marks.map((m) => {
              const i = laneOf(m.agent);
              if (i < 0) return null;
              return (
                <g
                  key={m.id}
                  className={`sw-mark k-${m.kind} t-${m.tone ?? "none"}${isSel("mark", m) ? " sel" : ""}`}
                  transform={`translate(${x(m.t)},${yMid(i) - 17})`}
                  onClick={() => onSelect({ kind: "mark", mark: m })}
                >
                  <MarkGlyph m={m} />
                  <title>{m.label}</title>
                </g>
              );
            })}
            {live && <line className="sw-now" x1={x(now)} x2={x(now)} y1={AXIS_H - 6} y2={H} />}
          </svg>
        </div>
      </div>
      <div className="swim-legend">
        <span><i className="lg k-think" />{tr("思考")}</span>
        <span><i className="lg k-tool" />{tr("调工具")}</span>
        <span><i className="lg k-computer" />{tr("用电脑")}</span>
        <span><i className="lg k-wait" />{tr("等待")}</span>
        <span><i className="lg err" />{tr("失败")}</span>
        <span><svg width="12" height="12" viewBox="-6 -6 12 12" aria-hidden="true"><g className="sw-mark k-note"><MarkGlyph m={{ kind: "note" } as Mark} /></g></svg>{tr("贴白板")}</span>
        <span><svg width="12" height="12" viewBox="-6 -6 12 12" aria-hidden="true"><g className="sw-mark k-progress t-ok"><MarkGlyph m={{ kind: "progress" } as Mark} /></g></svg>{tr("里程碑")}</span>
        <span><svg width="14" height="12" viewBox="0 0 14 12" aria-hidden="true"><line x1="7" x2="7" y1="0" y2="12" className="lg-msg" /></svg>{tr("消息")}</span>
        <span><svg width="14" height="12" viewBox="0 0 14 12" aria-hidden="true"><line x1="7" x2="7" y1="0" y2="12" className="lg-msg lg-steer" /></svg>{tr("主智能体改方向")}</span>
        <span><svg width="14" height="12" viewBox="0 0 14 12" aria-hidden="true"><line x1="7" x2="7" y1="0" y2="12" className="lg-msg lg-answer" /></svg>{tr("主智能体答复请示")}</span>
      </div>
    </div>
  );
}

function MarkGlyph({ m }: { m: Pick<Mark, "kind"> }) {
  switch (m.kind) {
    case "note":
      return <rect x={-4.5} y={-4.5} width={9} height={9} rx={1.5} />;
    case "review":
      return <circle r={4.5} />;
    case "plan":
      return <path d="M-3.5,5 V-5 L4,-2.5 L-3.5,0" />;
    case "progress":
      return <path d="M0,-5.5 L5.5,0 L0,5.5 L-5.5,0 Z" />;
    case "report":
      return <path d="M-4,-5 H2 L4,-3 V5 H-4 Z" />;
    case "error":
      return <circle r={5} />;
    case "refusal":
      return <path d="M0,-5 L5,4.5 H-5 Z" />;
    case "resume":
      return <path d="M-4,-5 L5,0 L-4,5 Z" />;
    case "ask":
      // a question mark's dot over a raised hand: stop and ask
      return <path d="M-3,-2.5 A3,3 0 1,1 1,0.5 V2 M1,4.5 V5" fill="none" strokeWidth={1.6} />;
    case "replace":
      // two arrows: one seat, another model
      return <path d="M-5,-2 H3 L1,-4.5 M5,2 H-3 L-1,4.5" fill="none" strokeWidth={1.6} />;
    default:
      return <circle r={2.5} />;
  }
}
