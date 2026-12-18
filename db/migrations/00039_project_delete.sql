-- +goose Up
-- Deleting a project now asks whether its data goes too. Without it the
-- project is only taken off the lists (deleted_at): its teams, missions,
-- conversations, knowledge and agent records stay, still counted in costs
-- and dossiers. With it everything is deleted outright (no column needed).
-- The name must only be unique among the projects still in use, so a name
-- can be taken again after its project was deleted.
ALTER TABLE projects ADD COLUMN deleted_at timestamptz;
ALTER TABLE projects DROP CONSTRAINT projects_name_key;
CREATE UNIQUE INDEX projects_name_live ON projects (name) WHERE deleted_at IS NULL;

-- +goose Down
-- Projects deleted without their data come back; the old unique name
-- constraint fails if a deleted name was taken again.
DROP INDEX projects_name_live;
ALTER TABLE projects ADD CONSTRAINT projects_name_key UNIQUE (name);
ALTER TABLE projects DROP COLUMN deleted_at;
