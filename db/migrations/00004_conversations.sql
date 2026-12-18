-- +goose Up
-- Chat with the Commander. native_history is the provider-native transcript
-- (restored as-is when the same endpoint/model continues the conversation);
-- the event log is the provider-neutral record used for display and for
-- rebuilding the transcript after a model switch.
CREATE TABLE conversations (
    id             uuid PRIMARY KEY DEFAULT uuidv7(),
    title          text NOT NULL DEFAULT '',
    created_by     uuid REFERENCES users(id) ON DELETE SET NULL,
    endpoint       text NOT NULL,
    model          text NOT NULL,
    status         text NOT NULL DEFAULT 'idle',
    usage          jsonb NOT NULL DEFAULT '{}'::jsonb,
    cost_usd       double precision NOT NULL DEFAULT 0,
    native_key     text NOT NULL DEFAULT '',
    native_history jsonb,
    created_at     timestamptz NOT NULL DEFAULT now(),
    updated_at     timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX conversations_created_by ON conversations (created_by, updated_at DESC);

ALTER TABLE events ADD COLUMN conversation_id uuid REFERENCES conversations(id) ON DELETE CASCADE;
CREATE INDEX events_conversation_id_id ON events (conversation_id, id) WHERE conversation_id IS NOT NULL;

ALTER TABLE sources ADD COLUMN conversation_id uuid REFERENCES conversations(id) ON DELETE CASCADE;

-- +goose Down
ALTER TABLE sources DROP COLUMN conversation_id;
DROP INDEX events_conversation_id_id;
ALTER TABLE events DROP COLUMN conversation_id;
DROP TABLE conversations;
