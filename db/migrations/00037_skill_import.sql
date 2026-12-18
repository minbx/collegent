-- +goose Up
-- Skills from outside the platform (internal/skillpkg): a zip, a lone
-- SKILL.md, or a GitHub folder. They wait for review like drafted ones; the
-- reviewer sees where they came from, a fingerprint of their files, their
-- licence, and what the import check marked.
ALTER TABLE skills
    ADD COLUMN source      text NOT NULL DEFAULT '', -- a GitHub address, or "上传：<file name>"
    ADD COLUMN fingerprint text NOT NULL DEFAULT '', -- sha256 over the sorted "path sha256" lines
    ADD COLUMN license     text NOT NULL DEFAULT '';
CREATE INDEX skills_fingerprint ON skills (fingerprint) WHERE fingerprint <> '';

-- The files of an imported skill, SKILL.md included, as they arrived.
CREATE TABLE skill_files (
    skill_id uuid NOT NULL REFERENCES skills(id) ON DELETE CASCADE,
    path     text NOT NULL,
    content  bytea NOT NULL,
    size     integer NOT NULL,
    sha256   text NOT NULL,
    is_text  boolean NOT NULL,
    PRIMARY KEY (skill_id, path)
);

-- +goose Down
DROP TABLE skill_files;
DROP INDEX skills_fingerprint;
ALTER TABLE skills DROP COLUMN license, DROP COLUMN fingerprint, DROP COLUMN source;
