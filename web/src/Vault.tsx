import { useEffect, useRef, useState } from "react";
import {
  approveWalletTx,
  createWallet,
  listWalletTxs,
  rejectWalletTx,
  walletTransfer,
  exportWalletKey,
  getVaultSettings,
  listTeams,
  listWallets,
  putVaultChains,
  putVaultRules,
  testVaultChain,
  updateWallet,
  walletBalances,
} from "./api";
import { go } from "./App";
import { ago, usd } from "./format";
import type * as core from "./gen/core";
import type * as vault from "./gen/vault";
import { useProject } from "./project";
import { Icon, PageHeader } from "./ui";
import { tr } from "./i18n";

export type VaultTab = "wallets" | "pending" | "txs" | "chains" | "rules";

// The vault pages, shown as a sub-menu under 金库 in the sidebar.
export const vaultTabs: { id: VaultTab; label: string; description: string }[] = [
  {
    id: "wallets",
    label: tr("钱包"),
    description:
      tr("平台为团队保管的链上钱包。私钥加密存放在服务器上，智能体永远拿不到；它们只能查余额、给出收款地址、申请转账。同一个地址在所有以太坊系的链上通用。"),
  },
  {
    id: "pending",
    label: tr("待批准"),
    description:
      tr("智能体申请、但超出规则的转账：超过上限、第一次转给某个地址、转出 ETH 等原生币。批准后平台自动签名发送；批准时收款地址会记为已知地址，之后在上限内转给它不再需要批准。"),
  },
  { id: "txs", label: tr("流水"), description: tr("所有钱包的收入和支出。收入每隔一段时间从链上扫描一次（只记 USDC、USDT 等代币；ETH 等原生币的收入只体现在余额里）。") },
  {
    id: "chains",
    label: tr("链与资产"),
    description: tr("金库使用的区块链和代币。余额和交易都通过这里的 RPC 节点读取和发送；节点能看到钱包地址和服务器的 IP，介意的话换成自己的节点。"),
  },
  { id: "rules", label: tr("规则"), description: tr("转账什么时候直接执行、什么时候等人批准。新建的钱包使用这里的默认上限，之后可以在钱包里单独修改。") },
];

export function Vault({ tab, id, onChanged }: { tab: VaultTab; id?: string; onChanged?: () => void }) {
  const info = vaultTabs.find((t) => t.id === tab) ?? vaultTabs[0];
  // 有表单的三个标签页保持挂载（只隐藏），切回来时没保存的输入还在。
  const seen = useRef<Set<VaultTab>>(new Set([tab]));
  seen.current.add(tab);
  return (
    <section className="page vault-page">
      <PageHeader title={info.label} description={info.description} crumbs={[{ label: tr("金库") }, { label: info.label }]} />
      {seen.current.has("wallets") && (
        <div style={{ display: tab === "wallets" ? undefined : "none" }}>
          <Wallets selected={id} />
        </div>
      )}
      {tab === "pending" && <Pending onChanged={onChanged} />}
      {tab === "txs" && <AllTxs />}
      {seen.current.has("chains") && (
        <div style={{ display: tab === "chains" ? undefined : "none" }}>
          <Chains />
        </div>
      )}
      {seen.current.has("rules") && (
        <div style={{ display: tab === "rules" ? undefined : "none" }}>
          <Rules />
        </div>
      )}
    </section>
  );
}

const short = (a: string) => `${a.slice(0, 6)}…${a.slice(-4)}`;

function CopyButton({ text, label = tr("复制") }: { text: string; label?: string }) {
  const [done, setDone] = useState(false);
  return (
    <button
      type="button"
      className="icon-btn"
      title={done ? tr("已复制") : label}
      aria-label={label}
      onClick={() => {
        navigator.clipboard?.writeText(text).then(
          () => {
            setDone(true);
            window.setTimeout(() => setDone(false), 1500);
          },
          () => undefined,
        );
      }}
    >
      <Icon name={done ? "check" : "copy"} size={15} />
    </button>
  );
}

// ---- wallets ----

function Wallets({ selected }: { selected?: string }) {
  const { current: project, projects, name: projectName } = useProject();
  const [wallets, setWallets] = useState<core.Wallet[] | null>(null);
  const [chains, setChains] = useState<core.Chain[]>([]);
  const [error, setError] = useState("");
  const creating = selected === "new";

  const load = async () => {
    const [ws, vs] = await Promise.all([listWallets(project), getVaultSettings()]);
    setWallets(ws);
    setChains(vs.chains);
    return ws;
  };
  useEffect(() => {
    load().catch((e: Error) => setError(e.message));
  }, [project]);

  const current = wallets?.find((w) => w.id === selected);

  if (error) return <p className="form-error">{error}</p>;
  if (!wallets) return <p className="muted">{tr("加载中…")}</p>;
  return (
    <div className="split">
      <nav className="list-pane card" aria-label={tr("钱包列表")}>
        <ul className="pick-list">
          {wallets.map((w) => (
            <li key={w.id}>
              <a href={`#/vault/wallets/${w.id}`} className={w.id === selected ? "active" : ""}>
                <span>
                  {w.name}
                  {w.status === "frozen" && <span className="badge badge-warning wallet-badge">{tr("已冻结")}</span>}
                </span>
                <span className="small muted">
                  {w.team_name ? tr("团队「{team_name}」", { team_name: w.team_name }) : tr("项目金库")}
                  {!project && ` · ${projectName(w.project_id)}`} · <span className="mono">{short(w.address)}</span>
                </span>
              </a>
            </li>
          ))}
        </ul>
        {wallets.length === 0 && <p className="empty">{tr("还没有钱包。")}</p>}
        <button className="btn add-btn" onClick={() => go("/vault/wallets/new")}>
          {tr("新建或导入钱包")}
        </button>
      </nav>
      <div className="edit-pane card card-pad">
        {creating ? (
          <NewWallet
            defaultProject={project || projects.find((p) => p.is_default)?.id || ""}
            onCreated={async (w) => {
              await load();
              go(`/vault/wallets/${w.id}`);
            }}
          />
        ) : current ? (
          <WalletDetail
            key={current.id}
            wallet={current}
            chains={chains}
            onSaved={(w) => setWallets((ws) => ws?.map((x) => (x.id === w.id ? w : x)) ?? null)}
          />
        ) : (
          <p className="muted">{tr("选择左侧的钱包，或新建一个。")}</p>
        )}
      </div>
    </div>
  );
}

function TeamSelect({ project, value, onChange }: { project: string; value: string; onChange: (id: string) => void }) {
  const [teams, setTeams] = useState<core.Team[]>([]);
  useEffect(() => {
    if (!project) return;
    listTeams(project)
      .then(setTeams)
      .catch(() => undefined);
  }, [project]);
  return (
    <select value={value} onChange={(e) => onChange(e.target.value)}>
      <option value="">{tr("不分配（项目金库，由主智能体调拨）")}</option>
      {teams.map((t) => (
        <option key={t.id} value={t.id}>
          {tr("团队「{name}」", { name: t.name })}
        </option>
      ))}
    </select>
  );
}

function NewWallet({ defaultProject, onCreated }: { defaultProject: string; onCreated: (w: core.Wallet) => void }) {
  const { projects } = useProject();
  const [form, setForm] = useState<vault.CreateWalletRequest>({ project_id: defaultProject, name: "", team_id: "", private_key: "" });
  const [importing, setImporting] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const set = (p: Partial<vault.CreateWalletRequest>) => setForm({ ...form, ...p });

  return (
    <form
      className="stack"
      onSubmit={async (e) => {
        e.preventDefault();
        setBusy(true);
        setError("");
        try {
          onCreated(await createWallet({ ...form, private_key: importing ? form.private_key : "" }));
        } catch (err) {
          setError((err as Error).message);
        } finally {
          setBusy(false);
        }
      }}
    >
      <h2>{tr("新建钱包")}</h2>
      <div className="seg-tabs seg-start" role="radiogroup" aria-label={tr("来源")}>
        <button type="button" role="radio" aria-checked={!importing} className={!importing ? "on" : ""} onClick={() => setImporting(false)}>
          {tr("生成新钱包")}
        </button>
        <button type="button" role="radio" aria-checked={importing} className={importing ? "on" : ""} onClick={() => setImporting(true)}>
          {tr("导入已有私钥")}
        </button>
      </div>
      <div className="row">
        <label>
          <span>{tr("名称")}</span>
          <input value={form.name} maxLength={40} onChange={(e) => set({ name: e.target.value })} placeholder={tr("例如 红队金库")} required />
        </label>
        <label>
          <span>{tr("项目（创建后不能修改）")}</span>
          <select value={form.project_id} onChange={(e) => set({ project_id: e.target.value, team_id: "" })}>
            {projects.map((p) => (
              <option key={p.id} value={p.id}>
                {p.name}
              </option>
            ))}
          </select>
        </label>
      </div>
      <label>
        <span>{tr("分配给")}</span>
        <TeamSelect project={form.project_id} value={form.team_id ?? ""} onChange={(team_id) => set({ team_id })} />
      </label>
      {importing && (
        <label>
          <span>{tr("私钥（64 位十六进制，可带 0x）")}</span>
          <input
            type="password"
            autoComplete="off"
            spellCheck={false}
            value={form.private_key}
            onChange={(e) => set({ private_key: e.target.value })}
            required
          />
        </label>
      )}
      <p className="muted small">
        {importing
          ? tr("私钥加密后保存在服务器上，页面和接口都不会再显示它，只有管理员输入密码后才能导出。导入后这把私钥也不要再在别处使用，以免两边同时动用同一笔钱。")
          : tr("在服务器上生成一把新私钥，加密保存。钱包地址在所有以太坊系的链上通用；要往里打钱时把地址发给对方即可。")}
      </p>
      {error && <p className="form-error">{error}</p>}
      <div className="actions">
        <button className="primary" type="submit" disabled={busy || !form.name.trim()}>
          {importing ? tr("导入") : tr("生成")}
        </button>
        <button type="button" className="link" onClick={() => go("/vault/wallets")}>
          {tr("取消")}
        </button>
      </div>
    </form>
  );
}

function WalletDetail({ wallet, chains, onSaved }: { wallet: core.Wallet; chains: core.Chain[]; onSaved: (w: core.Wallet) => void }) {
  const [draft, setDraft] = useState(wallet);
  const [busy, setBusy] = useState(false);
  const [msg, setMsg] = useState<{ ok: boolean; text: string } | null>(null);
  const dirty = JSON.stringify(draft) !== JSON.stringify(wallet);
  const set = (p: Partial<core.Wallet>) => setDraft({ ...draft, ...p });

  const save = async (w: core.Wallet, text: string) => {
    setBusy(true);
    setMsg(null);
    try {
      const saved = await updateWallet(w);
      setDraft(saved);
      onSaved(saved);
      setMsg({ ok: true, text });
    } catch (e) {
      setMsg({ ok: false, text: (e as Error).message });
    } finally {
      setBusy(false);
    }
  };
  const frozen = wallet.status === "frozen";

  return (
    <div className="stack wallet-detail">
      <div className="wallet-head">
        <h2>
          {wallet.name}
          {frozen && <span className="badge badge-warning wallet-badge">{tr("已冻结")}</span>}
        </h2>
        <div className="wallet-address">
          <span className="mono">{wallet.address}</span>
          <CopyButton text={wallet.address} label={tr("复制地址")} />
        </div>
        <p className="muted small">
          {wallet.source === "imported" ? tr("导入") : tr("生成")}{tr("于 {ago}", { ago: ago(wallet.created_at) })}
          {wallet.created_by === "commander" && tr("，由主智能体创建")}
        </p>
      </div>

      <Balances wallet={wallet} chains={chains} />

      <WalletTxs wallet={wallet} chains={chains} />

      <SendForm wallet={wallet} chains={chains} />

      <form
        className="stack"
        onSubmit={(e) => {
          e.preventDefault();
          save(draft, tr("已保存"));
        }}
      >
        <h3>{tr("设置")}</h3>
        <div className="row">
          <label>
            <span>{tr("名称")}</span>
            <input value={draft.name} maxLength={40} onChange={(e) => set({ name: e.target.value })} />
          </label>
          <label>
            <span>{tr("分配给")}</span>
            <TeamSelect project={wallet.project_id} value={draft.team_id} onChange={(team_id) => set({ team_id })} />
          </label>
        </div>
        <div className="row">
          <label>
            <span>{tr("单笔上限（美元）")}</span>
            <input type="number" min={0} step="0.01" value={draft.limit_tx_usd} onChange={(e) => set({ limit_tx_usd: Number(e.target.value) })} />
          </label>
          <label>
            <span>{tr("24 小时内累计上限（美元）")}</span>
            <input type="number" min={0} step="0.01" value={draft.limit_day_usd} onChange={(e) => set({ limit_day_usd: Number(e.target.value) })} />
          </label>
        </div>
        <p className="muted small">{tr("超过上限、转给新地址或转出 ETH 等原生币的申请，都会等你批准后才执行。")}</p>
        {msg && <p className={msg.ok ? "form-ok" : "form-error"}>{msg.text}</p>}
        <div className="actions">
          <button className="primary" type="submit" disabled={busy || !dirty}>
            {tr("保存")}
          </button>
          <button
            type="button"
            className={frozen ? "btn" : "danger"}
            disabled={busy}
            onClick={() =>
              (frozen || confirm(tr("冻结钱包「{name}」？冻结后任何人都不能从它转出，收款不受影响。", { name: wallet.name }))) &&
              save({ ...wallet, status: frozen ? "active" : "frozen" }, frozen ? tr("已解冻") : tr("已冻结"))
            }
          >
            {frozen ? tr("解冻") : tr("冻结")}
          </button>
        </div>
      </form>

      <ExportKey wallet={wallet} />
    </div>
  );
}

function Balances({ wallet, chains }: { wallet: core.Wallet; chains: core.Chain[] }) {
  const [rows, setRows] = useState<core.Balance[] | null>(null);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState("");
  const load = (fresh: boolean) => {
    setLoading(true);
    walletBalances(wallet.id, fresh)
      .then((b) => {
        setRows(b);
        setError("");
      })
      .catch((e: Error) => setError(e.message))
      .finally(() => setLoading(false));
  };
  useEffect(() => load(false), [wallet.id]);

  const chainOf = (id: string) => chains.find((c) => c.id === id);
  const total = (rows ?? []).reduce((s, b) => s + (b.usd ?? 0), 0);
  const nonzero = (rows ?? []).filter((b) => b.raw && b.raw !== "0");

  return (
    <section className="stack">
      <div className="vault-section-head">
        <h3>{tr("余额")}</h3>
        <span className="muted small">
          {rows && tr("稳定币合计 {usd}", { usd: usd(total) })}
          {nonzero.length === 0 && rows && tr("，各条链上都还没有钱")}
        </span>
        <button type="button" className="btn small" onClick={() => load(true)} disabled={loading}>
          {loading ? tr("读取中…") : tr("刷新")}
        </button>
      </div>
      {error && <p className="form-error">{error}</p>}
      {!rows ? (
        <p className="muted small">{tr("正在从各条链读取余额…")}</p>
      ) : (
        <div className="table-wrap">
          <table className="table compact-table balances">
            <thead>
              <tr>
                <th>{tr("链")}</th>
                <th>{tr("资产")}</th>
                <th className="num-col">{tr("余额")}</th>
                <th className="num-col">{tr("美元")}</th>
              </tr>
            </thead>
            <tbody>
              {rows.map((b, i) => {
                const c = chainOf(b.chain);
                const first = i === 0 || rows[i - 1].chain !== b.chain;
                const span = rows.filter((x) => x.chain === b.chain).length;
                return (
                  <tr key={`${b.chain}-${b.asset}`} className={`${b.raw && b.raw !== "0" ? "" : "zero"} ${first ? "chain-first" : ""}`}>
                    {first && (
                      <td rowSpan={span} className="chain-cell">
                        {c?.explorer_url ? (
                          <a href={`${c.explorer_url}/address/${wallet.address}`} target="_blank" rel="noreferrer" title={tr("在区块浏览器里查看")}>
                            {c.name}
                          </a>
                        ) : (
                          (c?.name ?? b.chain)
                        )}
                      </td>
                    )}
                    <td>{b.asset}</td>
                    <td className="num-col mono">{b.error ? <span className="form-error small" title={b.error}>{tr("读取失败")}</span> : b.amount}</td>
                    <td className="num-col">{b.usd !== undefined ? usd(b.usd) : b.testnet ? <span className="muted small">{tr("测试币")}</span> : ""}</td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        </div>
      )}
    </section>
  );
}

function ExportKey({ wallet }: { wallet: core.Wallet }) {
  const [open, setOpen] = useState(false);
  const [password, setPassword] = useState("");
  const [key, setKey] = useState("");
  const [error, setError] = useState("");
  if (!open)
    return (
      <div className="export-key">
        <button type="button" className="link small" onClick={() => setOpen(true)}>
          {tr("导出私钥…")}
        </button>
      </div>
    );
  return (
    <section className="stack export-key card-inset">
      <h3>{tr("导出私钥")}</h3>
      {key ? (
        <>
          <p className="notice small">
            {tr("任何拿到这把私钥的人都能转走钱包里的全部资产。只在需要把钱包搬到别的钱包软件时使用，不要截图、不要发到聊天里。")}
          </p>
          <div className="wallet-address">
            <span className="mono secret">{key}</span>
            <CopyButton text={key} label={tr("复制私钥")} />
          </div>
          <div className="actions">
            <button
              type="button"
              className="btn"
              onClick={() => {
                setKey("");
                setOpen(false);
              }}
            >
              {tr("隐藏")}
            </button>
          </div>
        </>
      ) : (
        <form
          className="stack"
          onSubmit={async (e) => {
            e.preventDefault();
            setError("");
            try {
              setKey((await exportWalletKey(wallet.id, password)).private_key);
              setPassword("");
            } catch (err) {
              setError((err as Error).message);
            }
          }}
        >
          <label>
            <span>{tr("输入你的登录密码")}</span>
            <input type="password" autoComplete="current-password" value={password} onChange={(e) => setPassword(e.target.value)} required />
          </label>
          {error && <p className="form-error">{error}</p>}
          <div className="actions">
            <button className="danger" type="submit" disabled={!password}>
              {tr("显示私钥")}
            </button>
            <button type="button" className="link" onClick={() => setOpen(false)}>
              {tr("取消")}
            </button>
          </div>
        </form>
      )}
    </section>
  );
}

// ---- transactions ----

const txStatus: Record<string, { label: string; badge: string }> = {
  pending_approval: { label: tr("待批准"), badge: "badge-warning" },
  approved: { label: tr("已批准，待发送"), badge: "badge-info" },
  submitted: { label: tr("已发送，待上链"), badge: "badge-info" },
  confirmed: { label: tr("已完成"), badge: "badge-success" },
  failed: { label: tr("失败"), badge: "badge-danger" },
  rejected: { label: tr("未批准"), badge: "" },
  expired: { label: tr("已过期"), badge: "" },
};

/** Who asked for a transfer, as people read it. */
function requester(t: core.WalletTx): string {
  const [kind, rest] = [t.requested_by.split(":")[0], t.requested_by.slice(t.requested_by.indexOf(":") + 1)];
  switch (kind) {
    case "run": {
      const [run, agent] = rest.split("/");
      return agent === "leader" ? tr("队长（执行 {slice}）", { slice: run.slice(-6) }) : tr("{agent}（执行 {slice}）", { agent, slice: run.slice(-6) });
    }
    case "conversation":
      return tr("主智能体");
    case "user":
      return t.decided_by ? tr("{decided_by}（网页）", { decided_by: t.decided_by }) : tr("网页");
    case "chain":
      return tr("链上收款");
  }
  return t.requested_by;
}

function RunLink({ t }: { t: core.WalletTx }) {
  if (t.requested_by.startsWith("run:")) {
    const run = t.requested_by.slice(4).split("/")[0];
    return <a href={`#/runs/${run}`}>{requester(t)}</a>;
  }
  if (t.requested_by.startsWith("conversation:")) return <a href={`#/chat/${t.requested_by.slice(13)}`}>{tr("主智能体")}</a>;
  return <>{requester(t)}</>;
}

function TxHash({ t, chains }: { t: core.WalletTx; chains: core.Chain[] }) {
  if (!t.tx_hash) return null;
  const c = chains.find((x) => x.id === t.chain);
  const label = `${t.tx_hash.slice(0, 10)}…`;
  return c?.explorer_url ? (
    <a className="mono" href={`${c.explorer_url}/tx/${t.tx_hash}`} target="_blank" rel="noreferrer">
      {label}
    </a>
  ) : (
    <span className="mono">{label}</span>
  );
}

function Amount({ t }: { t: core.WalletTx }) {
  return (
    <span className={`tx-amount ${t.direction === "in" ? "is-in" : "is-out"}`}>
      {t.direction === "in" ? "+" : "−"}
      {t.amount} {t.asset}
      {t.testnet && <span className="muted small">{tr("（测试币）")}</span>}
    </span>
  );
}

/** Names of the vault's wallets by lower-case address, for counterparties. */
function useWalletNames(): Record<string, string> {
  const [names, setNames] = useState<Record<string, string>>({});
  useEffect(() => {
    listWallets()
      .then((ws) => setNames(Object.fromEntries(ws.map((w) => [w.address.toLowerCase(), w.name]))))
      .catch(() => undefined);
  }, []);
  return names;
}

function TxTable({ txs, chains, showWallet }: { txs: core.WalletTx[]; chains: core.Chain[]; showWallet: boolean }) {
  const chainName = (id: string) => chains.find((c) => c.id === id)?.name ?? id;
  const walletNames = useWalletNames();
  return (
    <div className="table-wrap">
      <table className="table compact-table tx-table">
        <thead>
          <tr>
            <th>{tr("时间")}</th>
            {showWallet && <th>{tr("钱包")}</th>}
            <th>{tr("金额")}</th>
            <th>{tr("对方")}</th>
            <th>{tr("状态")}</th>
            <th>{tr("发起 / 用途")}</th>
            <th>{tr("交易")}</th>
          </tr>
        </thead>
        <tbody>
          {txs.map((t) => (
            <tr key={t.id}>
              <td className="nowrap" title={new Date(t.created_at).toLocaleString()}>
                {ago(t.created_at)}
              </td>
              {showWallet && (
                <td>
                  <a href={`#/vault/wallets/${t.wallet_id}`}>{t.wallet_name}</a>
                  {t.team_name && <div className="muted small">{t.team_name}</div>}
                </td>
              )}
              <td className="nowrap">
                <Amount t={t} />
                <div className="muted small">{chainName(t.chain)}</div>
              </td>
              <td className="small" title={t.counterparty}>
                {walletNames[t.counterparty.toLowerCase()] ? (
                  <span>{tr("钱包「{p}」", { p: walletNames[t.counterparty.toLowerCase()] })}</span>
                ) : t.counterparty === "0x0000000000000000000000000000000000000000" ? (
                  <span className="muted">{tr("新发行（mint）")}</span>
                ) : (
                  <span className="mono">{t.counterparty ? short(t.counterparty) : ""}</span>
                )}
              </td>
              <td>
                <span className={`badge ${txStatus[t.status]?.badge ?? ""}`}>{txStatus[t.status]?.label ?? t.status}</span>
                {t.note && <div className="muted small tx-note">{t.note}</div>}
              </td>
              <td className="small">
                <RunLink t={t} />
                {t.reason && <div className="muted">{t.reason}</div>}
              </td>
              <td className="small">
                <TxHash t={t} chains={chains} />
              </td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}

function WalletTxs({ wallet, chains }: { wallet: core.Wallet; chains: core.Chain[] }) {
  const [txs, setTxs] = useState<core.WalletTx[] | null>(null);
  useEffect(() => {
    const load = () =>
      listWalletTxs({ wallet: wallet.id, limit: 20 })
        .then(setTxs)
        .catch(() => undefined);
    load();
    const t = window.setInterval(load, 10000);
    return () => window.clearInterval(t);
  }, [wallet.id]);
  return (
    <section className="stack">
      <div className="vault-section-head">
        <h3>{tr("最近收支")}</h3>
        <a className="small" href="#/vault/txs">
          {tr("全部流水")}
        </a>
      </div>
      {!txs ? <p className="muted small">{tr("加载中…")}</p> : txs.length === 0 ? <p className="muted small">{tr("还没有收支记录。")}</p> : <TxTable txs={txs} chains={chains} showWallet={false} />}
    </section>
  );
}

function SendForm({ wallet, chains }: { wallet: core.Wallet; chains: core.Chain[] }) {
  const enabled = chains.filter((c) => c.enabled);
  const [open, setOpen] = useState(false);
  const [form, setForm] = useState<vault.WalletTransferRequest>({ chain: enabled[0]?.id ?? "", asset: "", amount: "", to: "", reason: "" });
  const [busy, setBusy] = useState(false);
  const [msg, setMsg] = useState<{ ok: boolean; text: string } | null>(null);
  const chain = enabled.find((c) => c.id === form.chain);
  const assets = chain ? [chain.native_symbol, ...chain.assets.map((a) => a.symbol)] : [];
  const set = (p: Partial<vault.WalletTransferRequest>) => setForm({ ...form, ...p });
  if (!open)
    return (
      <div className="export-key">
        <button type="button" className="link small" onClick={() => setOpen(true)} disabled={wallet.status === "frozen"}>
          {tr("从这个钱包转账…")}
        </button>
      </div>
    );
  return (
    <form
      className="stack export-key card-inset"
      onSubmit={async (e) => {
        e.preventDefault();
        if (!confirm(tr("从「{name}」转出 {amount} {p} 到 {to}？链上转账无法撤回。", { name: wallet.name, amount: form.amount, p: form.asset || assets[1] || assets[0], to: form.to }))) return;
        setBusy(true);
        setMsg(null);
        try {
          const t = await walletTransfer(wallet.id, { ...form, asset: form.asset || assets[1] || assets[0] });
          setMsg({ ok: true, text: tr("已提交（{p}），结果见上面的最近收支。", { p: txStatus[t.status]?.label ?? t.status }) });
          setForm({ ...form, amount: "", to: "", reason: "" });
        } catch (err) {
          setMsg({ ok: false, text: (err as Error).message });
        } finally {
          setBusy(false);
        }
      }}
    >
      <h3>{tr("转账")}</h3>
      <div className="row">
        <label>
          <span>{tr("链")}</span>
          <select value={form.chain} onChange={(e) => set({ chain: e.target.value, asset: "" })}>
            {enabled.map((c) => (
              <option key={c.id} value={c.id}>
                {c.name}
              </option>
            ))}
          </select>
        </label>
        <label>
          <span>{tr("资产")}</span>
          <select value={form.asset || assets[1] || assets[0]} onChange={(e) => set({ asset: e.target.value })}>
            {assets.map((a) => (
              <option key={a}>{a}</option>
            ))}
          </select>
        </label>
        <label>
          <span>{tr("金额")}</span>
          <input inputMode="decimal" value={form.amount} onChange={(e) => set({ amount: e.target.value.trim() })} placeholder={tr("例如 2.5")} required />
        </label>
      </div>
      <label>
        <span>{tr("收款地址")}</span>
        <input className="mono" value={form.to} onChange={(e) => set({ to: e.target.value.trim() })} placeholder="0x…" spellCheck={false} required />
      </label>
      <label>
        <span>{tr("用途（可选）")}</span>
        <input value={form.reason} onChange={(e) => set({ reason: e.target.value })} />
      </label>
      <p className="muted small">{tr("你在这里发起的转账算作你本人批准，不受上限限制，会直接签名发送；收款地址会记为已知地址。请仔细核对地址：链上转账无法撤回。")}</p>
      {msg && <p className={msg.ok ? "form-ok" : "form-error"}>{msg.text}</p>}
      <div className="actions">
        <button className="danger" type="submit" disabled={busy || !form.amount || !form.to}>
          {busy ? tr("提交中…") : tr("转账")}
        </button>
        <button type="button" className="link" onClick={() => setOpen(false)}>
          {tr("收起")}
        </button>
      </div>
    </form>
  );
}

function Pending({ onChanged }: { onChanged?: () => void }) {
  const { current: project } = useProject();
  const [txs, setTxs] = useState<core.WalletTx[] | null>(null);
  const [chains, setChains] = useState<core.Chain[]>([]);
  const [notes, setNotes] = useState<Record<string, string>>({});
  const [busy, setBusy] = useState("");
  const [error, setError] = useState("");
  const load = () =>
    listWalletTxs({ project, status: "pending_approval" })
      .then(setTxs)
      .catch((e: Error) => setError(e.message));
  useEffect(() => {
    load();
    getVaultSettings()
      .then((v) => setChains(v.chains))
      .catch(() => undefined);
    const t = window.setInterval(load, 10000);
    return () => window.clearInterval(t);
  }, [project]);

  const decide = async (t: core.WalletTx, approve: boolean) => {
    if (approve && !confirm(tr("批准从「{wallet_name}」转出 {amount} {asset} 到 {counterparty}？批准后平台立即签名发送，无法撤回。", { wallet_name: t.wallet_name, amount: t.amount, asset: t.asset, counterparty: t.counterparty }))) return;
    setBusy(t.id);
    setError("");
    try {
      await (approve ? approveWalletTx : rejectWalletTx)(t.id, notes[t.id] ?? "");
      await load();
      onChanged?.();
    } catch (e) {
      setError((e as Error).message);
    } finally {
      setBusy("");
    }
  };

  if (!txs) return error ? <p className="form-error">{error}</p> : <p className="muted">{tr("加载中…")}</p>;
  const chainName = (id: string) => chains.find((c) => c.id === id)?.name ?? id;
  return (
    <div className="stack">
      {error && <p className="form-error">{error}</p>}
      {txs.length === 0 && <p className="empty card card-pad">{tr("没有等待批准的转账。")}</p>}
      {txs.map((t) => (
        <article key={t.id} className="card card-pad approval-card">
          <div className="approval-top">
            <Amount t={t} />
            <span className="muted small">
              {tr("{chainName} · 从钱包", { chainName: chainName(t.chain) })} <a href={`#/vault/wallets/${t.wallet_id}`}>{t.wallet_name}</a>
              {t.team_name && tr("（团队「{team_name}」）", { team_name: t.team_name })} · {ago(t.created_at)}
            </span>
          </div>
          <dl className="approval-facts">
            <dt>{tr("收款地址")}</dt>
            <dd className="mono">
              {t.counterparty}
              {chains.find((c) => c.id === t.chain)?.explorer_url && (
                <a className="small" href={`${chains.find((c) => c.id === t.chain)!.explorer_url}/address/${t.counterparty}`} target="_blank" rel="noreferrer">
                  {tr("{p} 在浏览器里查看", { p: " " })}
                </a>
              )}
            </dd>
            <dt>{tr("发起")}</dt>
            <dd>
              <RunLink t={t} />
            </dd>
            <dt>{tr("用途")}</dt>
            <dd>{t.reason || <span className="muted">{tr("（没有说明）")}</span>}</dd>
            <dt>{tr("需要批准的原因")}</dt>
            <dd className="warn-text">{t.note}</dd>
          </dl>
          <div className="row">
            <input
              className="grow"
              placeholder={tr("备注（可选，会记在流水里）")}
              value={notes[t.id] ?? ""}
              onChange={(e) => setNotes({ ...notes, [t.id]: e.target.value })}
            />
          </div>
          <div className="actions">
            <button className="primary" disabled={busy === t.id} onClick={() => decide(t, true)}>
              {tr("批准并发送")}
            </button>
            <button className="btn" disabled={busy === t.id} onClick={() => decide(t, false)}>
              {tr("不批准")}
            </button>
          </div>
        </article>
      ))}
    </div>
  );
}

function AllTxs() {
  const { current: project } = useProject();
  const [txs, setTxs] = useState<core.WalletTx[] | null>(null);
  const [chains, setChains] = useState<core.Chain[]>([]);
  const [status, setStatus] = useState("");
  useEffect(() => {
    const load = () =>
      listWalletTxs({ project, status, limit: 200 })
        .then(setTxs)
        .catch(() => undefined);
    load();
    const t = window.setInterval(load, 15000);
    return () => window.clearInterval(t);
  }, [project, status]);
  useEffect(() => {
    getVaultSettings()
      .then((v) => setChains(v.chains))
      .catch(() => undefined);
  }, []);
  return (
    <div className="stack">
      <div className="seg-tabs seg-start" role="tablist" aria-label={tr("状态")}>
        {[
          ["", tr("全部")],
          ["confirmed", tr("已完成")],
          ["pending_approval", tr("待批准")],
          ["failed", tr("失败")],
        ].map(([id, label]) => (
          <button key={id} role="tab" aria-selected={status === id} className={status === id ? "on" : ""} onClick={() => setStatus(id)}>
            {label}
          </button>
        ))}
      </div>
      {!txs ? <p className="muted">{tr("加载中…")}</p> : txs.length === 0 ? <p className="empty card card-pad">{tr("没有记录。")}</p> : <div className="card"><TxTable txs={txs} chains={chains} showWallet /></div>}
    </div>
  );
}

// ---- chains ----

const blankChain = (): core.Chain => ({
  id: "",
  name: "",
  chain_id: 0,
  rpc_url: "",
  explorer_url: "",
  native_symbol: "ETH",
  testnet: false,
  enabled: true,
  assets: [],
});

function Chains() {
  const [saved, setSaved] = useState<core.Chain[] | null>(null);
  const [presets, setPresets] = useState<core.Chain[]>([]);
  const [draft, setDraft] = useState<core.Chain[]>([]);
  const [busy, setBusy] = useState(false);
  const [msg, setMsg] = useState<{ ok: boolean; text: string } | null>(null);
  const [tests, setTests] = useState<Record<number, vault.ChainTestResult | "busy">>({});

  useEffect(() => {
    getVaultSettings()
      .then((v) => {
        setSaved(v.chains);
        setDraft(v.chains);
        setPresets(v.presets);
      })
      .catch((e: Error) => setMsg({ ok: false, text: e.message }));
  }, []);
  if (!saved) return msg ? <p className="form-error">{msg.text}</p> : <p className="muted">{tr("加载中…")}</p>;

  const dirty = JSON.stringify(draft) !== JSON.stringify(saved);
  const setChain = (i: number, p: Partial<core.Chain>) => setDraft(draft.map((c, j) => (j === i ? { ...c, ...p } : c)));
  const setAsset = (i: number, k: number, p: Partial<core.ChainAsset>) =>
    setChain(i, { assets: draft[i].assets.map((a, j) => (j === k ? { ...a, ...p } : a)) });
  const missing = presets.filter((p) => !draft.some((c) => c.id === p.id));

  return (
    <form
      className="stack"
      onSubmit={async (e) => {
        e.preventDefault();
        setBusy(true);
        setMsg(null);
        try {
          const cs = await putVaultChains(draft);
          setSaved(cs);
          setDraft(cs);
          setMsg({ ok: true, text: tr("已保存") });
        } catch (err) {
          setMsg({ ok: false, text: (err as Error).message });
        } finally {
          setBusy(false);
        }
      }}
    >
      {draft.map((c, i) => {
        const t = tests[i];
        return (
          <fieldset key={i} className={`card card-pad chain-card ${c.enabled ? "" : "is-off"}`}>
            <div className="chain-head">
              <input className="chain-name" value={c.name} onChange={(e) => setChain(i, { name: e.target.value })} placeholder={tr("名称")} aria-label={tr("名称")} />
              {c.testnet && <span className="badge">{tr("测试网")}</span>}
              <label className="check">
                <input type="checkbox" checked={c.enabled} onChange={(e) => setChain(i, { enabled: e.target.checked })} />
                <span>{tr("启用")}</span>
              </label>
              <button
                type="button"
                className="icon-btn"
                title={tr("删除这条链")}
                aria-label={tr("删除这条链")}
                onClick={() => confirm(tr("删除链「{p}」？钱包不受影响，只是不再在这条链上读余额和转账。", { p: c.name || c.id })) && setDraft(draft.filter((_, j) => j !== i))}
              >
                <Icon name="trash" size={15} />
              </button>
            </div>
            <div className="row">
              <label>
                <span>ID</span>
                <input value={c.id} onChange={(e) => setChain(i, { id: e.target.value.toLowerCase() })} spellCheck={false} placeholder={tr("例如 base")} />
              </label>
              <label>
                <span>Chain ID</span>
                <input type="number" min={1} value={c.chain_id || ""} onChange={(e) => setChain(i, { chain_id: Number(e.target.value) })} />
              </label>
              <label>
                <span>{tr("原生币")}</span>
                <input value={c.native_symbol} onChange={(e) => setChain(i, { native_symbol: e.target.value })} spellCheck={false} />
              </label>
              <label className="check chain-testnet">
                <input type="checkbox" checked={c.testnet} onChange={(e) => setChain(i, { testnet: e.target.checked })} />
                <span>{tr("测试网（余额不计入美元）")}</span>
              </label>
            </div>
            <div className="row">
              <label className="grow">
                <span>{tr("RPC 地址")}</span>
                <input value={c.rpc_url} onChange={(e) => setChain(i, { rpc_url: e.target.value })} spellCheck={false} />
              </label>
              <label className="grow">
                <span>{tr("区块浏览器")}</span>
                <input value={c.explorer_url} onChange={(e) => setChain(i, { explorer_url: e.target.value })} spellCheck={false} />
              </label>
            </div>
            <div className="table-wrap">
              <table className="table compact-table assets">
                <thead>
                  <tr>
                    <th>{tr("代币")}</th>
                    <th>{tr("合约地址")}</th>
                    <th>{tr("小数位")}</th>
                    <th>{tr("稳定币")}</th>
                    <th />
                  </tr>
                </thead>
                <tbody>
                  {c.assets.map((a, k) => (
                    <tr key={k}>
                      <td>
                        <input value={a.symbol} onChange={(e) => setAsset(i, k, { symbol: e.target.value })} aria-label={tr("代币符号")} />
                      </td>
                      <td>
                        <input className="mono" value={a.contract} onChange={(e) => setAsset(i, k, { contract: e.target.value })} spellCheck={false} aria-label={tr("合约地址")} />
                      </td>
                      <td className="dec">
                        <input type="number" min={0} max={36} value={a.decimals} onChange={(e) => setAsset(i, k, { decimals: Number(e.target.value) })} aria-label={tr("小数位")} />
                      </td>
                      <td>
                        <input type="checkbox" checked={a.stable} onChange={(e) => setAsset(i, k, { stable: e.target.checked })} aria-label={tr("1 个等于 1 美元")} title={tr("1 个等于 1 美元")} />
                      </td>
                      <td>
                        <button type="button" className="icon-btn" aria-label={tr("删除代币")} onClick={() => setChain(i, { assets: c.assets.filter((_, j) => j !== k) })}>
                          <Icon name="close" size={14} />
                        </button>
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
            <div className="actions">
              <button type="button" className="btn small" onClick={() => setChain(i, { assets: [...c.assets, { symbol: "", contract: "", decimals: 6, stable: true }] })}>
                {tr("添加代币")}
              </button>
              <button
                type="button"
                className="btn small"
                disabled={t === "busy"}
                onClick={async () => {
                  setTests({ ...tests, [i]: "busy" });
                  const r = await testVaultChain(c).catch((e: Error) => ({ ok: false, block: 0, error: e.message }));
                  setTests((ts) => ({ ...ts, [i]: r }));
                }}
              >
                {t === "busy" ? tr("连接中…") : tr("测试连接")}
              </button>
              {t && t !== "busy" && (
                <span className={t.ok ? "form-ok small" : "form-error small"}>{t.ok ? tr("连接正常，当前区块 {toLocaleString}", { toLocaleString: t.block.toLocaleString() }) : t.error}</span>
              )}
            </div>
          </fieldset>
        );
      })}
      <div className="actions">
        <button type="button" className="btn" onClick={() => setDraft([...draft, blankChain()])}>
          <Icon name="plus" size={15} /> {tr("添加链")}
        </button>
        {missing.length > 0 && (
          <button type="button" className="btn" onClick={() => setDraft([...draft, ...missing])}>
            {tr("恢复预设的链（")}{missing.map((m) => m.name).join(tr("、"))}{tr("）")}
          </button>
        )}
      </div>
      <p className="muted small">
        {tr("预设的代币只收录 Circle 官方发行的 USDC 和 Tether 官方发行的 USDT，合约地址都在链上核对过。自己添加代币时请从发行方官网核对合约地址：同名的山寨代币很多。")}
      </p>
      {msg && <p className={msg.ok ? "form-ok" : "form-error"}>{msg.text}</p>}
      <div className="actions sticky-actions">
        <button className="primary" type="submit" disabled={busy || !dirty}>
          {tr("保存")}
        </button>
        {dirty && (
          <button type="button" className="link" onClick={() => setDraft(saved)}>
            {tr("撤销修改")}
          </button>
        )}
      </div>
    </form>
  );
}

// ---- rules ----

function Rules() {
  const [saved, setSaved] = useState<core.VaultRules | null>(null);
  const [draft, setDraft] = useState<core.VaultRules | null>(null);
  const [msg, setMsg] = useState<{ ok: boolean; text: string } | null>(null);
  const [busy, setBusy] = useState(false);
  useEffect(() => {
    getVaultSettings()
      .then((v) => {
        setSaved(v.rules);
        setDraft(v.rules);
      })
      .catch((e: Error) => setMsg({ ok: false, text: e.message }));
  }, []);
  if (!draft || !saved) return msg ? <p className="form-error">{msg.text}</p> : <p className="muted">{tr("加载中…")}</p>;
  const set = (p: Partial<core.VaultRules>) => setDraft({ ...draft, ...p });

  return (
    <form
      className="card card-pad stack rules-form"
      onSubmit={async (e) => {
        e.preventDefault();
        setBusy(true);
        setMsg(null);
        try {
          const r = await putVaultRules(draft);
          setSaved(r);
          setDraft(r);
          setMsg({ ok: true, text: tr("已保存") });
        } catch (err) {
          setMsg({ ok: false, text: (err as Error).message });
        } finally {
          setBusy(false);
        }
      }}
    >
      <label className="check">
        <input type="checkbox" checked={draft.allow_outgoing} onChange={(e) => set({ allow_outgoing: e.target.checked })} />
        <span>{tr("允许转出")}</span>
      </label>
      <p className="muted small field-note">{tr("关闭后所有钱包都只能收款，任何转账申请都会被拒绝，等你批准也不行。紧急情况下用它一键停住所有出账。")}</p>
      <div className="row">
        <label>
          <span>{tr("新钱包默认单笔上限（美元）")}</span>
          <input type="number" min={0} step="0.01" value={draft.default_limit_tx_usd} onChange={(e) => set({ default_limit_tx_usd: Number(e.target.value) })} />
        </label>
        <label>
          <span>{tr("新钱包默认 24 小时累计上限（美元）")}</span>
          <input type="number" min={0} step="0.01" value={draft.default_limit_day_usd} onChange={(e) => set({ default_limit_day_usd: Number(e.target.value) })} />
        </label>
      </div>
      <div className="row">
        <label>
          <span>{tr("等待批准的申请多久后过期（小时）")}</span>
          <input type="number" min={1} max={720} value={draft.approval_ttl_hours} onChange={(e) => set({ approval_ttl_hours: Number(e.target.value) })} />
        </label>
        <label>
          <span>{tr("多久检查一次收款（秒）")}</span>
          <input type="number" min={15} max={3600} value={draft.scan_seconds} onChange={(e) => set({ scan_seconds: Number(e.target.value) })} />
        </label>
      </div>
      <div className="notice small">
        <strong>{tr("这几种转账总是等你批准：")}</strong>{tr("收款方是第一次出现的地址；超过钱包的单笔或 24 小时上限；转出 ETH、POL 等原生币（无法换算成美元）。 其余在上限内、转给已知地址的稳定币转账直接执行。主智能体也一样要遵守这些规则。")}
      </div>
      {msg && <p className={msg.ok ? "form-ok" : "form-error"}>{msg.text}</p>}
      <div className="actions">
        <button className="primary" type="submit" disabled={busy || JSON.stringify(draft) === JSON.stringify(saved)}>
          {tr("保存")}
        </button>
      </div>
    </form>
  );
}
