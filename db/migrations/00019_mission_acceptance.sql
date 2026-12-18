-- +goose Up
-- What "done" means for a mission, written when it is dispatched; the
-- teams' reports answer each criterion and the platform checks the evidence.
ALTER TABLE missions ADD COLUMN acceptance jsonb NOT NULL DEFAULT '[]';

-- +goose Down
ALTER TABLE missions DROP COLUMN acceptance;
