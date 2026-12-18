-- +goose Up
-- The whiteboard stops being web-research only (design: 白板改造：从调研专用到通用).
-- A fixed core the platform checks, plus a shape set per task:
--   commands / files: evidence besides web sources — command numbers (c…)
--     this run ran and files on the team NAS, checked like an acceptance
--     criterion's evidence. Before, a note could only cite web source_ids, and
--     122 of 290 clues on the test copy cited none, at least 46 of them with
--     a command or file written into the text instead.
--   answers: the question note (id) this note answers; supersedes: the note
--     it replaces (kept, marked superseded_by), as an architecture decision
--     record is superseded rather than deleted.
--   tags: free labels; fields: values for the mission's note_fields, the
--     fields the dispatcher set for this kind of task (missions.note_fields),
--     approved with the task the way a Wikidata property is approved before use.
-- kind gains 'decision' (no column change: kind has no check constraint).
ALTER TABLE notes
    ADD COLUMN commands      text[] NOT NULL DEFAULT '{}',
    ADD COLUMN files         text[] NOT NULL DEFAULT '{}',
    ADD COLUMN answers       text   NOT NULL DEFAULT '',
    ADD COLUMN supersedes    text   NOT NULL DEFAULT '',
    ADD COLUMN superseded_by text   NOT NULL DEFAULT '',
    ADD COLUMN tags          text[] NOT NULL DEFAULT '{}',
    ADD COLUMN fields        jsonb  NOT NULL DEFAULT '{}'::jsonb;

ALTER TABLE missions ADD COLUMN note_fields text[] NOT NULL DEFAULT '{}';

-- +goose Down
ALTER TABLE missions DROP COLUMN note_fields;
ALTER TABLE notes
    DROP COLUMN fields, DROP COLUMN tags, DROP COLUMN superseded_by, DROP COLUMN supersedes,
    DROP COLUMN answers, DROP COLUMN files, DROP COLUMN commands;
