-- +goose Up
-- Prompts per project and per team, over the admin's defaults (app_settings
-- "prompts"). The nearest layer wins: team, then project, then default.
CREATE TABLE prompt_overrides (
    id          uuid PRIMARY KEY DEFAULT uuidv7(),
    project_id  uuid NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    team_id     uuid REFERENCES teams(id) ON DELETE CASCADE, -- NULL = the project layer
    role        text NOT NULL,  -- commander | leader | member | researcher
    text        text NOT NULL,
    updated_by  text NOT NULL DEFAULT '',
    updated_at  timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX prompt_overrides_scope
    ON prompt_overrides (project_id, coalesce(team_id, '00000000-0000-0000-0000-000000000000'::uuid), role);

-- Every change to a layer, or to a team member's duty (seat = the member's
-- name). Only the newest few per item are kept.
CREATE TABLE prompt_versions (
    id          uuid PRIMARY KEY DEFAULT uuidv7(),
    project_id  uuid NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    team_id     uuid REFERENCES teams(id) ON DELETE CASCADE,
    role        text NOT NULL,
    seat        text NOT NULL DEFAULT '',
    text        text NOT NULL, -- '' = back to inheriting (or duty cleared)
    author      text NOT NULL, -- user:<name> | commander:<conversation id>
    reason      text NOT NULL DEFAULT '',
    created_at  timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX prompt_versions_item ON prompt_versions (project_id, team_id, role, seat, created_at DESC);

-- +goose Down
DROP TABLE prompt_versions;
DROP TABLE prompt_overrides;
