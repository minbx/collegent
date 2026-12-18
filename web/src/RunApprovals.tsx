// Plugin calls on a run that wait for a person (the tool's policy is
// "approve"). The agent's call is held on the server until someone decides,
// the run ends, or 30 minutes pass; this card is where the decision is made.
import { useEffect, useState } from "react";
import { listRunApprovals, resolveRunApproval } from "./api";
import { ago } from "./format";
import type * as core from "./gen/core";
import { tr } from "./i18n";

export function RunApprovals({ runID, live, agentName }: { runID: string; live: boolean; agentName: (id: string) => string }) {
  const [items, setItems] = useState<core.PendingApproval[]>([]);
  const [comments, setComments] = useState<Record<string, string>>({});
  const [busy, setBusy] = useState("");
  const [error, setError] = useState("");

  useEffect(() => {
    if (!live) {
      setItems([]);
      return;
    }
    let stop = false;
    const load = () =>
      listRunApprovals()
        .then((all) => !stop && setItems(all.filter((a) => a.run_id === runID)))
        .catch(() => undefined);
    load();
    const t = window.setInterval(load, 3000);
    return () => {
      stop = true;
      window.clearInterval(t);
    };
  }, [runID, live]);

  if (items.length === 0) return null;
  const decide = async (a: core.PendingApproval, approve: boolean) => {
    setBusy(a.ask.approval_id);
    setError("");
    try {
      await resolveRunApproval(runID, a.ask.approval_id, { approve, comment: comments[a.ask.approval_id] ?? "" });
      setItems((xs) => xs.filter((x) => x.ask.approval_id !== a.ask.approval_id));
    } catch (e) {
      setError((e as Error).message);
    } finally {
      setBusy("");
    }
  };

  return (
    <section className="card run-approvals" aria-label={tr("等待批准")}>
      <h2>{tr("等你批准（{length}）", { length: items.length })}</h2>
      <p className="small muted">{tr("智能体的这些调用正停着等你决定；30 分钟没人处理就不执行。")}</p>
      {error && (
        <p className="form-error" role="alert">
          {error}
        </p>
      )}
      {items.map((a) => (
        <article key={a.ask.approval_id} className="approval-item">
          <div className="approval-head">
            <strong>{a.ask.title}</strong>
            <span className="small muted">
              {agentName(a.agent)} · {ago(a.since)}
            </span>
          </div>
          {a.ask.reason && <p className="small">{tr("理由：{reason}", { reason: a.ask.reason })}</p>}
          {a.ask.detail && <pre className="cmd approval-detail">{a.ask.detail}</pre>}
          <div className="row approval-actions">
            <input
              className="grow"
              value={comments[a.ask.approval_id] ?? ""}
              onChange={(e) => setComments({ ...comments, [a.ask.approval_id]: e.target.value })}
              placeholder={tr("给智能体的话（可选，拒绝时写上原因）")}
              aria-label={tr("备注")}
            />
            <button type="button" className="primary" disabled={busy !== ""} onClick={() => decide(a, true)}>
              {tr("批准")}
            </button>
            <button type="button" className="danger" disabled={busy !== ""} onClick={() => decide(a, false)}>
              {tr("拒绝")}
            </button>
          </div>
        </article>
      ))}
    </section>
  );
}
