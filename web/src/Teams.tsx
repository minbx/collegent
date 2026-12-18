import { useEffect, useRef, useState } from "react";
import { cloneTeam, createTeam, deleteTeam, listEndpoints, listTeams, listWallets, updateTeam, walletBalances } from "./api";
import { go } from "./App";
import type * as api from "./gen/api";
import type * as auth from "./gen/auth";
import type * as core from "./gen/core";
import { can, dutyKindLabel, dutyKinds } from "./format";
import { ContextMenu, PageHeader, useContextMenu } from "./ui";
import { PromptLayerEditor, VersionList } from "./PromptLayers";
import { ModelSelect } from "./ModelSelect";
import { useProject } from "./project";
import { tr } from "./i18n";

const MAX_MEMBERS = 6;

function blankTeam(eps: api.EndpointInfo[]): api.TeamInput {
  const ep = eps.find((e) => e.available) ?? eps[0];
  const seat = (name: string): core.AgentConfig => ({ name, endpoint: ep?.id ?? "", model: ep?.models[0]?.id ?? "" });
  return { name: "", config: { topology: "hierarchical", leader: seat(tr("队长")), members: [seat(tr("队员A")), seat(tr("队员B"))] } };
}

export type TeamTab = "members" | "prompts" | "wallet";

export function Teams({ user, selected, tab = "members" }: { user: auth.User; selected?: string; tab?: TeamTab }) {
  const [teams, setTeams] = useState<core.Team[]>([]);
  const [endpoints, setEndpoints] = useState<api.EndpointInfo[]>([]);
  const [draft, setDraft] = useState<api.TeamInput | null>(null);
  const [error, setError] = useState("");
  const [saved, setSaved] = useState("");
  const editable = can(user, "operator");
  const { current: project, projects, name: projectName } = useProject();
  // Where a new team goes: the current project, or (viewing all) the chosen one.
  const [newProject, setNewProject] = useState("");
  const [cloning, setCloning] = useState<{ project: string; name: string } | null>(null);
  // Right-click on a team in the list: copy to a project, or delete it.
  const ctx = useContextMenu<core.Team>();
  const cloneNext = useRef<string | null>(null); // open the copy form once this team is shown

  const load = () =>
    Promise.all([listTeams(project), listEndpoints()])
      .then(([ts, eps]) => {
        setTeams(ts);
        setEndpoints(eps);
        return [ts, eps] as const;
      })
      .catch((e: Error) => {
        setError(e.message);
        return null;
      });

  useEffect(() => {
    load().then((r) => {
      if (!r) return;
      const [ts, eps] = r;
      if (selected === "new") setDraft(blankTeam(eps));
      else {
        const t = ts.find((x) => x.id === selected) ?? (selected ? undefined : ts[0]);
        setDraft(t ? { name: t.name, config: structuredClone(t.config) } : ts.length ? null : blankTeam(eps));
        if (t && cloneNext.current === t.id) setCloning({ project: t.project_id, name: "" });
        cloneNext.current = null;
      }
    });
    setError("");
    setSaved("");
    setCloning(null);
  }, [selected, project]);

  const isNew = selected === "new" || (!selected && teams.length === 0);
  const current = teams.find((t) => t.id === selected) ?? (!selected ? teams[0] : undefined);
  // 提示词面板一旦打开过就保持挂载（只隐藏），切回「成员与模型」再回来时没保存的编辑还在。
  const seenPrompts = useRef(false);
  if (!isNew && tab === "prompts" && current) seenPrompts.current = true;

  const save = async () => {
    if (!draft) return;
    setError("");
    setSaved("");
    try {
      const t = isNew
        ? await createTeam({ ...draft, project_id: project || newProject || projects.find((p) => p.is_default)?.id })
        : await updateTeam(current!.id, draft);
      await load();
      setSaved(tr("已保存"));
      if (isNew) go(`/teams/${t.id}`);
    } catch (e) {
      setError((e as Error).message);
    }
  };

  const clone = async () => {
    if (!current || !cloning) return;
    setError("");
    try {
      const t = await cloneTeam(current.id, { project_id: cloning.project, name: cloning.name.trim() });
      setCloning(null);
      setSaved(tr("已复制到「{projectName}」", { projectName: projectName(t.project_id) }));
      await load();
    } catch (e) {
      setError((e as Error).message);
    }
  };

  const remove = async (t: core.Team | undefined = current) => {
    if (!t || !confirm(tr("删除团队「{name}」？已有的任务记录会保留。", { name: t.name }))) return;
    try {
      await deleteTeam(t.id);
      await load();
      if (t.id === current?.id) go("/teams");
    } catch (e) {
      setError((e as Error).message);
    }
  };

  const startClone = (t: core.Team) => {
    if (t.id === current?.id && !isNew) {
      setCloning({ project: t.project_id, name: "" });
      return;
    }
    cloneNext.current = t.id;
    go(`/teams/${t.id}`);
  };

  const setSeat = (i: number, patch: Partial<core.AgentConfig>) => {
    if (!draft) return;
    const cfg = structuredClone(draft.config);
    if (i < 0) cfg.leader = { ...cfg.leader, ...patch };
    else cfg.members[i] = { ...cfg.members[i], ...patch };
    setDraft({ ...draft, config: cfg });
  };

  return (
    <>
    <PageHeader
      crumbs={[{ label: tr("团队") }]}
      title={tr("团队")}
      description={
        project
          ? tr("本项目的团队。每个团队由一名队长和 1–6 名队员组成，每人可以用不同的模型；只属于这个项目，要在别的项目用请「复制到项目」。")
          : tr("所有项目的团队。每个团队只属于一个项目。")
      }
      actions={
        editable && (
          <a className="btn primary" href="#/teams/new">
            {tr("新建团队")}
          </a>
        )
      }
    />
    <section className="page split">
      <nav className="list-pane card" aria-label={tr("团队列表")}>
        <ul className="pick-list">
          {teams.map((t) => (
            <li key={t.id}>
              <a
                href={`#/teams/${t.id}`}
                className={`${current?.id === t.id && !isNew ? "active" : ""} ${ctx.menu?.item.id === t.id ? "menu-open" : ""}`}
                onContextMenu={editable ? (e) => ctx.open(e, t) : undefined}
              >
                {t.name}
                <span className="muted small">
                  {!project && `${projectName(t.project_id)} · `}
                  {tr("{n} 人", { n: t.config.members.length + 1 })}
                </span>
              </a>
            </li>
          ))}
        </ul>
        {teams.length === 0 && <p className="empty">{project ? tr("这个项目还没有团队。") : tr("还没有团队。")}</p>}
      </nav>
      <ContextMenu
        at={ctx.menu}
        onClose={ctx.close}
        items={
          ctx.menu
            ? [
                { label: tr("复制到项目…"), icon: "copy", onSelect: () => startClone(ctx.menu!.item) },
                { label: tr("删除团队"), icon: "trash", danger: true, onSelect: () => remove(ctx.menu!.item) },
              ]
            : []
        }
      />

      <div className="edit-pane card card-pad">
        {!isNew && current && draft && (
          <div className="team-head">
            <h2>{current.name}</h2>
            <nav className="seg-tabs" aria-label={tr("团队设置")}>
              {(
                [
                  ["members", tr("成员与模型")],
                  ["prompts", tr("提示词")],
                  ...(can(user, "admin") ? [["wallet", tr("钱包")]] : []),
                ] as [TeamTab, string][]
              ).map(([id, label]) => (
                <a key={id} href={`#/teams/${current.id}${id === "members" ? "" : `/${id}`}`} className={tab === id ? "on" : ""} aria-current={tab === id ? "page" : undefined}>
                  {label}
                </a>
              ))}
            </nav>
          </div>
        )}
        {!draft ? (
          <p className="muted">{tr("选择左侧的团队查看配置。")}</p>
        ) : (
          <>
            {!isNew && current && seenPrompts.current && (
              <section className="stack team-prompts" style={{ display: tab === "prompts" ? undefined : "none" }}>
                <p className="muted small">
                  {tr("这个团队的队长和队员用哪份系统提示词。默认使用本项目的设置（项目页里可改），也可以为这个团队单独设置；每个成员的职责说明在「成员与模型」里填写。主智能体也能修改这些，每次修改都留有历史版本。修改从之后开始的任务生效。")}
                </p>
                <PromptLayerEditor project={current.project_id} team={current.id} editable={editable} />
              </section>
            )}
            {tab !== "prompts" &&
              (!isNew && tab === "wallet" && current ? (
                <TeamWallets team={current} />
              ) : (
          <form
            className="stack"
            onSubmit={(e) => {
              e.preventDefault();
              save();
            }}
          >
            {isNew && <h2>{tr("新建团队")}</h2>}
            {isNew && !project && (
              <label>
                <span>{tr("所属项目")}</span>
                <select value={newProject} onChange={(e) => setNewProject(e.target.value)}>
                  <option value="">{projects.find((p) => p.is_default)?.name ?? tr("默认项目")}</option>
                  {projects
                    .filter((p) => !p.is_default)
                    .map((p) => (
                      <option key={p.id} value={p.id}>
                        {p.name}
                      </option>
                    ))}
                </select>
              </label>
            )}
            {isNew && project && <p className="muted small">{tr("将建在项目「{projectName}」里。", { projectName: projectName(project) })}</p>}
            {!isNew && current && <p className="muted small">{tr("所属项目：{projectName}", { projectName: projectName(current.project_id) })}</p>}
            <label>
              <span>{tr("团队名称")}</span>
              <input value={draft.name} onChange={(e) => setDraft({ ...draft, name: e.target.value })} disabled={!editable} placeholder={tr("例如：红队")} />
            </label>
            <fieldset className="topology" disabled>
              <legend>{tr("团队结构")}</legend>
              <label className="on">
                <input type="radio" checked readOnly /> {tr("层级：队长分配任务、汇总报告，队员只与队长沟通")}
              </label>
              <p className="muted small">{tr("扁平、轮值队长等结构会在后续版本中加入。")}</p>
            </fieldset>

            <h3>{tr("队长")}</h3>
            <SeatEditor
              seat={draft.config.leader}
              endpoints={endpoints}
              disabled={!editable}
              onChange={(p) => setSeat(-1, p)}
              history={!isNew && current ? { project: current.project_id, team: current.id, role: "leader" } : undefined}
            />

            <h3>{tr("队员（{length}）", { length: draft.config.members.length })}</h3>
            {draft.config.members.map((m, i) => (
              <SeatEditor
                key={i}
                seat={m}
                endpoints={endpoints}
                disabled={!editable}
                onChange={(p) => setSeat(i, p)}
                kind
                history={!isNew && current ? { project: current.project_id, team: current.id, role: "member" } : undefined}
                onRemove={
                  draft.config.members.length > 1
                    ? () => setDraft({ ...draft, config: { ...draft.config, members: draft.config.members.filter((_, j) => j !== i) } })
                    : undefined
                }
              />
            ))}
            {editable && draft.config.members.length < MAX_MEMBERS && (
              <button
                type="button"
                className="link"
                onClick={() => {
                  const last = draft.config.members.at(-1) ?? draft.config.leader;
                  const name = tr("队员{fromCharCode}", { fromCharCode: String.fromCharCode(65 + draft.config.members.length) });
                  setDraft({ ...draft, config: { ...draft.config, members: [...draft.config.members, { ...last, name }] } });
                }}
              >
                {tr("添加队员")}
              </button>
            )}
            {error && <p className="form-error" role="alert">{error}</p>}
            {saved && <p className="form-ok">{saved}</p>}
            {editable && (
              <div className="actions">
                <button className="primary" type="submit">
                  {isNew ? tr("创建团队") : tr("保存")}
                </button>
                {!isNew && current && (
                  <button type="button" className="secondary-neutral" onClick={() => setCloning({ project: current.project_id, name: "" })}>
                    {tr("复制到项目…")}
                  </button>
                )}
                {!isNew && current && (
                  <button type="button" className="danger" onClick={() => remove()}>
                    {tr("删除团队")}
                  </button>
                )}
              </div>
            )}
            {cloning && current && (
              <div className="clone-box">
                <p className="small">{tr("复制出的团队和原团队互不影响，以后各改各的。")}</p>
                <div className="row">
                  <label>
                    <span>{tr("复制到项目")}</span>
                    <select value={cloning.project} onChange={(e) => setCloning({ ...cloning, project: e.target.value })}>
                      {projects.map((p) => (
                        <option key={p.id} value={p.id}>
                          {p.name}
                          {p.id === current.project_id ? tr("（当前项目）") : ""}
                        </option>
                      ))}
                    </select>
                  </label>
                  <label>
                    <span>{tr("新团队名称")}</span>
                    <input
                      value={cloning.name}
                      onChange={(e) => setCloning({ ...cloning, name: e.target.value })}
                      placeholder={cloning.project === current.project_id ? tr("{name}（副本）", { name: current.name }) : current.name}
                      maxLength={40}
                    />
                  </label>
                </div>
                <div className="actions">
                  <button type="button" className="primary" onClick={clone}>
                    {tr("复制")}
                  </button>
                  <button type="button" className="link" onClick={() => setCloning(null)}>
                    {tr("取消")}
                  </button>
                </div>
              </div>
            )}
          </form>
              ))}
          </>
        )}
      </div>
    </section>
    </>
  );
}

function SeatEditor({
  seat,
  endpoints,
  disabled,
  onChange,
  onRemove,
  history,
  kind,
}: {
  seat: core.AgentConfig;
  endpoints: api.EndpointInfo[];
  disabled: boolean;
  onChange: (p: Partial<core.AgentConfig>) => void;
  onRemove?: () => void;
  /** Where this member's duty history lives (saved teams only). */
  history?: { project: string; team: string; role: string };
  /** Members choose a kind of work (their dossier record is kept under it). */
  kind?: boolean;
}) {
  const ep = endpoints.find((e) => e.id === seat.endpoint);
  const [showHistory, setShowHistory] = useState(false);
  return (
    <div className="seat-wrap">
    <div className="seat">
      <label>
        <span>{tr("名字")}</span>
        <input value={seat.name} onChange={(e) => onChange({ name: e.target.value })} disabled={disabled} />
      </label>
      <label>
        <span>{tr("模型端点")}</span>
        <select
          value={seat.endpoint}
          disabled={disabled}
          onChange={(e) => onChange({ endpoint: e.target.value, model: endpoints.find((x) => x.id === e.target.value)?.models[0]?.id ?? "" })}
        >
          {endpoints.map((e) => (
            <option key={e.id} value={e.id}>
              {e.name}
              {e.available ? "" : tr("（未设置 Key）")}
            </option>
          ))}
        </select>
      </label>
      <label>
        <span>{tr("模型")}</span>
        <ModelSelect models={ep?.models.map((m) => m.id) ?? []} value={seat.model} onChange={(model) => onChange({ model })} disabled={disabled} />
      </label>
      {kind && (
        <label>
          <span>{tr("职责类型")}</span>
          <select value={seat.duty_kind ?? ""} disabled={disabled} onChange={(e) => onChange({ duty_kind: e.target.value || undefined })}>
            <option value="">{tr("自动（按名字和职责说明推断）")}</option>
            {dutyKinds.map((k) => (
              <option key={k} value={k}>
                {dutyKindLabel[k]}
              </option>
            ))}
          </select>
        </label>
      )}
      {onRemove && !disabled && (
        <button type="button" className="link danger-link" onClick={onRemove} aria-label={tr("移除 {name}", { name: seat.name })}>
          {tr("移除")}
        </button>
      )}
      {ep && !ep.available && <p className="form-error small seat-warn">{tr("「{name}」还没有设置 API Key", { name: ep.name })}</p>}
    </div>
    <label className="seat-duty">
      <span>{tr("职责说明（可选，会写进这个成员的系统提示词）")}</span>
      <textarea
        rows={2}
        value={seat.duty ?? ""}
        onChange={(e) => onChange({ duty: e.target.value })}
        disabled={disabled}
        placeholder={tr("例如：只查日文媒体和报刊档案，不碰社交平台；发现线索先贴白板再汇报")}
      />
    </label>
    {history && (
      <div className="seat-history">
        <button type="button" className="link small" onClick={() => setShowHistory(!showHistory)}>
          {showHistory ? tr("收起职责历史") : tr("职责历史")}
        </button>
        {showHistory && <VersionList project={history.project} team={history.team} role={history.role} seat={seat.name} />}
      </div>
    )}
    </div>
  );
}

/** The team's wallets in the vault (admins). */
function TeamWallets({ team }: { team: core.Team }) {
  const [wallets, setWallets] = useState<core.Wallet[] | null>(null);
  const [balances, setBalances] = useState<Record<string, core.Balance[]>>({});
  useEffect(() => {
    listWallets(team.project_id)
      .then((ws) => {
        const mine = ws.filter((w) => w.team_id === team.id);
        setWallets(mine);
        for (const w of mine)
          walletBalances(w.id)
            .then((b) => setBalances((x) => ({ ...x, [w.id]: b })))
            .catch(() => undefined);
      })
      .catch(() => setWallets([]));
  }, [team.id, team.project_id]);
  if (!wallets) return <p className="muted small">{tr("加载中…")}</p>;
  if (wallets.length === 0)
    return (
      <p className="muted">
        {tr("这个团队还没有钱包。可以在")} <a href="#/vault/wallets/new">{tr("金库 › 钱包")}</a> {tr("里新建并分配给它，或者让主智能体创建。团队从拿到钱包之后开始的任务起，就能查看余额、收款和申请转账。")}
      </p>
    );
  return (
    <div className="stack">
      {wallets.map((w) => {
        const held = (balances[w.id] ?? []).filter((b) => b.raw && b.raw !== "0");
        return (
          <article key={w.id} className="team-wallet">
            <div className="team-wallet-head">
              <strong>{w.name}</strong>
              {w.status === "frozen" && <span className="badge badge-warning">{tr("已冻结")}</span>}
              <a className="small" href={`#/vault/wallets/${w.id}`}>
                {tr("在金库中管理")}
              </a>
            </div>
            <div className="mono small">{w.address}</div>
            <div className="muted small">
              {tr("单笔上限 ${limit_tx_usd} · 24 小时上限 ${limit_day_usd} ·{p}", { limit_tx_usd: w.limit_tx_usd, limit_day_usd: w.limit_day_usd, p: " " })}
              {!balances[w.id] ? tr("正在读取余额…") : held.length ? held.map((b) => `${b.chain} ${b.amount} ${b.asset}`).join(tr("，")) : tr("各条链上都还没有钱")}
            </div>
          </article>
        );
      })}
    </div>
  );
}
