-- +goose Up
-- History of the admin's default prompts (管理 › 提示词): the whole role
-- configuration (default text and per-model variants) after each change.
CREATE TABLE prompt_default_versions (
    id          uuid PRIMARY KEY DEFAULT uuidv7(),
    role        text NOT NULL,
    text        text NOT NULL,           -- '' = the built-in template
    variants    jsonb NOT NULL DEFAULT '[]',
    author      text NOT NULL,           -- user:<name> | commander:<conversation id>
    reason      text NOT NULL DEFAULT '',
    created_at  timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX prompt_default_versions_role ON prompt_default_versions (role, created_at DESC);

-- +goose Down
DROP TABLE prompt_default_versions;
