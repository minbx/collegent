// Skills: ways of doing a kind of work, distilled from reviewed lessons
// (internal/lessons/lessonmod/skill.go). A person picks the lessons on a theme, the
// platform drafts SKILL.md, a person reviews it, and each project decides
// which skills its agents get.
import { useCallback, useEffect, useState } from "react";
import ReactMarkdown from "react-markdown";
import remarkGfm from "remark-gfm";
import {
  draftSkill,
  getSkill,
  importSkillFile,
  importSkillURL,
  listSkills,
  redraftSkill,
  retireSkill,
  reviewSkill,
  setProjectSkill,
  skillCandidates,
  type Skill,
  type SkillCandidate,
  type SkillDetail,
  type SkillImportResult,
} from "./api";
import { ago } from "./format";
import { useProject } from "./project";
import { TopicChip, useTopics } from "./topics";
import { Card, PageHeader } from "./ui";
import { tr } from "./i18n";

const statusLabel: Record<string, string> = {
  drafting: tr("起草中"),
  pending: tr("待审核"),
  active: tr("可用"),
  failed: tr("起草失败"),
  retired: tr("已停用"),
};
const statusTone: Record<string, string> = {
  drafting: "info",
  pending: "warning",
  active: "success",
  failed: "danger",
  retired: "neutral",
};

const MAX_LESSONS = 12;

function errText(e: unknown): string {
  return e instanceof Error ? e.message : String(e);
}

/** Pick reviewed lessons on a theme and ask the platform for a draft. */
function NewSkill({ onDrafted }: { onDrafted: (k: Skill) => void }) {
  const topics = useTopics();
  const [theme, setTheme] = useState("");
  const [cands, setCands] = useState<SkillCandidate[] | null>(null);
  const [picked, setPicked] = useState<string[]>([]);
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState("");
  const find = async (q: string) => {
    setBusy(true);
    setErr("");
    try {
      const cs = await skillCandidates(q);
      setCands(cs);
      setPicked((p) => p.filter((r) => cs.some((c) => c.ref === r)));
    } catch (e) {
      setErr(errText(e));
    } finally {
      setBusy(false);
    }
  };
  const toggle = (ref: string) =>
    setPicked((p) => (p.includes(ref) ? p.filter((r) => r !== ref) : p.length < MAX_LESSONS ? [...p, ref] : p));
  const draft = async () => {
    setBusy(true);
    setErr("");
    try {
      const k = await draftSkill(theme.trim(), picked);
      setPicked([]);
      setCands(null);
      setTheme("");
      onDrafted(k);
    } catch (e) {
      setErr(errText(e));
    } finally {
      setBusy(false);
    }
  };
  return (
    <Card
      title={tr("从教训提炼一个 Skill")}
      description={tr("输入主题，平台列出所有项目里已审核的相关教训；勾选要用的几条，平台用主智能体的模型起草，起草好了等人审核。")}
    >
      <form
        className="skill-find"
        onSubmit={(e) => {
          e.preventDefault();
          find(theme);
        }}
      >
        <input
          value={theme}
          onChange={(e) => setTheme(e.target.value)}
          placeholder={tr("主题，例如：界面设计，配色，可访问性（逗号分开的每一项都会去找）")}
          aria-label={tr("主题")}
        />
        <button type="submit" className="secondary-neutral" disabled={busy}>
          {tr("找教训")}
        </button>
        <button type="button" className="secondary-neutral" disabled={busy} onClick={() => find("")}>
          {tr("列出全部已审核教训")}
        </button>
      </form>
      {cands && cands.length === 0 && <p className="muted small">{tr("没有找到已审核的相关教训。教训要先在知识库里审核过才能用。")}</p>}
      {cands && cands.length > 0 && (
        <>
          <ul className="skill-cands">
            {cands.map((c) => (
              <li key={c.ref} className={picked.includes(c.ref) ? "picked" : ""}>
                <label>
                  <input
                    type="checkbox"
                    checked={picked.includes(c.ref)}
                    onChange={() => toggle(c.ref)}
                    disabled={!picked.includes(c.ref) && picked.length >= MAX_LESSONS}
                  />
                  <span className="skill-cand-text">
                    <strong>{c.title}</strong>
                    <span className="muted small">
                      {c.project_name && tr("项目 {project_name} · ", { project_name: c.project_name })}
                      {c.mission && tr("任务 {mission} · ", { mission: c.mission })}
                      {ago(c.created_at)} · <code>{c.ref}</code>
                    </span>
                    {c.excerpt && <span className="small">{c.excerpt}</span>}
                  </span>
                </label>
                {(c.topics ?? []).length > 0 && (
                  <span className="skill-cand-topics">
                    {(c.topics ?? []).map((t) => (
                      <TopicChip key={t} id={t.split(" ")[0]} m={topics} />
                    ))}
                  </span>
                )}
              </li>
            ))}
          </ul>
          <div className="skill-draft-bar">
            <span className="muted small">
              {tr("已选 {length} 条（最多 {MAX_LESSONS} 条）", { length: picked.length, MAX_LESSONS })}
            </span>
            <button type="button" className="primary" disabled={busy || picked.length === 0 || theme.trim() === ""} onClick={draft}>
              {busy ? tr("正在提交…") : tr("让平台起草")}
            </button>
            {theme.trim() === "" && picked.length > 0 && <span className="muted small">{tr("先写上主题")}</span>}
          </div>
        </>
      )}
      {err && <p className="kb-error small">{err}</p>}
    </Card>
  );
}

/** Bring a skill in from outside: an uploaded zip or SKILL.md, or a GitHub folder. */
function ImportSkill({ onImported }: { onImported: (r: SkillImportResult) => void }) {
  const [url, setUrl] = useState("");
  const [file, setFile] = useState<File | null>(null);
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState("");
  const [done, setDone] = useState<SkillImportResult | null>(null);
  const run = async (f: () => Promise<SkillImportResult>) => {
    setBusy(true);
    setErr("");
    setDone(null);
    try {
      const r = await f();
      setDone(r);
      setUrl("");
      setFile(null);
      onImported(r);
    } catch (e) {
      setErr(errText(e));
    } finally {
      setBusy(false);
    }
  };
  return (
    <Card
      title={tr("导入外部 Skill")}
      description={tr("Agent Skills 格式（一个带 SKILL.md 的文件夹）。导入后先是「待审核」：管理员看过来源、文件和平台标出的可疑内容，审核通过后项目才能启用。")}
    >
      <div className="skill-import">
        <form
          className="skill-find"
          onSubmit={(e) => {
            e.preventDefault();
            if (url.trim()) run(() => importSkillURL(url.trim()));
          }}
        >
          <input
            value={url}
            onChange={(e) => setUrl(e.target.value)}
            placeholder={tr("GitHub 目录地址，如 https://github.com/anthropics/skills/tree/main/skills/frontend-design")}
            aria-label={tr("GitHub 目录地址")}
          />
          <button type="submit" className="secondary-neutral" disabled={busy || !url.trim()}>
            {busy && url ? tr("正在下载…") : tr("从 GitHub 导入")}
          </button>
        </form>
        <form
          className="skill-find"
          onSubmit={(e) => {
            e.preventDefault();
            if (file) run(() => importSkillFile(file));
          }}
        >
          <input type="file" accept=".zip,.md" onChange={(e) => setFile(e.target.files?.[0] ?? null)} aria-label={tr("skill 的 zip 或 SKILL.md")} />
          <button type="submit" className="secondary-neutral" disabled={busy || !file}>
            {tr("上传导入")}
          </button>
        </form>
        <p className="muted small">
          {tr("zip 里放 skill 文件夹（SKILL.md 在根目录或唯一的一层文件夹里）；单个文件就选 SKILL.md。每个文件最大 1 MiB，总共最大 4 MiB、100 个文件，超过的直接拒绝。")}
        </p>
      </div>
      {done && (
        <p className="small">
          {tr("已导入「{name}」，等待审核。", { name: done.skill.name })}
          {done.flags.length > 0 ? <span className="crit-problem"> {tr("平台标出了 {length} 处要看的地方。", { length: done.flags.length })}</span> : tr(" 平台没有标出可疑内容。")}
        </p>
      )}
      {err && <p className="kb-error small">{err}</p>}
    </Card>
  );
}

function fmtSize(n: number): string {
  return n < 1024 ? `${n} B` : `${(n / 1024).toFixed(1)} KiB`;
}

/** What a reviewer of an imported skill should see first. */
function ImportFacts({ d }: { d: SkillDetail }) {
  const k = d.skill;
  const flags = k.meta?.flags ?? [];
  return (
    <div className="skill-import-facts small">
      <dl>
        <dt>{tr("来源")}</dt>
        <dd>{k.source?.startsWith("https://") ? <a href={k.source} target="_blank" rel="noreferrer noopener">{k.source}</a> : k.source}</dd>
        <dt>{tr("指纹")}</dt>
        <dd>
          <code title={k.fingerprint}>{k.fingerprint?.slice(0, 16)}…</code>{tr("（全部文件的 sha256，同样的文件导入两次会被拒绝）")}
        </dd>
        <dt>{tr("许可证")}</dt>
        <dd>{k.license || <span className="crit-problem">{tr("没有写")}</span>}</dd>
        {k.meta?.original_name && k.meta.original_name !== k.name && (
          <>
            <dt>{tr("原名")}</dt>
            <dd>
              {tr("{original_name}（平台上已有同名的，改成了", { original_name: k.meta.original_name })} <code>{k.name}</code>{tr("）")}
            </dd>
          </>
        )}
      </dl>
      {(k.meta?.notes ?? []).length > 0 && (
        <ul className="skill-notes">
          {(k.meta?.notes ?? []).map((n) => (
            <li key={n}>{n}</li>
          ))}
        </ul>
      )}
      <div>
        <strong>{tr("平台标出的地方（{length}）", { length: flags.length })}</strong>
        <span className="muted">{tr("：只是提示，不是结论；正常的安装说明也可能被标出。")}</span>
      </div>
      {flags.length > 0 && (
        <ul className="skill-flags">
          {flags.map((f, i) => (
            <li key={i}>
              <span className="badge badge-warning">{f.kind}</span> <code>{f.path}{f.line ? `:${f.line}` : ""}</code> {f.text}
            </li>
          ))}
        </ul>
      )}
      <details>
        <summary>{tr("文件（{length}）", { length: d.files.length })}</summary>
        <ul className="skill-files">
          {d.files.map((f) => (
            <li key={f.path}>
              <code>{f.path}</code> <span className="muted">{fmtSize(f.size)}{f.text ? "" : tr(" · 二进制，智能体读不到")}</span>
            </li>
          ))}
        </ul>
      </details>
    </div>
  );
}

/** One skill opened: SKILL.md, the citation checks, the lessons, actions. */
function SkillOpen({
  id,
  canEdit,
  canReview,
  onChanged,
}: {
  id: string;
  canEdit: boolean;
  canReview: boolean;
  onChanged: () => void;
}) {
  const topics = useTopics();
  const [d, setD] = useState<SkillDetail | null>(null);
  const [err, setErr] = useState("");
  const [busy, setBusy] = useState(false);
  const [show, setShow] = useState<"skill" | "refs" | "raw">("skill");
  const load = useCallback(() => {
    getSkill(id)
      .then(setD)
      .catch((e) => setErr(errText(e)));
  }, [id]);
  useEffect(() => {
    load();
  }, [load]);
  useEffect(() => {
    if (d?.skill.status !== "drafting") return;
    const t = window.setInterval(load, 4000);
    return () => window.clearInterval(t);
  }, [d?.skill.status, load]);
  const act = async (f: () => Promise<unknown>) => {
    setBusy(true);
    setErr("");
    try {
      await f();
      load();
      onChanged();
    } catch (e) {
      setErr(errText(e));
    } finally {
      setBusy(false);
    }
  };
  if (!d) return <div className="skill-open muted small">{err || tr("正在读取…")}</div>;
  const k = d.skill;
  const imported = k.origin === "imported";
  const unbacked = (k.meta?.checks ?? []).filter((c) => (c.cited ?? []).length === 0);
  const dropped = (k.meta?.checks ?? []).flatMap((c) => c.unknown ?? []);
  return (
    <div className="skill-open">
      {k.status === "drafting" && <p className="muted small">{tr("平台正在起草，通常一两分钟。这一页会自己刷新。")}</p>}
      {k.status === "failed" && <p className="kb-error small">{tr("起草失败：{error}", { error: k.error })}</p>}
      {imported && <ImportFacts d={d} />}
      {(k.status === "pending" || k.status === "active" || k.status === "retired") && (
        <>
          {!imported && <div className="skill-checks small">
            <span>{tr("依据 {length} 条已审核教训", { length: d.lessons.length })}</span>
            {unbacked.length > 0 ? (
              <span className="crit-problem">{tr("没有依据的步骤：")}{unbacked.map((c) => c.step).join(tr("、"))}</span>
            ) : (
              <span>{tr("每一步都引用了给出的教训")}</span>
            )}
            {dropped.length > 0 && <span className="crit-problem">{tr("平台删去的编号（不在给出的教训里）：")}{dropped.join(tr("、"))}</span>}
            {k.meta?.model && (
              <span className="muted">
                {tr("起草模型 {model} {p}", { model: k.meta.model, p: k.meta.cost_usd ? ` · $${k.meta.cost_usd.toFixed(4)}` : "" })}
              </span>
            )}
          </div>}
          <div className="skill-tabs" role="tablist">
            {(
              [
                ["skill", "SKILL.md"],
                ["refs", "references/lessons.md"],
                ["raw", tr("原文")],
              ] as const
            )
              .filter(([v]) => !(imported && v === "refs"))
              .map(([v, label]) => (
              <button key={v} type="button" role="tab" aria-selected={show === v} className={show === v ? "active" : ""} onClick={() => setShow(v)}>
                {label}
              </button>
            ))}
          </div>
          {show === "skill" && (
            <div className="prose skill-md">
              <ReactMarkdown remarkPlugins={[remarkGfm]}>{k.body ?? ""}</ReactMarkdown>
            </div>
          )}
          {show === "refs" && (
            <div className="prose skill-md">
              <ReactMarkdown remarkPlugins={[remarkGfm]}>{k.references_md ?? ""}</ReactMarkdown>
            </div>
          )}
          {show === "raw" && <pre className="kb-body skill-raw">{d.skill_md}</pre>}
        </>
      )}
      {!imported && <div className="skill-lessons small">
        <span className="muted">{tr("依据的教训：")}</span>
        {d.lessons.map((l) => (
          <span key={l.ref} className={l.live ? "" : "muted"} title={l.live ? "" : tr("这条教训后来被归档或删除了；做法里保留着它当时的原文")}>
            {tr("{title}（{p}，", { title: l.title, p: l.project_name || "?" })}<code>{l.ref}</code>{tr("）")}
          </span>
        ))}
      </div>}
      {k.topics.length > 0 && (
        <div className="skill-topics">
          {k.topics.map((t) => (
            <TopicChip key={t} id={t} m={topics} />
          ))}
        </div>
      )}
      <div className="skill-actions">
        {canReview && k.status === "pending" && (
          <button type="button" className="primary" disabled={busy} onClick={() => act(() => reviewSkill(k.id))}>
            {tr("审核通过")}
          </button>
        )}
        {canEdit && !imported && (k.status === "pending" || k.status === "failed") && (
          <button type="button" className="secondary-neutral" disabled={busy} onClick={() => act(() => redraftSkill(k.id))}>
            {tr("重新起草")}
          </button>
        )}
        {canReview && k.status !== "retired" && (
          <button
            type="button"
            className="danger"
            disabled={busy}
            onClick={() => {
              if (confirm(tr("停用「{p}」？所有项目都不再把它交给智能体。", { p: k.title || k.name }))) act(() => retireSkill(k.id));
            }}
          >
            {tr("停用")}
          </button>
        )}
        {k.status === "pending" && !canReview && <span className="muted small">{tr("等管理员审核")}</span>}
      </div>
      {err && <p className="kb-error small">{err}</p>}
    </div>
  );
}

export function SkillsPage({ canEdit, canReview }: { canEdit: boolean; canReview: boolean }) {
  const { current, project, name } = useProject();
  const topics = useTopics();
  const [skills, setSkills] = useState<Skill[] | null>(null);
  const [retired, setRetired] = useState(false);
  const [open, setOpen] = useState<string | null>(null);
  const [err, setErr] = useState("");
  const load = useCallback(() => {
    listSkills(retired)
      .then(setSkills)
      .catch((e) => setErr(errText(e)));
  }, [retired]);
  useEffect(() => {
    load();
  }, [load]);
  const drafting = (skills ?? []).some((k) => k.status === "drafting");
  useEffect(() => {
    if (!drafting) return;
    const t = window.setInterval(load, 5000);
    return () => window.clearInterval(t);
  }, [drafting, load]);
  const toggle = async (k: Skill, on: boolean) => {
    setErr("");
    try {
      await setProjectSkill(current, k.id, on);
      load();
    } catch (e) {
      setErr(errText(e));
    }
  };
  const enabledHere = (skills ?? []).filter((k) => current && (k.projects ?? []).includes(current)).length;
  return (
    <div className="page skills-page">
      <PageHeader
        crumbs={[{ label: tr("知识库"), href: "#/kb" }, { label: "Skill" }]}
        title="Skill"
        description={
          <>
            {tr("教训是某次任务里发生了什么；Skill 是下次遇到这类工作该怎么做。Skill 有两种来源：从已审核的教训提炼，或者从外面导入（zip、SKILL.md、GitHub 目录）。两种都要经人审核才能用；每个项目自己决定把哪些 Skill 交给它的智能体。 智能体开工时只看到名字和简介，用到时再读全文。格式遵循 Agent Skills 规范（agentskills.io），和 Claude Code、Codex 等工具用的是同一种。")}
          </>
        }
        meta={
          current ? (
            <span>
              {tr("当前项目「{p}」启用了 {enabledHere} 个", { p: project?.name ?? name(current), enabledHere })}
            </span>
          ) : (
            <span>{tr("要给项目启用 Skill，先在左上角选一个项目")}</span>
          )
        }
        actions={
          <label className="small">
            <input type="checkbox" checked={retired} onChange={(e) => setRetired(e.target.checked)} /> {tr("显示已停用的")}
          </label>
        }
      />
      {canEdit && (
        <NewSkill
          onDrafted={(k) => {
            load();
            setOpen(k.id);
          }}
        />
      )}
      {canEdit && (
        <ImportSkill
          onImported={(r) => {
            load();
            setOpen(r.skill.id);
          }}
        />
      )}
      {err && <p className="kb-error small">{err}</p>}
      <Card title={tr("全部 Skill")} flush>
        {skills === null ? (
          <p className="muted small pad">{tr("正在读取…")}</p>
        ) : skills.length === 0 ? (
          <p className="muted small pad">{tr("还没有 Skill。")}{canEdit ? tr("在上面从已审核的教训提炼一个，或者导入外部的。") : ""}</p>
        ) : (
          <ul className="skill-list">
            {skills.map((k) => {
              const on = !!current && (k.projects ?? []).includes(current);
              return (
                <li key={k.id} className={open === k.id ? "open" : ""}>
                  <div className="skill-row">
                    <button type="button" className="skill-row-main" onClick={() => setOpen(open === k.id ? null : k.id)} aria-expanded={open === k.id}>
                      <span className="skill-row-head">
                        <span className={`badge badge-${statusTone[k.status] ?? "neutral"}`}>{statusLabel[k.status] ?? k.status}</span>
                        <span className={`kb-chip ${k.origin === "imported" ? "skill-origin-imported" : ""}`}>
                          {k.origin === "imported" ? tr("外部导入") : tr("平台提炼")}
                        </span>
                        <strong>{k.title || k.theme}</strong>
                        {k.name && <code className="small">{k.name}</code>}
                      </span>
                      {k.description && <span className="small">{k.description}</span>}
                      <span className="muted small">
                        {k.origin === "imported" ? tr("来自 {source}", { source: k.source }) : tr("主题「{theme}」 · 依据 {source_count} 条教训", { theme: k.theme, source_count: k.source_count })} {tr("· 被读 {reads} 次 · {length} 个项目启用 ·{p} {ago}", { reads: k.reads, length: (k.projects ?? []).length, p: " ", ago: ago(k.updated_at) })}
                      </span>
                    </button>
                    <span className="skill-row-side">
                      {k.topics.map((t) => (
                        <TopicChip key={t} id={t} m={topics} />
                      ))}
                      {canEdit && current && k.status === "active" && (
                        <label className="skill-enable small" title={tr("开了以后，这个项目新开的任务里，每个智能体都会看到它的名字和简介")}>
                          <input type="checkbox" checked={on} onChange={(e) => toggle(k, e.target.checked)} /> {tr("本项目启用")}
                        </label>
                      )}
                    </span>
                  </div>
                  {open === k.id && <SkillOpen id={k.id} canEdit={canEdit} canReview={canReview} onChanged={load} />}
                </li>
              );
            })}
          </ul>
        )}
      </Card>
    </div>
  );
}
