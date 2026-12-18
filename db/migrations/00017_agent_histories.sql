-- +goose Up
-- Each team agent's model context (the provider's native history), kept
-- up to date during a run so a finished or interrupted run can be resumed
-- with its members remembering what they did.
CREATE TABLE agent_histories (
    run_id      uuid NOT NULL REFERENCES runs(id) ON DELETE CASCADE,
    agent_id    text NOT NULL,
    endpoint    text NOT NULL,
    model       text NOT NULL,
    history     jsonb NOT NULL,
    updated_at  timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (run_id, agent_id)
);

-- +goose Down
DROP TABLE agent_histories;
