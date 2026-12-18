-- 00029_kb_team_archive.sql
-- Deleting a team archives its knowledge; it must not delete it.
--
-- 00027 created kb_entries.team_id as REFERENCES teams(id) ON DELETE CASCADE,
-- and no code in the repo ever runs DELETE FROM kb_entries: the cascade was the
-- only delete path. So `DELETE FROM teams` physically removed every entry the
-- team had written (122 rows were lost that way). The rule we want instead:
-- a deleted team's knowledge stays readable, it only leaves the active shelf —
-- 「团队删了就归档，可以查阅知识库，只是不在 active 的知识库中」.
--
-- This migration therefore:
--   1. turns the foreign key into ON DELETE SET NULL: deleting a team no longer
--      reaches the rows at all;
--   2. archives them in a BEFORE DELETE ON teams trigger, so *every* delete
--      path archives: the HTTP API, the Commander's delete_team tool, a psql
--      session years from now. A Go-side hook can only cover the paths it knows
--      about; a trigger cannot be bypassed;
--   3. moves scope 'team' -> 'project'. kb_entries_team_scope requires a
--      non-NULL team_id while scope='team', and after the delete team_id is
--      NULL and the team_members rows are gone, so a surviving 'team' row would
--      be both invalid and unreadable. As 'project' it is readable by whoever
--      can read the project — that is the "仍可查阅" half of the requirement.
--      Rows of scope 'agent' keep their scope: turning somebody's personal
--      library into project knowledge would leak it. They stay readable by
--      their owner / run through kb_read(ref);
--   4. records the origin in meta: archived_from_team, archived_from_team_id,
--      archived_prev_status, archived_at.
--
-- status, not a new archived_at column: 00027 already declares
-- kb_entries_status_check AS status IN ('active','superseded','archived'), so
-- 'archived' is an expressible state today. A second timestamp column would
-- duplicate it and make every query learn a second predicate; the index below
-- makes the default "exclude archived" filter cheap instead.
--
-- kb_entry_sources is deliberately untouched: its rows hang off entry_id
-- (ON DELETE CASCADE), the entries stay, so the sources stay with them.

-- +goose Up

-- ---------------------------------------------------------------------------
-- 1) 外键：删团队不再级联删除知识（约束名以真库为准：kb_entries_team_id_fkey）
-- ---------------------------------------------------------------------------
ALTER TABLE kb_entries DROP CONSTRAINT kb_entries_team_id_fkey;

ALTER TABLE kb_entries
    ADD CONSTRAINT kb_entries_team_id_fkey
    FOREIGN KEY (team_id) REFERENCES teams(id) ON DELETE SET NULL;

-- ---------------------------------------------------------------------------
-- 2) 归档触发器：任何 DELETE FROM teams 都先走到这里
-- ---------------------------------------------------------------------------
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION kb_archive_team_entries() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    UPDATE kb_entries
       SET status = 'archived',
           -- 团队没了，team scope 就不能留：kb_entries_team_scope 要求
           -- scope='team' 时 team_id 非空，而删除后 team_id 会被置 NULL。
           -- agent scope 保持原样：个人库不能因为团队被删就变成全项目可见。
           scope  = CASE WHEN scope = 'team' THEN 'project' ELSE scope END,
           -- SET 表达式读到的都是更新前的值，所以这里是原 status。
           meta   = COALESCE(meta, '{}'::jsonb) || jsonb_build_object(
                        'archived_from_team',    OLD.name,
                        'archived_from_team_id', OLD.id::text,
                        'archived_prev_status',  status,
                        'archived_at',           now()
                    ),
           updated_at = now()
     WHERE team_id = OLD.id;
    RETURN OLD;
END;
$$;
-- +goose StatementEnd

COMMENT ON FUNCTION kb_archive_team_entries()
    IS 'BEFORE DELETE ON teams: 归档该团队的全部 kb_entries（status=archived、scope team→project、meta 记原团队），删团队不再删知识';

-- +goose StatementBegin
CREATE TRIGGER teams_archive_kb_entries
    BEFORE DELETE ON teams
    FOR EACH ROW EXECUTE FUNCTION kb_archive_team_entries();
-- +goose StatementEnd

-- ---------------------------------------------------------------------------
-- 3) 默认查询（排除归档）的支撑索引：GET /api/kb/entries?archived=active 与
--    archived=only 都落在 (project_id, status) 上
-- ---------------------------------------------------------------------------
CREATE INDEX kb_entries_project_status ON kb_entries (project_id, status);

-- +goose Down

DROP TRIGGER IF EXISTS teams_archive_kb_entries ON teams;
DROP FUNCTION IF EXISTS kb_archive_team_entries();
DROP INDEX IF EXISTS kb_entries_project_status;

-- 恢复原外键（00027 的 ON DELETE CASCADE）。
ALTER TABLE kb_entries DROP CONSTRAINT IF EXISTS kb_entries_team_id_fkey;

ALTER TABLE kb_entries
    ADD CONSTRAINT kb_entries_team_id_fkey
    FOREIGN KEY (team_id) REFERENCES teams(id) ON DELETE CASCADE;

-- 数据不还原：被归档的行保持 status='archived'、scope='project'、team_id NULL
-- （原团队已经不存在，迁移无法把它重新挂回去）。结构回滚是干净的；
-- 重新启用级联后，这些行不会再被任何团队删除动作碰到。
