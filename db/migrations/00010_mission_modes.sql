-- +goose Up
-- How the teams of a mission work together: '' (one team or solo),
-- contest, collab, split or review. stage marks a run's part in a review
-- mission: target, review or response.
ALTER TABLE missions ADD COLUMN mode text NOT NULL DEFAULT '';
UPDATE missions SET mode = 'contest' WHERE kind = 'contest';
ALTER TABLE runs ADD COLUMN stage text NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE runs DROP COLUMN stage;
ALTER TABLE missions DROP COLUMN mode;
