import type * as api from "./gen/api";
import type * as auth from "./gen/auth";
import type * as core from "./gen/core";
import type * as cost from "./gen/cost";
import { tr } from "./i18n";
import { trServer } from "./i18n/server";

export class HttpError extends Error {
  constructor(
    message: string,
    public status: number,
  ) {
    super(message);
  }
}

// Fired on any 401 so the app can return to the login screen.
export const authEvents = new EventTarget();

async function request<T>(path: string, init?: RequestInit): Promise<T> {
  const res = await fetch(path, {
    ...init,
    credentials: "same-origin",
    headers: { "Content-Type": "application/json", "X-Requested-With": "fetch", ...(init?.headers ?? {}) },
  });
  if (res.status === 204) return undefined as T;
  const body = await res.json().catch(() => null);
  if (!res.ok) {
    if (res.status === 401) authEvents.dispatchEvent(new Event("unauthorized"));
    const msg = (body as api.ErrorResponse | null)?.error ?? `HTTP ${res.status}`;
    throw new HttpError(trServer(msg), res.status);
  }
  return body as T;
}

const post = <T>(path: string, body?: unknown) => request<T>(path, { method: "POST", body: JSON.stringify(body ?? {}) });
const put = <T>(path: string, body: unknown) => request<T>(path, { method: "PUT", body: JSON.stringify(body) });
const del = (path: string) => request<void>(path, { method: "DELETE" });
const enc = encodeURIComponent;

// auth
export const authStatus = () => request<api.AuthStatus>("/api/auth/status");
export const setup = (r: api.SetupRequest) => post<api.AuthStatus>("/api/auth/setup", r);
export const login = (r: api.LoginRequest) => post<api.AuthStatus>("/api/auth/login", r);
export const logout = () => post<void>("/api/auth/logout");
export const changePassword = (r: api.ChangePasswordRequest) => post<void>("/api/auth/password", r);

// users
export const listUsers = () => request<auth.User[]>("/api/users");
export const createUser = (r: api.CreateUserRequest) => post<auth.User>("/api/users", r);
export const updateUser = (id: string, r: api.UpdateUserRequest) => put<auth.User>(`/api/users/${enc(id)}`, r);
export const deleteUser = (id: string) => del(`/api/users/${enc(id)}`);

// endpoints
export const listEndpoints = () => request<api.EndpointInfo[]>("/api/endpoints");
export const listEndpointSettings = () => request<api.EndpointSettings[]>("/api/settings/endpoints");
export const createEndpoint = (r: api.SaveEndpointRequest) => post<api.EndpointSettings>("/api/settings/endpoints", r);
export const updateEndpoint = (id: string, r: api.SaveEndpointRequest) => put<api.EndpointSettings>(`/api/settings/endpoints/${enc(id)}`, r);
export const deleteEndpoint = (id: string) => del(`/api/settings/endpoints/${enc(id)}`);
export const testEndpoint = (id: string, model: string) => post<api.TestEndpointResult>(`/api/settings/endpoints/${enc(id)}/test`, { model });
export const listProviderModels = (id: string) => request<api.ModelSuggestion[]>(`/api/settings/endpoints/${enc(id)}/models`);

// whiteboards & knowledge base
/** ?project= for list endpoints; "" lists every project. */
const inProject = (project: string, sep = "?") => (project ? `${sep}project=${enc(project)}` : "");
export const listMissions = (project = "") => request<api.MissionSummary[]>(`/api/missions${inProject(project)}`);
export const getMission = (id: string) => request<api.MissionDetail>(`/api/missions/${enc(id)}`);
export const getReplay = (q: { project?: string; mission?: string }) =>
  request<api.ReplayData>(`/api/replay?${q.mission ? `mission=${enc(q.mission)}` : `project=${enc(q.project ?? "")}`}`);
export const runFiles = (runID: string) => request<api.FileEntry[]>(`/api/runs/${enc(runID)}/files`);
export const fileURL = (runID: string, path: string, asText = false) =>
  `/api/runs/${enc(runID)}/files/raw?path=${enc(path)}${asText ? "&as=text" : ""}`;
export const zipURL = (runID: string, paths: string[] = []) =>
  `/api/runs/${enc(runID)}/files/zip${paths.length ? "?" + paths.map((p) => `path=${enc(p)}`).join("&") : ""}`;
export const searchKB = (q: string, project = "") => request<api.KBHit[]>(`/api/kb/search?q=${enc(q)}${inProject(project, "&")}`);

// prompt layers (project / team)
export const getPromptLayer = (project: string, team?: string) =>
  request<api.PromptLayerRole[]>(`/api/prompt-layers?project=${enc(project)}${team ? `&team=${enc(team)}` : ""}`);
export const savePromptLayer = (r: api.SavePromptLayerRequest) => put<api.PromptLayerRole[]>("/api/prompt-layers", r);
export const promptLayerVersions = (q: { project: string; team?: string; role: string; seat?: string }) => {
  const p = new URLSearchParams();
  for (const [k, v] of Object.entries(q)) if (v) p.set(k, v);
  return request<core.PromptVersion[]>(`/api/prompt-layers/versions?${p}`);
};

// vault
export const getVaultSettings = () => request<api.VaultSettings>("/api/settings/vault");
export const putVaultChains = (cs: core.Chain[]) => put<core.Chain[]>("/api/settings/vault/chains", cs);
export const putVaultRules = (r: core.VaultRules) => put<core.VaultRules>("/api/settings/vault/rules", r);
export const testVaultChain = (c: core.Chain) => post<api.ChainTestResult>("/api/settings/vault/test-chain", c);
export const listWallets = (project = "") => request<core.Wallet[]>(`/api/vault/wallets${inProject(project)}`);
export const createWallet = (r: api.CreateWalletRequest) => post<core.Wallet>("/api/vault/wallets", r);
export const updateWallet = (w: core.Wallet) => put<core.Wallet>(`/api/vault/wallets/${enc(w.id)}`, w);
export const walletBalances = (id: string, fresh = false) => request<core.Balance[]>(`/api/vault/wallets/${enc(id)}/balances${fresh ? "?fresh=1" : ""}`);
export const walletTransfer = (id: string, r: api.WalletTransferRequest) => post<core.WalletTx>(`/api/vault/wallets/${enc(id)}/transfer`, r);
export const listWalletTxs = (q: { project?: string; wallet?: string; status?: string; limit?: number }) => {
  const p = new URLSearchParams();
  for (const [k, v] of Object.entries(q)) if (v) p.set(k, String(v));
  return request<core.WalletTx[]>(`/api/vault/txs?${p}`);
};
export const vaultPending = () => request<api.VaultPending>("/api/vault/pending");
export const approveWalletTx = (id: string, note: string) => post<core.WalletTx>(`/api/vault/txs/${enc(id)}/approve`, { note });
export const rejectWalletTx = (id: string, note: string) => post<core.WalletTx>(`/api/vault/txs/${enc(id)}/reject`, { note });
export const exportWalletKey = (id: string, password: string) => post<api.ExportKeyResult>(`/api/vault/wallets/${enc(id)}/export`, { password });

// remote computers
export const getRemote = () => request<api.RemoteOverview>("/api/settings/remote");
export const createRemote = (c: core.RemoteComputer) => post<core.RemoteComputer>("/api/settings/remote", c);
export const updateRemote = (c: core.RemoteComputer) => put<core.RemoteComputer>(`/api/settings/remote/${enc(c.id)}`, c);
export const deleteRemote = (id: string) => del(`/api/settings/remote/${enc(id)}`);
export const scanRemote = (id: string) => post<api.TrustRequest>(`/api/settings/remote/${enc(id)}/scan`);
export const trustRemote = (id: string, fingerprint: string) => post<core.RemoteComputer>(`/api/settings/remote/${enc(id)}/trust`, { fingerprint });
export const testRemote = (id: string) => post<api.RemoteTestResult>(`/api/settings/remote/${enc(id)}/test`);
export const revokeRemote = (id: string, team: string) => del(`/api/settings/remote/${enc(id)}/grants/${enc(team)}`);

// plugins (MCP servers)
export const getPlugins = () => request<api.PluginOverview>("/api/settings/plugins");
export const createPlugin = (p: api.PluginInput) => post<core.Plugin>("/api/settings/plugins", p);
export const updatePlugin = (p: api.PluginInput) => put<core.Plugin>(`/api/settings/plugins/${enc(p.id)}`, p);
export const deletePlugin = (id: string) => del(`/api/settings/plugins/${enc(id)}`);
export const checkPlugin = (id: string) => post<core.Plugin>(`/api/settings/plugins/${enc(id)}/check`);
export const setPluginPolicy = (id: string, tool: string, policy: core.PluginPolicy) =>
  put<core.Plugin>(`/api/settings/plugins/${enc(id)}/tools/${enc(tool)}`, { policy } satisfies api.PluginPolicyInput);
export const grantPlugin = (id: string, team: string) => put<void>(`/api/settings/plugins/${enc(id)}/grants/${enc(team)}`, {});
export const revokePlugin = (id: string, team: string) => del(`/api/settings/plugins/${enc(id)}/grants/${enc(team)}`);
// plugin calls waiting for a person, on runs
export const listRunApprovals = () => request<core.PendingApproval[]>("/api/approvals");
export const resolveRunApproval = (run: string, approval: string, d: api.ApprovalDecision) =>
  post<void>(`/api/runs/${enc(run)}/approvals/${enc(approval)}`, d);

// prompts
export const listPrompts = () => request<api.PromptRole[]>("/api/settings/prompts");
export const savePrompt = (role: string, r: api.SavePromptRequest) => put<api.PromptRole>(`/api/settings/prompts/${enc(role)}`, r);
export const promptVersions = (role: string) => request<core.DefaultPromptVersion[]>(`/api/settings/prompts/${enc(role)}/versions`);
export const previewPrompt = (role: string, r: api.PromptPreviewRequest) => post<api.PromptPreview>(`/api/settings/prompts/${enc(role)}/preview`, r);

// tools
export const getTools = () => request<api.ToolsOverview>("/api/settings/tools");
export const saveToolSettings = (s: core.ToolSettings) => put<api.ToolsOverview>("/api/settings/tools", s);
export const getToolStats = (days: number) => request<api.ToolStatsResponse>(`/api/settings/tools/stats?days=${days}`);
export const createSearchBackend = (r: api.SaveSearchBackendRequest) => post<core.SearchBackend>("/api/settings/search-backends", r);
export const updateSearchBackend = (id: string, r: api.SaveSearchBackendRequest) => put<core.SearchBackend>(`/api/settings/search-backends/${enc(id)}`, r);
export const deleteSearchBackend = (id: string) => del(`/api/settings/search-backends/${enc(id)}`);
export const testSearchBackend = (id: string, query: string) => post<api.TestSearchResult>(`/api/settings/search-backends/${enc(id)}/test`, { query });

// run limits (per run: model turns per agent task, wall-clock minutes)
export const getRunLimits = () => request<api.RunLimits>("/api/settings/limits");
export const saveRunLimits = (l: api.RunLimits) => put<api.RunLimits>("/api/settings/limits", l);
// How long the backend keeps unsent uploads (hours); the composer expires
// attachment drafts at the same age.
export const getAttachmentTTL = () =>
  request<api.AttachmentTTL>("/api/attachments/ttl").then((r) => r.attachment_ttl_hours);

// teams
export const listTeams = (project = "") => request<core.Team[]>(`/api/teams${inProject(project)}`);
export const cloneTeam = (id: string, r: api.CloneTeamInput) => post<core.Team>(`/api/teams/${enc(id)}/clone`, r);
export const listProjects = () => request<core.Project[]>("/api/projects");
export const getCost = (project: string, days: number) =>
  request<cost.Report>(`/api/cost?days=${days}&tz=${new Date().getTimezoneOffset()}${inProject(project, "&")}`);
export const createProject = (r: api.ProjectInput) => post<core.Project>("/api/projects", r);
export const updateProject = (id: string, r: api.ProjectInput) => put<core.Project>(`/api/projects/${enc(id)}`, r);
/** withData: also delete its teams, tasks, conversations, knowledge and files; otherwise only the project goes and its data stays. */
export const deleteProject = (id: string, withData = false) => del(`/api/projects/${enc(id)}${withData ? "?data=1" : ""}`);
export const createTeam = (t: api.TeamInput) => post<core.Team>("/api/teams", t);
export const updateTeam = (id: string, t: api.TeamInput) => put<core.Team>(`/api/teams/${enc(id)}`, t);
export const deleteTeam = (id: string) => del(`/api/teams/${enc(id)}`);

// runs
export const listRuns = (project = "") => request<core.Run[]>(`/api/runs${inProject(project)}`);
export const getRun = (id: string) => request<api.RunDetail>(`/api/runs/${enc(id)}`);
export const cancelRun = (id: string) => post<{ cancelled: boolean }>(`/api/runs/${enc(id)}/cancel`);
export const pauseRun = (id: string, reason: string) => post<{ paused: boolean }>(`/api/runs/${enc(id)}/pause`, { reason });
export const resumeRun = (id: string, note: string) => post<core.Run>(`/api/runs/${enc(id)}/resume`, { note });
export const replaceMember = (id: string, r: api.ReplaceMemberRequest) => post<api.ReplaceMemberResult>(`/api/runs/${enc(id)}/replace`, r);
export const runAudits = (id: string) => request<core.Audit[]>(`/api/runs/${enc(id)}/audits`);
export const startAudit = (id: string, r: api.StartAuditRequest = {}) => post<core.Run>(`/api/runs/${enc(id)}/audit`, r);
export const listAudits = (project = "") => request<core.Audit[]>(`/api/audits${project ? `?project=${enc(project)}` : ""}`);
export const getProjectAuditor = (id: string) => request<core.ProjectAuditor>(`/api/projects/${enc(id)}/auditor`);
export const setProjectAuditor = (id: string, a: core.ProjectAuditor) => put<core.ProjectAuditor>(`/api/projects/${enc(id)}/auditor`, a);

// model dossier (shapes from internal/dossier; not generated)
export interface DossierEntry extends core.AgentRecord {
  run_created_at: string;
  run_label: string;
  run_team: string;
  run_status: string;
  scores: core.AgentScore[];
  findings: core.AuditFinding[];
}
export interface ScoreDist {
  poor: number;
  fair: number;
  good: number;
}
export interface DossierFacts {
  commands: number;
  failed_commands: number;
  made_up_tool_calls: number;
  other_run_visits: number;
  errors: number;
  blockers: number;
  asks: number;
  replaced_out: number;
  criteria_met: number;
  criteria_claimed: number;
  criteria_unmet: number;
  criteria_unanswered: number;
  audit_high: number;
  audit_medium: number;
  audit_low: number;
  cost_usd: number;
}
export interface DossierTrack {
  track: string;
  duty_kind?: string;
  records: number;
  scored: number;
  dims: Record<string, ScoreDist>;
  facts: DossierFacts;
  on_trial: boolean;
  score?: number;
}
export interface DossierModel {
  model: string;
  endpoints: string[];
  runs: number;
  as_leader: number;
  tracks: DossierTrack[];
  scored: number;
  score?: number;
  rank?: number;
  cost_usd: number;
  last_run_at: string;
}
export interface RunScores {
  entries: DossierEntry[];
  can_score: boolean;
  me: string;
}
export const runScores = (id: string) => request<RunScores>(`/api/runs/${enc(id)}/scores`);
export const putScore = (id: string, s: api.ScoreRequest) => put<RunScores>(`/api/runs/${enc(id)}/scores`, s);
export const deleteScore = (id: string, agent: string, model: string) =>
  request<RunScores>(`/api/runs/${enc(id)}/scores?agent_id=${enc(agent)}&model=${enc(model)}`, { method: "DELETE" });
export const putRecordKind = (id: string, r: api.RecordKindRequest) => put<RunScores>(`/api/runs/${enc(id)}/records/kind`, r);
const projectQ = (project: string) => (project ? `project=${enc(project)}` : "");
export const getDossier = (project = "") => request<{ models: DossierModel[] }>(`/api/dossier?${projectQ(project)}`);
export const getDossierModel = (model: string, project = "") =>
  request<{ model: DossierModel; entries: DossierEntry[] }>(`/api/dossier/model?model=${enc(model)}&${projectQ(project)}`);

// commander & conversations
export const getCommander = () => request<api.CommanderStatus>("/api/commander");
export const setCommander = (c: core.CommanderModel) => put<api.CommanderStatus>("/api/commander", c);
export const currentConversation = (project = "") => request<core.Conversation>(`/api/conversations/current${inProject(project)}`);
export const listConversations = (project = "") => request<core.Conversation[]>(`/api/conversations${inProject(project)}`);
export const createConversation = (r: api.ConversationInput) => post<core.Conversation>("/api/conversations", r);
export const updateConversation = (id: string, r: api.ConversationInput) => put<core.Conversation>(`/api/conversations/${enc(id)}`, r);
export const deleteConversation = (id: string) => del(`/api/conversations/${enc(id)}`);
export const conversationHistory = (id: string, before: number, exchanges: number) =>
  request<api.ConversationHistory>(`/api/conversations/${enc(id)}/history?before=${before}&exchanges=${exchanges}`);
export const sendMessage = (id: string, text: string, attachments: string[] = []) =>
  post<{ accepted: boolean }>(`/api/conversations/${enc(id)}/messages`, { text, attachments } satisfies api.SendMessageRequest);

/** Messages waiting for the Commander's current reply to end. */
export const listQueue = (id: string) => request<api.QueuedMessages>(`/api/conversations/${enc(id)}/queue`);
/** Rewrites the waiting messages: order is priority, texts can be edited, IDs left out are removed. */
export const setQueue = (id: string, items: api.QueuedMessage[]) =>
  put<api.QueuedMessages>(`/api/conversations/${enc(id)}/queue`, { items } satisfies api.SetQueueRequest);

/** Uploads a file for the next message, reporting progress (0–1). */
export function uploadAttachment(convID: string, file: Blob, name: string, onProgress?: (p: number) => void): Promise<core.Attachment> {
  return new Promise((resolve, reject) => {
    const xhr = new XMLHttpRequest();
    xhr.open("POST", `/api/conversations/${enc(convID)}/attachments`);
    xhr.setRequestHeader("X-Requested-With", "fetch");
    xhr.upload.onprogress = (e) => e.lengthComputable && onProgress?.(e.loaded / e.total);
    xhr.onload = () => {
      let body: unknown = null;
      try {
        body = JSON.parse(xhr.responseText);
      } catch {
        /* not JSON */
      }
      if (xhr.status >= 200 && xhr.status < 300) resolve(body as core.Attachment);
      else {
        if (xhr.status === 401) authEvents.dispatchEvent(new Event("unauthorized"));
        reject(new HttpError(trServer((body as api.ErrorResponse | null)?.error ?? "") || tr("上传失败（HTTP {status}）", { status: xhr.status }), xhr.status));
      }
    };
    xhr.onerror = () => reject(new HttpError(tr("上传失败：网络错误"), 0));
    const form = new FormData();
    form.append("file", file, name);
    xhr.send(form);
  });
}
export const deleteAttachment = (id: string) => del(`/api/attachments/${enc(id)}`);
export const attachmentURL = (id: string) => `/api/attachments/${enc(id)}`;
export const cancelReply = (id: string) => post<{ cancelled: boolean }>(`/api/conversations/${enc(id)}/cancel`);
export const resolveApproval = (id: string, approval: string, d: api.ApprovalDecision) =>
  post<{ ok: boolean }>(`/api/conversations/${enc(id)}/approvals/${enc(approval)}`, d);

export type Scope = "run" | "conversation";

/** tail: on a first connect to a conversation, only its last tail exchanges. */
export function wsURL(scope: Scope, id: string, after: number, tail = 0): string {
  const proto = location.protocol === "https:" ? "wss" : "ws";
  return `${proto}://${location.host}/api/ws?${scope}=${enc(id)}&after=${after}${tail && !after ? `&tail=${tail}` : ""}`;
}

// platform notices
export type StartupNotice = {
  id: string;
  started_at: string;
  pid: number;
  reason: "cold" | "restart";
  recovered: number;
  /** the Commander's one-line report about this start (empty if disabled or failed) */
  commander_note?: string;
  commander_model?: string;
  commander_tokens?: number;
  commander_cost_usd?: number;
  commander_error?: string;
  commander_at?: string | null;
  created_at: string;
};
export const startupNotices = () => request<StartupNotice[]>("/api/notices/startup");


// ---- knowledge base as a browsable place (the sandbox draws it as a library) ----
// Two read-only endpoints, see internal/api/kb.go. Permission is decided by the
// server (kb_can_read), so `total` is already "how many you may see".

export type KBKind = "lesson" | "summary" | "progress" | "note" | "detail" | "conv_summary";
export type KBScopeName = "project" | "team" | "agent" | "commander";

/** One row of the list: metadata only, no body. */
export type KBEntrySummary = {
  ref: string;
  title: string;
  kind: KBKind;
  scope: KBScopeName;
  project_id: string;
  team_id?: string;
  token_count: number;
  status: string;
  source_count: number;
  created_at: string;
  meta?: unknown;
  /** How often agents met the entry; absent when nobody has yet. */
  usage?: KBUsage;
};

/** How often agents met an entry (kb_access_log): in kb_search results, read with kb_read, read from another project. */
export type KBUsage = { search_hits: number; reads: number; cross_project_reads: number };

export type KBEntryList = {
  entries: KBEntrySummary[];
  total: number;
  truncated: boolean;
  limit: number;
  offset: number;
};

export type KBEntryFull = {
  ref: string;
  id: string;
  title: string;
  kind: KBKind;
  scope: KBScopeName;
  project_id: string;
  team_id?: string;
  agent_id?: string;
  owner_user_id?: string;
  run_id?: string;
  mission_id?: string;
  body: string;
  token_count: number;
  status: string;
  searchable: boolean;
  dedupe_key?: string;
  folded_into?: string;
  superseded_by?: string;
  compressed_at?: string;
  meta?: unknown;
  created_at: string;
  updated_at: string;
  /** Shared with every project by an admin (project-level entries only). */
  shared_at?: string;
  /** A person reviewed it: shared it, or kept it in its project. */
  reviewed_at?: string;
};

export type KBSourceRef = { kind: string; ref: string; live: boolean };

/** Share a project-level entry with every project, or take it back (admin). */
export const reviewKBEntry = (ref: string) =>
  post<{ ref: string; reviewed_at?: string }>(`/api/kb/entries/${enc(ref)}/review`, {});

export const shareKBEntry = (ref: string, shared: boolean) =>
  post<{ ref: string; shared_at?: string }>(`/api/kb/entries/${enc(ref)}/share`, { shared });

export type KBEntryDetail = {
  entry: KBEntryFull;
  sources: KBSourceRef[];
  degraded: boolean;
  usage?: KBUsage;
};

/** Query for the list. Empty strings / undefined are simply not sent. */
export type KBListParams = {
  project?: string;
  kind?: KBKind | KBKind[];
  scope?: KBScopeName;
  q?: string;
  limit?: number;
  offset?: number;
};

export function listKBEntries(params: KBListParams = {}): Promise<KBEntryList> {
  const qs = new URLSearchParams();
  if (params.project) qs.set("project", params.project);
  if (params.kind) qs.set("kind", Array.isArray(params.kind) ? params.kind.join(",") : params.kind);
  if (params.scope) qs.set("scope", params.scope);
  if (params.q) qs.set("q", params.q);
  if (params.limit) qs.set("limit", String(params.limit));
  if (params.offset) qs.set("offset", String(params.offset));
  const tail = qs.toString();
  return request<KBEntryList>(`/api/kb/entries${tail ? `?${tail}` : ""}`);
}

/** One entry with its body and the sources it was built from. */
export const getKBEntry = (ref: string) => request<KBEntryDetail>(`/api/kb/entries/${enc(ref)}`);

// Topics (internal/kb/topics.go): CWE View-699 and ACM CCS 2012, for labels.
export type KBTopic = { id: string; name: string; zh: string; group?: string; vocab: "CWE" | "ACM"; href: string };
export const listKBTopics = () => request<KBTopic[]>("/api/kb/topics");

// Skills (internal/api/skills.go): ways of doing a kind of work, distilled
// from reviewed lessons and handed to the agents of the projects that enable them.
export type SkillStatus = "drafting" | "pending" | "active" | "failed" | "retired";
export type Skill = {
  id: string;
  name: string;
  title: string;
  description: string;
  body?: string;
  references_md?: string;
  status: SkillStatus;
  origin: "internal" | "imported";
  theme: string;
  topics: string[];
  version: number;
  error?: string;
  meta?: {
    model?: string;
    cost_usd?: number;
    skipped?: string;
    checks?: { step: string; cited?: string[]; unknown?: string[] }[];
    /** Imported: what the import check marked, and departures from the spec. */
    flags?: SkillFlag[];
    notes?: string[];
    original_name?: string;
    compatibility?: string;
  };
  /** Imported: where from, a fingerprint of the files, the licence. */
  source?: string;
  fingerprint?: string;
  license?: string;
  created_at: string;
  updated_at: string;
  reviewed_at?: string;
  source_count: number;
  reads: number;
  /** Projects that hand it to their agents. */
  projects?: string[];
};
export type SkillLesson = { ref: string; title: string; topics: string[]; project_name: string; live: boolean };
export type SkillFlag = { path: string; line?: number; kind: string; text: string };
export type SkillFile = { path: string; size: number; sha256: string; text: boolean };
export type SkillDetail = { skill: Skill; skill_md: string; lessons: SkillLesson[]; files: SkillFile[] };
export type SkillImportResult = { skill: Skill; flags: SkillFlag[]; notes?: string[] };
export type SkillCandidate = {
  ref: string;
  title: string;
  excerpt: string;
  project_name?: string;
  mission?: string;
  topics?: string[];
  score: number;
  created_at: string;
};

export const listSkills = (retired = false) => request<Skill[]>(`/api/skills${retired ? "?retired=1" : ""}`);
export const getSkill = (id: string) => request<SkillDetail>(`/api/skills/${enc(id)}`);
export const skillCandidates = (q: string) => request<SkillCandidate[]>(`/api/skills/candidates?q=${enc(q)}`);
export const draftSkill = (theme: string, lesson_refs: string[]) => post<Skill>("/api/skills", { theme, lesson_refs });
export const redraftSkill = (id: string) => post<Skill>(`/api/skills/${enc(id)}/redraft`);
export const reviewSkill = (id: string) => post<Skill>(`/api/skills/${enc(id)}/review`);
export const retireSkill = (id: string) => post<Skill>(`/api/skills/${enc(id)}/retire`);
/** Import a skill folder from GitHub. */
export const importSkillURL = (url: string) => post<SkillImportResult>("/api/skills/import", { url });

/** Import an uploaded zip of a skill folder, or a lone SKILL.md. */
export async function importSkillFile(file: File): Promise<SkillImportResult> {
  const fd = new FormData();
  fd.append("file", file);
  const res = await fetch("/api/skills/import", {
    method: "POST",
    body: fd,
    credentials: "same-origin",
    headers: { "X-Requested-With": "fetch" },
  });
  const body = await res.json().catch(() => null);
  if (!res.ok) {
    if (res.status === 401) authEvents.dispatchEvent(new Event("unauthorized"));
    throw new HttpError(trServer((body as api.ErrorResponse | null)?.error ?? `HTTP ${res.status}`), res.status);
  }
  return body as SkillImportResult;
}

export const setProjectSkill = (project: string, skill: string, enabled: boolean) =>
  put<{ enabled: boolean }>(`/api/projects/${enc(project)}/skills/${enc(skill)}`, { enabled });
