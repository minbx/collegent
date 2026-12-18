import { useCallback, useEffect, useState } from "react";
import { getProjectAuditor, listAudits, listEndpoints, runAudits, setProjectAuditor, startAudit } from "./api";
import type * as api from "./gen/api";
import type * as auth from "./gen/auth";
import type * as core from "./gen/core";
import { ago, can, taskLabel } from "./format";
import { useProject } from "./project";
import { Card, PageHeader, StatusBadge } from "./ui";
import { tr } from "./i18n";

// The auditor is off by default. A run is audited when someone asks for it
// (here or through the Commander, with approval), or — in a project that
// turns it on — when it ends with a risk sign. Its report comes here, not
// to the Commander.

const blameLabel: Record<string, string> = { model: tr("模型的问题"), platform: tr("平台的问题"), process: tr("任务本身"), unclear: tr("说不清") };
const sevLabel: Record<string, string> = { high: tr("严重"), medium: tr("中等"), low: tr("轻微") };
const triggerLabel: Record<string, string> = { manual: tr("点名审计"), commander: tr("主智能体提议"), risk: tr("风险触发") };

export function Findings({ findings }: { findings: core.AuditFinding[] }) {
  if (findings.length === 0) return <p className="muted small">{tr("没有发现问题。")}</p>;
  return (
    <ol className="audit-findings">
      {findings.map((f, i) => (
        <li key={i} className={`sev-${f.severity}`}>
          <div className="audit-finding-head">
            <span className={`audit-sev sev-${f.severity}`}>{sevLabel[f.severity] ?? f.severity}</span>
            <span className={`audit-blame blame-${f.attribution}`}>{blameLabel[f.attribution] ?? f.attribution}</span>
            {(f.agents ?? []).length > 0 && <span className="muted small">{(f.agents ?? []).join(tr("、"))}</span>}
          </div>
          <strong>{f.title}</strong>
          <p>{f.detail}</p>
          {f.advice && <p className="muted small">{tr("建议：{advice}", { advice: f.advice })}</p>}
          <p className="muted small">
            {tr("证据：")}{(f.evidence ?? []).length > 0 ? (f.evidence ?? []).join(tr("、")) : tr("（无）")}
            {(f.unverified ?? []).length > 0 && <span className="crit-problem"> {tr("未能核实：")}{(f.unverified ?? []).join(tr("、"))}</span>}
          </p>
        </li>
      ))}
    </ol>
  );
}

function AuditItem({ a }: { a: core.Audit }) {
  const running = a.status === "running";
  return (
    <div className="audit-item">
      <div className="audit-item-head">
        <StatusBadge status={a.status} />
        <span className="small">{triggerLabel[a.trigger] ?? a.trigger}</span>
        <span className="muted small">{ago(a.created_at)}</span>
        <a className="small" href={`#/runs/${a.run_id}`}>
          {tr("审计过程")}
        </a>
      </div>
      {(a.reasons ?? []).length > 0 && <p className="muted small">{tr("起因：")}{(a.reasons ?? []).join(tr("；"))}</p>}
      {running ? <p className="muted small">{tr("审计员正在读记录…")}</p> : a.summary && <p>{a.summary}</p>}
      {!running && a.finished_at && <Findings findings={a.findings ?? []} />}
    </div>
  );
}

function AuditorPicker({ value, onChange, none = tr("用项目设置的模型") }: { value: string; onChange: (v: string) => void; none?: string }) {
  const [eps, setEps] = useState<api.EndpointInfo[]>([]);
  useEffect(() => {
    listEndpoints().then(setEps).catch(() => undefined);
  }, []);
  return (
    <select value={value} onChange={(e) => onChange(e.target.value)} aria-label={tr("审计员用的模型")}>
      <option value="">{none}</option>
      {eps
        .filter((ep) => ep.available && ep.protocol !== "mock")
        .map((ep) => (
          <optgroup key={ep.id} label={ep.name}>
            {ep.models.map((m) => (
              <option key={m.id} value={`${ep.id}\u0000${m.id}`}>
                {m.id}
              </option>
            ))}
          </optgroup>
        ))}
    </select>
  );
}

/** The audits of one run, and a way to ask for one. */
export function AuditPanel({ runID, running, user }: { runID: string; running: boolean; user: auth.User }) {
  const [audits, setAudits] = useState<core.Audit[] | null>(null);
  const [choice, setChoice] = useState("");
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState("");
  const load = useCallback(() => {
    runAudits(runID)
      .then(setAudits)
      .catch(() => setAudits([]));
  }, [runID]);
  useEffect(() => {
    load();
  }, [load]);
  const pending = (audits ?? []).some((a) => a.status === "running");
  useEffect(() => {
    if (!pending) return;
    const t = window.setInterval(load, 5000);
    return () => window.clearInterval(t);
  }, [pending, load]);
  const ask = async () => {
    const [endpoint, model] = choice ? choice.split("\u0000") : ["", ""];
    setBusy(true);
    setErr("");
    try {
      await startAudit(runID, { endpoint, model });
      load();
    } catch (e) {
      setErr((e as Error).message);
    } finally {
      setBusy(false);
    }
  };
  if (audits === null) return null;
  const canAsk = !running && can(user, "operator");
  if (audits.length === 0 && !canAsk) return null;
  return (
    <section className="answer audit-panel" aria-label={tr("审计")}>
      <h2>
        {tr("审计")} <span className="muted small">{tr("独立审计员的报告直接给你；主智能体之后也能读到")}</span>
      </h2>
      {audits.map((a) => (
        <AuditItem key={a.id} a={a} />
      ))}
      {canAsk && !pending && (
        <form
          className="audit-ask"
          onSubmit={(e) => {
            e.preventDefault();
            ask();
          }}
        >
          <AuditorPicker value={choice} onChange={setChoice} />
          <button type="submit" className="secondary" disabled={busy}>
            {busy ? tr("正在开始…") : audits.length > 0 ? tr("再审计一次") : tr("请审计员审查")}
          </button>
          {err && <p className="form-error small">{err}</p>}
        </form>
      )}
    </section>
  );
}

/** Every audit of the project, with the platform's own problems on top. */
export function AuditsPage() {
  const { current: project, name: projectName } = useProject();
  const [audits, setAudits] = useState<core.Audit[] | null>(null);
  useEffect(() => {
    listAudits(project)
      .then(setAudits)
      .catch(() => setAudits([]));
  }, [project]);
  const platform = (audits ?? []).flatMap((a) => (a.findings ?? []).filter((f) => f.attribution === "platform").map((f) => ({ f, a })));
  return (
    <>
      <PageHeader
        crumbs={[{ label: tr("审计") }]}
        title={tr("审计")}
        description={tr("独立审计员审查已结束的任务：核对说法和记录，判定问题出在模型、平台还是任务本身。默认不参与：在执行页点名审计，或者让主智能体提议（要你批准）；项目开启自动审计后，有风险迹象的任务结束时会自动审计。")}
      />
      <Card title={tr("平台问题")} description={tr("审计员判定为平台造成的问题：工具出错、记录错误、该给的材料没给到。这些要改平台，不该算到模型头上。")}>
        {platform.length === 0 ? (
          <p className="empty">{tr("还没有。")}</p>
        ) : (
          <ul className="audit-platform">
            {platform.map(({ f, a }, i) => (
              <li key={i}>
                <strong>{f.title}</strong>{tr("：{detail}", { detail: f.detail })}
                <span className="muted small">
                  {" "}
                  — <a href={`#/runs/${a.target_run_id}`}>{taskLabel(a.target_label ?? "", "")}</a>{tr("，{ago}", { ago: ago(a.created_at) })}
                </span>
              </li>
            ))}
          </ul>
        )}
      </Card>
      <Card title={tr("审计记录")} flush>
        {audits === null ? null : audits.length === 0 ? (
          <p className="empty">{tr("还没有审计过任务。")}</p>
        ) : (
          <div className="table-wrap">
            <table className="table">
              <thead>
                <tr>
                  <th>{tr("状态")}</th>
                  <th>{tr("审计的任务")}</th>
                  <th>{tr("起因")}</th>
                  <th className="num-col">{tr("发现")}</th>
                  <th>{tr("时间")}</th>
                </tr>
              </thead>
              <tbody>
                {audits.map((a) => {
                  const fs = a.findings ?? [];
                  const high = fs.filter((f) => f.severity === "high").length;
                  return (
                    <tr key={a.id} className="clickable" onClick={() => (location.hash = `#/runs/${a.target_run_id}`)}>
                      <td>
                        <StatusBadge status={a.status} />
                      </td>
                      <td className="question">
                        <a href={`#/runs/${a.target_run_id}`} onClick={(e) => e.stopPropagation()}>
                          {taskLabel(a.target_label ?? "", "")}
                        </a>
                        {a.target_team && <span className="tag">{a.target_team}</span>}
                        {!project && <span className="tag">{projectName(a.project_id)}</span>}
                      </td>
                      <td className="muted small">{triggerLabel[a.trigger] ?? a.trigger}</td>
                      <td className="num-col">
                        {fs.length}
                        {high > 0 && <span className="audit-sev sev-high"> {tr("{high} 严重", { high })}</span>}
                      </td>
                      <td className="muted nowrap">{ago(a.created_at)}</td>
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

/** A project's auditor setting: off by default. */
export function AuditorSettings({ projectID, canEdit }: { projectID: string; canEdit: boolean }) {
  const [set, setSet] = useState<core.ProjectAuditor | null>(null);
  const [choice, setChoice] = useState("");
  const [msg, setMsg] = useState<{ ok: boolean; text: string } | null>(null);
  useEffect(() => {
    getProjectAuditor(projectID)
      .then((a) => {
        setSet(a);
        setChoice(a.endpoint && a.model ? `${a.endpoint}\u0000${a.model}` : "");
      })
      .catch(() => undefined);
  }, [projectID]);
  if (!set) return null;
  const save = async (next: core.ProjectAuditor) => {
    try {
      const saved = await setProjectAuditor(projectID, next);
      setSet(saved);
      setMsg({ ok: true, text: tr("已保存") });
    } catch (e) {
      setMsg({ ok: false, text: (e as Error).message });
    }
  };
  const [endpoint, model] = choice ? choice.split("\u0000") : ["", ""];
  return (
    <div className="auditor-settings">
      <span className="small">{tr("审计员")}</span>
      <AuditorPicker value={choice} onChange={setChoice} none={tr("未选（不能审计）")} />
      <label className="small">
        <input type="checkbox" checked={set.auto} disabled={!canEdit} onChange={(e) => save({ auto: e.target.checked, endpoint, model })} /> {tr("有风险迹象的任务结束时自动审计")}
      </label>
      {canEdit && (
        <button type="button" className="secondary small" onClick={() => save({ auto: set.auto, endpoint, model })}>
          {tr("保存")}
        </button>
      )}
      {msg && <span className={msg.ok ? "form-ok small" : "form-error small"}>{msg.text}</span>}
    </div>
  );
}
