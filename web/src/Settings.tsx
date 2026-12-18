import { useEffect, useState } from "react";
import { createEndpoint, deleteEndpoint, getRunLimits, listEndpointSettings, listProviderModels, saveRunLimits, testEndpoint, updateEndpoint } from "./api";
import type * as api from "./gen/api";
import { PageHeader } from "./ui";
import { ModelSelect } from "./ModelSelect";
import { tr } from "./i18n";

const protocols = [
  { id: "anthropic-messages", label: tr("Anthropic Messages（Claude 及兼容服务）") },
  { id: "openai-chat", label: tr("OpenAI Chat Completions（OpenAI、DeepSeek、OpenCode Go、Ollama 等）") },
  { id: "mock", label: tr("模拟模型（离线测试）") },
];

function blank(): api.EndpointSettings {
  return {
    id: "",
    name: "",
    protocol: "openai-chat",
    base_url: "",
    headers: {},
    max_concurrency: 4,
    first_party: false,
    refusal_fallback: false,
    session_header: "",
    billing: "usage",
    monthly_fee: 0,
    models: [],
    has_key: false,
    key_hint: "",
  };
}

const blankModel = (): api.ModelSettings => ({
  id: "",
  protocol: "",
  base_url: "",
  max_tokens: 0,
  effort: "",
  reasoning_field: "",
  vision: false,
  price_input: 0,
  price_output: 0,
  price_cache_read: 0,
});

// Anthropic's effort levels, or the reasoning_effort values OpenAI-compatible
// servers accept (not every model takes every value).
function effortLevels(anthropic: boolean): string[] {
  return anthropic ? ["low", "medium", "high", "xhigh", "max"] : ["none", "minimal", "low", "medium", "high", "xhigh", "max"];
}

export function Settings() {
  const [list, setList] = useState<api.EndpointSettings[]>([]);
  const [selected, setSelected] = useState<string | null>(null);
  const [draft, setDraft] = useState<api.EndpointSettings | null>(null);
  const [keyMode, setKeyMode] = useState<"keep" | "set" | "clear">("keep");
  const [apiKey, setApiKey] = useState("");
  const [msg, setMsg] = useState<{ ok: boolean; text: string } | null>(null);
  const [testModel, setTestModel] = useState("");
  const [testing, setTesting] = useState(false);
  const [testResult, setTestResult] = useState<api.TestEndpointResult | null>(null);
  const [skipped, setSkipped] = useState<api.ModelSuggestion[]>([]);

  const load = async (keep?: string) => {
    const l = await listEndpointSettings();
    setList(l);
    const id = keep ?? selected ?? l[0]?.id ?? null;
    if (id) pick(l.find((e) => e.id === id) ?? l[0]);
  };

  useEffect(() => {
    load().catch((e: Error) => setMsg({ ok: false, text: e.message }));
  }, []);

  const pick = (e: api.EndpointSettings | undefined) => {
    if (!e) return;
    setSelected(e.id);
    setDraft(structuredClone(e));
    setKeyMode(e.has_key ? "keep" : "set");
    setApiKey("");
    setMsg(null);
    setTestResult(null);
    setSkipped([]);
    setTestModel(e.models[0]?.id ?? "");
  };

  const isNew = selected === "";
  const anthropic = draft?.protocol === "anthropic-messages";

  const save = async () => {
    if (!draft) return;
    setMsg(null);
    const req: api.SaveEndpointRequest = {
      endpoint: { ...draft, models: draft.models.filter((m) => m.id.trim() !== "") },
      key_action: draft.protocol === "mock" ? "keep" : keyMode,
      api_key: keyMode === "set" ? apiKey : undefined,
    };
    if (keyMode === "set" && !apiKey.trim() && draft.protocol !== "mock") {
      req.key_action = "keep";
    }
    try {
      const saved = isNew ? await createEndpoint(req) : await updateEndpoint(draft.id, req);
      await load(saved.id ?? draft.id);
      setMsg({ ok: true, text: tr("已保存") });
    } catch (e) {
      setMsg({ ok: false, text: (e as Error).message });
    }
  };

  const remove = async () => {
    if (!draft || !confirm(tr("删除端点「{name}」？使用它的团队将无法开始任务。", { name: draft.name }))) return;
    try {
      await deleteEndpoint(draft.id);
      setSelected(null);
      await load(undefined);
    } catch (e) {
      setMsg({ ok: false, text: (e as Error).message });
    }
  };

  const runTest = async () => {
    if (!draft) return;
    setTesting(true);
    setTestResult(null);
    try {
      setTestResult(await testEndpoint(draft.id, testModel));
    } catch (e) {
      setTestResult({ ok: false, tool_call: false, latency_ms: 0, text: "", error: (e as Error).message });
    } finally {
      setTesting(false);
    }
  };

  const importModels = async () => {
    if (!draft) return;
    try {
      const list = await listProviderModels(draft.id);
      const ok = list.filter((s) => s.supported);
      // Models the provider says we cannot drive (wrong protocol, no tools) are dropped.
      const unsupported = new Set(list.filter((s) => !s.supported).map((s) => s.model.id));
      const removed = draft.models.filter((m) => unsupported.has(m.id)).length;
      const byID = new Map(draft.models.filter((m) => !unsupported.has(m.id)).map((m) => [m.id, m]));
      let added = 0;
      for (const s of ok) {
        const cur = byID.get(s.model.id);
        if (!cur) added++;
        // Provider metadata fills protocol/URL/price; keep any effort the admin set.
        byID.set(s.model.id, { ...s.model, effort: cur?.effort ?? s.model.effort });
      }
      setDraft({ ...draft, models: [...byID.values()] });
      setSkipped(list.filter((s) => !s.supported));
      setMsg({
        ok: true,
        text:
          tr("获取到 {length} 个模型：新增 {added} 个，更新 {p} 个", { length: list.length, added, p: ok.length - added }) +
          (unsupported.size ? tr("，{size} 个暂不支持（见下方）", { size: unsupported.size }) : "") +
          (removed ? tr("，已从列表移除其中 {removed} 个", { removed }) : "") +
          tr("。点「保存」后生效。"),
      });
    } catch (e) {
      setMsg({ ok: false, text: (e as Error).message });
    }
  };

  const setModel = (i: number, patch: Partial<api.ModelSettings>) => {
    if (!draft) return;
    const models = [...draft.models];
    models[i] = { ...models[i], ...patch };
    setDraft({ ...draft, models });
  };

  const dirty = draft && selected !== null && JSON.stringify(draft) !== JSON.stringify(list.find((e) => e.id === selected));

  return (
    <>
    <PageHeader crumbs={[{ label: tr("模型") }, { label: tr("接入") }]} title={tr("模型端点")} description={tr("接入的模型服务和 API Key。Key 加密保存，任何页面和接口都不会再显示它的明文。")} />
    <section className="page split">
      <nav className="list-pane card" aria-label={tr("模型端点列表")}>
        <ul className="pick-list">
          {list.map((e) => (
            <li key={e.id}>
              <button className={selected === e.id ? "active" : ""} onClick={() => pick(e)}>
                {e.name}
                <span className={`small ${e.has_key || e.protocol === "mock" ? "key-ok" : "muted"}`}>
                  {e.protocol === "mock" ? tr("无需 Key") : e.has_key ? `Key ${e.key_hint}` : tr("未设置 Key")}
                </span>
              </button>
            </li>
          ))}
        </ul>
        <button
          className="btn add-btn"
          onClick={() => {
            setSelected("");
            setDraft(blank());
            setKeyMode("set");
            setApiKey("");
            setMsg(null);
            setTestResult(null);
          }}
        >
          {tr("添加端点")}
        </button>
      </nav>

      <div className="edit-pane card card-pad">
        {!draft ? (
          <p className="muted">{tr("选择左侧的端点进行设置。")}</p>
        ) : (
          <form
            className="stack"
            onSubmit={(e) => {
              e.preventDefault();
              save();
            }}
          >
            <h2>{isNew ? tr("添加端点") : draft.name}</h2>
            <div className="row">
              <label>
                <span>{tr("名称")}</span>
                <input value={draft.name} onChange={(e) => setDraft({ ...draft, name: e.target.value })} />
              </label>
              <label>
                <span>{tr("ID（创建后不能修改）")}</span>
                <input
                  value={draft.id}
                  onChange={(e) => setDraft({ ...draft, id: e.target.value.toLowerCase() })}
                  disabled={!isNew}
                  placeholder={tr("例如 my-gateway")}
                  spellCheck={false}
                />
              </label>
            </div>
            <label>
              <span>{tr("协议")}</span>
              <select value={draft.protocol} onChange={(e) => setDraft({ ...draft, protocol: e.target.value })}>
                {protocols.map((p) => (
                  <option key={p.id} value={p.id}>
                    {p.label}
                  </option>
                ))}
              </select>
            </label>
            {draft.protocol !== "mock" && (
              <>
                <label>
                  <span>Base URL{anthropic ? tr("（留空表示官方 Claude API）") : ""}</span>
                  <input
                    value={draft.base_url}
                    onChange={(e) => setDraft({ ...draft, base_url: e.target.value })}
                    placeholder={anthropic ? "https://api.anthropic.com" : "https://api.example.com/v1"}
                    spellCheck={false}
                  />
                </label>

                <fieldset className="key-box">
                  <legend>API Key</legend>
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
                  <p className="muted small">{tr("Key 加密后保存在服务器数据库中，任何接口都不会再返回它的明文。")}</p>
                </fieldset>

                <div className="row">
                  <label>
                    <span>{tr("会话 ID 请求头（可选）")}</span>
                    <input
                      value={draft.session_header}
                      onChange={(e) => setDraft({ ...draft, session_header: e.target.value })}
                      placeholder={tr("例如 x-opencode-session")}
                      spellCheck={false}
                    />
                  </label>
                  <label>
                    <span>{tr("最大并发请求数")}</span>
                    <input
                      type="number"
                      min={1}
                      max={64}
                      value={draft.max_concurrency}
                      onChange={(e) => setDraft({ ...draft, max_concurrency: Number(e.target.value) })}
                    />
                  </label>
                </div>
                <div className="row">
                  <label>
                    <span>{tr("计费方式")}</span>
                    <select value={draft.billing} onChange={(e) => setDraft({ ...draft, billing: e.target.value })}>
                      <option value="usage">{tr("按量付费（价格 × token）")}</option>
                      <option value="subscription">{tr("订阅（固定月费）")}</option>
                    </select>
                  </label>
                  {draft.billing === "subscription" ? (
                    <label>
                      <span>{tr("月费（美元）")}</span>
                      <input
                        type="number"
                        min={0}
                        step="0.01"
                        value={draft.monthly_fee}
                        onChange={(e) => setDraft({ ...draft, monthly_fee: Math.max(0, Number(e.target.value)) })}
                      />
                    </label>
                  ) : (
                    <span />
                  )}
                </div>
                {draft.billing === "subscription" && (
                  <p className="muted small">{tr("订阅的实际支出按月费计算；模型价格仍然要填，成本页会据此算出「如果按量付费要花多少」，方便比较和优化。")}</p>
                )}
                {anthropic && (
                  <div className="checks">
                    <label className="check">
                      <input type="checkbox" checked={draft.first_party} onChange={(e) => setDraft({ ...draft, first_party: e.target.checked })} />
                      {tr("官方 Claude API（启用思考摘要和提示词缓存）")}
                    </label>
                    <label className="check">
                      <input
                        type="checkbox"
                        checked={draft.refusal_fallback}
                        onChange={(e) => setDraft({ ...draft, refusal_fallback: e.target.checked })}
                      />
                      {tr("请求被拒绝时由服务端自动换模型重试（仅官方 API）")}
                    </label>
                  </div>
                )}
              </>
            )}

            <h3>{tr("模型")}</h3>
            <p className="muted small">{tr("列在这里的模型会出现在下拉建议中，价格用于费用统计（美元 / 百万 token）。也可以在团队配置里直接填写未列出的模型 ID。")}</p>
            <div className="model-table" role="table" aria-label={tr("模型列表")}>
              <div className="model-row head" role="row">
                <span role="columnheader">{tr("模型 ID")}</span>
                <span role="columnheader">{tr("协议")}</span>
                <span role="columnheader">{tr("输入价格")}</span>
                <span role="columnheader">{tr("输出价格")}</span>
                <span role="columnheader" title={tr("Anthropic: effort；OpenAI 兼容: reasoning_effort（Mistral、OpenAI 等推理模型）")}>{tr("推理强度")}</span>
                <span role="columnheader" title={tr("模型能识别图片（聊天里附上的图片会发给它）")}>{tr("识图")}</span>
                <span role="columnheader">
                  <span className="visually-hidden">{tr("操作")}</span>
                </span>
              </div>
              {draft.models.map((m, i) => (
                <div className="model-row" role="row" key={i}>
                  <input value={m.id} onChange={(e) => setModel(i, { id: e.target.value })} aria-label={tr("模型 ID")} spellCheck={false} />
                  <select value={m.protocol} onChange={(e) => setModel(i, { protocol: e.target.value })} aria-label={tr("协议")}>
                    <option value="">{tr("同端点")}</option>
                    <option value="anthropic-messages">Anthropic</option>
                    <option value="openai-chat">OpenAI Chat</option>
                  </select>
                  <input type="number" step="0.01" min={0} value={m.price_input} onChange={(e) => setModel(i, { price_input: Number(e.target.value) })} aria-label={tr("输入价格")} />
                  <input type="number" step="0.01" min={0} value={m.price_output} onChange={(e) => setModel(i, { price_output: Number(e.target.value) })} aria-label={tr("输出价格")} />
                  <select value={m.effort} onChange={(e) => setModel(i, { effort: e.target.value })} aria-label={tr("推理强度")}>
                    <option value="">{tr("默认")}</option>
                    {effortLevels((m.protocol || draft.protocol) === "anthropic-messages").map((x) => (
                      <option key={x} value={x}>
                        {x}
                      </option>
                    ))}
                  </select>
                  <input type="checkbox" className="model-vision" checked={m.vision} onChange={(e) => setModel(i, { vision: e.target.checked })} aria-label={tr("{id} 能识别图片", { id: m.id })} />
                  <button type="button" className="link danger-link" onClick={() => setDraft({ ...draft, models: draft.models.filter((_, j) => j !== i) })}>
                    {tr("删除")}
                  </button>
                  {(m.protocol || m.base_url) && (
                    <input
                      className="model-base"
                      value={m.base_url}
                      onChange={(e) => setModel(i, { base_url: e.target.value })}
                      placeholder={tr("该模型使用的 Base URL（留空同端点）")}
                      aria-label={tr("{id} 的 Base URL", { id: m.id })}
                      spellCheck={false}
                    />
                  )}
                  {m.reasoning_field && <span className="model-note small muted">{tr("推理内容字段 {reasoning_field}，会在多轮对话中回传", { reasoning_field: m.reasoning_field })}</span>}
                </div>
              ))}
            </div>
            {skipped.length > 0 && (
              <details className="skipped">
                <summary className="small">{tr("{length} 个模型暂不支持，未导入", { length: skipped.length })}</summary>
                <ul className="small">
                  {skipped.map((s) => (
                    <li key={s.model.id}>
                      {tr("{id}：{note}", { id: s.model.id, note: s.note })}
                    </li>
                  ))}
                </ul>
              </details>
            )}
            <div className="actions">
              <button type="button" className="link" onClick={() => setDraft({ ...draft, models: [...draft.models, blankModel()] })}>
                {tr("添加模型")}
              </button>
              {draft.protocol === "openai-chat" && draft.has_key && !isNew && (
                <button type="button" className="link" onClick={importModels}>
                  {tr("从服务商获取模型列表")}
                </button>
              )}
            </div>

            {msg && (
              <p className={msg.ok ? "form-ok" : "form-error"} role="status">
                {msg.text}
              </p>
            )}
            <div className="actions">
              <button className="primary" type="submit">
                {isNew ? tr("创建端点") : tr("保存")}
              </button>
              {!isNew && (
                <button type="button" className="danger" onClick={remove}>
                  {tr("删除端点")}
                </button>
              )}
            </div>

            {!isNew && (
              <fieldset className="test-box">
                <legend>{tr("测试连接")}</legend>
                <p className="muted small">{tr("发一个很小的请求，确认 Key 有效、模型能正确调用工具。会产生少量费用。")}{dirty ? tr("请先保存修改。") : ""}</p>
                <div className="row">
                  <label>
                    <span>{tr("模型")}</span>
                    <ModelSelect models={draft.models.map((m) => m.id).filter(Boolean)} value={testModel} onChange={setTestModel} />
                  </label>
                </div>
                <button type="button" className="secondary-neutral" onClick={runTest} disabled={testing || !!dirty || !testModel}>
                  {testing ? tr("测试中…") : tr("开始测试")}
                </button>
                {testResult && (
                  <p className={testResult.ok && testResult.tool_call && !testResult.error ? "form-ok" : "form-error"} role="status">
                    {testResult.error
                      ? tr("失败：{error}", { error: testResult.error })
                      : testResult.tool_call
                        ? tr("连接正常，模型正确调用了工具（{latency_ms} ms）", { latency_ms: testResult.latency_ms })
                        : tr("连接正常，但模型没有调用工具（{latency_ms} ms），可能不适合做智能体。回复：{slice}", { latency_ms: testResult.latency_ms, slice: testResult.text.slice(0, 120) })}
                  </p>
                )}
                {testResult?.vision !== undefined && (
                  <p className="muted small" role="status">
                    {testResult.vision
                      ? tr("看图：能，正确说出了测试图片的颜色。") + (draft.models.find((m) => m.id === testModel)?.vision ? "" : tr("可以勾上这个模型的「识图」，团队用它时就能看截图和图表。"))
                      : tr("看图：不能（{said}）。", { said: (testResult.vision_text ?? "").slice(0, 120) }) + (draft.models.find((m) => m.id === testModel)?.vision ? tr("这个模型勾了「识图」，建议取消。") : "")}
                  </p>
                )}
              </fieldset>
            )}
          </form>
        )}
      </div>
    </section>
    <RunLimitsCard />
    </>
  );
}

// ---- run limits ----

// RunLimitsCard edits the per-run limits and the attachment retention. They are stored in app_settings,
// so saving takes effect for the next run without a restart.
function RunLimitsCard() {
  const [draft, setDraft] = useState<api.RunLimits | null>(null);
  const [msg, setMsg] = useState<{ ok: boolean; text: string } | null>(null);

  useEffect(() => {
    getRunLimits()
      // A backend from before the leader limit sends 0: show the default
      // (max_turns × 3) so saving without touching it keeps the old behaviour.
      .then((l) => setDraft({ ...l, leader_max_turns: l.leader_max_turns || l.max_turns * 3 }))
      .catch((err: Error) => setMsg({ ok: false, text: err.message }));
  }, []);

  const set = (p: Partial<api.RunLimits>) => {
    if (!draft) return;
    const next = { ...draft, ...p };
    // While the leader value is still the derived default (max_turns × 3), keep
    // it in step with the member limit; an explicitly set value is left alone.
    if (p.max_turns !== undefined && draft.leader_max_turns === draft.max_turns * 3) {
      next.leader_max_turns = next.max_turns * 3;
    }
    setDraft(next);
    setMsg(null);
  };

  const save = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!draft) return;
    setMsg(null);
    try {
      const saved = await saveRunLimits(draft);
      setDraft(saved);
      setMsg({ ok: true, text: tr("已保存，对下一次任务与下一次附件清理生效。") });
    } catch (err) {
      setMsg({ ok: false, text: (err as Error).message });
    }
  };

  return (
    <section className="page">
      <form className="card card-pad stack" onSubmit={save}>
        <h2>{tr("运行上限")}</h2>
        <p className="muted small">
          {tr("保存后对下一次开始的任务立即生效，不需要重启。环境变量")} <code>AGENT_MAX_TURNS</code>{tr("、")}<code>RUN_TIMEOUT_MINUTES</code> {tr("只在从未保存过时作为默认值。附件保留时长由后端每小时清理一次时读取，保存后对下一次清理生效。")}
        </p>
        <div className="checks">
          <label className="check">
            <input type="checkbox" checked={!!draft?.turns_unlimited} disabled={!draft} onChange={(e) => set({ turns_unlimited: e.target.checked })} />
            {tr("任务不限回合数")}
          </label>
          <p className="muted small">
            {tr("打开后，队员和队长调用模型的次数不封顶，做完或到了下面的超时分钟数才停；派活时也不再告诉模型「你有几轮」。和主智能体对话时的单次回复仍按「队长/指挥回合数」封顶，因为它没有时长上限。现在还没有成本控制，用量要自己留意。")}
          </p>
        </div>
        <div className="row">
          <label>
            <span>{tr("单次任务的最大回合数（1–200）")}{draft?.turns_unlimited ? tr("：现在不限，关掉上面的开关后生效") : ""}</span>
            <input
              type="number"
              min={1}
              max={200}
              value={draft ? draft.max_turns : ""}
              disabled={!draft || draft.turns_unlimited}
              onChange={(e) => set({ max_turns: Number(e.target.value) })}
            />
          </label>
          <label>
            <span>{tr("队长/指挥回合数（1–600）")}</span>
            <input
              type="number"
              min={1}
              max={600}
              value={draft ? draft.leader_max_turns : ""}
              disabled={!draft}
              onChange={(e) => set({ leader_max_turns: Number(e.target.value) })}
            />
            <span className="muted small">{tr("队员按上面的值；队长与指挥按这个值（不再自动 ×3）。")}</span>
          </label>
          <label>
            <span>{tr("单次任务的超时分钟数（1–1440）")}</span>
            <input
              type="number"
              min={1}
              max={1440}
              value={draft ? draft.timeout_minutes : ""}
              disabled={!draft}
              onChange={(e) => set({ timeout_minutes: Number(e.target.value) })}
            />
          </label>
          <label>
            <span>{tr("附件保留时长（小时，1–720）")}</span>
            <input
              type="number"
              min={1}
              max={720}
              value={draft ? draft.attachment_ttl_hours : ""}
              disabled={!draft}
              onChange={(e) => set({ attachment_ttl_hours: Number(e.target.value) })}
            />
          </label>
          <label>
            <span>{tr("服务重启后，被中断的任务")}</span>
            <select
              value={draft ? draft.restart_resume : "auto"}
              disabled={!draft}
              onChange={(e) => set({ restart_resume: e.target.value })}
            >
              <option value="auto">{tr("自动接着做")}</option>
              <option value="ask">{tr("先暂停，等我确认")}</option>
              <option value="off">{tr("不续跑，标为失败")}</option>
            </select>
            <span className="muted small">
              {tr("不管怎么选：有转账或远程命令中断时结果未知的，一律先暂停等你确认；你自己暂停的任务不会被自动恢复。")}
            </span>
          </label>
          <label>
            <span>{tr("自动接着做的时限（分钟，1–10080）")}</span>
            <input
              type="number"
              min={1}
              max={10080}
              value={draft ? draft.resume_within_minutes : ""}
              disabled={!draft || draft.restart_resume !== "auto"}
              onChange={(e) => set({ resume_within_minutes: Number(e.target.value) })}
            />
            <span className="muted small">{tr("中断超过这个时长的任务改为先暂停，等你确认（现场可能已经变了）。")}</span>
          </label>
        </div>
        <div className="actions">
          <button className="btn" type="submit" disabled={!draft}>
            {tr("保存")}
          </button>
          {msg && (
            <span className={msg.ok ? "form-ok" : "form-error"} role="status">
              {msg.text}
            </span>
          )}
        </div>
      </form>
    </section>
  );
}
