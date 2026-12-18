-- +goose Up
-- Where each file of a team's shared directory (NAS) last came from: written
-- by hand with a file tool, or produced by a command on an agent's computer
-- or a remote computer. A hand-written file must not pass for, or replace,
-- the output of a command such as a test run.
CREATE TABLE nas_files (
    run_id      uuid NOT NULL REFERENCES runs(id) ON DELETE CASCADE,
    path        text NOT NULL,              -- as in the run's file tree: nas/…
    agent_id    text NOT NULL,
    how         text NOT NULL,              -- written | command
    computer    text NOT NULL DEFAULT '',   -- remote computer of a remote command
    updated_at  timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (run_id, path)
);

-- +goose Down
DROP TABLE nas_files;
