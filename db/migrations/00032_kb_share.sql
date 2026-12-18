-- +goose Up
-- Sharing a project-level entry with every project.
--
-- The knowledge base is scoped by project, so a team in one project never sees
-- what another project learned, even when it is exactly what it needs (a game
-- team with a database problem, an archive full of a supermarket system's
-- database lessons). Like a consulting firm that strips client-specific
-- material before a piece of work becomes reusable across clients, a person
-- decides: an admin shares an entry, and from then on agents and people of
-- every project can find and read it. Only project-scope entries can be shared;
-- team, personal and Commander entries stay where they are.
ALTER TABLE kb_entries
    ADD COLUMN shared_at timestamptz,
    ADD COLUMN shared_by uuid REFERENCES users(id) ON DELETE SET NULL;
ALTER TABLE kb_entries
    ADD CONSTRAINT kb_entries_share_project_scope CHECK (shared_at IS NULL OR scope = 'project');
CREATE INDEX kb_entries_shared ON kb_entries (shared_at) WHERE shared_at IS NOT NULL;

-- +goose Down
DROP INDEX kb_entries_shared;
ALTER TABLE kb_entries DROP CONSTRAINT kb_entries_share_project_scope;
ALTER TABLE kb_entries DROP COLUMN shared_by, DROP COLUMN shared_at;
