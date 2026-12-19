import { useEffect, useState } from "react";
import { createRemote, deleteRemote, getRemote, revokeRemote, scanRemote, testRemote, trustRemote, updateRemote } from "./api";
import type * as remote from "./gen/remote";
import type * as core from "./gen/core";
import { tr } from "./i18n";

function blank(): core.RemoteComputer {
  return {
    id: "",
    name: "",
    host: "",
    port: 22,
    user: "",
    base_dir: "collegent",
    description: "",
    timeout_sec: 300,
    max_sessions: 4,
    enabled: true,
    public_key: "",
    host_fingerprint: "",
  };
}

export function RemoteComputers() {
  const [data, setData] = useState<remote.RemoteOverview | null>(null);
  const [selected, setSelected] = useState<string | null>(null);
  const [draft, setDraft] = useState<core.RemoteComputer | null>(null);
  const [msg, setMsg] = useState<{ ok: boolean; text: string } | null>(null);
  const [busy, setBusy] = useState("");
  const [test, setTest] = useState<remote.RemoteTestResult | null>(null);
  const [copied, setCopied] = useState(false);

  const load = async (keep?: string) => {
    const d = await getRemote();
    setData(d);
    const id = keep ?? selected ?? d.computers[0]?.id;
    const c = d.computers.find((x) => x.id === id) ?? d.computers[0];
    if (c) pick(c);
    return d;
  };
  useEffect(() => {
    load().catch((e: Error) => setMsg({ ok: false, text: e.message }));
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  const pick = (c: core.RemoteComputer) => {
    setSelected(c.id);
    setDraft(structuredClone(c));
    setMsg(null);
    setTest(null);
    setCopied(false);
  };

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
  const current = data.computers.find((c) => c.id === selected);
  const dirty = !!draft && !!current && JSON.stringify(draft) !== JSON.stringify(current);
  const grants = data.grants.filter((g) => g.computer_id === selected);
  const set = (p: Partial<core.RemoteComputer>) => draft && setDraft({ ...draft, ...p });

  return (
    <>
      <div className="notice small remote-warning">
        <strong>{tr("远程电脑不是隔离环境。")}</strong>
        {tr("被授权团队的队员会以下面填写的账号直接在那台机器上执行命令，拥有这个账号的全部权限和那台机器的网络。请使用专门准备的机器（最好是虚拟机）， 建一个专用账号（可以给 sudo 权限，智能体就能自己装软件、改系统配置），上面不要放与任务无关的重要数据。平台不允许用 root 登录。")}
      </div>
      <div className="split">
        <nav className="list-pane card" aria-label={tr("远程电脑列表")}>
          <ul className="pick-list">
            {data.computers.map((c) => (
              <li key={c.id}>
                <button className={selected === c.id ? "active" : ""} onClick={() => pick(c)}>
                  <span>{c.name}</span>
                  <span className="small muted">
                    {c.user}@{c.host}
                    {!c.enabled ? tr(" · 已停用") : !c.host_fingerprint ? tr(" · 待确认指纹") : ""}
                  </span>
                </button>
              </li>
            ))}
          </ul>
          {data.computers.length === 0 && <p className="empty">{tr("还没有远程电脑。")}</p>}
          <button
            className="btn add-btn"
            onClick={() => {
              setSelected("");
              setDraft(blank());
              setMsg(null);
              setTest(null);
            }}
          >
            {tr("添加远程电脑")}
          </button>
        </nav>

        <div className="edit-pane card card-pad">
          {!draft ? (
            <p className="muted">{tr("选择左侧的远程电脑，或添加一台。")}</p>
          ) : (
            <form
              className="stack"
              onSubmit={(e) => {
                e.preventDefault();
                act("save", async () => {
                  const c = isNew ? await createRemote(draft) : await updateRemote(draft);
                  await load(c.id);
                }, isNew ? tr("已创建。请把下面的公钥加到远程机器上，再获取并确认主机指纹。") : tr("已保存"));
              }}
            >
              <h2>{isNew ? tr("添加远程电脑") : draft.name}</h2>
              <div className="row">
                <label>
                  <span>{tr("名称")}</span>
                  <input value={draft.name} onChange={(e) => set({ name: e.target.value })} placeholder={tr("例如 实验室 GPU 机器")} />
                </label>
                <label>
                  <span>{tr("ID（创建后不能修改）")}</span>
                  <input value={draft.id} onChange={(e) => set({ id: e.target.value.toLowerCase() })} disabled={!isNew} placeholder={tr("例如 gpu-box")} spellCheck={false} />
                </label>
              </div>
              <div className="row">
                <label className="grow">
                  <span>{tr("主机地址")}</span>
                  <input value={draft.host} onChange={(e) => set({ host: e.target.value })} placeholder={tr("例如 192.168.1.50")} spellCheck={false} />
                </label>
                <label className="method">
                  <span>{tr("端口")}</span>
                  <input type="number" min={1} max={65535} value={draft.port} onChange={(e) => set({ port: Number(e.target.value) })} />
                </label>
                <label>
                  <span>{tr("登录账号")}</span>
                  <input value={draft.user} onChange={(e) => set({ user: e.target.value })} placeholder={tr("专用的普通账号，例如 agent")} spellCheck={false} />
                </label>
              </div>
              <label>
                <span>{tr("说明（智能体会看到，写清楚这台机器有什么特殊环境）")}</span>
                <textarea rows={3} value={draft.description} onChange={(e) => set({ description: e.target.value })} placeholder={tr("例如：装有 MATLAB R2026a 和内部的销售数据库只读副本（/data/sales）")} />
              </label>
              <div className="row">
                <label>
                  <span>{tr("工作目录（相对路径在家目录下）")}</span>
                  <input value={draft.base_dir} onChange={(e) => set({ base_dir: e.target.value })} spellCheck={false} />
                </label>
                <label>
                  <span>{tr("单条命令最长运行（秒）")}</span>
                  <input type="number" min={5} max={3600} value={draft.timeout_sec} onChange={(e) => set({ timeout_sec: Number(e.target.value) })} />
                </label>
                <label>
                  <span>{tr("同时执行的命令数")}</span>
                  <input type="number" min={1} max={32} value={draft.max_sessions} onChange={(e) => set({ max_sessions: Number(e.target.value) })} />
                </label>
              </div>
              <p className="muted small">
                {tr("每次任务、每个队员在工作目录下有自己的目录（runs/执行编号/队员），团队共享 runs/执行编号/nas。多个团队可以同时用同一台机器。")}
              </p>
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
                  {isNew ? tr("创建") : tr("保存")}
                </button>
                {!isNew && (
                  <button
                    type="button"
                    className="danger"
                    disabled={!!busy}
                    onClick={() =>
                      confirm(tr("删除远程电脑「{name}」？它的授权也会一起删除。远程机器上的文件不会被删除。", { name: draft.name })) &&
                      act("delete", async () => {
                        await deleteRemote(draft.id);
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
                    <legend>{tr("1. 平台的公钥")}</legend>
                    <p className="small muted">
                      {tr("在远程机器上，用上面的账号把这一行加到")} <code>~/.ssh/authorized_keys</code>{tr("。私钥加密保存在平台上，不会显示。")}
                    </p>
                    <pre className="cmd pubkey">{current.public_key}</pre>
                    <button
                      type="button"
                      className="link self-start"
                      onClick={() => navigator.clipboard?.writeText(current.public_key).then(() => setCopied(true))}
                    >
                      {copied ? tr("已复制") : tr("复制公钥")}
                    </button>
                  </fieldset>

                  <fieldset className="key-box">
                    <legend>{tr("2. 主机指纹")}</legend>
                    {current.host_fingerprint ? (
                      <p className="small">
                        {tr("已确认：{host_key_type}", { host_key_type: current.host_key_type })} <code>{current.host_fingerprint}</code>{tr("。以后如果这台机器出示不同的指纹，平台会拒绝连接。")}
                      </p>
                    ) : (
                      <p className="small muted">{tr("确认指纹后才能使用。平台第一次连接时读取指纹，请和机器上的指纹核对，防止连到冒充的机器。")}</p>
                    )}
                    {current.pending_fingerprint && (
                      <>
                        <p className="small">
                          {tr("读取到的指纹：{pending_key_type}", { pending_key_type: current.pending_key_type })} <code>{current.pending_fingerprint}</code>
                        </p>
                        <p className="small muted">
                          {tr("在远程机器上运行")} <code>ssh-keygen -lf /etc/ssh/ssh_host_{(current.pending_key_type ?? "ed25519").toLowerCase()}_key.pub</code>{tr("，看到的 SHA256 指纹和上面一致再确认。")}
                        </p>
                        <button
                          type="button"
                          className="secondary-neutral self-start"
                          disabled={!!busy}
                          onClick={() => act("trust", async () => {
                            await trustRemote(current.id, current.pending_fingerprint!);
                            await load(current.id);
                          }, tr("指纹已确认"))}
                        >
                          {tr("两边一致，确认可信")}
                        </button>
                      </>
                    )}
                    <button
                      type="button"
                      className="link self-start"
                      disabled={!!busy}
                      onClick={() => act("scan", async () => {
                        await scanRemote(current.id);
                        await load(current.id);
                      })}
                    >
                      {busy === "scan" ? tr("连接中…") : current.host_fingerprint ? tr("重新读取指纹") : tr("读取主机指纹")}
                    </button>
                  </fieldset>

                  <fieldset className="test-box">
                    <legend>{tr("3. 测试连接")}</legend>
                    <p className="muted small">{tr("用平台的密钥登录，显示账号、系统信息，以及这个账号能不能免密码 sudo。")}</p>
                    <button
                      type="button"
                      className="secondary-neutral"
                      disabled={!!busy || dirty}
                      onClick={() => act("test", async () => setTest(await testRemote(current.id)))}
                    >
                      {busy === "test" ? tr("测试中…") : tr("开始测试")}
                    </button>
                    {test && (
                      <>
                        <p className={test.ok ? "form-ok" : "form-error"} role="status">
                          {test.ok ? tr("连接正常") : tr("失败：{error}", { error: test.error ?? tr("命令返回错误") })}
                        </p>
                        {test.output && <pre className="cmd">{test.output}</pre>}
                      </>
                    )}
                  </fieldset>

                  <fieldset className="key-box">
                    <legend>{tr("被授权的团队")}</legend>
                    {grants.length === 0 ? (
                      <p className="small muted">{tr("还没有团队被授权。在「主智能体」对话里说，例如“允许红队使用{name}”，确认后生效。", { name: current.name })}</p>
                    ) : (
                      <ul className="grant-list">
                        {grants.map((g) => (
                          <li key={g.team_id}>
                            <span>{g.team_name}</span>
                            <button
                              type="button"
                              className="link danger-link"
                              onClick={() => act("revoke", async () => {
                                await revokeRemote(current.id, g.team_id);
                                await load(current.id);
                              }, tr("已取消「{team_name}」的授权", { team_name: g.team_name }))}
                            >
                              {tr("取消授权")}
                            </button>
                          </li>
                        ))}
                      </ul>
                    )}
                    <p className="small muted">{tr("授权和取消授权从团队之后开始的任务生效。")}</p>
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
