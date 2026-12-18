-- +goose Up
-- How hard the Commander thinks in this conversation, chosen beside the model
-- on the Commander page. '' = the model's own setting (endpoint settings);
-- otherwise the value is sent as Anthropic's effort or the OpenAI-compatible
-- reasoning_effort. Which values a model accepts depends on its protocol, so
-- the API checks them, not the column.
ALTER TABLE conversations ADD COLUMN effort text NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE conversations DROP COLUMN effort;
