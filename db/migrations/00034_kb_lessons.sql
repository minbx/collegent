-- +goose Up
-- Lessons: what a mission learned, written at its end by a model that reads
-- the platform's records, in a form another domain can recognise.
--
-- A mission summary says what one team concluded, in that team's words. That
-- is how people remember a case too, and it is why they seldom think of it
-- when the same problem comes back in other clothes: retrieval follows surface
-- similarity, usefulness follows structure (Gentner, Rattermann & Forbus 1993).
-- A lesson therefore separates the problem's essence and the mechanism that
-- worked from the domain's own terms (Hope et al. 2017, purpose/mechanism),
-- and is written against one or two earlier lessons on the same topic, since
-- comparing cases is what yields a transferable schema (Gick & Holyoak 1983).
--
-- A lesson stays in its project until a person has looked at it, as the
-- Army's Center for Army Lessons Learned validates an observation before it is
-- disseminated as a lesson (AR 11-33). reviewed_at says a person looked:
-- sharing it (shared_at) or keeping it in the project both count.
ALTER TABLE kb_entries DROP CONSTRAINT kb_entries_kind_check;
ALTER TABLE kb_entries ADD CONSTRAINT kb_entries_kind_check
    CHECK (kind IN ('summary', 'progress', 'note', 'detail', 'conv_summary', 'lesson'));
ALTER TABLE kb_entries ADD CONSTRAINT kb_entries_lesson_scope
    CHECK (kind <> 'lesson' OR scope = 'project');
ALTER TABLE kb_entries
    ADD COLUMN reviewed_at timestamptz,
    ADD COLUMN reviewed_by uuid REFERENCES users(id) ON DELETE SET NULL;
-- Entries shared before this column existed were looked at by the admin who
-- shared them.
UPDATE kb_entries SET reviewed_at = shared_at, reviewed_by = shared_by WHERE shared_at IS NOT NULL;
CREATE INDEX kb_entries_lesson_pending ON kb_entries (created_at DESC)
    WHERE kind = 'lesson' AND reviewed_at IS NULL AND status = 'active';

-- +goose Down
DROP INDEX kb_entries_lesson_pending;
ALTER TABLE kb_entries DROP COLUMN reviewed_by, DROP COLUMN reviewed_at;
DELETE FROM kb_entries WHERE kind = 'lesson';
ALTER TABLE kb_entries DROP CONSTRAINT kb_entries_lesson_scope;
ALTER TABLE kb_entries DROP CONSTRAINT kb_entries_kind_check;
ALTER TABLE kb_entries ADD CONSTRAINT kb_entries_kind_check
    CHECK (kind IN ('summary', 'progress', 'note', 'detail', 'conv_summary'));
