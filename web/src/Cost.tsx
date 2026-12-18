// 成本: what the platform spends — tokens and money, where they go, and
// where they are wasted.
import { useEffect, useMemo, useState } from "react";
import { getCost } from "./api";
import type * as cost from "./gen/cost";
import { count, statusLabel } from "./format";
import { useProject } from "./project";
import { PageHeader } from "./ui";
import { tr } from "./i18n";

const periods = [
  { days: 7, label: tr("近 7 天") },
  { days: 30, label: tr("近 30 天") },
  { days: 90, label: tr("近 90 天") },
  { days: 0, label: tr("全部") },
];

export function money(n: number): string {
  if (!n) return "$0";
  if (n < 0.01) return `$${n.toFixed(4)}`;
  if (n < 100) return `$${n.toFixed(2)}`;
  return `$${Math.round(n).toLocaleString("en-US")}`;
}

const pct = (x: number) => `${(x * 100).toFixed(x < 0.1 ? 1 : 0)}%`;
const tokensOf = (l: cost.Line) => l.input_tokens + l.cache_read_tokens + l.cache_write_tokens + l.output_tokens;
const sentOf = (l: cost.Line) => l.input_tokens + l.cache_read_tokens + l.cache_write_tokens;

type Dim = "by_project" | "by_mission" | "by_run" | "by_role" | "by_model";
const dims: { id: Dim; label: string }[] = [
  { id: "by_mission", label: tr("按任务") },
  { id: "by_run", label: tr("按团队执行") },
  { id: "by_role", label: tr("按角色") },
  { id: "by_model", label: tr("按模型") },
  { id: "by_project", label: tr("按项目") },
];

export function CostPage() {
  const { current: project, name: projectName } = useProject();
  const [days, setDays] = useState(30);
  const [rep, setRep] = useState<cost.Report | null>(null);
  const [error, setError] = useState("");
  const [dim, setDim] = useState<Dim>("by_mission");

  useEffect(() => {
    setRep(null);
    setError("");
    getCost(project, days)
      .then(setRep)
      .catch((e: Error) => setError(e.message));
  }, [project, days]);

  const priced = !!rep && rep.total.cost + rep.tool_cost > 0;

  return (
    <>
      <PageHeader
        title={tr("成本")}
        description={project ? tr("项目「{name}」的 token 用量和花费：从哪里来、花在哪、哪里浪费。金额按模型端点里填的价格计算。", { name: projectName(project) }) : tr("所有项目的 token 用量和花费：从哪里来、花在哪、哪里浪费。金额按模型端点里填的价格计算。")}
        actions={
          <div className="seg-tabs" role="tablist" aria-label={tr("时间范围")}>
            {periods.map((p) => (
              <button key={p.days} role="tab" aria-selected={days === p.days} className={days === p.days ? "on" : ""} onClick={() => setDays(p.days)}>
                {p.label}
              </button>
            ))}
          </div>
        }
      />
      <section className="page cost-page">
        {error && <p className="form-error">{error}</p>}
        {!rep && !error && <p className="muted">{tr("加载中…")}</p>}
        {rep && (
          <>
            {rep.unpriced.length > 0 && <UnpricedNotice rep={rep} />}
            <Tiles rep={rep} />
            <DailyChart rep={rep} priced={priced} />
            <div className="card table-card">
              <div className="card-head">
                <h2>{tr("花在哪里")}</h2>
                <div className="seg-tabs small-tabs" role="tablist" aria-label={tr("分组")}>
                  {dims.map((d) => (
                    <button key={d.id} role="tab" aria-selected={dim === d.id} className={dim === d.id ? "on" : ""} onClick={() => setDim(d.id)}>
                      {d.label}
                    </button>
                  ))}
                </div>
              </div>
              <Breakdown key={dim} lines={rep[dim]} total={rep.total} dim={dim} priced={priced} showSub={!(project && dim === "by_mission")} />
            </div>
            <Waste rep={rep} priced={priced} />
            <Tools rep={rep} />
          </>
        )}
      </section>
    </>
  );
}

function UnpricedNotice({ rep }: { rep: cost.Report }) {
  return (
    <div className="notice notice-warning">
      <strong>{tr("有模型没有填价格，金额会偏低。")}</strong>
      <ul>
        {rep.unpriced.slice(0, 6).map((u) => (
          <li key={u.endpoint + u.model}>
            {u.name} / <code>{u.model}</code>{tr("：{count} token，{note}", { count: count(u.tokens), note: u.note })}
          </li>
        ))}
      </ul>
      <a href="#/settings">{tr("到「模型端点」填价格")}</a>
      <span className="muted small">{tr("（OpenCode Go 等服务商可以「从服务商获取模型列表」自动带价格）")}</span>
    </div>
  );
}

function Tiles({ rep }: { rep: cost.Report }) {
  const t = rep.total;
  const spend = t.spend + rep.tool_cost;
  return (
    <div className="cost-tiles">
      <div className="tile">
        <div className="tile-label">{tr("折算总成本")}</div>
        <div className="tile-value">{money(t.cost + rep.tool_cost)}</div>
        <div className="tile-sub">{tr("按量支出 + 订阅用量按标价折算，用来比较和优化")}</div>
      </div>
      <div className="tile">
        <div className="tile-label">{tr("按量支出")}</div>
        <div className="tile-value">{money(spend)}</div>
        <div className="tile-sub">
          {rep.estimated > 0 ? tr("其中 {money} 按现价估算", { money: money(rep.estimated) }) : tr("模型 + 付费搜索")}
          {rep.tool_cost > 0 && tr(" · 搜索 {money}", { money: money(rep.tool_cost) })}
        </div>
      </div>
      <div className="tile">
        <div className="tile-label">{tr("订阅")}</div>
        <div className="tile-value">{rep.fees.length ? tr("{money}/月", { money: money(rep.fees_total) }) : "—"}</div>
        <div className="tile-sub">{rep.fees.length ? tr("用量折算 {value}（{fees}）", { value: money(t.sub_value), fees: rep.fees.map((f) => f.name).join(tr("、")) }) : tr("没有用到订阅制端点")}</div>
      </div>
      <div className="tile">
        <div className="tile-label">Token</div>
        <div className="tile-value">{count(tokensOf(t))}</div>
        <div className="tile-sub">
          {tr("{toLocaleString} 次调用 · 输入占 {pct} · 缓存命中 {pct2}", { toLocaleString: t.calls.toLocaleString(), pct: pct(rep.waste.input_share), pct2: pct(rep.waste.cache_hit_rate) })}
        </div>
      </div>
    </div>
  );
}

function DailyChart({ rep, priced }: { rep: cost.Report; priced: boolean }) {
  const [hover, setHover] = useState<number | null>(null);
  const [byMoney, setByMoney] = useState(priced);
  useEffect(() => setByMoney(priced), [priced]);
  const days = rep.by_day;
  const val = (l: cost.Line) => (byMoney ? l.cost : tokensOf(l));
  const max = Math.max(1e-9, ...days.map(val));
  if (days.length === 0) {
    return (
      <div className="card card-pad">
        <p className="muted">{tr("这段时间没有模型调用。")}</p>
      </div>
    );
  }
  const W = 720,
    H = 140,
    pad = 28;
  const bw = Math.max(4, Math.min(28, (W - pad) / days.length - 4));
  const step = (W - pad) / days.length;
  const h = hover !== null ? days[hover] : null;
  return (
    <div className="card card-pad daily">
      <div className="card-head">
        <h2>{tr("每日")}{byMoney ? tr("折算成本") : " token"}</h2>
        <div className="seg-tabs small-tabs" role="tablist" aria-label={tr("单位")}>
          <button role="tab" aria-selected={byMoney} className={byMoney ? "on" : ""} onClick={() => setByMoney(true)} disabled={!priced}>
            {tr("金额")}
          </button>
          <button role="tab" aria-selected={!byMoney} className={!byMoney ? "on" : ""} onClick={() => setByMoney(false)}>
            Token
          </button>
        </div>
      </div>
      <div className="daily-wrap" onMouseLeave={() => setHover(null)}>
        <svg viewBox={`0 0 ${W} ${H + 22}`} role="img" aria-label={tr("每日用量柱状图")} className="daily-svg">
          {[0.5, 1].map((f) => (
            <g key={f}>
              <line x1={pad} x2={W} y1={H - (H - 10) * f} y2={H - (H - 10) * f} className="grid" />
              <text x={pad - 4} y={H - (H - 10) * f + 4} className="axis" textAnchor="end">
                {byMoney ? money(max * f) : count(Math.round(max * f))}
              </text>
            </g>
          ))}
          <line x1={pad} x2={W} y1={H} y2={H} className="baseline" />
          {days.map((d, i) => {
            const bh = Math.max(val(d) > 0 ? 2 : 0, ((H - 10) * val(d)) / max);
            const x = pad + i * step + (step - bw) / 2;
            return (
              <g key={d.key} onMouseEnter={() => setHover(i)}>
                <rect x={pad + i * step} y={0} width={step} height={H} className="hit" />
                <path
                  d={`M${x},${H} V${H - bh + Math.min(4, bh)} q0,-${Math.min(4, bh)} ${Math.min(4, bw / 2)},-${Math.min(4, bh)} H${x + bw - Math.min(4, bw / 2)} q${Math.min(4, bw / 2)},0 ${Math.min(4, bw / 2)},${Math.min(4, bh)} V${H} z`}
                  className={`bar ${hover === i ? "on" : ""}`}
                />
                {(days.length <= 14 || i % Math.ceil(days.length / 10) === 0) && (
                  <text x={x + bw / 2} y={H + 16} className="axis" textAnchor="middle">
                    {d.key.slice(5)}
                  </text>
                )}
              </g>
            );
          })}
        </svg>
        {h && (
          <div className="chart-tip" style={{ left: `${((pad + (hover! + 0.5) * step) / W) * 100}%` }}>
            <strong>{h.key}</strong>
            <span>{money(h.cost)}</span>
            <span>
              {tr("{count} token · {calls} 次调用", { count: count(tokensOf(h)), calls: h.calls })}
            </span>
          </div>
        )}
      </div>
    </div>
  );
}

function Breakdown({ lines, total, dim, priced, showSub }: { lines: cost.Line[]; total: cost.Line; dim: Dim; priced: boolean; showSub: boolean }) {
  const [all10, setAll] = useState(false);
  const all = Math.max(1, priced ? total.cost : tokensOf(total));
  if (lines.length === 0) return <p className="empty">{tr("没有数据。")}</p>;
  const shown = all10 ? lines : lines.slice(0, 10);
  return (
    <>
    <table className="table cost-table">
      <thead>
        <tr>
          <th>{{ by_project: tr("项目"), by_mission: tr("任务"), by_run: tr("团队执行"), by_role: tr("角色"), by_model: tr("模型") }[dim]}</th>
          <th className="num-col">{tr("调用")}</th>
          <th className="num-col">{tr("发送 token")}</th>
          <th className="num-col">{tr("输出")}</th>
          <th className="num-col">{tr("金额")}</th>
          <th className="share-col">{tr("占比")}</th>
        </tr>
      </thead>
      <tbody>
        {shown.map((l) => {
          const share = (priced ? l.cost : tokensOf(l)) / all;
          return (
            <tr key={l.key}>
              <td>
                {dim === "by_run" ? <a href={`#/runs/${l.key}`}>{l.label}</a> : l.label}
                {l.status && l.status !== "succeeded" && <span className={`tag ${l.status === "running" ? "" : "tag-warn"}`}>{statusLabel[l.status] ?? l.status}</span>}
                {l.sub && showSub && <div className="muted small">{l.sub}</div>}
              </td>
              <td className="num-col">{l.calls.toLocaleString()}</td>
              <td className="num-col" title={tr("其中缓存读取 {count}", { count: count(l.cache_read_tokens) })}>
                {count(sentOf(l))}
              </td>
              <td className="num-col">{count(l.output_tokens)}</td>
              <td className="num-col" title={l.sub_value ? tr("含订阅折算 {money}", { money: money(l.sub_value) }) : undefined}>
                {l.cost ? money(l.cost) : l.unpriced_tokens ? <span className="muted">{tr("未定价")}</span> : "$0"}
              </td>
              <td className="share-col">
                <span className="share-bar" aria-label={pct(share)}>
                  <span style={{ width: `${Math.max(share > 0 ? 2 : 0, share * 100)}%` }} />
                </span>
                <span className="share-num">{pct(share)}</span>
              </td>
            </tr>
          );
        })}
      </tbody>
    </table>
    {lines.length > 10 && (
      <button className="link table-more" onClick={() => setAll(!all10)}>
        {all10 ? tr("只看前 10 项") : tr("显示全部 {length} 项", { length: lines.length })}
      </button>
    )}
    </>
  );
}

function Waste({ rep, priced }: { rep: cost.Report; priced: boolean }) {
  const w = rep.waste;
  const failedShare = tokensOf(rep.total) ? tokensOf(w.failed_runs) / tokensOf(rep.total) : 0;
  return (
    <div className="card card-pad waste">
      <h2>{tr("可以省在哪里")}</h2>
      <div className="waste-grid">
        <div className="waste-item">
          <div className="tile-label">{tr("没出结果的执行")}</div>
          <div className="waste-value">
            {count(tokensOf(w.failed_runs))} token{priced && w.failed_runs.cost ? ` · ${money(w.failed_runs.cost)}` : ""}
          </div>
          <p className="muted small">{tr("失败、被停止或达到上限的执行，占全部 token 的 {pct}。", { pct: pct(failedShare) })}</p>
          {w.failed_list.length > 0 && (
            <ul className="waste-list">
              {w.failed_list.slice(0, 5).map((l) => (
                <li key={l.key}>
                  <a href={`#/runs/${l.key}`}>{l.sub && l.sub !== "—" ? l.sub : l.label}</a>
                  <span className="muted small">
                    {l.label} · {statusLabel[l.status ?? ""] ?? l.status} · {count(tokensOf(l))}
                  </span>
                </li>
              ))}
            </ul>
          )}
        </div>
        <div className="waste-item">
          <div className="tile-label">{tr("上下文反复发送")}</div>
          <div className="waste-value">{tr("输入占 {pct}", { pct: pct(w.input_share) })}</div>
          <p className="muted small">
            {tr("每一轮都要把之前的对话、网页和工具结果重新发给模型，所以输入远多于输出。缓存命中 {pct} （命中的部分通常便宜很多）。上下文压缩、网页只留要点可以直接降低这一项。", { pct: pct(w.cache_hit_rate) })}
          </p>
        </div>
        <div className="waste-item">
          <div className="tile-label">{tr("重复读取网页")}</div>
          <div className="waste-value">{tr("{toLocaleString} 次", { toLocaleString: w.duplicate_fetches.toLocaleString() })}</div>
          <p className="muted small">{tr("同一次执行里同一个网页被读了不止一次，每次都把整页内容带回上下文。")}</p>
        </div>
      </div>
      {w.by_role.length > 0 && (
        <table className="table compact-table">
          <thead>
            <tr>
              <th>{tr("角色")}</th>
              <th className="num-col">{tr("调用")}</th>
              <th className="num-col">{tr("每次平均发送")}</th>
              <th className="num-col">{tr("输出占比")}</th>
              <th className="num-col">{tr("缓存命中")}</th>
            </tr>
          </thead>
          <tbody>
            {w.by_role.map((r) => (
              <tr key={r.role}>
                <td>{r.role}</td>
                <td className="num-col">{r.calls.toLocaleString()}</td>
                <td className="num-col">{count(r.avg_prompt_tokens)} token</td>
                <td className="num-col">{pct(r.output_share)}</td>
                <td className="num-col">{pct(r.cache_hit_rate)}</td>
              </tr>
            ))}
          </tbody>
        </table>
      )}
    </div>
  );
}

const toolNames: Record<string, string> = {
  web_fetch: tr("读取网页"),
  web_search: tr("搜索"),
  kb_search: tr("查知识库"),
  note_list: tr("查看白板"),
  sandbox_run: tr("沙箱运行"),
  sandbox_download: tr("沙箱下载"),
  remote_run: tr("远程电脑运行"),
  wait_for_messages: tr("等待汇报"),
  mission_boards: tr("查看其他团队白板"),
};

function Tools({ rep }: { rep: cost.Report }) {
  const rows = useMemo(() => rep.tools.filter((t) => t.calls > 0).slice(0, 15), [rep.tools]);
  if (rows.length === 0) return null;
  const maxChars = Math.max(1, ...rows.map((t) => t.chars));
  return (
    <div className="card table-card">
      <div className="card-head">
        <h2>{tr("工具调用")}</h2>
        <span className="muted small">{tr("「带进上下文」是工具结果的字数：它们会留在智能体的上下文里，之后每一轮都重新发送。")}</span>
      </div>
      <table className="table cost-table">
        <thead>
          <tr>
            <th>{tr("工具")}</th>
            <th className="num-col">{tr("调用")}</th>
            <th className="num-col">{tr("出错")}</th>
            <th className="num-col">{tr("耗时")}</th>
            <th className="num-col">{tr("费用")}</th>
            <th className="share-col">{tr("带进上下文")}</th>
          </tr>
        </thead>
        <tbody>
          {rows.map((t) => (
            <tr key={t.name + t.backend}>
              <td>
                {toolNames[t.name] ? (
                  <>
                    {toolNames[t.name]} <code className="muted small">{t.name}</code>
                  </>
                ) : (
                  <code>{t.name}</code>
                )}
                {t.backend && <div className="muted small">{tr("搜索后端：{backend}", { backend: t.backend })}</div>}
              </td>
              <td className="num-col">{t.calls.toLocaleString()}</td>
              <td className="num-col">{t.errors || "—"}</td>
              <td className="num-col">{t.seconds >= 60 ? tr("{toFixed} 分", { toFixed: (t.seconds / 60).toFixed(1) }) : tr("{toFixed} 秒", { toFixed: t.seconds.toFixed(0) })}</td>
              <td className="num-col">{t.cost ? money(t.cost) : "—"}</td>
              <td className="share-col">
                <span className="share-bar">
                  <span style={{ width: `${(t.chars / maxChars) * 100}%` }} />
                </span>
                <span className="share-num">{tr("{count} 字", { count: count(t.chars) })}</span>
              </td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}
