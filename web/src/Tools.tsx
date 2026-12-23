import { useEffect, useRef, useState } from "react";
import { createSearchBackend, deleteSearchBackend, getRemote, getTools, getToolStats, listProjectTools, removeProjectTool, saveToolSettings, testSearchBackend, updateSearchBackend } from "./api";
import type * as api from "./gen/api";
import type * as core from "./gen/core";
import { Plugins } from "./Plugins";
import { RemoteComputers } from "./Remote";
import { PageHeader } from "./ui";
import { humanSize } from "./Composer";
import { ago } from "./format";
import { useProject } from "./project";
import { tr } from "./i18n";

const kinds: { id: core.SearchBackendKind; label: string; help: string; key: "none" | "required" | "optional" }[] = [
  { id: "searxng", label: "SearXNG", help: tr("自建的元搜索引擎，平台自带一个，不需要 Key。"), key: "none" },
  { id: "tavily", label: "Tavily", help: tr("为 AI 智能体设计的搜索 API，需要 API Key。"), key: "required" },
  { id: "brave", label: "Brave Search", help: tr("Brave 的网页搜索 API，需要 API Key。"), key: "required" },
  { id: "serper", label: tr("Serper（Google 搜索结果）"), help: tr("通过 serper.dev 获取 Google 搜索结果，需要 API Key。"), key: "required" },
  { id: "custom", label: tr("自定义 HTTP 接口"), help: tr("任何返回 JSON 的搜索接口：填写请求方式和结果字段的位置。"), key: "optional" },
];
const kindOf = (k: string) => kinds.find((x) => x.id === k) ?? kinds[kinds.length - 1];

// groupLabel names each group, in the order the catalog shows them.
const groupLabel: Record<string, string> = {
  research: tr("所有执行任务的智能体、主智能体"),
  agent: tr("所有执行任务的智能体"),
  all: tr("所有智能体"),
  computer: tr("队员、单独执行任务的智能体"),
  remote: tr("被授权团队的队员和队长"),
  member: tr("团队成员"),
  leader: tr("队长"),
  mission: tr("多团队任务的参与者"),
  commander: tr("主智能体"),
  vault: tr("有钱包的团队的队长和队员"),
  "vault-leader": tr("有钱包的团队的队长；主智能体也有同名工具"),
};
const groupOrder = Object.keys(groupLabel);

// byGroup keeps each group together, groups in groupLabel's order (others
// last), tools in the server's order within one.
function byGroup<T extends { group: string }>(tools: T[]): T[] {
  const rank = (g: string) => {
    const i = groupOrder.indexOf(g);
    return i < 0 ? groupOrder.length : i;
  };
  return tools.map((t, i) => ({ t, i })).sort((a, b) => rank(a.t.group) - rank(b.t.group) || a.i - b.i).map((x) => x.t);
}

const defaultURL: Record<string, string> = {
  searxng: "http://searxng:8080",
  tavily: "https://api.tavily.com",
  brave: "https://api.search.brave.com",
  serper: "https://google.serper.dev",
  custom: "https://api.example.com/search?q={query}&limit={max_results}",
};

function blankBackend(): core.SearchBackend {
  return {
    id: "",
    name: "",
    kind: "tavily",
    base_url: "",
    method: "GET",
    body_template: "",
    headers: {},
    results_path: "",
    title_field: "title",
    url_field: "url",
    snippet_field: "",
    date_field: "",
    price_per_call: 0,
    has_key: false,
    key_hint: "",
  };
}

type SettingsDraft = core.ToolSettings & { allowedText: string; blockedText: string; termsText: string };
const toDraft = (s: core.ToolSettings): SettingsDraft => ({
  ...s,
  allowedText: s.allowed_domains.join("\n"),
  blockedText: s.blocked_domains.join("\n"),
  termsText: (s.blocked_search_terms ?? []).join("\n"),
});
const lines = (t: string) => t.split(/[\n,，\s]+/).map((x) => x.trim()).filter(Boolean);

export type ToolTab = "settings" | "sandbox" | "remote" | "plugins" | "backends" | "usage" | "catalog";

// The tools pages, shown as a sub-menu under 工具 in the sidebar.
export const toolTabs: { id: ToolTab; label: string; description: string }[] = [
  {
    id: "settings",
    label: tr("联网工具"),
    description: tr("web_search 和 web_fetch 的开关、参数与访问限制。修改只影响之后开始的任务：每次任务都会记录开始时的工具配置，方便对比和复现。"),
  },
  {
    id: "sandbox",
    label: tr("沙箱"),
    description: tr("每个队员、队长、单独执行任务的智能体和主智能体都有一台自己的电脑（隔离的容器，不能联网），团队共享一个 NAS。其他团队交付的文件只有队长和主智能体能看。修改只影响之后开始的任务。"),
  },
  {
    id: "remote",
    label: tr("远程电脑"),
    description: tr("通过 SSH 接入有特殊环境的机器。在主智能体对话里授权某个团队后，这个团队的队员可以直接在上面执行命令。"),
  },
  {
    id: "plugins",
    label: tr("插件"),
    description: tr("接入外部 MCP 服务（例如 CTFd 比赛平台），给被授权的团队增加工具。每个工具可以设成自动执行、每次要人批准或不提供。"),
  },
  { id: "backends", label: tr("搜索后端"), description: tr("web_search 实际调用的搜索服务。API Key 加密保存，任何页面和接口都不会再显示它的明文。") },
  { id: "usage", label: tr("用量"), description: tr("工具调用次数、失败率和平均耗时。失败率高的搜索后端可能不稳定或额度用完了。") },
  { id: "catalog", label: tr("工具目录"), description: tr("智能体能用到的全部工具。联网工具可以开关；协作工具是团队和主智能体运作的一部分，按角色固定提供。") },
];

export function Tools({ tab }: { tab: ToolTab }) {
  const [data, setData] = useState<api.ToolsOverview | null>(null);
  const [error, setError] = useState("");
  const info = toolTabs.find((t) => t.id === tab) ?? toolTabs[0];
  // 访问过的标签页保持挂载（只隐藏），切回来时没保存的输入还在；没访问过的仍按需加载。
  const seen = useRef<Set<ToolTab>>(new Set([tab]));
  seen.current.add(tab);

  const load = async () => {
    const d = await getTools();
    setData(d);
    return d;
  };
  useEffect(() => {
    load().catch((e: Error) => setError(e.message));
  }, []);

  return (
    <section className="page tools-page">
      <PageHeader title={info.label} description={info.description} crumbs={[{ label: tr("工具") }, { label: info.label }]} />
      {error && (
        <p className="form-error" role="alert">
          {error}
        </p>
      )}
      {data && (
        <>
          {seen.current.has("settings") && (
            <div style={{ display: tab === "settings" ? undefined : "none" }}>
              <ResearchSettings data={data} onSaved={setData} />
            </div>
          )}
          {seen.current.has("sandbox") && (
            <div style={{ display: tab === "sandbox" ? undefined : "none" }}>
              <SandboxSettings data={data} onSaved={setData} />
            </div>
          )}
          {seen.current.has("remote") && (
            <div style={{ display: tab === "remote" ? undefined : "none" }}>
              <RemoteComputers />
            </div>
          )}
          {seen.current.has("plugins") && (
            <div style={{ display: tab === "plugins" ? undefined : "none" }}>
              <Plugins />
            </div>
          )}
          {seen.current.has("backends") && (
            <div style={{ display: tab === "backends" ? undefined : "none" }}>
              <Backends data={data} reload={load} />
            </div>
          )}
          {seen.current.has("usage") && (
            <div style={{ display: tab === "usage" ? undefined : "none" }}>
              <Stats backends={data.backends} />
            </div>
          )}
          {seen.current.has("catalog") && (
            <div style={{ display: tab === "catalog" ? undefined : "none" }}>
              <Catalog data={data} />
            </div>
          )}
        </>
      )}
    </section>
  );
}

// ---- research tool settings ----

function ResearchSettings({ data, onSaved }: { data: api.ToolsOverview; onSaved: (d: api.ToolsOverview) => void }) {
  const [draft, setDraft] = useState<SettingsDraft>(() => toDraft(data.settings));
  const [msg, setMsg] = useState<{ ok: boolean; text: string } | null>(null);
  const savedKey = JSON.stringify(data.settings);
  // Reset only when the saved settings change, not on every reload.
  // eslint-disable-next-line react-hooks/exhaustive-deps
  useEffect(() => setDraft(toDraft(data.settings)), [savedKey]);

  const settingsOf = (d: SettingsDraft): core.ToolSettings => {
    const { allowedText, blockedText, termsText, ...rest } = d;
    return { ...rest, allowed_domains: lines(allowedText), blocked_domains: lines(blockedText), blocked_search_terms: lines(termsText) };
  };
  const dirty = JSON.stringify(settingsOf(draft)) !== JSON.stringify(data.settings);
  const set = (p: Partial<SettingsDraft>) => {
    setDraft({ ...draft, ...p });
    setMsg(null);
  };

  const save = async (e: React.FormEvent) => {
    e.preventDefault();
    setMsg(null);
    try {
      const d = await saveToolSettings(settingsOf(draft));
      onSaved(d);
      setMsg({ ok: true, text: tr("已保存，之后开始的任务会使用新配置。") });
    } catch (err) {
      setMsg({ ok: false, text: (err as Error).message });
    }
  };

  const backend = data.backends.find((b) => b.id === draft.search_backend);
  const missingKey = backend && kindOf(backend.kind).key === "required" && !backend.has_key;

  return (
    <form className="card card-pad stack tool-settings" onSubmit={save}>
      <div className="tool-row">
        <label className="check">
          <input type="checkbox" checked={draft.search_enabled} onChange={(e) => set({ search_enabled: e.target.checked })} />
          <span>
            <code>web_search</code> {tr("搜索网页")}
          </span>
        </label>
        <div className="row">
          <label>
            <span>{tr("使用的搜索后端")}</span>
            <select value={draft.search_backend} onChange={(e) => set({ search_backend: e.target.value })} disabled={!draft.search_enabled}>
              {!backend && <option value="">{tr("请选择")}</option>}
              {data.backends.map((b) => (
                <option key={b.id} value={b.id}>
                  {b.name}
                </option>
              ))}
            </select>
          </label>
          <label>
            <span>{tr("每次搜索最多返回几条结果")}</span>
            <input
              type="number"
              min={1}
              max={20}
              value={draft.search_max_results}
              onChange={(e) => set({ search_max_results: Number(e.target.value) })}
              disabled={!draft.search_enabled}
            />
          </label>
        </div>
        {draft.search_enabled && missingKey && <p className="form-error small">
            {tr("这个搜索后端还没有设置 API Key，任务会无法开始。请到")}<a href="#/tools/backends">{tr("搜索后端")}</a>{tr("设置。")}
          </p>}
      </div>

      <div className="tool-row">
        <label className="check">
          <input type="checkbox" checked={draft.fetch_enabled} onChange={(e) => set({ fetch_enabled: e.target.checked })} />
          <span>
            <code>web_fetch</code> {tr("读取网页")}
          </span>
        </label>
        <div className="row">
          <label>
            <span>{tr("返回给模型的正文最多多少字")}</span>
            <input
              type="number"
              min={1000}
              max={100000}
              step={1000}
              value={draft.fetch_max_chars}
              onChange={(e) => set({ fetch_max_chars: Number(e.target.value) })}
              disabled={!draft.fetch_enabled}
            />
          </label>
          <p className="muted small field-note">{tr("超出部分会截断。完整正文仍然保存在来源里，报告可以引用。")}</p>
        </div>
      </div>
      {!draft.search_enabled && !draft.fetch_enabled && (
        <p className="notice small">{tr("两个联网工具都关闭后，智能体无法上网查资料，只能依靠模型自身的知识回答。")}</p>
      )}

      <h3>{tr("限制")}</h3>
      <div className="row">
        <label>
          <span>{tr("每个团队每次任务最多调用几次（搜索 + 读取，所有成员合计，0 表示不限）")}</span>
          <input type="number" min={0} max={2000} value={draft.max_calls_per_run} onChange={(e) => set({ max_calls_per_run: Number(e.target.value) })} />
        </label>
        <p className="muted small field-note">{tr("用完后工具会告诉智能体停止搜索、用已有信息完成任务。用来控制成本，也可以作为实验条件。")}</p>
      </div>
      <div className="row">
        <label>
          <span>{tr("只允许这些网站（每行一个域名，留空表示不限）")}</span>
          <textarea rows={4} value={draft.allowedText} onChange={(e) => set({ allowedText: e.target.value })} placeholder={tr("例如\nwikipedia.org\ngov.cn")} spellCheck={false} />
        </label>
        <label>
          <span>{tr("禁止这些网站（每行一个域名，或域名加路径）")}</span>
          <textarea rows={4} value={draft.blockedText} onChange={(e) => set({ blockedText: e.target.value })} placeholder={tr("例如\nexample.com\ngithub.com/某个组织")} spellCheck={false} />
        </label>
      </div>
      <p className="muted small">{tr("域名包含它的子域名，例如 gov.cn 也包括 www.gov.cn。带路径的只屏蔽那一部分，例如 github.com/某个组织 只屏蔽这个组织的仓库，GitHub 上别的仓库照常能看。不符合规则的搜索结果会被去掉，读取和下载这些网页会被拒绝。")}</p>
      <div className="row">
        <label>
          <span>{tr("禁止包含这些词的搜索（每行一个，不分大小写）")}</span>
          <textarea rows={3} value={draft.termsText} onChange={(e) => set({ termsText: e.target.value })} placeholder={tr("例如\nwriteup")} spellCheck={false} />
        </label>
        <p className="muted small field-note">{tr("用公开的往届题目测试团队时，可以屏蔽「writeup」和比赛名，免得队员直接搜到题解。远程电脑上的命令不经过这里，需要的话在远程电脑上另外屏蔽。")}</p>
      </div>

      {msg && (
        <p className={msg.ok ? "form-ok" : "form-error"} role="status">
          {msg.text}
        </p>
      )}
      <div className="actions">
        <button className="primary" type="submit" disabled={!dirty}>
          {tr("保存")}
        </button>
        {dirty && (
          <button type="button" className="link" onClick={() => setDraft(toDraft(data.settings))}>
            {tr("撤销修改")}
          </button>
        )}
      </div>
    </form>
  );
}

// ---- sandboxes ----

/** 两种容器各自的代价；auto 本身在选项里已经说清楚了，不额外解释。 */
function modeNote(mode: string): string {
  switch (mode) {
    case "runsc":
      return tr("容器跑在 gVisor 的用户态内核里，系统调用不直接进主机内核，隔离最强，代价是慢一些。主机没装 runsc 时保存会失败，原设置保留。");
    case "runc":
      return tr("普通容器：靠 namespace、cgroups 和 seccomp 隔离，速度正常，隔离中等。需要 Docker，取不到会保存失败。");
    case "native":
      return tr("没有隔离：命令用 SSH 在宿主机上下面选的专用账号里执行，这台机器上装的命令和网络都能用，这个账号能碰到的文件它都能碰到。读写文件、看图照旧走沙箱服务，和命令看到的是同一批文件。");
  }
  return "";
}

function SandboxSettings({ data, onSaved }: { data: api.ToolsOverview; onSaved: (d: api.ToolsOverview) => void }) {
  const [draft, setDraft] = useState<core.ToolSettings>(data.settings);
  const [msg, setMsg] = useState<{ ok: boolean; text: string } | null>(null);
  const [computers, setComputers] = useState<core.RemoteComputer[]>([]);
  useEffect(() => {
    getRemote()
      .then((r) => setComputers(r.computers ?? []))
      .catch(() => setComputers([]));
  }, []);
  const savedKey = JSON.stringify(data.settings);
  // eslint-disable-next-line react-hooks/exhaustive-deps
  useEffect(() => setDraft(data.settings), [savedKey]);
  const st = data.sandbox;
  const dirty = JSON.stringify(draft) !== savedKey;
  const num = (k: keyof core.ToolSettings) => (e: React.ChangeEvent<HTMLInputElement>) => {
    setDraft({ ...draft, [k]: Number(e.target.value) });
    setMsg(null);
  };

  const save = async (e: React.FormEvent) => {
    e.preventDefault();
    try {
      onSaved(await saveToolSettings(draft));
      setMsg({ ok: true, text: tr("已保存，之后开始的任务会使用新配置。") });
    } catch (err) {
      setMsg({ ok: false, text: (err as Error).message });
    }
  };

  return (
    <>
      <div className="card card-pad sandbox-status">
        <div className="status-row">
          <span className="status-label">{tr("沙箱服务")}</span>
          {st.available ? <span className="badge badge-success">{tr("运行中")}</span> : <span className="badge badge-danger">{tr("不可用")}</span>}
        </div>
        <div className="status-row">
          <span className="status-label">{tr("隔离方式")}</span>
          {st.gvisor ? (
            <span className="badge badge-success" title={tr("容器与主机内核之间多一层 gVisor 隔离")}>{tr("gVisor（runsc）")}</span>
          ) : st.runtime ? (
            <span className="badge badge-warning" title={tr("主机没有安装 gVisor，隔离较弱")}>{tr("标准容器（runc），隔离较弱")}</span>
          ) : (
            <span className="muted">—</span>
          )}
        </div>
        <div className="status-row">
          <span className="status-label">{tr("运行环境镜像")}</span>
          <code>{st.image || "—"}</code>
          {st.image && !st.image_ok && <span className="badge badge-danger">{tr("未构建")}</span>}
        </div>
        <div className="status-row">
          <span className="status-label">{tr("正在运行")}</span>
          <span>{tr("{active} 台", { active: st.active })}</span>
        </div>
        {st.error && <p className="form-error small">{st.error}</p>}
        <p className="muted small">
          {tr("每台电脑：Python 3（pandas、numpy、scipy、matplotlib、pdfplumber、pypdf、openpyxl、python-docx、beautifulsoup4）、jq、ripgrep、sqlite3、poppler-utils、中文字体。不能联网，文件由平台通过 sandbox_download 下载进去（经过网站规则检查，记为来源，计入调用次数）。任务结束后电脑关闭，文件保留，在「白板」页可以查看和下载。")}
        </p>
      </div>

      <form className="card card-pad stack tool-settings" onSubmit={save}>
        <label className="check">
          <input type="checkbox" checked={draft.sandbox_enabled} onChange={(e) => setDraft({ ...draft, sandbox_enabled: e.target.checked })} />
          <span>{tr("给队员和单独执行任务的智能体配电脑，团队配共享 NAS")}</span>
        </label>
        <h3>{tr("运行方式")}</h3>
        <label>
          <span>{tr("智能体的电脑（容器）隔离有多严")}</span>
          <select value={draft.sandbox_mode} onChange={(e) => setDraft({ ...draft, sandbox_mode: e.target.value })}>
            <option value="auto">{tr("自动：装了 gVisor 就用 gVisor，否则用普通容器（容器用不了时报错）")}</option>
            <option value="runsc">{tr("容器 + gVisor（runsc，隔离最强）")}</option>
            <option value="runc">{tr("容器（runc，标准隔离）")}</option>
            <option value="native">{tr("本机：在宿主机上直接执行，没有隔离")}</option>
          </select>
        </label>
        {modeNote(draft.sandbox_mode) && <p className="muted small field-note">{modeNote(draft.sandbox_mode)}</p>}
        {draft.sandbox_mode === "native" && (
          <div className="row">
            <label>
              <span>{tr("本机账号（远程电脑）")}</span>
              <select value={draft.native_computer ?? ""} onChange={(e) => setDraft({ ...draft, native_computer: e.target.value })}>
                <option value="">{tr("选一台远程电脑")}</option>
                {computers.map((c) => (
                  <option key={c.id} value={c.id} disabled={!c.enabled}>
                    {tr("{p}（{user}@{host}）", { p: c.name || c.id, user: c.user, host: c.host })}
                  </option>
                ))}
              </select>
            </label>
            <label>
              <span>{tr("沙箱数据目录在宿主机上的路径")}</span>
              <input value={draft.native_data_dir ?? ""} placeholder="/srv/collegent/data" onChange={(e) => setDraft({ ...draft, native_data_dir: e.target.value })} />
            </label>
          </div>
        )}

        <h3>{tr("每台电脑的资源")}</h3>
        <div className="row">
          <label>
            <span>{tr("内存（MB）")}</span>
            <input type="number" min={256} max={8192} step={256} value={draft.sandbox_memory_mb} onChange={num("sandbox_memory_mb")} />
          </label>
          <label>
            <span>{tr("CPU（个）")}</span>
            <input type="number" min={1} max={4} value={draft.sandbox_cpus} onChange={num("sandbox_cpus")} />
          </label>
          <label>
            <span>{tr("命令超时（秒）")}</span>
            <input type="number" min={5} max={1800} value={draft.sandbox_timeout_sec} onChange={num("sandbox_timeout_sec")} />
          </label>
          <label>
            <span>{tr("存储（MB）")}</span>
            <input type="number" min={0} max={10240} step={50} value={draft.sandbox_disk_mb} onChange={num("sandbox_disk_mb")} />
          </label>
        </div>
        <p className="muted small">{tr("命令超时是单条命令的上限；存储空间按个人目录和团队 NAS 各自算，填 0 表示不限。")}</p>
        <h3>{tr("整个平台")}</h3>
        <div className="row">
          <label>
            <span>{tr("最多同时运行几台电脑")}</span>
            <input type="number" min={1} max={64} value={draft.sandbox_max_active} onChange={num("sandbox_max_active")} />
          </label>
          <p className="muted small field-note">{tr("超出时后来的智能体会排队等待。每台按上面的内存计算，请留出主机内存给数据库和其他服务。空闲 15 分钟的电脑会自动关闭。")}</p>
        </div>
        {msg && (
          <p className={msg.ok ? "form-ok" : "form-error"} role="status">
            {msg.text}
          </p>
        )}
        <div className="actions">
          <button className="primary" type="submit" disabled={!dirty}>
            {tr("保存")}
          </button>
        </div>
      </form>
      <InstalledTools />
    </>
  );
}

// What the agents of the current project installed with install_tools.
function InstalledTools() {
  const { current, name } = useProject();
  const [tools, setTools] = useState<core.ProjectTool[] | null>(null);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState("");
  const load = () => (current ? listProjectTools(current).then(setTools) : Promise.resolve(setTools(null)));
  useEffect(() => {
    setTools(null);
    setError("");
    load().catch((e: Error) => setError(e.message));
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [current]);
  const remove = async (t: core.ProjectTool) => {
    if (!confirm(tr("删除 {name}？本项目的智能体下一条命令起就用不了它，需要时可以再装。", { name: t.packages.join(tr("、")) }))) return;
    setBusy(t.id);
    setError("");
    try {
      await removeProjectTool(current, t.id);
      await load();
    } catch (e) {
      setError((e as Error).message);
    }
    setBusy("");
  };
  return (
    <div className="card">
      <h3>{tr("智能体装的工具")}</h3>
      <p className="muted small">
        {tr("智能体缺工具时，自己用 install_tools 从系统的官方软件源安装，不用批准。只有本项目的智能体看得到，主机本身没有装。")}
      </p>
      {error && (
        <p className="form-error" role="alert">
          {error}
        </p>
      )}
      {!current ? (
        <p className="muted">{tr("先在左上角选一个项目。")}</p>
      ) : !tools ? null : tools.length === 0 ? (
        <p className="muted">{tr("「{name}」还没有装过工具。", { name: name(current) })}</p>
      ) : (
        <div className="table-wrap">
          <table className="table">
            <thead>
              <tr>
                <th>{tr("软件包")}</th>
                <th>{tr("用途")}</th>
                <th>{tr("大小")}</th>
                <th>{tr("谁装的")}</th>
                <th />
              </tr>
            </thead>
            <tbody>
              {tools.map((t) => (
                <tr key={t.id}>
                  <td title={t.installed.join("\n")}>
                    <code>{t.packages.join(" ")}</code>
                    {t.commands.length > 0 && (
                      <div className="muted small">
                        {tr("命令：{list}", { list: t.commands.slice(0, 8).join(tr("、")) + (t.commands.length > 8 ? " …" : "") })}
                      </div>
                    )}
                  </td>
                  <td>{t.why}</td>
                  <td className="nowrap">{humanSize(t.bytes)}</td>
                  <td className="nowrap">
                    {t.run_id ? <a href={`#/runs/${t.run_id}`}>{t.agent_id}</a> : t.agent_id === "commander" ? tr("主智能体") : t.agent_id}
                    <div className="muted small">{ago(t.created_at)}</div>
                  </td>
                  <td>
                    <button type="button" disabled={busy !== ""} onClick={() => remove(t)}>
                      {busy === t.id ? tr("正在删除…") : tr("删除")}
                    </button>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
    </div>
  );
}

// ---- search backends ----

function Backends({ data, reload }: { data: api.ToolsOverview; reload: () => Promise<api.ToolsOverview> }) {
  const list = data.backends;
  const [selected, setSelected] = useState<string | null>(list[0]?.id ?? null);
  const [draft, setDraft] = useState<core.SearchBackend | null>(list[0] ? structuredClone(list[0]) : null);
  const [headers, setHeaders] = useState<[string, string][]>([]);
  const [keyMode, setKeyMode] = useState<"keep" | "set" | "clear">("keep");
  const [apiKey, setApiKey] = useState("");
  const [msg, setMsg] = useState<{ ok: boolean; text: string } | null>(null);
  const [query, setQuery] = useState(tr("多智能体系统 组织沉默"));
  const [testing, setTesting] = useState(false);
  const [result, setResult] = useState<api.TestSearchResult | null>(null);

  const pick = (b: core.SearchBackend | undefined) => {
    if (!b) return;
    setSelected(b.id);
    setDraft(structuredClone(b));
    setHeaders(Object.entries(b.headers ?? {}));
    setKeyMode(b.has_key ? "keep" : "set");
    setApiKey("");
    setMsg(null);
    setResult(null);
  };
  const isNew = selected === "";
  const kind = draft ? kindOf(draft.kind) : kinds[0];
  const isDefault = !!draft && draft.id === data.settings.search_backend && !isNew;
  const current = list.find((b) => b.id === selected);
  const effective = (d: core.SearchBackend): core.SearchBackend => ({
    ...d,
    headers: Object.fromEntries(headers.filter(([k]) => k.trim() !== "")),
  });
  const dirty = !!draft && !!current && JSON.stringify(effective(draft)) !== JSON.stringify({ ...current, headers: current.headers ?? {} });

  const save = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!draft) return;
    setMsg(null);
    let action = kind.key === "none" ? "keep" : keyMode;
    if (action === "set" && !apiKey.trim()) action = "keep";
    const req: api.SaveSearchBackendRequest = { backend: effective(draft), key_action: action, api_key: action === "set" ? apiKey : undefined };
    try {
      const saved = isNew ? await createSearchBackend(req) : await updateSearchBackend(draft.id, req);
      const d = await reload();
      pick(d.backends.find((b) => b.id === saved.id));
      setMsg({ ok: true, text: tr("已保存") });
    } catch (err) {
      setMsg({ ok: false, text: (err as Error).message });
    }
  };

  const remove = async () => {
    if (!draft || !confirm(tr("删除搜索后端「{name}」？", { name: draft.name }))) return;
    try {
      await deleteSearchBackend(draft.id);
      setSelected(null);
      const d = await reload();
      pick(d.backends[0]);
    } catch (err) {
      setMsg({ ok: false, text: (err as Error).message });
    }
  };

  const runTest = async () => {
    if (!draft) return;
    setTesting(true);
    setResult(null);
    try {
      setResult(await testSearchBackend(draft.id, query));
    } catch (err) {
      setResult({ ok: false, latency_ms: 0, results: [], error: (err as Error).message });
    } finally {
      setTesting(false);
    }
  };

  const set = (p: Partial<core.SearchBackend>) => draft && setDraft({ ...draft, ...p });

  return (
    <div className="tool-section">
      <div className="split">
        <nav className="list-pane card" aria-label={tr("搜索后端列表")}>
          <ul className="pick-list">
            {list.map((b) => (
              <li key={b.id}>
                <button className={selected === b.id ? "active" : ""} onClick={() => pick(b)}>
                  <span>
                    {b.name}
                    {b.id === data.settings.search_backend && (
                      <span className="tag tag-info" title={tr("联网工具设置里选用的后端")}>
                        {tr("默认")}
                      </span>
                    )}
                  </span>
                  <span className={`small ${kindOf(b.kind).key === "none" || b.has_key ? "muted" : "form-error"}`}>
                    {kindOf(b.kind).label}
                    {kindOf(b.kind).key !== "none" && (b.has_key ? ` · Key ${b.key_hint}` : kindOf(b.kind).key === "required" ? tr(" · 未设置 Key") : "")}
                  </span>
                </button>
              </li>
            ))}
          </ul>
          <button
            className="btn add-btn"
            onClick={() => {
              setSelected("");
              setDraft(blankBackend());
              setHeaders([]);
              setKeyMode("set");
              setApiKey("");
              setMsg(null);
              setResult(null);
            }}
          >
            {tr("添加搜索后端")}
          </button>
        </nav>

        <div className="edit-pane card card-pad">
          {!draft ? (
            <p className="muted">{tr("选择左侧的搜索后端进行设置。")}</p>
          ) : (
            <form className="stack" onSubmit={save}>
              <h2>{isNew ? tr("添加搜索后端") : draft.name}</h2>
              <label>
                <span>{tr("类型")}</span>
                <select value={draft.kind} onChange={(e) => set({ kind: e.target.value as core.SearchBackendKind, base_url: "" })} disabled={!isNew}>
                  {kinds.map((k) => (
                    <option key={k.id} value={k.id}>
                      {k.label}
                    </option>
                  ))}
                </select>
              </label>
              <p className="muted small">{kind.help}</p>
              <div className="row">
                <label>
                  <span>{tr("名称")}</span>
                  <input value={draft.name} onChange={(e) => set({ name: e.target.value })} placeholder={kind.label} />
                </label>
                <label>
                  <span>{tr("ID（创建后不能修改）")}</span>
                  <input
                    value={draft.id}
                    onChange={(e) => set({ id: e.target.value.toLowerCase() })}
                    disabled={!isNew}
                    placeholder={tr("例如 {p}", { p: draft.kind === "custom" ? "my-search" : draft.kind })}
                    spellCheck={false}
                  />
                </label>
              </div>

              {draft.kind === "custom" ? (
                <CustomFields draft={draft} set={set} headers={headers} setHeaders={setHeaders} />
              ) : (
                <label>
                  <span>{draft.kind === "searxng" ? tr("SearXNG 地址") : tr("API 地址（留空使用官方地址）")}</span>
                  <input value={draft.base_url} onChange={(e) => set({ base_url: e.target.value })} placeholder={defaultURL[draft.kind]} spellCheck={false} />
                </label>
              )}

              <label className="price-field">
                <span>{tr("每次调用的价格（美元，用于成本统计；免费服务填 0）")}</span>
                <input
                  type="number"
                  min={0}
                  step="0.0001"
                  value={draft.price_per_call}
                  onChange={(e) => set({ price_per_call: Math.max(0, Number(e.target.value)) })}
                />
              </label>

              {kind.key !== "none" && (
                <fieldset className="key-box">
                  <legend>API Key{kind.key === "optional" ? tr("（可选，用 {api_key} 引用）") : ""}</legend>
                  {draft.has_key && keyMode !== "set" && (
                    <p>
                      {keyMode === "clear" ? (
                        <span className="form-error">{tr("保存后将清除已设置的 Key")}</span>
                      ) : (
                        <>
                          {tr("已设置")} <span className="key-ok">{draft.key_hint}</span>
                        </>
                      )}
                    </p>
                  )}
                  {keyMode === "set" && (
                    <input
                      type="password"
                      value={apiKey}
                      onChange={(e) => setApiKey(e.target.value)}
                      placeholder={draft.has_key ? tr("输入新的 Key 以替换") : tr("粘贴 API Key")}
                      autoComplete="off"
                      spellCheck={false}
                    />
                  )}
                  <div className="actions">
                    {draft.has_key && keyMode !== "set" && (
                      <button type="button" className="link" onClick={() => setKeyMode("set")}>
                        {tr("更换 Key")}
                      </button>
                    )}
                    {draft.has_key && keyMode !== "clear" && (
                      <button type="button" className="link danger-link" onClick={() => setKeyMode("clear")}>
                        {tr("清除 Key")}
                      </button>
                    )}
                    {draft.has_key && keyMode !== "keep" && (
                      <button type="button" className="link" onClick={() => setKeyMode("keep")}>
                        {tr("保留原 Key")}
                      </button>
                    )}
                  </div>
                </fieldset>
              )}

              {msg && (
                <p className={msg.ok ? "form-ok" : "form-error"} role="status">
                  {msg.text}
                </p>
              )}
              <div className="actions">
                <button className="primary" type="submit">
                  {isNew ? tr("创建") : tr("保存")}
                </button>
                {!isNew && (
                  <button type="button" className="danger" onClick={remove} disabled={isDefault} title={isDefault ? tr("正在使用的搜索后端不能删除，请先在「联网工具」里换成其他后端") : undefined}>
                    {tr("删除")}
                  </button>
                )}
                {isDefault && (
                  <span className="muted small">
                    {tr("这是正在使用的搜索后端，不能删除。可以先在")}<a href="#/tools/settings">{tr("联网工具")}</a>{tr("里换成其他后端。")}
                  </span>
                )}
              </div>

              {!isNew && (
                <fieldset className="test-box">
                  <legend>{tr("测试搜索")}</legend>
                  <p className="muted small">{tr("用这个后端搜索一次，看看能不能返回结果。")}{dirty ? tr("请先保存修改。") : ""}</p>
                  <div className="row">
                    <label>
                      <span>{tr("搜索词")}</span>
                      <input value={query} onChange={(e) => setQuery(e.target.value)} />
                    </label>
                  </div>
                  <button type="button" className="secondary-neutral" onClick={runTest} disabled={testing || dirty || !query.trim()}>
                    {testing ? tr("搜索中…") : tr("开始测试")}
                  </button>
                  {result &&
                    (result.error ? (
                      <p className="form-error" role="status">
                        {tr("失败：{error}", { error: result.error })}
                      </p>
                    ) : (
                      <>
                        <p className={result.results.length ? "form-ok" : "form-error"} role="status">
                          {result.results.length ? tr("返回 {length} 条结果（{latency_ms} ms）", { length: result.results.length, latency_ms: result.latency_ms }) : tr("请求成功但没有结果（{latency_ms} ms），请检查字段设置", { latency_ms: result.latency_ms })}
                        </p>
                        <ol className="search-results">
                          {result.results.map((r) => (
                            <li key={r.url}>
                              <a href={r.url} target="_blank" rel="noreferrer noopener">
                                {r.title || r.url}
                              </a>
                              <span className="muted small">
                                {r.url}
                                {r.published ? ` · ${r.published}` : ""}
                              </span>
                              {r.snippet && <span className="small">{r.snippet}</span>}
                            </li>
                          ))}
                        </ol>
                      </>
                    ))}
                </fieldset>
              )}
            </form>
          )}
        </div>
      </div>
    </div>
  );
}

function CustomFields({
  draft,
  set,
  headers,
  setHeaders,
}: {
  draft: core.SearchBackend;
  set: (p: Partial<core.SearchBackend>) => void;
  headers: [string, string][];
  setHeaders: (h: [string, string][]) => void;
}) {
  return (
    <>
      <p className="muted small">
        {tr("可以在 URL、请求体和请求头里使用占位符：")}<code>{"{query}"}</code> {tr("搜索词、")}<code>{"{max_results}"}</code> {tr("结果数、")}<code>{"{api_key}"}</code> {tr("下方填写的 Key。")}
      </p>
      <div className="row">
        <label className="method">
          <span>{tr("请求方法")}</span>
          <select value={draft.method || "GET"} onChange={(e) => set({ method: e.target.value })}>
            <option>GET</option>
            <option>POST</option>
          </select>
        </label>
        <label className="grow">
          <span>URL</span>
          <input value={draft.base_url} onChange={(e) => set({ base_url: e.target.value })} placeholder={defaultURL.custom} spellCheck={false} />
        </label>
      </div>
      {draft.method === "POST" && (
        <label>
          <span>{tr("请求体（JSON）")}</span>
          <textarea
            rows={3}
            value={draft.body_template}
            onChange={(e) => set({ body_template: e.target.value })}
            placeholder={'{"q": "{query}", "num": {max_results}}'}
            spellCheck={false}
            className="code-input"
          />
        </label>
      )}
      <div className="stack-tight">
        <span className="field-label">{tr("请求头")}</span>
        {headers.map(([k, v], i) => (
          <div className="row header-row" key={i}>
            <input
              value={k}
              onChange={(e) => setHeaders(headers.map((h, j) => (j === i ? [e.target.value, h[1]] : h)))}
              placeholder={tr("名称，例如 Authorization")}
              aria-label={tr("请求头名称")}
              spellCheck={false}
            />
            <input
              value={v}
              onChange={(e) => setHeaders(headers.map((h, j) => (j === i ? [h[0], e.target.value] : h)))}
              placeholder={tr("值，例如 Bearer {api_key}")}
              aria-label={tr("请求头的值")}
              spellCheck={false}
            />
            <button type="button" className="link danger-link" onClick={() => setHeaders(headers.filter((_, j) => j !== i))}>
              {tr("删除")}
            </button>
          </div>
        ))}
        <button type="button" className="link self-start" onClick={() => setHeaders([...headers, ["", ""]])}>
          {tr("添加请求头")}
        </button>
      </div>
      <h3>{tr("返回结果的字段")}</h3>
      <p className="muted small">
        {tr("用")} <code>.</code> {tr("分隔层级，例如结果在")} <code>{'{"data": {"items": [...]}}'}</code> {tr("里就填")} <code>data.items</code>{tr("；返回的整体就是数组时留空。")}
      </p>
      <div className="row">
        <label>
          <span>{tr("结果数组的位置")}</span>
          <input value={draft.results_path} onChange={(e) => set({ results_path: e.target.value })} placeholder={tr("例如 data.items")} spellCheck={false} />
        </label>
        <label>
          <span>{tr("链接字段（必填）")}</span>
          <input value={draft.url_field} onChange={(e) => set({ url_field: e.target.value })} placeholder="url" spellCheck={false} />
        </label>
      </div>
      <div className="row">
        <label>
          <span>{tr("标题字段")}</span>
          <input value={draft.title_field} onChange={(e) => set({ title_field: e.target.value })} placeholder="title" spellCheck={false} />
        </label>
        <label>
          <span>{tr("摘要字段")}</span>
          <input value={draft.snippet_field} onChange={(e) => set({ snippet_field: e.target.value })} placeholder="snippet" spellCheck={false} />
        </label>
        <label>
          <span>{tr("日期字段")}</span>
          <input value={draft.date_field} onChange={(e) => set({ date_field: e.target.value })} placeholder={tr("可选")} spellCheck={false} />
        </label>
      </div>
    </>
  );
}

// ---- usage ----

function Stats({ backends }: { backends: core.SearchBackend[] }) {
  const [days, setDays] = useState(7);
  const [stats, setStats] = useState<core.ToolStat[] | null>(null);
  const [error, setError] = useState("");
  useEffect(() => {
    setStats(null);
    getToolStats(days)
      .then((r) => setStats(r.stats))
      .catch((e: Error) => setError(e.message));
  }, [days]);
  const backendName = (id?: string) => (id ? (backends.find((b) => b.id === id)?.name ?? tr("{id}（已删除）", { id })) : "");

  return (
    <div className="card table-card">
      <div className="card-header">
        <h2>{tr("按工具和搜索后端统计")}</h2>
        <select value={days} onChange={(e) => setDays(Number(e.target.value))} aria-label={tr("统计时间范围")} className="compact-select">
          <option value={1}>{tr("最近 1 天")}</option>
          <option value={7}>{tr("最近 7 天")}</option>
          <option value={30}>{tr("最近 30 天")}</option>
          <option value={90}>{tr("最近 90 天")}</option>
        </select>
      </div>
      {error ? (
        <p className="form-error card-body">{error}</p>
      ) : !stats ? (
        <p className="muted card-body">{tr("加载中…")}</p>
      ) : stats.length === 0 ? (
        <p className="empty">{tr("这段时间没有工具调用。")}</p>
      ) : (
        <div className="table-wrap">
          <table className="table">
            <thead>
              <tr>
                <th>{tr("工具")}</th>
                <th>{tr("搜索后端")}</th>
                <th className="num-col">{tr("调用次数")}</th>
                <th className="num-col">{tr("失败")}</th>
                <th className="num-col">{tr("失败率")}</th>
                <th className="num-col">{tr("平均耗时")}</th>
              </tr>
            </thead>
            <tbody>
              {stats.map((s) => {
                const rate = s.calls ? s.errors / s.calls : 0;
                return (
                  <tr key={`${s.name}/${s.backend ?? ""}`}>
                    <td>
                      {s.invalid ? (
                        <span title={tr("模型编造的工具名，例如：{list}", { list: (s.examples ?? []).join(tr("、")) })}>
                          {tr("不存在的工具")} <span className="muted small">{tr("（模型编造的名字）")}</span>
                        </span>
                      ) : (
                        <code>{s.name}</code>
                      )}
                    </td>
                    <td>{backendName(s.backend) || <span className="muted">—</span>}</td>
                    <td className="num-col">{s.calls}</td>
                    <td className="num-col">{s.errors}</td>
                    <td className={`num-col ${rate >= 0.2 ? "form-error" : ""}`}>{(rate * 100).toFixed(rate > 0 && rate < 0.1 ? 1 : 0)}%</td>
                    <td className="num-col">{s.avg_ms >= 1000 ? `${(s.avg_ms / 1000).toFixed(1)} s` : `${Math.round(s.avg_ms)} ms`}</td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        </div>
      )}
    </div>
  );
}

// ---- catalog ----

function Catalog({ data }: { data: api.ToolsOverview }) {
  const state = (name: string) => {
    if (name === "web_search") return data.settings.search_enabled;
    if (name === "web_fetch") return data.settings.fetch_enabled;
    if (name.startsWith("sandbox_") || name.startsWith("nas_")) return data.settings.sandbox_enabled;
    return null;
  };
  return (
    <div className="card table-card">
      <div className="table-wrap">
        <table className="table">
          <thead>
            <tr>
              <th>{tr("工具")}</th>
              <th>{tr("谁可以用")}</th>
              <th>{tr("说明")}</th>
              <th>{tr("状态")}</th>
            </tr>
          </thead>
          <tbody>
            {byGroup(data.catalog).map((t) => {
              const on = state(t.name);
              return (
                <tr key={t.name}>
                  <td>
                    <code>{t.name}</code>
                  </td>
                  <td className="nowrap">{groupLabel[t.group] ?? t.group}</td>
                  <td>{t.description}</td>
                  <td className="nowrap">
                    {on === null ? (
                      <span className="muted">{tr("固定")}</span>
                    ) : on ? (
                      <span className="badge badge-success">{tr("已启用")}</span>
                    ) : (
                      <span className="badge">{tr("已关闭")}</span>
                    )}
                  </td>
                </tr>
              );
            })}
          </tbody>
        </table>
      </div>
    </div>
  );
}
