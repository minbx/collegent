// Project switcher (top of the sidebar) and the project management page.
import { useEffect, useRef, useState } from "react";
import type * as core from "./gen/core";
import { createProject, deleteProject, updateProject } from "./api";
import { AuditorSettings } from "./Audits";
import { useProject } from "./project";
import { PromptLayerEditor } from "./PromptLayers";
import { Icon, PageHeader, useDismiss } from "./ui";
import { tr } from "./i18n";

export function ProjectSwitcher({ canEdit }: { canEdit: boolean }) {
  const { projects, current, project, setCurrent, reload } = useProject();
  const [open, setOpen] = useState(false);
  const [creating, setCreating] = useState(false);
  const [name, setName] = useState("");
  const [error, setError] = useState("");
  const box = useRef<HTMLDivElement>(null);

  useDismiss(open, box, () => setOpen(false));

  const pick = (id: string) => {
    setCurrent(id);
    setOpen(false);
  };
  const create = async () => {
    setError("");
    try {
      const p = await createProject({ name: name.trim(), description: "" });
      await reload();
      setName("");
      setCreating(false);
      pick(p.id);
    } catch (e) {
      setError((e as Error).message);
    }
  };

  return (
    <div className="project-switcher" ref={box}>
      <button
        type="button"
        className="ps-button"
        onClick={() => {
          if (!open) reload(); // fresh counts
          setOpen(!open);
        }}
        aria-haspopup="listbox"
        aria-expanded={open}
      >
        <span className="ps-text">
          <span className="ps-label">{tr("项目")}</span>
          <span className="ps-name">{project?.name ?? tr("全部项目")}</span>
        </span>
        <Icon name="chevronDown" size={14} />
      </button>
      {open && (
        <div className="ps-menu" role="listbox" aria-label={tr("项目")}>
          {projects.map((p) => (
            <button key={p.id} role="option" aria-selected={p.id === current} className={`ps-item ${p.id === current ? "on" : ""}`} onClick={() => pick(p.id)}>
              <span className="ps-item-name">{p.name}</span>
              <span className="ps-item-meta">
                {tr("{teams} 个团队 · {missions} 个任务", { teams: p.teams, missions: p.missions })}
              </span>
              {p.id === current && <Icon name="check" size={15} />}
            </button>
          ))}
          <button role="option" aria-selected={current === ""} className={`ps-item ${current === "" ? "on" : ""}`} onClick={() => pick("")}>
            <span className="ps-item-name">{tr("全部项目")}</span>
            <span className="ps-item-meta">{tr("只用于浏览总览")}</span>
            {current === "" && <Icon name="check" size={15} />}
          </button>
          {canEdit && (
            <div className="ps-foot">
              {creating ? (
                <form
                  className="ps-new"
                  onSubmit={(e) => {
                    e.preventDefault();
                    create();
                  }}
                >
                  <input autoFocus value={name} onChange={(e) => setName(e.target.value)} placeholder={tr("新项目名称")} maxLength={40} aria-label={tr("新项目名称")} />
                  <button className="primary small-btn" disabled={!name.trim()}>
                    {tr("创建")}
                  </button>
                </form>
              ) : (
                <button className="link" onClick={() => setCreating(true)}>
                  <Icon name="plus" size={14} /> {tr("新建项目")}
                </button>
              )}
              <a href="#/projects" onClick={() => setOpen(false)}>
                {tr("管理项目")}
              </a>
              {error && <p className="form-error small">{error}</p>}
            </div>
          )}
        </div>
      )}
    </div>
  );
}

/** 删除项目的确认框。默认只删项目：它从列表里消失，里面的团队、任务、对话、知识库都还在数据库里，
    成本和档案照常算。勾上「同时删除全部数据」才连数据和文件一起删，删了找不回来，所以要再输一遍项目名。 */
function DeleteProjectDialog({ project, onClose, onDeleted }: { project: core.Project; onClose: () => void; onDeleted: (withData: boolean) => void }) {
  const box = useRef<HTMLDialogElement>(null);
  const [withData, setWithData] = useState(false);
  const [typed, setTyped] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  useEffect(() => {
    box.current?.showModal();
  }, []);
  const go = async (e: React.FormEvent) => {
    e.preventDefault();
    setBusy(true);
    setError("");
    try {
      await deleteProject(project.id, withData);
      onDeleted(withData);
    } catch (err) {
      setError((err as Error).message);
      setBusy(false);
    }
  };
  const parts = [project.teams && tr("{teams} 个团队", { teams: project.teams }), project.missions && tr("{missions} 个任务", { missions: project.missions }), project.conversations && tr("{conversations} 个对话", { conversations: project.conversations })].filter(Boolean);
  return (
    <dialog ref={box} className="confirm-dialog" aria-label={tr("删除项目「{name}」", { name: project.name })} onClose={onClose}>
      <form className="stack" onSubmit={go}>
        <h2>{tr("删除项目「{name}」", { name: project.name })}</h2>
        <p className="small">{tr("默认只删除项目：它从项目列表里消失，里面的团队、任务、对话、知识库都还留在数据库里，成本和模型档案照常算。")}</p>
        <label className="check">
          <input type="checkbox" checked={withData} onChange={(e) => setWithData(e.target.checked)} />
          {tr("同时删除项目里的全部数据")}
        </label>
        {withData && (
          <div className="confirm-danger stack">
            <p className="small">
              {tr("会永久删除")}{parts.length ? tr(" {parts}，以及", { parts: parts.join(tr("、")) }) : ""}{tr("白板、知识库条目、上传的附件和每次执行的工作区与共享盘文件。删了找不回来。")}
            </p>
            <label>
              <span className="small">{tr("输入项目名确认")}</span>
              <input value={typed} onChange={(e) => setTyped(e.target.value)} placeholder={project.name} autoFocus />
            </label>
          </div>
        )}
        {error && <p className="form-error small">{error}</p>}
        <div className="row-end">
          <button type="button" className="btn" onClick={() => box.current?.close()} disabled={busy}>
            {tr("取消")}
          </button>
          <button type="submit" className="btn danger" disabled={busy || (withData && typed.trim() !== project.name)}>
            {busy ? tr("正在删除…") : withData ? tr("删除项目和全部数据") : tr("删除项目")}
          </button>
        </div>
      </form>
    </dialog>
  );
}

export function ProjectsPage({ canEdit, prompts }: { canEdit: boolean; prompts?: string }) {
  const { projects, reload, setCurrent, current } = useProject();
  const [editing, setEditing] = useState<string | null>(null);
  const [draft, setDraft] = useState({ name: "", description: "" });
  const [msg, setMsg] = useState<{ ok: boolean; text: string } | null>(null);

  useEffect(() => {
    reload();
  }, [reload]);

  const save = async (id: string) => {
    try {
      await updateProject(id, draft);
      setEditing(null);
      setMsg({ ok: true, text: tr("已保存") });
      await reload();
    } catch (e) {
      setMsg({ ok: false, text: (e as Error).message });
    }
  };
  // 要删的项目：弹出确认框，问要不要连数据一起删
  const [removing, setRemoving] = useState<core.Project | null>(null);
  const removed = async (p: core.Project, withData: boolean) => {
    setRemoving(null);
    if (current === p.id) setCurrent("");
    setMsg({ ok: true, text: withData ? tr("已删除「{name}」和它的全部数据", { name: p.name }) : tr("已删除「{name}」，数据还留着", { name: p.name }) });
    await reload();
  };

  return (
    <>
      {removing && <DeleteProjectDialog project={removing} onClose={() => setRemoving(null)} onDeleted={(withData) => removed(removing, withData)} />}
      <PageHeader
        title={tr("项目")}
        description={tr("项目把团队、任务（执行记录和白板）和主智能体对话分开。智能体只能查到本项目的知识库；团队只属于一个项目，要在别的项目用请在团队页「复制到项目」。")}
      />
      <section className="page">
        {msg && <p className={msg.ok ? "form-ok" : "form-error"}>{msg.text}</p>}
        <div className="card table-card">
          <table className="table">
            <thead>
              <tr>
                <th>{tr("项目")}</th>
                <th className="num-col">{tr("团队")}</th>
                <th className="num-col">{tr("任务")}</th>
                <th className="num-col">{tr("对话")}</th>
                <th>
                  <span className="visually-hidden">{tr("操作")}</span>
                </th>
              </tr>
            </thead>
            <tbody>
              {projects.map((p) => (
                <tr key={p.id}>
                  <td>
                    {editing === p.id ? (
                      <div className="stack project-edit">
                        <input value={draft.name} onChange={(e) => setDraft({ ...draft, name: e.target.value })} maxLength={40} aria-label={tr("项目名称")} />
                        <input
                          value={draft.description}
                          onChange={(e) => setDraft({ ...draft, description: e.target.value })}
                          maxLength={500}
                          placeholder={tr("说明（可选）")}
                          aria-label={tr("项目说明")}
                        />
                      </div>
                    ) : (
                      <>
                        <button
                          className="link project-name"
                          onClick={() => {
                            setCurrent(p.id);
                            location.hash = "#/teams";
                          }}
                        >
                          {p.name}
                        </button>
                        {p.is_default && <span className="tag">{tr("默认")}</span>}
                        {p.description && <div className="muted small">{p.description}</div>}
                        <AuditorSettings projectID={p.id} canEdit={canEdit} />
                      </>
                    )}
                  </td>
                  <td className="num-col">{p.teams}</td>
                  <td className="num-col">{p.missions}</td>
                  <td className="num-col">{p.conversations}</td>
                  <td className="nowrap actions-col">
                    {canEdit &&
                      (editing === p.id ? (
                        <>
                          <button className="link" onClick={() => save(p.id)} disabled={!draft.name.trim()}>
                            {tr("保存")}
                          </button>
                          <button className="link" onClick={() => setEditing(null)}>
                            {tr("取消")}
                          </button>
                        </>
                      ) : (
                        <>
                          <a className="link" href={prompts === p.id ? "#/projects" : `#/projects/${p.id}`}>
                            {tr("提示词")}
                          </a>
                          <button
                            className="link"
                            onClick={() => {
                              setEditing(p.id);
                              setDraft({ name: p.name, description: p.description });
                            }}
                          >
                            {tr("编辑")}
                          </button>
                          {!p.is_default && (
                            <button className="link danger-link" onClick={() => setRemoving(p)}>
                              {tr("删除")}
                            </button>
                          )}
                        </>
                      ))}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
        {prompts && projects.some((p) => p.id === prompts) && (
          <section className="card card-pad stack project-prompts">
            <h2>{tr("「{name}」的提示词", { name: projects.find((p) => p.id === prompts)!.name })}</h2>
            <p className="muted small">
              {tr("这个项目里各角色用的系统提示词。默认使用「管理 › 提示词」里所有项目的默认模板；在这里单独设置后，只影响本项目。团队还可以在团队页里再单独设置队长和队员的提示词。主智能体也能修改这些（改它自己的会先请你确认），每次修改都留有历史版本。")}
            </p>
            <PromptLayerEditor project={prompts} editable={canEdit} />
          </section>
        )}
      </section>
    </>
  );
}
