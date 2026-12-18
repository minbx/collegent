-- +goose Up
-- A short title for lists; the full task text stays in missions.title /
-- runs.prompt. Runs carry their mission's label so run lists need no join.
ALTER TABLE missions ADD COLUMN label text NOT NULL DEFAULT '';
ALTER TABLE runs ADD COLUMN label text NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE runs DROP COLUMN label;
ALTER TABLE missions DROP COLUMN label;
