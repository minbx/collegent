import type * as core from "./gen/core";
import { ago, stageLabel, tokens, usd, taskLabel } from "./format";
import { useProject } from "./project";
import { Card, PageHeader, RunDuration, StatusBadge } from "./ui";
import { tr } from "./i18n";

export function RunsPage({ runs }: { runs: core.Run[] }) {
  const { current: project, name: projectName } = useProject();
  const contests = new Map<string, number>();
  for (const r of runs) if (r.contest_id) contests.set(r.contest_id, (contests.get(r.contest_id) ?? 0) + 1);

  return (
    <>
      <PageHeader crumbs={[{ label: tr("任务列表") }]} title={tr("任务列表")} description={tr("所有团队和单个智能体执行过的任务。点进去可以在泳道里看到每个成员什么时候在做什么，以及每一步的思考、工具调用和团队之间的消息。")} />
      <Card flush>
        {runs.length === 0 ? (
          <p className="empty">{tr("还没有任务。在「主智能体」里说一句\"派某个团队去做……\"就会开始。")}</p>
        ) : (
          <div className="table-wrap">
            <table className="table">
              <thead>
                <tr>
                  <th>{tr("状态")}</th>
                  <th>{tr("任务")}</th>
                  <th>{tr("执行者")}</th>
                  <th className="num-col">{tr("用时")}</th>
                  <th className="num-col">Token</th>
                  <th className="num-col">{tr("费用")}</th>
                  <th>{tr("开始")}</th>
                </tr>
              </thead>
              <tbody>
                {[...runs].sort((a, b) => (a.created_at < b.created_at ? 1 : a.created_at > b.created_at ? -1 : 0)).map((r) => (
                  <tr key={r.id} onClick={() => (location.hash = `#/runs/${r.id}`)} className="clickable">
                    <td>
                      <StatusBadge status={r.status} />
                    </td>
                    <td className="question">
                      <a href={`#/runs/${r.id}`} onClick={(e) => e.stopPropagation()}>
                        {taskLabel(r.label, r.prompt)}
                      </a>
                      {r.contest_id && <span className="tag">{tr("{get} 队竞赛", { get: contests.get(r.contest_id) })}</span>}
                      {r.stage && <span className="tag">{tr("挑错·{p}", { p: stageLabel[r.stage] ?? r.stage })}</span>}
                      {r.kind === "audit" && <span className="tag">{tr("审计")}</span>}
                      {r.progress_snapshot?.summary && <p className="muted small progress-line">{r.progress_snapshot.summary}</p>}
                      {!project && <span className="tag">{projectName(r.project_id)}</span>}
                    </td>
                    <td className="muted">{r.kind === "team" ? r.team_name || tr("团队") : r.model}</td>
                    <td className="num-col nowrap">
                      <RunDuration run={r} />
                    </td>
                    <td className="num-col">{tokens(r.usage)}</td>
                    <td className="num-col">{usd(r.cost_usd)}</td>
                    <td className="muted nowrap">{ago(r.created_at)}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </Card>
    </>
  );
}
