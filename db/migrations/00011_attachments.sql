-- +goose Up
-- Files and images attached to messages in a conversation with the
-- Commander. text holds what was extracted from a document for the model.
CREATE TABLE attachments (
    id              uuid PRIMARY KEY DEFAULT uuidv7(),
    conversation_id uuid NOT NULL REFERENCES conversations(id) ON DELETE CASCADE,
    created_by      uuid REFERENCES users(id) ON DELETE SET NULL,
    name            text NOT NULL,
    mime            text NOT NULL,
    size            bigint NOT NULL,
    kind            text NOT NULL, -- image | file
    data            bytea NOT NULL,
    text            text NOT NULL DEFAULT '',
    info            text NOT NULL DEFAULT '',
    sent            boolean NOT NULL DEFAULT false,
    created_at      timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX attachments_conversation ON attachments (conversation_id);

-- +goose Down
DROP TABLE attachments;
