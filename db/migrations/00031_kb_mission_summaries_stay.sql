-- +goose Up
-- One summary per mission, all of them active.
--
-- 00027 allowed one active project summary per project (a single running
-- summary meant to be merged in place). The mission-end hook wrote one summary
-- per mission into that slot, and nothing merged: each new mission's summary
-- marked the previous one 'superseded', and kb_search and the knowledge page
-- only show active rows. A project therefore had exactly one searchable
-- mission summary, its latest (seen on the test copy: of eight missions, only
-- the last could be found).
--
-- The one-active rule now holds only for a project summary that belongs to no
-- mission (the merged one 00027 had in mind; nothing writes it yet), and the
-- mission summaries a later mission had pushed out are active again.
DROP INDEX kb_entries_one_project_summary;
CREATE UNIQUE INDEX kb_entries_one_project_summary
    ON kb_entries (project_id)
    WHERE kind = 'summary' AND scope = 'project' AND status = 'active' AND mission_id IS NULL;

UPDATE kb_entries
   SET status = 'active', superseded_by = NULL, updated_at = now()
 WHERE kind = 'summary' AND scope = 'project' AND status = 'superseded'
   AND mission_id IS NOT NULL AND dedupe_key LIKE 'mission:%';

-- +goose Down
-- Keep the newest mission summary of each project active, as before.
UPDATE kb_entries e
   SET status = 'superseded', updated_at = now()
 WHERE e.kind = 'summary' AND e.scope = 'project' AND e.status = 'active' AND e.mission_id IS NOT NULL
   AND e.created_at < (SELECT max(x.created_at) FROM kb_entries x
                        WHERE x.project_id = e.project_id AND x.kind = 'summary' AND x.scope = 'project' AND x.status = 'active');
DROP INDEX kb_entries_one_project_summary;
CREATE UNIQUE INDEX kb_entries_one_project_summary
    ON kb_entries (project_id)
    WHERE kind = 'summary' AND scope = 'project' AND status = 'active';
