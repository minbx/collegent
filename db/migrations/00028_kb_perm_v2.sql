-- 00028_kb_perm_v2.sql
-- Permission model v2. kb_can_read() gains a 13th argument, p_role (the seat
-- role: leader / member / commander / solo / ''), and three fixes:
--   * a team leader may read the personal libraries of its own team — agent
--     side: same run (e_run = p_run) and p_role='leader'; human side: p_user is
--     'leader' in team_members and e_owner_user_id is a member of the same team
--     (team_members self-join);
--   * project scope is no longer project_members-only: a member of any team in
--     the project counts, and an agent counts only when its run belongs to the
--     project (runs.project_id), not merely because p_run is set;
--   * unchanged from 00027: p_admin / p_commander short-circuit, team = own
--     team + its members, agent = yourself only, commander layer only for the
--     Commander.
--
-- No table changes: kb_entries / team_members / project_members keep their
-- columns exactly as 00027 created them.
--
-- +goose Up

-- CREATE OR REPLACE cannot change the argument list; leaving the 12-argument
-- version in place would keep the old rules alive for any 12-argument caller
-- (and make a 13-argument call ambiguous). Drop it, then create the new one.
DROP FUNCTION IF EXISTS kb_can_read(text, uuid, uuid, uuid, uuid, text, uuid, boolean, boolean, uuid, uuid, text);

-- +goose StatementBegin
CREATE FUNCTION kb_can_read(
    e_scope     text,
    e_project   uuid,
    e_team      uuid,
    e_owner     uuid,
    e_run       uuid,
    e_agent     text,
    p_user      uuid,
    p_admin     boolean,
    p_commander boolean,   -- the Commander: every scope, see 5.8
    p_run       uuid,
    p_team      uuid,
    p_agent     text,
    p_role      text       -- the seat's role: leader / member / commander / solo / ''
) RETURNS boolean
LANGUAGE sql STABLE PARALLEL SAFE AS $$
    -- COALESCE(..., false): SQL's three-valued logic must not turn "unknown"
    -- into "allow" (erratum E-1 of 00027: a plain user on team scope used to
    -- get NULL, which `WHERE NOT kb_can_read(...)` silently dropped).
    SELECT COALESCE(
        COALESCE(p_admin, false)
        OR COALESCE(p_commander, false)
        -- project: a project member, OR a member of any team of the project,
        -- OR an agent whose run belongs to the project.
        OR (e_scope = 'project' AND (
                EXISTS (SELECT 1 FROM project_members m
                        WHERE m.project_id = e_project AND m.user_id = p_user)
             OR EXISTS (SELECT 1 FROM team_members tm
                          JOIN teams t ON t.id = tm.team_id
                         WHERE t.project_id = e_project AND tm.user_id = p_user)
             OR (p_run IS NOT NULL AND EXISTS (
                    SELECT 1 FROM runs r
                     WHERE r.id = p_run AND r.project_id = e_project))))
        -- team: this team's agents, and this team's human members.
        OR (e_scope = 'team' AND e_team IS NOT NULL AND (
                (p_team IS NOT NULL AND e_team = p_team)
             OR EXISTS (SELECT 1 FROM team_members tm
                        WHERE tm.team_id = e_team AND tm.user_id = p_user)))
        -- agent: yourself, or the same agent of the same run, or the team
        -- leader reading a teammate's personal library.
        OR (e_scope = 'agent' AND (
                (e_owner IS NOT NULL AND e_owner = p_user)
             OR (e_run IS NOT NULL AND p_run IS NOT NULL
                 AND e_run = p_run AND e_agent = p_agent)
             -- agent side of the leader branch: same run = same team.
             OR (e_run IS NOT NULL AND p_run IS NOT NULL
                 AND e_run = p_run AND COALESCE(p_role, '') = 'leader')
             -- human side: p_user leads a team that e_owner belongs to.
             OR (e_owner IS NOT NULL AND EXISTS (
                    SELECT 1
                      FROM team_members me
                      JOIN team_members tm ON tm.team_id = me.team_id
                     WHERE me.user_id = p_user
                       AND me.role = 'leader'
                       AND tm.user_id = e_owner))))
        -- The Commander's private layer: only the Commander (admin is already
        -- covered by the first line).
        OR (e_scope = 'commander' AND COALESCE(p_commander, false))
    , false)
$$;
-- +goose StatementEnd

COMMENT ON FUNCTION kb_can_read(text, uuid, uuid, uuid, uuid, text, uuid, boolean, boolean, uuid, uuid, text, text)
    IS 'The single scope judge. admin and commander (the Commander) always pass; team uses team_members; project uses project_members OR team_members of any team in the project OR runs.project_id of p_run; agent = yourself, the same agent of the same run, or a team leader reading its teammates; the commander layer is only for the Commander. p_role: leader reads its team, member does not';

-- +goose Down

DROP FUNCTION IF EXISTS kb_can_read(text, uuid, uuid, uuid, uuid, text, uuid, boolean, boolean, uuid, uuid, text, text);

-- The 00027 definition, verbatim, so a rollback restores the exact rules the
-- old binary calls.
-- +goose StatementBegin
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
-- +goose StatementEnd

COMMENT ON FUNCTION kb_can_read(text, uuid, uuid, uuid, uuid, text, uuid, boolean, boolean, uuid, uuid, text)
    IS '知识库 scope 的唯一权限判定；admin 与 commander（主智能体）恒真；team 依赖 team_members；project 依赖 project_members；agent 只认本人或同一 run 的同一 agent；commander 私有层只认 p_commander';
