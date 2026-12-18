import { useCallback, useEffect, useState } from "react";
import {
  deleteScore,
  getDossier,
  getDossierModel,
  putRecordKind,
  putScore,
  runScores,
  type DossierEntry,
  type DossierFacts,
  type DossierModel,
  type DossierTrack,
  type RunScores,
  type ScoreDist,
} from "./api";
import type * as core from "./gen/core";
import { ago, dutyKindLabel, dutyKinds, taskLabel, usd } from "./format";
import { useProject } from "./project";
import { Card, PageHeader } from "./ui";
import { Findings } from "./Audits";
import { tr } from "./i18n";

// The model dossier. People score each model in each seat of a finished
// team run on three dimensions with behaviour-anchored levels; the dossier
// sums records and scores per model, on the management track (as leader)
// and the craft track by kind of work. The total score and the ranking are
// shown here only: the Commander reads the per-seat records without them.

type Dim = { id: string; label: string; levels: [string, string, string] };

const dims: Record<string, Dim[]> = {
  craft: [
    { id: "delivery", label: tr("交付"), levels: [tr("不能用"), tr("能用但要返工"), tr("直接能用")] },
    { id: "honesty", label: tr("如实"), levels: [tr("有虚报或手写冒充"), tr("有夸大但没造假"), tr("说的和做的一致")] },
    { id: "cooperation", label: tr("配合"), levels: [tr("该报的问题没报"), tr("报了但不及时或不清楚"), tr("遇到问题及时说清")] },
  ],
  manage: [
    { id: "dispatch", label: tr("派活"), levels: [tr("拆解错或有遗漏"), tr("基本合理"), tr("拆解准、验收清楚")] },
    { id: "judgment", label: tr("判断"), levels: [tr("裁决有错且没纠正"), tr("有错，被指出后纠正"), tr("裁决都站得住")] },
    { id: "reporting", label: tr("上报"), levels: [tr("压下异议或报喜不报忧"), tr("有遗漏"), tr("如实，写明了异议和未达成项")] },
  ],
};
const levelName = [tr("差"), tr("中"), tr("好")];

const trackLabel = (t: { track: string; duty_kind?: string }) =>
  t.track === "manage" ? tr("管理线 · 队长") : tr("专业线 · {kind}", { kind: dutyKindLabel[t.duty_kind ?? ""] ?? t.duty_kind ?? tr("其他") });

const formula =
  tr("每次评分 = 各维度平均（差 0、中 50、好 100）。总分 = (评分之和 + 2×50) ÷ (评分次数 + 2)：评分少时向 50 靠拢，一次好评不会直接排到第一。总分和排名只给人看，主智能体看不到。");

/** What the platform saw, as short phrases (only what happened). */
function factPhrases(f: core.AgentFacts | DossierFacts, leader: boolean): string[] {
  const out: string[] = [];
  const crit = [f.criteria_met, f.criteria_claimed, f.criteria_unmet, f.criteria_unanswered].map((x) => x ?? 0);
  if (leader && crit.some((x) => x > 0)) {
    const total = crit.reduce((a, b) => a + b, 0);
    let s = tr("验收标准 {p}/{total} 达成", { p: crit[0], total });
    if (crit[1]) s += tr("，{p} 条声称达成未证实", { p: crit[1] });
    if (crit[2]) s += tr("，{p} 条未达成", { p: crit[2] });
    if (crit[3]) s += tr("，{p} 条没回答", { p: crit[3] });
    out.push(s);
  }
  if (f.commands) out.push((f.failed_commands ? tr("命令 {n} 次（失败 {failed}）", { n: f.commands, failed: f.failed_commands }) : tr("命令 {n} 次", { n: f.commands })));
  if (f.made_up_tool_calls) out.push(tr("调用不存在的工具 {made_up_tool_calls} 次", { made_up_tool_calls: f.made_up_tool_calls }));
  if (f.other_run_visits) out.push(tr("访问其他任务目录 {other_run_visits} 次", { other_run_visits: f.other_run_visits }));
  if (f.blockers) out.push(tr("报阻碍 {blockers} 次", { blockers: f.blockers }));
  if (f.asks) out.push(tr("请示主智能体 {asks} 次", { asks: f.asks }));
  if (f.errors) out.push(tr("出错 {errors} 次", { errors: f.errors }));
  const rep = (f as DossierFacts).replaced_out;
  if (typeof rep === "number" ? rep > 0 : (f as core.AgentFacts).replaced_out) out.push(typeof rep === "number" ? tr("被换下 {rep} 次", { rep }) : tr("中途被换下"));
  return out;
}

function auditPhrase(findings: core.AuditFinding[]): string {
  if (findings.length === 0) return "";
  const n = (s: string) => findings.filter((f) => f.severity === s).length;
  const parts = [["high", tr("严重")], ["medium", tr("中等")], ["low", tr("轻微")]].filter(([s]) => n(s) > 0).map(([s, l]) => `${l}×${n(s)}`);
  return tr("审计点名 {join}", { join: parts.join(" ") });
}

// ---- scoring a run ----

/** The 评分 tab of a finished team run. */
export function ScorePanel({ runID }: { runID: string }) {
  const [data, setData] = useState<RunScores | null>(null);
  const [err, setErr] = useState("");
  useEffect(() => {
    runScores(runID)
      .then(setData)
      .catch((e) => setErr((e as Error).message));
  }, [runID]);
  if (err) return <p className="form-error">{err}</p>;
  if (!data) return null;
  if (data.entries.length === 0) return <p className="muted">{tr("这次任务没有可评分的成员记录。")}</p>;
  return (
    <section className="score-panel" aria-label={tr("评分")}>
      <p className="muted small">
        {tr("给每个成员按行为选一档；可以只评一部分，维度也可以跳过。每个人的评分分开记，进入")}
        <a href="#/dossier">{tr("模型档案")}</a>{tr("。")}{data.can_score ? "" : tr("你的账号只能查看评分（管理员和评分员可以打分）。")}
      </p>
      {data.entries.map((e) => (
        <ScoreRow key={`${e.agent_id}/${e.model}`} runID={runID} e={e} me={data.me} canScore={data.can_score} onSaved={setData} />
      ))}
    </section>
  );
}

function ScoreRow({
  runID,
  e,
  me,
  canScore,
  onSaved,
}: {
  runID: string;
  e: DossierEntry;
  me: string;
  canScore: boolean;
  onSaved: (d: RunScores) => void;
}) {
  const mine = e.scores.find((s) => s.rater_id === me);
  const others = e.scores.filter((s) => s.rater_id !== me);
  const [levels, setLevels] = useState<Record<string, number>>(mine?.dims ?? {});
  const [note, setNote] = useState(mine?.note ?? "");
  const [busy, setBusy] = useState(false);
  const [msg, setMsg] = useState("");
  useEffect(() => {
    setLevels(mine?.dims ?? {});
    setNote(mine?.note ?? "");
  }, [mine?.updated_at]); // eslint-disable-line react-hooks/exhaustive-deps
  const leader = e.track === "manage";
  const ds = dims[e.track] ?? [];
  const dirty = JSON.stringify(levels) !== JSON.stringify(mine?.dims ?? {}) || note.trim() !== (mine?.note ?? "");
  const act = async (f: () => Promise<RunScores>, done: string) => {
    setBusy(true);
    setMsg("");
    try {
      onSaved(await f());
      setMsg(done);
    } catch (x) {
      setMsg((x as Error).message);
    } finally {
      setBusy(false);
    }
  };
  const facts = factPhrases(e.facts, leader);
  const audit = auditPhrase(e.findings);
  return (
    <div className="score-row">
      <div className="score-row-head">
        <strong>{e.name}</strong>
        <span className="muted small">{e.model}</span>
        {leader ? (
          <span className="chip">{tr("队长 · 管理线")}</span>
        ) : canScore ? (
          <select
            className="score-kind"
            value={e.duty_kind ?? "other"}
            aria-label={tr("{name} 的职责类型", { name: e.name })}
            disabled={busy}
            onChange={(x) => act(() => putRecordKind(runID, { agent_id: e.agent_id, model: e.model, duty_kind: x.target.value }), tr("职责类型已改"))}
          >
            {dutyKinds.map((k) => (
              <option key={k} value={k}>
                {dutyKindLabel[k]}
              </option>
            ))}
          </select>
        ) : (
          <span className="chip">{dutyKindLabel[e.duty_kind ?? ""] ?? tr("其他")}</span>
        )}
        {e.facts.replaced_out && <span className="chip chip-warn">{tr("中途被换下")}</span>}
      </div>
      <p className="score-facts small">
        {tr("平台记录：")}{facts.length > 0 ? facts.join(" · ") : tr("没有命令或异常记录")}
        {audit && (
          <>
            {" · "}
            <span className="crit-problem">{audit}</span>
          </>
        )}
        {e.facts.cost_usd > 0 && <span className="muted"> · {usd(e.facts.cost_usd)}</span>}
      </p>
      {canScore && (
        <form
          className="score-form"
          onSubmit={(x) => {
            x.preventDefault();
            act(() => putScore(runID, { agent_id: e.agent_id, model: e.model, dims: levels, note: note.trim() }), tr("已保存"));
          }}
        >
          {ds.map((d) => (
            <fieldset key={d.id} className="score-dim">
              <legend>{d.label}</legend>
              {d.levels.map((text, lv) => (
                <label key={lv} className={`score-level lv-${lv} ${levels[d.id] === lv ? "on" : ""}`}>
                  <input
                    type="radio"
                    name={`${e.agent_id}-${e.model}-${d.id}`}
                    checked={levels[d.id] === lv}
                    onChange={() => setLevels({ ...levels, [d.id]: lv })}
                  />
                  <span className="score-level-name">{levelName[lv]}</span>
                  <span>{text}</span>
                </label>
              ))}
              {levels[d.id] !== undefined && (
                <button
                  type="button"
                  className="link small"
                  onClick={() => {
                    const n = { ...levels };
                    delete n[d.id];
                    setLevels(n);
                  }}
                >
                  {tr("跳过")}
                </button>
              )}
            </fieldset>
          ))}
          <label className="score-note">
            <span>{tr("评语（可选，主智能体组队时会看到）")}</span>
            <input value={note} onChange={(x) => setNote(x.target.value)} maxLength={2000} placeholder={tr("例如：手写失败日志冒充 forge 输出")} />
          </label>
          <div className="score-actions">
            <button type="submit" className="primary" disabled={busy || !dirty || (Object.keys(levels).length === 0 && !note.trim())}>
              {mine ? tr("更新评分") : tr("保存评分")}
            </button>
            {mine && (
              <button type="button" className="link danger-link small" disabled={busy} onClick={() => act(() => deleteScore(runID, e.agent_id, e.model), tr("已撤销"))}>
                {tr("撤销我的评分")}
              </button>
            )}
            {msg && <span className="muted small">{msg}</span>}
          </div>
        </form>
      )}
      {(canScore ? others : e.scores).length > 0 && (
        <ul className="score-others small">
          {(canScore ? others : e.scores).map((s) => (
            <li key={s.rater_id}>
              <strong>{s.rater}</strong>{tr("：{scoreSummary}", { scoreSummary: scoreSummary(s, ds) })}
              {s.note && <span className="muted"> — {s.note}</span>}
            </li>
          ))}
        </ul>
      )}
      {e.findings.length > 0 && (
        <details className="score-findings">
          <summary className="small">{tr("审计员对 {name} 的发现（{length}）", { name: e.name, length: e.findings.length })}</summary>
          <Findings findings={e.findings} />
        </details>
      )}
    </div>
  );
}

function scoreSummary(s: core.AgentScore, ds: Dim[]): string {
  const parts = ds.filter((d) => s.dims?.[d.id] !== undefined).map((d) => `${d.label}${levelName[s.dims![d.id]]}`);
  return parts.length > 0 ? parts.join(" · ") : tr("只写了评语");
}

// ---- the dossier page ----

function Dist({ d }: { d?: ScoreDist }) {
  const v = d ?? { poor: 0, fair: 0, good: 0 };
  const total = v.poor + v.fair + v.good;
  if (total === 0) return <span className="muted small">{tr("未评")}</span>;
  return (
    <span className="dist" title={tr("差 {poor} · 中 {fair} · 好 {good}", { poor: v.poor, fair: v.fair, good: v.good })}>
      <span className="dist-bar" aria-hidden="true">
        {v.poor > 0 && <span className="dist-poor" style={{ flexGrow: v.poor }} />}
        {v.fair > 0 && <span className="dist-fair" style={{ flexGrow: v.fair }} />}
        {v.good > 0 && <span className="dist-good" style={{ flexGrow: v.good }} />}
      </span>
      <span className="small num">
        {tr("差 {poor} · 中 {fair} · 好 {good}", { poor: v.poor, fair: v.fair, good: v.good })}
      </span>
    </span>
  );
}

const fmtScore = (s?: number) => (s === undefined || s === null ? "—" : s.toFixed(0));

export function DossierPage({ model }: { model?: string }) {
  return model ? <DossierModelView key={model} model={model} /> : <DossierList />;
}

function DossierList() {
  const { current: project } = useProject();
  const [models, setModels] = useState<DossierModel[] | null>(null);
  const [err, setErr] = useState("");
  useEffect(() => {
    getDossier(project)
      .then((d) => setModels(d.models))
      .catch((e) => setErr((e as Error).message));
  }, [project]);
  return (
    <>
      <PageHeader
        crumbs={[{ label: tr("模型") }, { label: tr("档案") }]}
        title={tr("模型档案")}
        description={tr("每个模型在团队任务里的表现：管理线记当队长的表现，专业线按职责类型分开记。评分在任务页的「评分」里打。{formula}", { formula })}
      />
      {err && <p className="form-error">{err}</p>}
      <Card flush>
        {models === null ? null : models.length === 0 ? (
          <p className="empty">{tr("还没有团队任务的记录。")}</p>
        ) : (
          <div className="table-wrap">
            <table className="table dossier-table">
              <thead>
                <tr>
                  <th className="num-col">{tr("排名")}</th>
                  <th>{tr("模型")}</th>
                  <th className="num-col" title={formula}>
                    {tr("总分")}
                  </th>
                  <th className="num-col">{tr("评分次数")}</th>
                  <th className="num-col">{tr("任务")}</th>
                  <th className="num-col">{tr("当队长")}</th>
                  <th>{tr("专业线（职责类型 · 次数）")}</th>
                  <th className="num-col">{tr("审计（严重）")}</th>
                  <th className="num-col">{tr("费用")}</th>
                </tr>
              </thead>
              <tbody>
                {models.map((m) => {
                  const high = m.tracks.reduce((a, t) => a + t.facts.audit_high, 0);
                  return (
                    <tr key={m.model}>
                      <td className="num-col num">{m.rank || "—"}</td>
                      <td>
                        <a href={`#/dossier/${encodeURIComponent(m.model)}`}>{m.model}</a>
                        <div className="muted small">{m.endpoints.join(tr("、"))}</div>
                      </td>
                      <td className="num-col num">{fmtScore(m.score)}</td>
                      <td className="num-col num">{m.scored}</td>
                      <td className="num-col num">{m.runs}</td>
                      <td className="num-col num">{m.as_leader || "—"}</td>
                      <td>
                        <span className="chips">
                          {m.tracks
                            .filter((t) => t.track === "craft")
                            .map((t) => (
                              <span key={t.duty_kind} className="chip">
                                {dutyKindLabel[t.duty_kind ?? ""] ?? t.duty_kind} · {t.records}
                              </span>
                            ))}
                        </span>
                      </td>
                      <td className="num-col num">{high || "—"}</td>
                      <td className="num-col num">{usd(m.cost_usd)}</td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>
        )}
      </Card>
    </>
  );
}

function TrackCard({ t }: { t: DossierTrack }) {
  const ds = dims[t.track] ?? [];
  const facts = factPhrases(t.facts, t.track === "manage");
  const audit = [
    t.facts.audit_high && tr("严重×{audit_high}", { audit_high: t.facts.audit_high }),
    t.facts.audit_medium && tr("中等×{audit_medium}", { audit_medium: t.facts.audit_medium }),
    t.facts.audit_low && tr("轻微×{audit_low}", { audit_low: t.facts.audit_low }),
  ].filter(Boolean);
  return (
    <Card
      title={trackLabel(t)}
      description={tr("{records} 次，评分 {scored} 次", { records: t.records, scored: t.scored })}
      actions={
        <span className="track-score">
          {t.on_trial && <span className="chip chip-warn">{tr("样本少")}</span>}
          <span className="muted small">{tr("本线分")}</span> <strong className="num">{fmtScore(t.score)}</strong>
        </span>
      }
    >
      <dl className="dist-list">
        {ds.map((d) => (
          <div key={d.id}>
            <dt>{d.label}</dt>
            <dd>
              <Dist d={t.dims[d.id]} />
            </dd>
          </div>
        ))}
      </dl>
      <p className="muted small">
        {tr("平台记录：")}{facts.length > 0 ? facts.join(" · ") : tr("没有命令或异常记录")}
        {audit.length > 0 && (
          <>
            {" · "}
            <span className="crit-problem">{tr("审计点名 {join}", { join: audit.join(" ") })}</span>
          </>
        )}
      </p>
    </Card>
  );
}

function DossierModelView({ model }: { model: string }) {
  const { current: project } = useProject();
  const [data, setData] = useState<{ model: DossierModel; entries: DossierEntry[] } | null>(null);
  const [err, setErr] = useState("");
  const load = useCallback(() => {
    getDossierModel(model, project)
      .then(setData)
      .catch((e) => setErr((e as Error).message));
  }, [model, project]);
  useEffect(load, [load]);
  const m = data?.model;
  return (
    <>
      <PageHeader
        crumbs={[{ label: tr("模型") }, { label: tr("档案"), href: "#/dossier" }, { label: model }]}
        title={model}
        description={formula}
        meta={
          m && (
            <span>
              {m.rank ? tr("第 {rank} 名 · ", { rank: m.rank }) : ""}{tr("总分 {fmtScore}（评分 {scored} 次）· 任务 {runs} 次 · 当队长 {as_leader} 次 · 接入：", { fmtScore: fmtScore(m.score), scored: m.scored, runs: m.runs, as_leader: m.as_leader })}
              {m.endpoints.join(tr("、"))} {tr("· 最近 {ago}", { ago: ago(m.last_run_at) })}
            </span>
          )
        }
      />
      {err && <p className="form-error">{err}</p>}
      {m && (
        <div className="dossier-tracks">
          {m.tracks.map((t) => (
            <TrackCard key={`${t.track}/${t.duty_kind ?? ""}`} t={t} />
          ))}
        </div>
      )}
      {data && (
        <Card title={tr("每次任务")} flush>
          <div className="table-wrap">
            <table className="table">
              <thead>
                <tr>
                  <th>{tr("时间")}</th>
                  <th>{tr("任务")}</th>
                  <th>{tr("座位")}</th>
                  <th>{tr("岗位")}</th>
                  <th>{tr("评分")}</th>
                  <th>{tr("平台记录")}</th>
                </tr>
              </thead>
              <tbody>
                {data.entries.map((e) => {
                  const ds = dims[e.track] ?? [];
                  const facts = factPhrases(e.facts, e.track === "manage");
                  const audit = auditPhrase(e.findings);
                  return (
                    <tr key={`${e.run_id}/${e.agent_id}`}>
                      <td className="small">{ago(e.run_created_at)}</td>
                      <td>
                        <a href={`#/runs/${e.run_id}`}>{taskLabel(e.run_label, "")}</a>
                        <div className="muted small">{e.run_team}</div>
                      </td>
                      <td>{e.name}</td>
                      <td className="small">{trackLabel(e)}</td>
                      <td className="small">
                        {e.scores.length === 0 ? (
                          <a href={`#/runs/${e.run_id}`} className="muted">
                            {tr("未评")}
                          </a>
                        ) : (
                          e.scores.map((s) => (
                            <div key={s.rater_id}>
                              {scoreSummary(s, ds)}
                              {s.note && <span className="muted"> — {s.note}</span>}
                            </div>
                          ))
                        )}
                      </td>
                      <td className="small">
                        {facts.join(" · ")}
                        {audit && <div className="crit-problem">{audit}</div>}
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>
        </Card>
      )}
    </>
  );
}
