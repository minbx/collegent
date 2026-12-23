-- +goose Up
-- Tools agents installed for their project (install_tools): Debian packages
-- unpacked into the project's own directory and laid over the system
-- directories in its agents' view. The host itself does not have them.
CREATE TABLE project_tools (
    id              uuid        PRIMARY KEY DEFAULT uuidv7(),
    project_id      uuid        NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    packages        text[]      NOT NULL,              -- as asked for
    installed       text[]      NOT NULL DEFAULT '{}', -- what that brought, dependencies included: name version
    commands        text[]      NOT NULL DEFAULT '{}',
    bytes           bigint      NOT NULL DEFAULT 0,    -- downloaded
    why             text        NOT NULL DEFAULT '',
    agent_id        text        NOT NULL DEFAULT '',
    run_id          uuid        REFERENCES runs (id) ON DELETE SET NULL,
    conversation_id uuid        REFERENCES conversations (id) ON DELETE SET NULL,
    created_at      timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX project_tools_project_idx ON project_tools (project_id, created_at);

-- +goose Down
DROP TABLE project_tools;
