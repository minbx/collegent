-- +goose Up
-- The knowledge-base access log records every kb_search and kb_read an agent
-- or the Commander makes, not only the cross-scope ones.
--
-- 00027 planned to log only reads across scopes and denials, to keep the log
-- small. Nothing ever wrote it, and so nobody could tell whether the knowledge
-- base is used at all. NASA ran into exactly this: its Lessons Learned
-- Information System cost about $750,000 a year, and only an audit found that
-- project managers rarely searched it and 12 of 28 had ever contributed
-- (NASA OIG, IG-12-012, 2012). A tool call a few times per task is a small
-- log; what was found and what was read is what the usage question needs.
--
--   query           now the query with every alternative, cut to 1000 runes
--                   (was 200): how agents word a need is the vocabulary data
--   hit_refs        the refs a search returned, in rank order
--   project_id      the project the caller worked in
--   cross_project   the entry (or any hit) belongs to another project, that is,
--                   it reached the caller because a person shared it (00032)
--   conversation_id the Commander's conversation (the Commander has no runs row)
ALTER TABLE kb_access_log
    ADD COLUMN hit_refs        text[]  NOT NULL DEFAULT '{}',
    ADD COLUMN project_id      uuid    REFERENCES projects(id)      ON DELETE SET NULL,
    ADD COLUMN cross_project   boolean NOT NULL DEFAULT false,
    ADD COLUMN conversation_id uuid    REFERENCES conversations(id) ON DELETE SET NULL;
CREATE INDEX kb_access_log_hits    ON kb_access_log USING gin (hit_refs);
CREATE INDEX kb_access_log_project ON kb_access_log (project_id, at DESC) WHERE project_id IS NOT NULL;
COMMENT ON TABLE kb_access_log IS '知识库使用留痕：智能体和主智能体的每次 kb_search（含命中的 ref）与 kb_read';

-- +goose Down
COMMENT ON TABLE kb_access_log IS '知识库跨范围读取留痕：主智能体的每次跨 scope 读、以及全部 forbidden；保留期见 5.8.4';
DROP INDEX kb_access_log_project;
DROP INDEX kb_access_log_hits;
ALTER TABLE kb_access_log
    DROP COLUMN conversation_id,
    DROP COLUMN cross_project,
    DROP COLUMN project_id,
    DROP COLUMN hit_refs;
