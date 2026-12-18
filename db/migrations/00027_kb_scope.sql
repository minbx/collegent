-- 00027_kb_scope.sql
-- Knowledge base, step 1: the schema only. No code reads these tables yet, so
-- this migration is safe to apply while the old kb_search keeps working.
--
-- Five tables (kb_entries / kb_entry_sources / project_members / team_members
-- / kb_access_log) + kb_can_read(), the single permission judge every future
-- query goes through. `notes` is untouched: whiteboard entries are promoted
-- into kb_entries as kind='note' (S3), never moved.
--
-- Differences from the first draft of the design (KB-DESIGN §1.1), added here
-- so the table does not need a second migration two days later:
--   * kind  += 'conv_summary'  — the Commander's long-conversation compaction
--     summary (§5.8.8). NOT progress: progress carries an origin CHECK (run or
--     mission) and is what S2 injects as "the last N steps", so reusing it
--     would let a conversation summary pose as mission progress.
--   * scope += 'commander'     — the Commander's private working-memory layer.
--     Not project (that would leak to every project member) and not agent
--     (that CHECK wants owner_user_id or run_id+agent_id, and the Commander has
--     no runs row: its runState.id is a conversation id, §5.8.1).
--   * project_id stays NOT NULL even for scope='commander': conversations
--     .project_id is NOT NULL since 00012, so every conversation — and thus
--     every conversation summary — has a project to hang from.
--   * kb_can_read() is COALESCEd to a total boolean (erratum E-1, §1.1): the
--     first real-database run returned NULL for a plain user on team scope.
--
-- +goose Up

-- ---------------------------------------------------------------------------
-- 1) 成员表：三级 scope 的授权基础（现状完全没有，F-09/F-11）
-- ---------------------------------------------------------------------------

-- 谁能看哪个项目。project 级知识、以及"项目内所有团队"的元信息都靠它。
CREATE TABLE project_members (
    project_id uuid NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    user_id    uuid NOT NULL REFERENCES users(id)    ON DELETE CASCADE,
    role       text NOT NULL DEFAULT 'member'
               CHECK (role IN ('owner', 'member', 'viewer')),
    created_by uuid REFERENCES users(id) ON DELETE SET NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (project_id, user_id)
);
CREATE INDEX project_members_user ON project_members (user_id, project_id);

-- 谁能看哪个团队的知识。团队知识 = 本团队成员可读。
-- 不变式（写入层保证，库层无法跨表约束）：team_members 里的人必须同时是
-- 该 team 所属项目的 project_members；否则他读不到项目摘要却读得到团队知识，
-- 语义会怪。
CREATE TABLE team_members (
    team_id    uuid NOT NULL REFERENCES teams(id) ON DELETE CASCADE,
    user_id    uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    role       text NOT NULL DEFAULT 'member'
               CHECK (role IN ('leader', 'member', 'viewer')),
    created_by uuid REFERENCES users(id) ON DELETE SET NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (team_id, user_id)
);
CREATE INDEX team_members_user ON team_members (user_id, team_id);

-- ---------------------------------------------------------------------------
-- 2) 知识条目：摘要、进度、提升的白板条目、明细指针，全部一张表
-- ---------------------------------------------------------------------------

CREATE TABLE kb_entries (
    id            uuid PRIMARY KEY DEFAULT uuidv7(),
    -- 稳定引用键，见 0.5；写入后永不修改、永不复用
    ref           text NOT NULL UNIQUE,
    -- commander = the Commander's private layer (§5.8.8); see kb_can_read
    scope         text NOT NULL CHECK (scope IN ('project', 'team', 'agent', 'commander')),
    -- conv_summary = a long conversation compacted (§5.8.8); commander-only
    kind          text NOT NULL CHECK (kind IN ('summary', 'progress', 'note', 'detail', 'conv_summary')),
    -- 归属：project 必填（所有知识都落在某个项目内，跨项目不共享）
    project_id    uuid NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    team_id       uuid REFERENCES teams(id) ON DELETE CASCADE,
    -- agent 身份是 run 内字符串（如 member-1 / leader），不是 users.id（F-12）
    agent_id      text NOT NULL DEFAULT '',
    -- agent scope 的两条路：人类个人库用 owner_user_id；agent 个人库用 run_id+agent_id
    owner_user_id uuid REFERENCES users(id) ON DELETE CASCADE,
    run_id        uuid REFERENCES runs(id) ON DELETE SET NULL,
    mission_id    uuid REFERENCES missions(id) ON DELETE SET NULL,
    title         text NOT NULL DEFAULT '',
    body          text NOT NULL,
    -- 估算值（CJK 按字、拉丁按词），只用于注入/返回的体积裁剪，不要求精确
    token_count   integer NOT NULL DEFAULT 0 CHECK (token_count >= 0),
    status        text NOT NULL DEFAULT 'active'
                  CHECK (status IN ('active', 'superseded', 'archived')),
    -- 是否可被 kb_search / 注入候选命中；detail 恒为 false（0.4）
    searchable    boolean NOT NULL DEFAULT true,
    -- 是否已折叠进更高层摘要（"是否已压缩"），与 folded_into 同步写
    compressed_at timestamptz,
    folded_into   uuid REFERENCES kb_entries(id) ON DELETE SET NULL,
    -- 纠错：错误条目指向取代它的新条目；旧行保留（可审计、旧 ref 仍可解析）
    superseded_by uuid REFERENCES kb_entries(id) ON DELETE SET NULL,
    -- 幂等键：如 'progress:run:<run_id>'、'summary:project:<project_id>'、
    --         'note:<note_id>'。空串表示不参与去重（见 4.x 写入幂等）
    dedupe_key    text NOT NULL DEFAULT '',
    meta          jsonb NOT NULL DEFAULT '{}'::jsonb,
    created_at    timestamptz NOT NULL DEFAULT now(),
    updated_at    timestamptz NOT NULL DEFAULT now(),

    CONSTRAINT kb_entries_ref_fmt CHECK (ref ~ '^kb_[0-9a-f]{32}$'),
    CONSTRAINT kb_entries_team_scope CHECK (scope <> 'team' OR team_id IS NOT NULL),
    CONSTRAINT kb_entries_agent_scope CHECK (
        scope <> 'agent'
        OR owner_user_id IS NOT NULL
        OR (run_id IS NOT NULL AND agent_id <> '')
    ),
    CONSTRAINT kb_entries_summary_scope CHECK (kind <> 'summary' OR scope = 'project'),
    CONSTRAINT kb_entries_progress_origin CHECK (
        kind <> 'progress' OR run_id IS NOT NULL OR mission_id IS NOT NULL
    ),
    CONSTRAINT kb_entries_no_self_fold CHECK (folded_into IS NULL OR folded_into <> id),
    CONSTRAINT kb_entries_no_self_supersede CHECK (superseded_by IS NULL OR superseded_by <> id),

    -- 对话压缩摘要（conv_summary）只能落在主智能体私有层
    CONSTRAINT kb_entries_conv_summary_scope CHECK (kind <> 'conv_summary' OR scope = 'commander'),
    -- 它不参与 kb_search / 注入候选（§2.1 的 kinds 默认不含它，这里再兜一层）
    CONSTRAINT kb_entries_conv_summary_private CHECK (kind <> 'conv_summary' OR searchable = false),
    -- 主智能体私有层的合法形状：无 team、无 run、无 owner_user，
    -- agent_id 固定写 'commander'（它没有 runs 行，这是唯一可追溯的身份标记）
    CONSTRAINT kb_entries_commander_shape CHECK (
        scope <> 'commander'
        OR (team_id IS NULL AND run_id IS NULL AND owner_user_id IS NULL AND agent_id = 'commander')
    ),
    -- 私有层里只允许"记忆类"条目：progress 会被 S2 的注入消费，放进来等于把
    -- 主智能体的私有记忆泄漏成任务进度；summary 已被 kb_entries_summary_scope 挡住
    CONSTRAINT kb_entries_commander_kind CHECK (
        scope <> 'commander' OR kind IN ('conv_summary', 'note', 'detail')
    )
);

-- 注入用：某项目最近 N 条可注入的 progress/note
CREATE INDEX kb_entries_project_kind ON kb_entries (project_id, kind, created_at DESC);
CREATE INDEX kb_entries_project_live ON kb_entries (project_id, created_at DESC)
    WHERE searchable AND status = 'active';
-- kb_search 候选：按 scope 收窄（project 共享 / team 私有 / 个人）
CREATE INDEX kb_entries_team   ON kb_entries (team_id, created_at DESC)   WHERE team_id IS NOT NULL;
CREATE INDEX kb_entries_run    ON kb_entries (run_id, agent_id)           WHERE run_id IS NOT NULL;
CREATE INDEX kb_entries_mission ON kb_entries (mission_id, created_at DESC) WHERE mission_id IS NOT NULL;
CREATE INDEX kb_entries_owner  ON kb_entries (owner_user_id, created_at DESC) WHERE owner_user_id IS NOT NULL;
CREATE INDEX kb_entries_folded ON kb_entries (folded_into) WHERE folded_into IS NOT NULL;
-- 幂等：同 dedupe_key 只允许一行（收尾重复触发不能写两条）
CREATE UNIQUE INDEX kb_entries_dedupe ON kb_entries (dedupe_key) WHERE dedupe_key <> '';
-- 每项目最多一条 active 的项目总摘要 → 强制"合并而不是追加"
CREATE UNIQUE INDEX kb_entries_one_project_summary
    ON kb_entries (project_id)
    WHERE kind = 'summary' AND scope = 'project' AND status = 'active';

COMMENT ON TABLE  kb_entries IS '知识库条目：summary 项目总摘要 / progress 进度摘要 / note 提升的白板条目 / detail 明细指针 / conv_summary 主智能体对话压缩摘要（commander 私有层）';
COMMENT ON COLUMN kb_entries.folded_into IS '该条目已被吸收进哪条更高层摘要；非空即"已压缩"';
COMMENT ON COLUMN kb_entries.token_count IS '写入方估算的 token 数，仅用于预算裁剪';
COMMENT ON COLUMN kb_entries.meta IS '结构化附加信息；kind=conv_summary 时放 conversation_id / compacted_upto（events.id 水位线）/ covered_turns';
COMMENT ON COLUMN kb_entries.dedupe_key IS '幂等键：progress:run:<run_id> / summary:project:<project_id> / note:<note_id> / conv:<conversation_id>；空串表示不参与去重';

-- ---------------------------------------------------------------------------
-- 3) 来源映射：这条摘要覆盖了哪些 note/run/memo/report/网页来源/其他条目
-- ---------------------------------------------------------------------------

-- source_ref 是权威值（NOT NULL、永不置空）；下面 6 个外键列只是"还能 join 到
-- 原文吗"的快捷方式，可以变 NULL，**不参与任何约束判定**。这样原文被删
-- （notes 会随 runs CASCADE 删，notes.run_id 是 ON DELETE CASCADE，F-03）时
-- source_ref 原样保留 → kb_read 能给出 tombstone，而不会因 CHECK 失败让删除报错。
CREATE TABLE kb_entry_sources (
    id              bigserial PRIMARY KEY,
    entry_id        uuid NOT NULL REFERENCES kb_entries(id) ON DELETE CASCADE,
    source_kind     text NOT NULL CHECK (source_kind IN
                        ('note','memo','run','mission','report','web_source','entry','file')),
    -- 规范化引用串，格式见 0.5；与 source_kind 前缀一致（CHECK 强制）
    source_ref      text NOT NULL,
    -- 仅用于 join / 反查的辅助列，可为 NULL（原文已删）
    note_id         uuid REFERENCES notes(id)        ON DELETE SET NULL,
    memo_id         uuid REFERENCES memos(id)        ON DELETE SET NULL,
    run_id          uuid REFERENCES runs(id)         ON DELETE SET NULL,
    mission_id      uuid REFERENCES missions(id)     ON DELETE SET NULL,
    web_source_id   uuid REFERENCES sources(id)      ON DELETE SET NULL,
    -- 条目覆盖条目：summary 覆盖 progress；progress 覆盖 note
    covers_entry_id uuid REFERENCES kb_entries(id)   ON DELETE SET NULL,
    created_at      timestamptz NOT NULL DEFAULT now(),

    -- 前缀必须是该 kind 认的；不校验 uuid 的具体格式（那是 kb_read 的事）
    CONSTRAINT kb_entry_sources_ref_kind CHECK (
        (source_kind = 'note'       AND source_ref ~ '^note:[0-9a-f-]{36}$')
     OR (source_kind = 'memo'       AND source_ref ~ '^memo:[0-9a-f-]{36}$')
     OR (source_kind = 'run'        AND source_ref ~ '^run:[0-9a-f-]{36}$')
     OR (source_kind = 'mission'    AND source_ref ~ '^mission:[0-9a-f-]{36}$')
     OR (source_kind = 'report'     AND source_ref ~ '^run:[0-9a-f-]{36}$')
     OR (source_kind = 'web_source' AND source_ref ~ '^src:[0-9a-f-]{36}$')
     OR (source_kind = 'entry'      AND source_ref ~ '^kb_[0-9a-f]{32}$')
     OR (source_kind = 'file'       AND source_ref ~ '^file:.{1,500}$')
    ),
    -- 辅助列与 kind 对得上：本 kind 对应的那一列可以非空也可以 NULL（原文已删），
    -- 但**其它 kind 的辅助列必须为 NULL**，防止写入方把 note_id 塞进 run 行
    CONSTRAINT kb_entry_sources_hint_kind CHECK (
           (source_kind <> 'note'       OR (memo_id IS NULL AND run_id IS NULL AND mission_id IS NULL AND web_source_id IS NULL AND covers_entry_id IS NULL))
       AND (source_kind <> 'memo'       OR (note_id IS NULL AND run_id IS NULL AND mission_id IS NULL AND web_source_id IS NULL AND covers_entry_id IS NULL))
       AND (source_kind <> 'run'        OR (note_id IS NULL AND memo_id IS NULL AND mission_id IS NULL AND web_source_id IS NULL AND covers_entry_id IS NULL))
       AND (source_kind <> 'mission'    OR (note_id IS NULL AND memo_id IS NULL AND run_id IS NULL AND web_source_id IS NULL AND covers_entry_id IS NULL))
       AND (source_kind <> 'report'     OR (note_id IS NULL AND memo_id IS NULL AND mission_id IS NULL AND web_source_id IS NULL AND covers_entry_id IS NULL))
       AND (source_kind <> 'web_source' OR (note_id IS NULL AND memo_id IS NULL AND run_id IS NULL AND mission_id IS NULL AND covers_entry_id IS NULL))
       AND (source_kind <> 'entry'      OR (note_id IS NULL AND memo_id IS NULL AND run_id IS NULL AND mission_id IS NULL AND web_source_id IS NULL))
    ),
    CONSTRAINT kb_entry_sources_not_self CHECK (covers_entry_id IS NULL OR covers_entry_id <> entry_id)
);

-- 同一 (条目, 同一个来源) 只允许一行；source_ref 永不置空，所以去重键稳定
CREATE UNIQUE INDEX kb_entry_sources_uniq     ON kb_entry_sources (entry_id, source_ref);
CREATE INDEX kb_entry_sources_note    ON kb_entry_sources (note_id)         WHERE note_id IS NOT NULL;
CREATE INDEX kb_entry_sources_memo    ON kb_entry_sources (memo_id)         WHERE memo_id IS NOT NULL;
CREATE INDEX kb_entry_sources_run     ON kb_entry_sources (run_id)          WHERE run_id IS NOT NULL;
CREATE INDEX kb_entry_sources_mission ON kb_entry_sources (mission_id)      WHERE mission_id IS NOT NULL;
CREATE INDEX kb_entry_sources_covers  ON kb_entry_sources (covers_entry_id) WHERE covers_entry_id IS NOT NULL;
CREATE INDEX kb_entry_sources_web     ON kb_entry_sources (web_source_id)   WHERE web_source_id IS NOT NULL;
-- 反查"这个 ref 被哪些条目覆盖"（不依赖辅助列，原文删除后仍可查）
CREATE INDEX kb_entry_sources_ref     ON kb_entry_sources (source_ref);

-- ---------------------------------------------------------------------------
-- 4) 权限判定：唯一真相（查询层、kb_read、注入、HTTP 全部调它）
-- ---------------------------------------------------------------------------

-- 前提：调用方的查询**已经**按 project_id 过滤（principal 只在其所在项目内查）。
-- 本函数只回答"这个 scope 的这条条目，该主体该不该看见"。
--   user 主体：  p_user=<users.id>, p_admin=<role='admin'>, 其余三个传 NULL
--   agent 主体： p_user=NULL, p_admin=false, p_run/p_team/p_agent = 当前 run 的三元组
CREATE FUNCTION kb_can_read(
    e_scope     text,
    e_project   uuid,
    e_team      uuid,
    e_owner     uuid,
    e_run       uuid,
    e_agent     text,
    p_user      uuid,
    p_admin     boolean,
    p_commander boolean,   -- 主智能体（Commander）：跨全部 scope 放行，见 5.8
    p_run       uuid,
    p_team      uuid,
    p_agent     text
) RETURNS boolean
LANGUAGE sql STABLE PARALLEL SAFE AS $$
    -- 整体 COALESCE(..., false)：SQL 的三值逻辑里"未知"不等于"拒绝"。
    -- 真库演练（00027 上线前）撞到过：普通用户查 team scope 时 p_team IS NULL，
    -- `e_team = p_team` 得 NULL，整条 OR 链最终返回 NULL 而不是 false。
    -- 调用方写 `WHERE kb_can_read(...)` 看不出差别，但 `WHERE NOT kb_can_read(...)`
    -- 会把本该拒绝的行静默漏掉，Go 侧扫 bool 也会报错。见 §1.1 勘误 E-1。
    SELECT COALESCE(
        COALESCE(p_admin, false)
        OR COALESCE(p_commander, false)      -- 主智能体：先于任何归属判定短路放行
        OR (e_scope = 'project' AND (
                p_run IS NOT NULL                                   -- 项目内运行的 agent
             OR EXISTS (SELECT 1 FROM project_members m
                        WHERE m.project_id = e_project AND m.user_id = p_user)))
        OR (e_scope = 'team' AND e_team IS NOT NULL AND (
                (p_team IS NOT NULL AND e_team = p_team)            -- 该团队的 agent
             OR EXISTS (SELECT 1 FROM team_members tm
                        WHERE tm.team_id = e_team AND tm.user_id = p_user)))
        OR (e_scope = 'agent' AND (
                (e_owner IS NOT NULL AND e_owner = p_user)          -- 本人的个人库
             OR (e_run IS NOT NULL AND p_run IS NOT NULL
                 AND e_run = p_run AND e_agent = p_agent)))         -- 同一 agent 自己的
        -- 主智能体私有层：只有它自己（p_commander）。admin 由上方的
        -- COALESCE(p_admin,false) 短路覆盖；这里把"commander 层只对主智能体可见"
        -- 写成显式分支，免得日后有人以为它漏了就"顺手补上"
        OR (e_scope = 'commander' AND COALESCE(p_commander, false))
    , false)
$$;

COMMENT ON FUNCTION kb_can_read(text, uuid, uuid, uuid, uuid, text, uuid, boolean, boolean, uuid, uuid, text)
    IS '知识库 scope 的唯一权限判定；admin 与 commander（主智能体）恒真；team 依赖 team_members；project 依赖 project_members；agent 只认本人或同一 run 的同一 agent；commander 私有层只认 p_commander';

-- ---------------------------------------------------------------------------
-- 5) 上线数据：只建成员关系，不动 notes
-- ---------------------------------------------------------------------------

-- 不做 backfill：notes 保持原样（见 1.4）。新表初始为空。
-- 唯一必须做的事：给现有 admin/operator 建项目成员关系，否则改造上线后
-- 除 admin 外没人读得到项目摘要（kb_can_read 默认拒绝）。
INSERT INTO project_members (project_id, user_id, role)
SELECT p.id, u.id, 'owner'
FROM projects p
CROSS JOIN users u
WHERE u.role = 'admin' AND NOT u.disabled
ON CONFLICT DO NOTHING;

INSERT INTO project_members (project_id, user_id, role)
SELECT p.id, u.id, 'member'
FROM projects p
CROSS JOIN users u
WHERE u.role = 'operator' AND NOT u.disabled
ON CONFLICT DO NOTHING;

-- ---------------------------------------------------------------------------
-- 6) 跨范围读取的审计留痕（5.8）
--    只记"越过自己范围"的读：commander 的每一次 kb_read/kb_search 命中的跨
--    scope 条目、以及任何 principal 拿到的 forbidden。普通同范围读取不记，
--    否则日志量 = 工具调用量（每任务数百行），成本远大于价值。
-- ---------------------------------------------------------------------------

CREATE TABLE kb_access_log (
    id          bigserial PRIMARY KEY,
    at          timestamptz NOT NULL DEFAULT now(),
    -- 谁：user 主体填 user_id，agent 主体填 run/team/agent 三元组
    user_id     uuid REFERENCES users(id) ON DELETE SET NULL,
    run_id      uuid REFERENCES runs(id)  ON DELETE SET NULL,
    team_id     uuid REFERENCES teams(id) ON DELETE SET NULL,
    agent_id    text NOT NULL DEFAULT '',
    -- 以什么身份：admin | commander | member（决定性的是前两个）
    as_role     text NOT NULL CHECK (as_role IN ('user','admin','commander','agent')),
    -- 做了什么
    action      text NOT NULL CHECK (action IN ('read','search','write','denied')),
    entry_ref   text NOT NULL DEFAULT '',   -- 读了哪条（kb_ 或 note:/memo:/run:…）
    entry_scope text NOT NULL DEFAULT '' CHECK (entry_scope IN ('','project','team','agent','commander')),
    cross_scope boolean NOT NULL DEFAULT false,  -- 该条目是否在本主体范围之外
    result      text NOT NULL DEFAULT '' CHECK (result IN ('','ok','forbidden','not_found','tombstone')),
    query       text NOT NULL DEFAULT '',   -- action='search' 时的查询串（截断 200）
    -- 主体至少要有一个可追溯的标识：user、run、或 admin/commander。
    -- 注意 commander 没有 runs 行（它的 runState.id 是 conversation id，见 5.8.1），
    -- 所以它的 run_id 为 NULL，这里必须放行。
    CONSTRAINT kb_access_log_who CHECK (
        user_id IS NOT NULL OR run_id IS NOT NULL OR as_role IN ('admin','commander')
    )
);

CREATE INDEX kb_access_log_at    ON kb_access_log (at DESC);
CREATE INDEX kb_access_log_cross ON kb_access_log (cross_scope, at DESC) WHERE cross_scope;
CREATE INDEX kb_access_log_run   ON kb_access_log (run_id, at DESC)      WHERE run_id IS NOT NULL;
CREATE INDEX kb_access_log_entry ON kb_access_log (entry_ref)            WHERE entry_ref <> '';

COMMENT ON TABLE kb_access_log IS '知识库跨范围读取留痕：主智能体的每次跨 scope 读、以及全部 forbidden；保留期见 5.8.4';

-- +goose Down

DROP TABLE IF EXISTS kb_access_log;
DROP FUNCTION IF EXISTS kb_can_read(text, uuid, uuid, uuid, uuid, text, uuid, boolean, boolean, uuid, uuid, text);
DROP TABLE IF EXISTS kb_entry_sources;
DROP TABLE IF EXISTS kb_entries;
DROP TABLE IF EXISTS team_members;
DROP TABLE IF EXISTS project_members;
