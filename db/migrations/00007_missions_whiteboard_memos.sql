-- +goose Up
-- A mission is one dispatch from the Commander (one team, or several teams
-- competing on the same question) or one directly started run. It is
-- finished once it was fully dispatched and none of its runs is running;
-- only then do its teams' whiteboards become searchable (knowledge base).
CREATE TABLE missions (
    id              uuid PRIMARY KEY DEFAULT uuidv7(),
    created_at      timestamptz NOT NULL DEFAULT now(),
    title           text NOT NULL,
    kind            text NOT NULL,              -- solo | team | contest
    conversation_id uuid REFERENCES conversations(id) ON DELETE SET NULL,
    created_by      uuid REFERENCES users(id) ON DELETE SET NULL,
    use_kb          boolean NOT NULL DEFAULT true, -- its agents may search the knowledge base
    dispatched      boolean NOT NULL DEFAULT false,
    finished_at     timestamptz
);
CREATE INDEX missions_created_at ON missions (created_at DESC);

ALTER TABLE runs ADD COLUMN mission_id uuid REFERENCES missions(id) ON DELETE SET NULL;
CREATE INDEX runs_mission_id ON runs (mission_id);

-- Existing runs: one finished mission per contest, or per run.
INSERT INTO missions (id, created_at, title, kind, created_by, dispatched, finished_at)
SELECT COALESCE(contest_id, id),
       min(created_at),
       min(prompt),
       CASE WHEN count(*) > 1 THEN 'contest' ELSE min(kind) END,
       (array_agg(created_by))[1],
       true,
       max(COALESCE(finished_at, created_at))
FROM runs
GROUP BY COALESCE(contest_id, id);
UPDATE runs SET mission_id = COALESCE(contest_id, id);

-- Team whiteboard: notes gain a kind, links to the notes they build on,
-- a review status set by the leader, and a short per-run reference (n1, n2…).
ALTER TABLE notes
    ADD COLUMN ref         text NOT NULL DEFAULT '',
    ADD COLUMN kind        text NOT NULL DEFAULT 'clue',   -- clue | inference | question
    ADD COLUMN based_on    text[] NOT NULL DEFAULT '{}',   -- note IDs
    ADD COLUMN status      text NOT NULL DEFAULT 'open',   -- open | verified | disputed | rejected
    ADD COLUMN review_note text NOT NULL DEFAULT '',
    ADD COLUMN reviewed_by text NOT NULL DEFAULT '',
    ADD COLUMN updated_at  timestamptz NOT NULL DEFAULT now();
UPDATE notes n SET ref = 'n' || x.rn, updated_at = n.created_at
FROM (SELECT id, row_number() OVER (PARTITION BY run_id ORDER BY created_at, id) AS rn FROM notes) x
WHERE x.id = n.id;

-- Private memos: only the agent that wrote them (and humans) can read them.
CREATE TABLE memos (
    id         uuid PRIMARY KEY DEFAULT uuidv7(),
    run_id     uuid NOT NULL REFERENCES runs(id) ON DELETE CASCADE,
    agent_id   text NOT NULL,
    content    text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX memos_run_agent ON memos (run_id, agent_id);

-- +goose Down
DROP TABLE memos;
ALTER TABLE notes
    DROP COLUMN ref, DROP COLUMN kind, DROP COLUMN based_on, DROP COLUMN status,
    DROP COLUMN review_note, DROP COLUMN reviewed_by, DROP COLUMN updated_at;
DROP INDEX runs_mission_id;
ALTER TABLE runs DROP COLUMN mission_id;
DROP TABLE missions;
