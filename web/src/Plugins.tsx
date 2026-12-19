// The plugins page: MCP servers that add tools for agents. An admin adds the
// server's address and the headers it needs (stored sealed, never shown
// again), checks it to list its tools, sets a policy per tool and grants the
// plugin to teams. The platform does not know what a plugin's tools do.
import { useEffect, useState } from "react";
import { checkPlugin, createPlugin, deletePlugin, getPlugins, grantPlugin, listTeams, revokePlugin, setPluginPolicy, updatePlugin } from "./api";
import { ago } from "./format";
import type * as plugins from "./gen/plugins";
import type * as core from "./gen/core";
import { tr } from "./i18n";

const policyLabel: Record<string, string> = { auto: tr("自动执行"), approve: tr("每次要人批准"), off: tr("不提供") };

function blank(): core.Plugin {
  return { id: "", name: "", url: "", description: "", enabled: true, header_names: [], tools: [] };
}

interface HeaderRow {
  name: string;
  value: string; // "" with stored=true keeps the stored value
  stored: boolean;
  remove: boolean;
}

export function Plugins() {
  const [data, setData] = useState<plugins.PluginOverview | null>(null);
  const [teams, setTeams] = useState<core.Team[]>([]);
  const [selected, setSelected] = useState<string | null>(null);
  const [draft, setDraft] = useState<core.Plugin | null>(null);
  const [headers, setHeaders] = useState<HeaderRow[]>([]);
  const [msg, setMsg] = useState<{ ok: boolean; text: string } | null>(null);
  const [busy, setBusy] = useState("");
  const [grantTo, setGrantTo] = useState("");

  const pick = (p: core.Plugin) => {
    setSelected(p.id);
    setDraft(structuredClone(p));
    setHeaders(p.header_names.map((name) => ({ name, value: "", stored: true, remove: false })));
    setMsg(null);
    setGrantTo("");
  };
  const load = async (keep?: string) => {
    const d = await getPlugins();
    setData(d);
    const id = keep ?? selected ?? d.plugins[0]?.id;
    const p = d.plugins.find((x) => x.id === id) ?? d.plugins[0];
    if (p) pick(p);
    return d;
  };
  useEffect(() => {
    load().catch((e: Error) => setMsg({ ok: false, text: e.message }));
    listTeams().then(setTeams).catch(() => undefined);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  const act = async (label: string, f: () => Promise<unknown>, ok?: string) => {
    setBusy(label);
    setMsg(null);
    try {
      await f();
      if (ok) setMsg({ ok: true, text: ok });
    } catch (e) {
      setMsg({ ok: false, text: (e as Error).message });
    } finally {
      setBusy("");
    }
  };

  if (!data) return msg ? <p className="form-error">{msg.text}</p> : <p className="muted">{tr("加载中…")}</p>;
  const isNew = selected === "";
  const current = data.plugins.find((p) => p.id === selected);
  const grants = data.grants.filter((g) => g.plugin_id === selected);
  const set = (p: Partial<core.Plugin>) => draft && setDraft({ ...draft, ...p });
  const headerChanges = (): Record<string, string | null> => {
    const out: Record<string, string | null> = {};
    for (const h of headers) {
      const name = h.name.trim();
      if (!name) continue;
      if (h.remove) out[name] = null;
      else if (h.value !== "") out[name] = h.value;
    }
    return out;
  };
  const changed = Object.keys(headerChanges()).length > 0;
  const dirty =
    !!draft &&
    !!current &&
    (changed || draft.name !== current.name || draft.url !== current.url || draft.description !== current.description || draft.enabled !== current.enabled);
  const setHeader = (i: number, p: Partial<HeaderRow>) => setHeaders(headers.map((h, j) => (j === i ? { ...h, ...p } : h)));
  const grantable = teams.filter((t) => !grants.some((g) => g.team_id === t.id));
  const status = (p: core.Plugin) =>
    !p.enabled ? tr("已停用") : !p.checked_at ? tr("未检查") : p.check_error ? tr("连接失败") : tr("{length} 个工具", { length: p.tools.length });

  return (
    <>
      <div className="notice small remote-warning">
        <strong>{tr("插件是外部服务。")}</strong>
        {tr("插件的工具由它自己的服务器执行，平台只转发调用、记录结果。只添加你信任的插件；它返回的内容对智能体来说只是数据。 会改动外部状态或花钱的工具，建议设成「每次要人批准」：调用会停在执行页上等你批准，30 分钟没人处理就不执行。")}
      </div>
      <div className="split">
        <nav className="list-pane card" aria-label={tr("插件列表")}>
          <ul className="pick-list">
            {data.plugins.map((p) => (
              <li key={p.id}>
                <button className={selected === p.id ? "active" : ""} onClick={() => pick(p)}>
                  <span>{p.name}</span>
                  <span className="small muted">{status(p)}</span>
                </button>
              </li>
            ))}
          </ul>
          {data.plugins.length === 0 && <p className="empty">{tr("还没有插件。")}</p>}
          <button
            className="btn add-btn"
            onClick={() => {
              setSelected("");
              setDraft(blank());
              setHeaders([{ name: "Authorization", value: "", stored: false, remove: false }]);
              setMsg(null);
            }}
          >
            {tr("添加插件")}
          </button>
        </nav>

        <div className="edit-pane card card-pad">
          {!draft ? (
            <p className="muted">{tr("选择左侧的插件，或添加一个。")}</p>
          ) : (
            <form
              className="stack"
              onSubmit={(e) => {
                e.preventDefault();
                act(
                  "save",
                  async () => {
                    const body = { ...draft, headers: headerChanges() } as plugins.PluginInput;
                    const p = isNew ? await createPlugin(body) : await updatePlugin(body);
                    let after = p;
                    try {
                      after = await checkPlugin(p.id);
                    } catch {
                      /* the result is recorded on the plugin and shown below */
                    }
                    await load(after.id);
                  },
                  isNew ? tr("已添加，并试着连接了一次，结果见下方。") : tr("已保存，并重新检查了连接。"),
                );
              }}
            >
              <h2>{isNew ? tr("添加插件") : draft.name}</h2>
              <div className="row">
                <label>
                  <span>{tr("名称")}</span>
                  <input value={draft.name} onChange={(e) => set({ name: e.target.value })} placeholder={tr("例如 CTFd")} />
                </label>
                <label>
                  <span>{tr("ID（创建后不能修改，也是工具名的前缀）")}</span>
                  <input
                    value={draft.id}
                    onChange={(e) => set({ id: e.target.value.toLowerCase() })}
                    disabled={!isNew}
                    placeholder={tr("例如 ctfd")}
                    spellCheck={false}
                  />
                </label>
              </div>
              <label>
                <span>{tr("地址（MCP 服务，Streamable HTTP）")}</span>
                <input value={draft.url} onChange={(e) => set({ url: e.target.value })} placeholder={tr("例如 http://ctfd-plugin:8080/mcp")} spellCheck={false} />
              </label>
              <label>
                <span>{tr("说明（智能体会看到，写清楚这个插件用来做什么）")}</span>
                <textarea
                  rows={2}
                  value={draft.description}
                  onChange={(e) => set({ description: e.target.value })}
                  placeholder={tr("例如：参加 XX 比赛，账号是我们的队伍；只打比赛规定范围内的目标")}
                />
              </label>

              <fieldset className="key-box">
                <legend>{tr("连接参数（请求头）")}</legend>
                <p className="small muted">
                  {tr("插件需要的密钥和设置，例如")} <code>Authorization</code>{tr("（插件自己的密钥，写")} <code>Bearer …</code>{tr("）、")}<code>X-CTFd-URL</code>{tr("、")}
                  <code>X-CTFd-Username</code>{tr("、")}<code>X-CTFd-Password</code>{tr("。值加密保存，保存后不再显示；留空表示不改。")}
                </p>
                {headers.map((h, i) => (
                  <div className="row header-row" key={i}>
                    <input
                      value={h.name}
                      onChange={(e) => setHeader(i, { name: e.target.value })}
                      disabled={h.stored}
                      placeholder={tr("名称")}
                      spellCheck={false}
                      aria-label={tr("请求头名称")}
                    />
                    <input
                      className="grow"
                      type="password"
                      autoComplete="new-password"
                      value={h.value}
                      onChange={(e) => setHeader(i, { value: e.target.value })}
                      disabled={h.remove}
                      placeholder={h.stored ? tr("已保存（留空不改）") : tr("值")}
                      aria-label={tr("{name} 的值", { name: h.name || tr("请求头") })}
                    />
                    {h.stored ? (
                      <label className="check">
                        <input type="checkbox" checked={h.remove} onChange={(e) => setHeader(i, { remove: e.target.checked })} />
                        <span>{tr("删除")}</span>
                      </label>
                    ) : (
                      <button type="button" className="link" onClick={() => setHeaders(headers.filter((_, j) => j !== i))}>
                        {tr("移除")}
                      </button>
                    )}
                  </div>
                ))}
                <button
                  type="button"
                  className="link self-start"
                  onClick={() => setHeaders([...headers, { name: "", value: "", stored: false, remove: false }])}
                >
                  {tr("添加一项")}
                </button>
              </fieldset>

              <label className="check">
                <input type="checkbox" checked={draft.enabled} onChange={(e) => set({ enabled: e.target.checked })} />
                <span>{tr("启用")}</span>
              </label>

              {msg && (
                <p className={msg.ok ? "form-ok" : "form-error"} role="status">
                  {msg.text}
                </p>
              )}
              <div className="actions">
                <button className="primary" type="submit" disabled={!!busy || (!isNew && !dirty)}>
                  {isNew ? tr("添加并连接") : tr("保存")}
                </button>
                {!isNew && current && (
                  <button
                    type="button"
                    className="secondary-neutral"
                    disabled={!!busy || dirty}
                    onClick={() => act("check", async () => {
                      try {
                        await checkPlugin(current.id);
                      } finally {
                        await load(current.id);
                      }
                    })}
                  >
                    {busy === "check" ? tr("连接中…") : tr("重新检查")}
                  </button>
                )}
                {!isNew && (
                  <button
                    type="button"
                    className="danger"
                    disabled={!!busy}
                    onClick={() =>
                      confirm(tr("删除插件「{name}」？它的授权也会一起删除。", { name: draft.name })) &&
                      act("delete", async () => {
                        await deletePlugin(draft.id);
                        setSelected(null);
                        setDraft(null);
                        await load();
                      })
                    }
                  >
                    {tr("删除")}
                  </button>
                )}
              </div>

              {!isNew && current && (
                <>
                  <fieldset className="key-box">
                    <legend>{tr("连接状态")}</legend>
                    {!current.checked_at ? (
                      <p className="small muted">{tr("还没检查过。检查通过后，被授权的团队才能用它。")}</p>
                    ) : current.check_error ? (
                      <p className="form-error small">
                        {tr("{ago}检查失败：{check_error}", { ago: ago(current.checked_at), check_error: current.check_error })}
                      </p>
                    ) : (
                      <p className="form-ok small">
                        {tr("{ago}检查通过，插件提供 {length} 个工具。", { ago: ago(current.checked_at), length: current.tools.length })}
                      </p>
                    )}
                    {current.instructions && <p className="small muted">{tr("插件的说明：{instructions}", { instructions: current.instructions })}</p>}
                  </fieldset>

                  {current.tools.length > 0 && (
                    <fieldset className="key-box">
                      <legend>{tr("工具和放行规则")}</legend>
                      <p className="small muted">
                        {tr("智能体看到的工具名是")} <code>{tr("{replace}__工具名", { replace: current.id.replace(/[^A-Za-z0-9_-]/g, "_") })}</code>{tr("。新工具的默认规则：插件声明只读的自动执行，其他的每次要人批准。 插件自己的声明不一定可信，请按实际用途设置。")}
                      </p>
                      <ul className="plugin-tools">
                        {current.tools.map((t) => (
                          <li key={t.name}>
                            <div className="plugin-tool-head">
                              <code>{t.name}</code>
                              {t.read_only && <span className="badge">{tr("声明只读")}</span>}
                              <select
                                className="plugin-policy"
                                value={t.policy}
                                disabled={!!busy}
                                aria-label={tr("{name} 的放行规则", { name: t.name })}
                                onChange={(e) =>
                                  act("policy", async () => {
                                    await setPluginPolicy(current.id, t.name, e.target.value);
                                    await load(current.id);
                                  })
                                }
                              >
                                {Object.entries(policyLabel).map(([v, l]) => (
                                  <option key={v} value={v}>
                                    {l}
                                  </option>
                                ))}
                              </select>
                            </div>
                            <p className="small muted">{t.description}</p>
                          </li>
                        ))}
                      </ul>
                    </fieldset>
                  )}

                  <fieldset className="key-box">
                    <legend>{tr("被授权的团队")}</legend>
                    {grants.length === 0 ? (
                      <p className="small muted">{tr("还没有团队被授权。")}</p>
                    ) : (
                      <ul className="grant-list">
                        {grants.map((g) => (
                          <li key={g.team_id}>
                            <span>{g.team_name}</span>
                            <button
                              type="button"
                              className="link danger-link"
                              onClick={() =>
                                act(
                                  "revoke",
                                  async () => {
                                    await revokePlugin(current.id, g.team_id);
                                    await load(current.id);
                                  },
                                  tr("已取消「{team_name}」的授权", { team_name: g.team_name }),
                                )
                              }
                            >
                              {tr("取消授权")}
                            </button>
                          </li>
                        ))}
                      </ul>
                    )}
                    {grantable.length > 0 && (
                      <div className="row">
                        <select value={grantTo} onChange={(e) => setGrantTo(e.target.value)} aria-label={tr("要授权的团队")}>
                          <option value="">{tr("选择团队…")}</option>
                          {grantable.map((t) => (
                            <option key={t.id} value={t.id}>
                              {t.name}
                            </option>
                          ))}
                        </select>
                        <button
                          type="button"
                          className="secondary-neutral"
                          disabled={!grantTo || !!busy}
                          onClick={() =>
                            act(
                              "grant",
                              async () => {
                                await grantPlugin(current.id, grantTo);
                                setGrantTo("");
                                await load(current.id);
                              },
                              tr("已授权"),
                            )
                          }
                        >
                          {tr("授权")}
                        </button>
                      </div>
                    )}
                    <p className="small muted">{tr("授权和取消授权从团队之后开始的任务生效；队长和队员都能用。")}</p>
                  </fieldset>
                </>
              )}
            </form>
          )}
        </div>
      </div>
    </>
  );
}
