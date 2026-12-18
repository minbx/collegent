import type { AgentStatus } from "./timeline";
import { tr } from "./i18n";

export const statusLabel: Record<AgentStatus, string> = {
  off: tr("未开始"),
  idle: tr("空闲"),
  work: tr("在想"),
  computer: tr("在用电脑"),
  wait: tr("在等"),
  stuck: tr("卡住"),
  silent: tr("没汇报"),
  done: tr("已交付"),
};

/** The glyph inside a status badge, drawn around (0,0) in a 16×16 box. */
export function StatusGlyph({ st }: { st: AgentStatus }) {
  switch (st) {
    case "work":
      return (
        <>
          <circle className="gf d1" cx={-3} r={1.2} />
          <circle className="gf d2" r={1.2} />
          <circle className="gf d3" cx={3} r={1.2} />
        </>
      );
    case "computer":
      return (
        <>
          <rect className="g" x={-3.8} y={-3.4} width={7.6} height={5.2} rx={0.8} />
          <path className="g" d="M-1.8,3.6 H1.8 M0,1.8 V3.6" />
        </>
      );
    case "wait":
      return <path className="g" d="M-2.8,-3.8 H2.8 L-2.8,3.8 H2.8 Z" />;
    case "stuck":
      return (
        <>
          <rect className="gf" x={-0.95} y={-4.2} width={1.9} height={5} rx={0.6} />
          <circle className="gf" cy={3} r={1.05} />
        </>
      );
    case "silent":
      return (
        <>
          <path className="g" d="M-3.8,-3 H3.8 V1.6 H-0.6 L-2.6,3.4 V1.6 H-3.8 Z" />
          <path className="g" d="M-4.6,4.4 L4.6,-4.4" />
        </>
      );
    case "done":
      return <path className="g" d="M-3.4,0.2 L-1,2.6 L3.6,-2.4" style={{ strokeWidth: 1.6 }} />;
    default:
      return null;
  }
}

/** A round status badge as a standalone icon. */
export function StatusIcon({ st, size = 16, title }: { st: AgentStatus; size?: number; title?: string }) {
  return (
    <svg className="status-icon" width={size} height={size} viewBox="-8 -8 16 16" role="img" aria-label={title ?? statusLabel[st]}>
      <g className={`sbadge s-${st}`}>
        <circle className="bg" r={7} />
        <StatusGlyph st={st} />
      </g>
    </svg>
  );
}
