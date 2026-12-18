-- +goose Up
-- Where a conversation's title came from: '' none yet, 'auto' the first
-- message (placeholder), 'model' written by the Commander's model, 'user'
-- set by hand (never replaced). titled_turns is the number of user
-- messages the title was written from.
ALTER TABLE conversations
    ADD COLUMN title_source text NOT NULL DEFAULT '',
    ADD COLUMN titled_turns integer NOT NULL DEFAULT 0;
UPDATE conversations SET title_source = 'auto' WHERE title <> '';

-- +goose Down
ALTER TABLE conversations DROP COLUMN titled_turns, DROP COLUMN title_source;
