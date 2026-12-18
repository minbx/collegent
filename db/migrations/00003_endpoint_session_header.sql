-- +goose Up
-- Name of a request header that carries a stable per-conversation session ID
-- (OpenCode Go requires x-opencode-session). Empty = not sent.
ALTER TABLE endpoints ADD COLUMN session_header text NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE endpoints DROP COLUMN session_header;
