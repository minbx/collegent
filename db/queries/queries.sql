-- name: CreateRun :one
INSERT INTO runs (status, endpoint, model, prompt, kind, team_id, team_name, team_snapshot, created_by, contest_id, tool_snapshot, mission_id, label, stage, project_id)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15)
RETURNING *;

-- name: SetRunReport :exec
UPDATE runs SET report = $2 WHERE id = $1;

-- name: FinishRun :exec
UPDATE runs
SET status = $2, final_text = $3, error = $4, usage = $5, cost_usd = $6, finished_at = CASE WHEN $2 = 'paused' THEN NULL ELSE now() END
WHERE id = $1;

-- name: SetRunPauseReason :exec
-- Why an operator paused a run; shown in the UI and cleared by the resume.
UPDATE runs SET pause_reason = $2 WHERE id = $1;

-- name: SaveAgentHistory :exec
INSERT INTO agent_histories (run_id, agent_id, endpoint, model, history, updated_at)
VALUES ($1, $2, $3, $4, $5, now())
ON CONFLICT (run_id, agent_id) DO UPDATE
SET endpoint = EXCLUDED.endpoint, model = EXCLUDED.model, history = EXCLUDED.history, updated_at = now();

-- name: SetNASFileOrigin :exec
INSERT INTO nas_files (run_id, path, agent_id, how, computer, updated_at)
VALUES ($1, $2, $3, $4, $5, now())
ON CONFLICT (run_id, path) DO UPDATE
SET agent_id = EXCLUDED.agent_id, how = EXCLUDED.how, computer = EXCLUDED.computer, updated_at = now();

-- name: ListNASFileOrigins :many
SELECT path, agent_id, how, computer, updated_at FROM nas_files WHERE run_id = $1;

-- name: ListAgentHistories :many
SELECT agent_id, endpoint, model, history, updated_at FROM agent_histories WHERE run_id = $1;

-- name: DeleteAgentHistory :exec
DELETE FROM agent_histories WHERE run_id = $1 AND agent_id = $2;

-- name: SetRunUsage :exec
-- The running total of a run that is still going, so lists show it live.
UPDATE runs SET usage = $2, cost_usd = $3 WHERE id = $1 AND status = 'running';

-- name: SetRunTeamSnapshot :exec
-- A member was replaced: the run's roster as it now stands.
UPDATE runs SET team_snapshot = $2 WHERE id = $1;

-- name: ListRunEventsOfAgentType :many
-- One agent's events of one type in a run, oldest first.
SELECT id, ts, run_id, agent_id, parent_id, type, payload
FROM events
WHERE run_id = $1 AND agent_id = $2 AND type = $3
ORDER BY id;

-- name: ReopenRun :one
-- Puts a finished or paused run back to running (resume); returns how many
-- rows changed. The pause reason is history now: the run.resumed event keeps it.
WITH re AS (
    UPDATE runs SET status = 'running', error = '', finished_at = NULL, pause_reason = NULL, progress_snapshot = NULL
    WHERE id = @id::uuid AND status <> 'running'
    RETURNING id
)
SELECT count(*)::int FROM re;

-- name: ReopenMission :exec
-- A reopened mission will end again and owe a new end notice.
UPDATE missions SET finished_at = NULL, notified_at = NULL WHERE id = $1;

-- name: GetRun :one
SELECT * FROM runs WHERE id = $1;

-- name: ListRuns :many
SELECT * FROM runs WHERE (sqlc.narg('project')::uuid IS NULL OR project_id = sqlc.narg('project'))
ORDER BY created_at DESC LIMIT sqlc.arg('lim');

-- name: MarkInterruptedRuns :many
UPDATE runs SET status = 'failed', error = $1, finished_at = now()
WHERE status = 'running'
RETURNING id, usage, cost_usd;

-- name: InsertEvent :one
INSERT INTO events (run_id, conversation_id, agent_id, parent_id, type, payload)
VALUES ($1, $2, $3, $4, $5, $6)
RETURNING id, ts;

-- name: ListConversationEvents :many
SELECT id, ts, conversation_id, agent_id, parent_id, type, payload
FROM events
WHERE conversation_id = $1 AND id > $2
ORDER BY id
LIMIT $3;

-- name: ConversationExchangeStart :one
-- The ID of the user message that opens the (offset+1)-th latest exchange
-- before before_id.
SELECT id FROM events
WHERE conversation_id = $1 AND type = 'chat.user' AND id < sqlc.arg(before_id)
ORDER BY id DESC
OFFSET sqlc.arg(skip)
LIMIT 1;

-- name: ConversationHasUserMessageBefore :one
SELECT EXISTS (SELECT 1 FROM events WHERE conversation_id = $1 AND type = 'chat.user' AND id < $2);

-- name: ListConversationEventsRange :many
SELECT id, ts, conversation_id, agent_id, parent_id, type, payload
FROM events
WHERE conversation_id = $1 AND id >= sqlc.arg(from_id) AND id < sqlc.arg(before_id)
ORDER BY id
LIMIT sqlc.arg(max_rows);

-- name: ListEventsOfRuns :many
-- Every event of the given runs, oldest first (for replays).
SELECT id, ts, run_id, agent_id, parent_id, type, payload
FROM events
WHERE run_id = ANY(sqlc.arg(run_ids)::uuid[])
ORDER BY id;

-- name: ListRunEvents :many
SELECT id, ts, run_id, agent_id, parent_id, type, payload
FROM events
WHERE run_id = $1 AND id > $2
ORDER BY id
LIMIT $3;

-- name: InsertSource :one
INSERT INTO sources (run_id, conversation_id, url, final_url, title, content)
VALUES ($1, $2, $3, $4, $5, $6)
RETURNING id, fetched_at;

-- name: GetSource :one
SELECT * FROM sources WHERE id = $1;

-- name: ListRunSources :many
SELECT id, run_id, url, final_url, title, length(content)::int AS chars, fetched_at
FROM sources WHERE run_id = $1 ORDER BY fetched_at;

-- name: CountRunSources :one
SELECT count(*)::int FROM sources WHERE run_id = $1 AND id::text = ANY(@ids::text[]);

-- ---- notes ----

-- name: InsertNote :one
INSERT INTO notes (run_id, author, milestone_id, content, source_ids, ref, kind, based_on,
                   commands, files, answers, supersedes, tags, fields)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14)
RETURNING *;

-- name: SetNoteSupersededBy :one
-- The replaced note is kept (it was the finding, it no longer is) and marked.
UPDATE notes SET superseded_by = $3, updated_at = now()
WHERE id = $1 AND run_id = $2
RETURNING *;

-- name: ReviewNote :one
UPDATE notes SET status = $3, review_note = $4, reviewed_by = $5, updated_at = now()
WHERE id = $1 AND run_id = $2
RETURNING *;

-- name: ListArchivedNotes :many
-- Whiteboard notes of finished missions: the knowledge base.
SELECT n.*, r.team_name, m.id AS mission_id, (CASE WHEN m.label <> '' THEN m.label ELSE m.title END)::text AS mission_title, m.finished_at AS mission_finished_at
FROM notes n
JOIN runs r ON r.id = n.run_id
JOIN missions m ON m.id = r.mission_id
WHERE m.finished_at IS NOT NULL AND (sqlc.narg('project')::uuid IS NULL OR m.project_id = sqlc.narg('project'))
ORDER BY n.created_at DESC
LIMIT sqlc.arg('lim');

-- name: SourcesByIDs :many
SELECT id, url, title FROM sources WHERE id::text = ANY(@ids::text[]);

-- ---- memos ----

-- name: InsertMemo :one
INSERT INTO memos (run_id, agent_id, content) VALUES ($1, $2, $3) RETURNING *;

-- name: ListRunMemos :many
SELECT * FROM memos WHERE run_id = $1 ORDER BY created_at;

-- ---- missions ----

-- name: CreateMission :one
INSERT INTO missions (title, kind, conversation_id, created_by, use_kb, dispatched, label, mode, project_id, acceptance, budget_minutes, acceptance_by, note_fields)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)
RETURNING *;

-- name: SetMissionLabel :exec
UPDATE missions SET label = $2 WHERE id = $1;

-- name: SetMissionRunsLabel :exec
UPDATE runs SET label = $2 WHERE mission_id = $1;

-- name: ListUnlabeledMissions :many
SELECT * FROM missions WHERE label = '' ORDER BY created_at DESC LIMIT 200;

-- name: GetMission :one
SELECT * FROM missions WHERE id = $1;

-- name: ListMissions :many
SELECT * FROM missions WHERE (sqlc.narg('project')::uuid IS NULL OR project_id = sqlc.narg('project'))
ORDER BY created_at DESC LIMIT sqlc.arg('lim');

-- name: ListMissionRuns :many
SELECT * FROM runs WHERE mission_id = $1 ORDER BY created_at;

-- name: MarkMissionDispatched :exec
UPDATE missions SET dispatched = true WHERE id = $1;

-- name: MarkMissionNotified :exec
-- The mission's end notice is in its conversation (or was not needed).
UPDATE missions SET notified_at = now() WHERE id = @id::uuid AND notified_at IS NULL;

-- name: ListUnnotifiedMissions :many
-- Finished missions of a conversation whose end notice was never delivered,
-- from the last day (older ones are stale news).
SELECT id FROM missions
WHERE finished_at IS NOT NULL AND notified_at IS NULL AND conversation_id IS NOT NULL
  AND finished_at > now() - interval '24 hours'
ORDER BY finished_at;

-- name: FinishMissionIfDone :one
-- Finishes the mission when it is fully dispatched and none of its runs is
-- still running or paused; returns how many rows changed (0 or 1).
WITH done AS (
    UPDATE missions m SET finished_at = now()
    WHERE m.id = @id::uuid AND m.dispatched AND m.finished_at IS NULL
      AND NOT EXISTS (SELECT 1 FROM runs r WHERE r.mission_id = @id::uuid AND r.status IN ('running', 'paused'))
    RETURNING m.id
)
SELECT count(*)::int FROM done;

-- name: FinishIdleMissions :exec
-- After a restart: every mission without running or paused runs is finished.
UPDATE missions SET dispatched = true, finished_at = now()
WHERE finished_at IS NULL
  AND NOT EXISTS (SELECT 1 FROM runs WHERE runs.mission_id = missions.id AND runs.status IN ('running', 'paused'));

-- name: MissionNoteCounts :many
SELECT r.mission_id::uuid AS mission_id, count(n.id)::int AS notes
FROM runs r LEFT JOIN notes n ON n.run_id = r.id
WHERE r.mission_id = ANY(@ids::uuid[])
GROUP BY r.mission_id;

-- name: ListRunNotes :many
SELECT * FROM notes WHERE run_id = $1 ORDER BY created_at;

-- ---- milestones ----

-- name: DeleteRunMilestones :exec
DELETE FROM milestones WHERE run_id = $1;

-- name: InsertMilestone :exec
INSERT INTO milestones (run_id, id, position, title) VALUES ($1, $2, $3, $4);

-- name: UpdateMilestone :exec
UPDATE milestones
SET status = $3, evidence_note_ids = $4, comment = $5, claimed = $6, evidenced = $7, updated_at = now()
WHERE run_id = $1 AND id = $2;

-- name: ListRunMilestones :many
SELECT * FROM milestones WHERE run_id = $1 ORDER BY position;

-- ---- users & sessions ----

-- name: CountUsers :one
SELECT count(*)::int FROM users;

-- name: CreateUser :one
INSERT INTO users (username, password_hash, role) VALUES ($1, $2, $3) RETURNING *;

-- name: GetUserByUsername :one
SELECT * FROM users WHERE username = $1;

-- name: GetUser :one
SELECT * FROM users WHERE id = $1;

-- name: ListUsers :many
SELECT * FROM users ORDER BY created_at;

-- name: UpdateUser :one
UPDATE users SET role = $2, disabled = $3 WHERE id = $1 RETURNING *;

-- name: SetUserPassword :exec
UPDATE users SET password_hash = $2 WHERE id = $1;

-- name: DeleteUser :exec
DELETE FROM users WHERE id = $1;

-- name: CountActiveAdmins :one
SELECT count(*)::int FROM users WHERE role = 'admin' AND NOT disabled;

-- name: CreateSession :exec
INSERT INTO sessions (token_hash, user_id, expires_at) VALUES ($1, $2, $3);

-- name: GetSessionUser :one
SELECT u.* FROM sessions s JOIN users u ON u.id = s.user_id
WHERE s.token_hash = $1 AND s.expires_at > now() AND NOT u.disabled;

-- name: DeleteSession :exec
DELETE FROM sessions WHERE token_hash = $1;

-- name: DeleteUserSessions :exec
DELETE FROM sessions WHERE user_id = $1;

-- name: DeleteExpiredSessions :exec
DELETE FROM sessions WHERE expires_at <= now();

-- ---- endpoints ----

-- name: CountEndpoints :one
SELECT count(*)::int FROM endpoints;

-- name: ListEndpoints :many
SELECT * FROM endpoints ORDER BY position, name;

-- name: UpsertEndpoint :exec
INSERT INTO endpoints (id, name, protocol, base_url, headers, max_concurrency, first_party, refusal_fallback, models, position, session_header, billing, monthly_fee, updated_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, now())
ON CONFLICT (id) DO UPDATE SET
    name = EXCLUDED.name, protocol = EXCLUDED.protocol, base_url = EXCLUDED.base_url,
    headers = EXCLUDED.headers, max_concurrency = EXCLUDED.max_concurrency,
    first_party = EXCLUDED.first_party, refusal_fallback = EXCLUDED.refusal_fallback,
    models = EXCLUDED.models, position = EXCLUDED.position, session_header = EXCLUDED.session_header,
    billing = EXCLUDED.billing, monthly_fee = EXCLUDED.monthly_fee,
    updated_at = now();

-- name: SetEndpointKey :exec
UPDATE endpoints SET api_key_enc = $2, api_key_hint = $3, updated_at = now() WHERE id = $1;

-- name: DeleteEndpoint :exec
DELETE FROM endpoints WHERE id = $1;

-- ---- teams ----

-- name: ListTeams :many
SELECT * FROM teams WHERE (sqlc.narg('project')::uuid IS NULL OR project_id = sqlc.narg('project')) ORDER BY name;

-- name: GetTeam :one
SELECT * FROM teams WHERE id = $1;

-- name: CreateTeam :one
INSERT INTO teams (name, config, project_id) VALUES ($1, $2, $3) RETURNING *;

-- name: UpdateTeam :one
UPDATE teams SET name = $2, config = $3, updated_at = now() WHERE id = $1 RETURNING *;

-- name: DeleteTeam :exec
DELETE FROM teams WHERE id = $1;

-- ---- conversations ----

-- name: CreateConversation :one
INSERT INTO conversations (title, created_by, endpoint, model, project_id) VALUES ($1, $2, $3, $4, $5) RETURNING *;

-- name: GetConversation :one
SELECT * FROM conversations WHERE id = $1;

-- name: ListConversations :many
SELECT * FROM conversations WHERE created_by = sqlc.arg('user_id')
  AND (sqlc.narg('project')::uuid IS NULL OR project_id = sqlc.narg('project'))
ORDER BY updated_at DESC LIMIT 200;

-- name: UpdateConversationMeta :one
UPDATE conversations SET title = $2, endpoint = $3, model = $4, updated_at = now() WHERE id = $1 RETURNING *;

-- name: SetConversationEffort :one
UPDATE conversations SET effort = $2 WHERE id = $1 RETURNING *;

-- name: SetConversationTitle :exec
UPDATE conversations SET title = $2, title_source = $3, titled_turns = $4 WHERE id = $1;

-- name: AddConversationCost :exec
UPDATE conversations SET usage = $2, cost_usd = cost_usd + $3 WHERE id = $1;

-- name: ListConversationsToTitle :many
SELECT id FROM conversations WHERE title_source IN ('', 'auto') AND status = 'idle' ORDER BY updated_at DESC LIMIT 100;

-- name: SetConversationStatus :exec
UPDATE conversations SET status = $2, updated_at = now() WHERE id = $1;

-- name: SaveConversationState :exec
UPDATE conversations
SET status = $2, usage = $3, cost_usd = $4, native_key = $5, native_history = $6, updated_at = now()
WHERE id = $1;

-- name: DeleteConversation :exec
DELETE FROM conversations WHERE id = $1;

-- name: MarkInterruptedConversations :many
UPDATE conversations SET status = 'idle', updated_at = now() WHERE status = 'working' RETURNING id;

-- ---- app settings ----

-- name: GetSetting :one
SELECT value FROM app_settings WHERE key = $1;

-- name: PutSetting :exec
INSERT INTO app_settings (key, value, updated_at) VALUES ($1, $2, now())
ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = now();

-- ---- tool statistics ----

-- name: ToolStats :many
SELECT (payload->>'name')::text AS name,
       COALESCE(payload->'meta'->>'backend', '')::text AS backend,
       count(*)::int AS calls,
       (count(*) FILTER (WHERE (payload->>'is_error')::boolean))::int AS errors,
       COALESCE(avg((payload->>'duration_ms')::float8), 0)::float8 AS avg_ms
FROM events
WHERE type = 'tool.result' AND ts >= $1
GROUP BY 1, 2
ORDER BY 3 DESC, 1;

-- name: ListArchivedTeamRuns :many
SELECT r.id, r.team_name, (CASE WHEN m.label <> '' THEN m.label ELSE m.title END)::text AS mission_title
FROM runs r JOIN missions m ON m.id = r.mission_id
WHERE m.finished_at IS NOT NULL AND r.kind = 'team'
  AND (sqlc.narg('project')::uuid IS NULL OR m.project_id = sqlc.narg('project'))
ORDER BY r.created_at DESC
LIMIT 1000;

-- name: ListMissionMessages :many
-- Messages between participants of a multi-team mission, once each (the
-- copy logged in the sender's run).
SELECT e.id, e.ts, e.payload FROM events e JOIN runs r ON r.id = e.run_id
WHERE r.mission_id = $1 AND e.type = 'message.sent'
  AND e.payload->>'from_handle' IS NOT NULL AND e.payload->>'from_run' = e.run_id::text
ORDER BY e.id
LIMIT 2000;

-- name: CreateAttachment :one
INSERT INTO attachments (conversation_id, created_by, name, mime, size, kind, data, text, info)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
RETURNING id, conversation_id, name, mime, size, kind, info, length(text)::int AS text_chars, sent, created_at;

-- name: GetAttachment :one
SELECT * FROM attachments WHERE id = $1;

-- name: ListAttachments :many
SELECT * FROM attachments WHERE id = ANY($1::uuid[]) ORDER BY created_at;

-- name: MarkAttachmentsSent :exec
UPDATE attachments SET sent = true WHERE id = ANY($1::uuid[]);

-- name: DeleteUnsentAttachment :execrows
DELETE FROM attachments WHERE id = $1 AND NOT sent;

-- name: DeleteStaleAttachments :execrows
DELETE FROM attachments WHERE NOT sent AND created_at < now() - make_interval(hours => sqlc.arg(ttl_hours)::int);

-- name: ListProjects :many
SELECT p.*,
  (SELECT count(*) FROM teams t WHERE t.project_id = p.id)::int AS teams,
  (SELECT count(*) FROM missions m WHERE m.project_id = p.id)::int AS missions,
  (SELECT count(*) FROM conversations c WHERE c.project_id = p.id)::int AS conversations
FROM projects p WHERE p.deleted_at IS NULL ORDER BY p.is_default DESC, p.created_at;

-- name: GetProject :one
-- A project deleted without its data is gone for every caller.
SELECT * FROM projects WHERE id = $1 AND deleted_at IS NULL;

-- name: DefaultProject :one
SELECT * FROM projects WHERE is_default;

-- name: CreateProject :one
INSERT INTO projects (name, description) VALUES ($1, $2) RETURNING *;

-- name: UpdateProject :one
UPDATE projects SET name = $2, description = $3 WHERE id = $1 AND deleted_at IS NULL RETURNING *;

-- name: LockProjectForDelete :one
-- What stops a project from being deleted, with the row locked until the
-- delete commits: the default project, wallets (real money: they are dealt
-- with in the vault first), and runs still going or paused for a person.
SELECT p.is_default,
  (SELECT count(*) FROM wallets w WHERE w.project_id = p.id)::int AS wallets,
  (SELECT count(*) FROM runs r WHERE r.project_id = p.id AND r.status IN ('running', 'paused'))::int AS active_runs
FROM projects p WHERE p.id = $1 AND p.deleted_at IS NULL
FOR UPDATE;

-- name: MarkProjectDeleted :exec
UPDATE projects SET deleted_at = now() WHERE id = $1;

-- name: ListProjectRunIDs :many
-- The runs and conversations of a project: what has files with the sandbox service.
SELECT r.id FROM runs r WHERE r.project_id = $1 UNION ALL SELECT c.id FROM conversations c WHERE c.project_id = $1;

-- name: DeleteProjectKBAccessLog :exec
-- The project's knowledge-base access log, before its runs: a log row keeps
-- its run (kb_access_log_who), and deleting the run would null it.
DELETE FROM kb_access_log l
WHERE l.project_id = $1
   OR l.run_id IN (SELECT r.id FROM runs r WHERE r.project_id = $1)
   OR l.conversation_id IN (SELECT c.id FROM conversations c WHERE c.project_id = $1);

-- name: DeleteProjectKBEntries :exec
-- The project's knowledge, before its runs, missions and teams: an entry's
-- run, mission and team are SET NULL on delete, and several checks need them
-- (one active project summary per project counts the mission-less ones; a
-- team entry needs its team; a progress entry its run or mission). Entries
-- elsewhere drawn from this project's work go too.
DELETE FROM kb_entries k
WHERE k.project_id = $1
   OR k.run_id IN (SELECT r.id FROM runs r WHERE r.project_id = $1)
   OR k.mission_id IN (SELECT m.id FROM missions m WHERE m.project_id = $1)
   OR k.team_id IN (SELECT t.id FROM teams t WHERE t.project_id = $1);

-- name: DeleteProjectRuns :exec
-- Events, notes, memos, milestones, sources, NAS file records, histories,
-- agent records and audits of these runs go with them (ON DELETE CASCADE).
DELETE FROM runs WHERE project_id = $1;

-- name: DeleteProjectMissions :exec
DELETE FROM missions WHERE project_id = $1;

-- name: DeleteProjectConversations :exec
-- Their events, attachments and sources go with them.
DELETE FROM conversations WHERE project_id = $1;

-- name: DeleteProjectTeams :exec
DELETE FROM teams WHERE project_id = $1;

-- name: DeleteProjectRow :exec
-- Knowledge, agent records, members, skills, prompt overrides and the
-- address book go with it (ON DELETE CASCADE).
DELETE FROM projects WHERE id = $1;

-- ---- cost ----

-- name: CostCalls :many
-- Every model call since a time, with what it is attributed to. Calls
-- recorded before llm.completed carried the model take it from the agent's
-- agent.started event.
SELECT e.id, e.ts, e.agent_id,
  COALESCE(e.payload->'usage', '{}'::jsonb)::jsonb AS usage,
  COALESCE((e.payload->>'cost_usd')::float8, 0)::float8 AS cost,
  COALESCE(NULLIF(e.payload->>'endpoint', ''), st.payload->'agent'->>'endpoint', '')::text AS endpoint,
  COALESCE(NULLIF(e.payload->>'model', ''), st.payload->'agent'->>'model', '')::text AS model,
  COALESCE(r.project_id::text, c.project_id::text, '')::text AS project_id,
  COALESCE(r.id::text, '')::text AS run_id,
  COALESCE(e.conversation_id::text, '')::text AS conversation_id,
  COALESCE(r.mission_id::text, '')::text AS mission_id,
  COALESCE(r.team_name, '')::text AS team_name,
  COALESCE(r.status, '')::text AS run_status,
  COALESCE(r.kind, '')::text AS run_kind,
  COALESCE(CASE WHEN m.label <> '' THEN m.label ELSE m.title END, '')::text AS mission_title,
  COALESCE(c.title, '')::text AS conversation_title
FROM events e
LEFT JOIN runs r ON r.id = e.run_id
LEFT JOIN missions m ON m.id = r.mission_id
LEFT JOIN conversations c ON c.id = e.conversation_id
LEFT JOIN LATERAL (
  SELECT s.payload FROM events s
  WHERE e.payload->>'model' IS NULL AND s.type = 'agent.started' AND s.agent_id = e.agent_id
    AND (s.run_id = e.run_id OR s.conversation_id = e.conversation_id) AND s.id < e.id
  ORDER BY s.id DESC LIMIT 1
) st ON true
WHERE e.type = 'llm.completed' AND e.ts >= sqlc.arg('since')
  AND (sqlc.narg('project')::uuid IS NULL OR COALESCE(r.project_id, c.project_id) = sqlc.narg('project'))
ORDER BY e.id;

-- name: CostOverhead :many
-- Platform work billed to conversations (titles, task labels).
SELECT e.ts, COALESCE(e.payload->'usage', '{}'::jsonb)::jsonb AS usage, COALESCE((e.payload->>'cost_usd')::float8, 0)::float8 AS cost
FROM events e JOIN conversations c ON c.id = e.conversation_id
WHERE e.type = 'chat.titled' AND e.ts >= sqlc.arg('since')
  AND (sqlc.narg('project')::uuid IS NULL OR c.project_id = sqlc.narg('project'));

-- name: CostTools :many
SELECT COALESCE(e.payload->>'name', '')::text AS name,
  COALESCE(e.payload->'meta'->>'backend', '')::text AS backend,
  count(*)::int AS calls,
  COALESCE(sum((e.payload->>'duration_ms')::bigint), 0)::bigint AS duration_ms,
  COALESCE(sum(length(e.payload->>'content')), 0)::bigint AS chars,
  count(*) FILTER (WHERE (e.payload->>'is_error')::boolean)::int AS errors
FROM events e
LEFT JOIN runs r ON r.id = e.run_id
LEFT JOIN conversations c ON c.id = e.conversation_id
WHERE e.type = 'tool.result' AND e.ts >= sqlc.arg('since')
  AND (sqlc.narg('project')::uuid IS NULL OR COALESCE(r.project_id, c.project_id) = sqlc.narg('project'))
GROUP BY 1, 2;

-- name: CostDuplicateFetches :one
-- Pages read again by the same run (each repeat brings the page back
-- into the context).
SELECT (count(*) - count(DISTINCT (e.run_id, e.payload->'input'->>'url')))::int AS repeats
FROM events e JOIN runs r ON r.id = e.run_id
WHERE e.type = 'tool.called' AND e.payload->>'name' = 'web_fetch' AND e.ts >= sqlc.arg('since')
  AND (sqlc.narg('project')::uuid IS NULL OR r.project_id = sqlc.narg('project'));

-- ---- vault ----

-- name: CreateWallet :one
INSERT INTO wallets (project_id, name, address, key_sealed, source, team_id, limit_tx_usd, limit_day_usd, created_by)
VALUES ($1, $2, $3, $4, $5, sqlc.narg(team_id), $6, $7, $8)
RETURNING id;

-- name: ListWallets :many
SELECT w.id, w.project_id, w.name, w.address, w.source, w.team_id, coalesce(t.name, '')::text AS team_name,
       w.status, w.limit_tx_usd, w.limit_day_usd, w.created_by, w.created_at, w.updated_at
FROM wallets w LEFT JOIN teams t ON t.id = w.team_id
WHERE (sqlc.narg(project_id)::uuid IS NULL OR w.project_id = sqlc.narg(project_id))
  AND (sqlc.narg(team_id)::uuid IS NULL OR w.team_id = sqlc.narg(team_id))
ORDER BY w.created_at;

-- name: GetWallet :one
SELECT w.id, w.project_id, w.name, w.address, w.source, w.team_id, coalesce(t.name, '')::text AS team_name,
       w.status, w.limit_tx_usd, w.limit_day_usd, w.created_by, w.created_at, w.updated_at
FROM wallets w LEFT JOIN teams t ON t.id = w.team_id
WHERE w.id = $1;

-- name: GetWalletKey :one
SELECT key_sealed FROM wallets WHERE id = $1;

-- name: UpdateWallet :exec
UPDATE wallets SET name = $2, team_id = sqlc.narg(team_id), status = $3, limit_tx_usd = $4, limit_day_usd = $5, updated_at = now()
WHERE id = $1;

-- name: CreateWalletTx :one
INSERT INTO wallet_txs (wallet_id, chain, asset, direction, amount, usd, counterparty, status, requested_by, reason, note)
VALUES ($1, $2, $3, $4, CAST(sqlc.arg(amount)::text AS numeric), sqlc.narg(usd), $5, $6, $7, $8, $9)
RETURNING id;

-- name: RecordIncomingTx :execrows
INSERT INTO wallet_txs (wallet_id, chain, asset, direction, amount, usd, counterparty, tx_hash, block, log_index, status, requested_by)
VALUES ($1, $2, $3, 'in', CAST(sqlc.arg(amount)::text AS numeric), sqlc.narg(usd), $4, $5, $6, $7, 'confirmed', 'chain')
ON CONFLICT (chain, tx_hash, log_index) WHERE direction = 'in' AND log_index IS NOT NULL DO NOTHING;

-- name: GetWalletTx :one
SELECT x.id, x.wallet_id, w.name AS wallet_name, w.project_id, w.address AS wallet_address, coalesce(t.name, '')::text AS team_name,
       x.chain, x.asset, x.direction, x.amount::text AS amount, x.usd, x.counterparty, x.tx_hash, x.block,
       x.status, x.requested_by, x.reason, x.note, x.decided_by, x.created_at, x.updated_at
FROM wallet_txs x JOIN wallets w ON w.id = x.wallet_id LEFT JOIN teams t ON t.id = w.team_id
WHERE x.id = $1;

-- name: ListWalletTxs :many
SELECT x.id, x.wallet_id, w.name AS wallet_name, w.project_id, w.address AS wallet_address, coalesce(t.name, '')::text AS team_name,
       x.chain, x.asset, x.direction, x.amount::text AS amount, x.usd, x.counterparty, x.tx_hash, x.block,
       x.status, x.requested_by, x.reason, x.note, x.decided_by, x.created_at, x.updated_at
FROM wallet_txs x JOIN wallets w ON w.id = x.wallet_id LEFT JOIN teams t ON t.id = w.team_id
WHERE (sqlc.narg(project_id)::uuid IS NULL OR w.project_id = sqlc.narg(project_id))
  AND (sqlc.narg(wallet_id)::uuid IS NULL OR x.wallet_id = sqlc.narg(wallet_id))
  AND (sqlc.narg(status)::text IS NULL OR x.status = sqlc.narg(status))
ORDER BY x.created_at DESC
LIMIT $1;

-- name: ListWalletTxsByStatus :many
SELECT id FROM wallet_txs WHERE status = $1 ORDER BY created_at;

-- name: SetWalletTxStatus :execrows
-- Moves a transaction on only from the status the caller saw.
UPDATE wallet_txs SET status = sqlc.arg(status), note = sqlc.arg(note), decided_by = CASE WHEN sqlc.arg(decided_by)::text = '' THEN decided_by ELSE sqlc.arg(decided_by)::text END,
       updated_at = now()
WHERE id = sqlc.arg(id) AND status = sqlc.arg(from_status);

-- name: SetWalletTxSubmitted :exec
UPDATE wallet_txs SET status = 'submitted', tx_hash = $2, note = '', updated_at = now() WHERE id = $1;

-- name: SetWalletTxMined :exec
UPDATE wallet_txs SET status = $2, block = $3, note = $4, updated_at = now() WHERE id = $1;

-- name: ExpireWalletTxs :execrows
UPDATE wallet_txs SET status = 'expired', note = '等待批准超时', updated_at = now()
WHERE status = 'pending_approval' AND created_at < $1;

-- name: WalletSpentSince :one
-- USD going out of a wallet since a time: executed or about to be.
SELECT coalesce(sum(usd), 0)::double precision FROM wallet_txs
WHERE wallet_id = $1 AND direction = 'out' AND status IN ('approved', 'submitted', 'confirmed') AND created_at >= $2;

-- name: CountSameRunTransfers :one
-- Outgoing transfers a run already asked for with the same recipient, asset
-- and amount (smallest units), not failed, rejected or expired: a second one
-- may be a step repeated after an interruption.
SELECT count(*) FROM wallet_txs
WHERE wallet_id = sqlc.arg(wallet_id) AND direction = 'out'
  AND requested_by LIKE sqlc.arg(run_prefix)::text || '%'
  AND lower(counterparty) = lower(sqlc.arg(counterparty)::text) AND asset = sqlc.arg(asset)::text
  AND amount::text = sqlc.arg(amount)::text
  AND status NOT IN ('failed', 'rejected', 'expired');

-- name: CountPendingWalletTxs :one
SELECT count(*) FROM wallet_txs WHERE status = 'pending_approval';

-- name: AddressKnown :one
SELECT EXISTS (SELECT 1 FROM address_book b WHERE b.project_id = sqlc.arg(project_id)::uuid AND lower(b.address) = lower(sqlc.arg(address)::text))
    OR EXISTS (SELECT 1 FROM wallets w WHERE w.project_id = sqlc.arg(project_id)::uuid AND lower(w.address) = lower(sqlc.arg(address)::text));

-- name: AddKnownAddress :exec
INSERT INTO address_book (project_id, address, label, approved_by) VALUES ($1, $2, $3, $4)
ON CONFLICT (project_id, address) DO NOTHING;

-- name: GetScanBlock :one
SELECT last_block FROM vault_scan WHERE chain = $1;

-- name: SetScanBlock :exec
INSERT INTO vault_scan (chain, last_block) VALUES ($1, $2)
ON CONFLICT (chain) DO UPDATE SET last_block = excluded.last_block, updated_at = now();

-- name: ListWalletAddresses :many
SELECT id, address FROM wallets;

-- ---- prompt layers ----

-- name: ListPromptOverrides :many
-- The overrides of one layer: a project's (team NULL) or a team's.
SELECT role, text, updated_by, updated_at FROM prompt_overrides
WHERE project_id = sqlc.arg(project_id) AND team_id IS NOT DISTINCT FROM sqlc.narg(team_id)::uuid;

-- name: UpdatePromptOverride :execrows
UPDATE prompt_overrides SET text = sqlc.arg(text), updated_by = sqlc.arg(updated_by), updated_at = now()
WHERE project_id = sqlc.arg(project_id) AND team_id IS NOT DISTINCT FROM sqlc.narg(team_id)::uuid AND role = sqlc.arg(role);

-- name: InsertPromptOverride :exec
INSERT INTO prompt_overrides (project_id, team_id, role, text, updated_by)
VALUES (sqlc.arg(project_id), sqlc.narg(team_id), sqlc.arg(role), sqlc.arg(text), sqlc.arg(updated_by));

-- name: DeletePromptOverride :execrows
DELETE FROM prompt_overrides
WHERE project_id = sqlc.arg(project_id) AND team_id IS NOT DISTINCT FROM sqlc.narg(team_id)::uuid AND role = sqlc.arg(role);

-- name: AddPromptVersion :exec
INSERT INTO prompt_versions (project_id, team_id, role, seat, text, author, reason)
VALUES (sqlc.arg(project_id), sqlc.narg(team_id), sqlc.arg(role), sqlc.arg(seat), sqlc.arg(text), sqlc.arg(author), sqlc.arg(reason));

-- name: PrunePromptVersions :exec
-- Keeps the newest versions of one item.
DELETE FROM prompt_versions d WHERE d.id IN (
    SELECT v.id FROM prompt_versions v
    WHERE v.project_id = sqlc.arg(project_id) AND v.team_id IS NOT DISTINCT FROM sqlc.narg(team_id)::uuid
      AND v.role = sqlc.arg(role) AND v.seat = sqlc.arg(seat)
    ORDER BY v.created_at DESC OFFSET sqlc.arg(keep)::int
);

-- name: ListPromptVersions :many
SELECT id, role, seat, text, author, reason, created_at FROM prompt_versions
WHERE project_id = sqlc.arg(project_id) AND team_id IS NOT DISTINCT FROM sqlc.narg(team_id)::uuid
  AND role = sqlc.arg(role) AND seat = sqlc.arg(seat)
ORDER BY created_at DESC
LIMIT sqlc.arg(lim)::int;

-- name: AddDefaultPromptVersion :exec
INSERT INTO prompt_default_versions (role, text, variants, author, reason) VALUES ($1, $2, $3, $4, $5);

-- name: PruneDefaultPromptVersions :exec
DELETE FROM prompt_default_versions d WHERE d.id IN (
    SELECT v.id FROM prompt_default_versions v WHERE v.role = sqlc.arg(role)
    ORDER BY v.created_at DESC OFFSET sqlc.arg(keep)::int
);

-- name: ListDefaultPromptVersions :many
SELECT id, role, text, variants, author, reason, created_at FROM prompt_default_versions
WHERE role = sqlc.arg(role) ORDER BY created_at DESC LIMIT sqlc.arg(lim)::int;

-- name: SetProjectAuditor :exec
UPDATE projects SET auditor = $2 WHERE id = $1;

-- name: CreateAudit :one
INSERT INTO audits (run_id, target_run_id, trigger, reasons, requested_by)
VALUES ($1, $2, $3, $4, $5)
RETURNING *;

-- name: FinishAudit :exec
UPDATE audits SET summary = $2, findings = $3, finished_at = now() WHERE run_id = $1;

-- name: ListTargetAudits :many
SELECT a.*, r.status AS run_status, r.project_id AS project_id
FROM audits a JOIN runs r ON r.id = a.run_id
WHERE a.target_run_id = $1 ORDER BY a.created_at DESC;

-- name: ListAudits :many
SELECT a.*, r.status AS run_status, r.project_id AS project_id, t.label AS target_label, t.prompt AS target_prompt, t.team_name AS target_team
FROM audits a JOIN runs r ON r.id = a.run_id JOIN runs t ON t.id = a.target_run_id
WHERE (sqlc.arg(project)::text = '' OR r.project_id::text = sqlc.arg(project)::text)
ORDER BY a.created_at DESC LIMIT sqlc.arg(lim);

-- name: GetAuditByRun :one
SELECT * FROM audits WHERE run_id = $1;

-- ---- Model dossier ----

-- name: UpsertAgentRecord :exec
INSERT INTO agent_records (run_id, agent_id, model, endpoint, name, track, duty_kind, duty, project_id, facts)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
ON CONFLICT (run_id, agent_id, model) DO UPDATE SET
    endpoint = EXCLUDED.endpoint, name = EXCLUDED.name, track = EXCLUDED.track,
    duty = EXCLUDED.duty, facts = EXCLUDED.facts,
    -- a kind someone corrected by hand stays
    duty_kind = CASE WHEN agent_records.duty_kind = '' THEN EXCLUDED.duty_kind ELSE agent_records.duty_kind END;

-- name: ListRunAgentRecords :many
SELECT * FROM agent_records WHERE run_id = $1 ORDER BY agent_id, created_at;

-- name: ListAgentRecords :many
SELECT ar.*, r.created_at AS run_created_at, r.label AS run_label, r.prompt AS run_prompt, r.team_name AS run_team, r.status AS run_status
FROM agent_records ar JOIN runs r ON r.id = ar.run_id
WHERE (sqlc.arg(project)::text = '' OR ar.project_id::text = sqlc.arg(project)::text)
  AND (sqlc.arg(model)::text = '' OR ar.model = sqlc.arg(model)::text)
ORDER BY r.created_at DESC;

-- name: SetAgentRecordDutyKind :execrows
UPDATE agent_records SET duty_kind = $4 WHERE run_id = $1 AND agent_id = $2 AND model = $3 AND track = 'craft';

-- name: TeamRunsWithoutRecords :many
SELECT r.id FROM runs r
WHERE r.kind = 'team' AND r.status <> 'running' AND r.team_snapshot IS NOT NULL
  AND NOT EXISTS (SELECT 1 FROM agent_records ar WHERE ar.run_id = r.id)
ORDER BY r.created_at;

-- name: UpsertAgentScore :exec
INSERT INTO agent_scores (run_id, agent_id, model, rater_id, dims, note)
VALUES ($1, $2, $3, $4, $5, $6)
ON CONFLICT (run_id, agent_id, model, rater_id) DO UPDATE SET dims = EXCLUDED.dims, note = EXCLUDED.note, updated_at = now();

-- name: DeleteAgentScore :execrows
DELETE FROM agent_scores WHERE run_id = $1 AND agent_id = $2 AND model = $3 AND rater_id = $4;

-- name: ListRunAgentScores :many
SELECT s.*, u.username AS rater FROM agent_scores s JOIN users u ON u.id = s.rater_id
WHERE s.run_id = $1 ORDER BY s.updated_at;

-- name: ListAgentScores :many
SELECT s.*, u.username AS rater FROM agent_scores s
JOIN users u ON u.id = s.rater_id
JOIN agent_records ar ON ar.run_id = s.run_id AND ar.agent_id = s.agent_id AND ar.model = s.model
WHERE (sqlc.arg(project)::text = '' OR ar.project_id::text = sqlc.arg(project)::text)
  AND (sqlc.arg(model)::text = '' OR s.model = sqlc.arg(model)::text)
ORDER BY s.updated_at DESC;

-- name: ListFinishedAuditFindings :many
SELECT a.target_run_id, a.findings FROM audits a WHERE a.finished_at IS NOT NULL;

-- name: AddProjectTool :one
INSERT INTO project_tools (id, project_id, packages, installed, commands, bytes, why, agent_id, run_id, conversation_id)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10) RETURNING *;

-- name: ListProjectTools :many
SELECT * FROM project_tools WHERE project_id = $1 ORDER BY created_at DESC;

-- name: DeleteProjectTool :execrows
DELETE FROM project_tools WHERE project_id = $1 AND id = $2;
