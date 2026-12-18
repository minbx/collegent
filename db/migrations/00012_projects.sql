-- +goose Up
-- Projects group teams, missions (and their runs) and conversations. Each
-- team belongs to one project; the knowledge base agents search is the
-- project's. Existing data goes into the default project.
CREATE TABLE projects (
    id          uuid PRIMARY KEY DEFAULT uuidv7(),
    name        text NOT NULL UNIQUE,
    description text NOT NULL DEFAULT '',
    is_default  boolean NOT NULL DEFAULT false,
    created_at  timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX projects_one_default ON projects (is_default) WHERE is_default;
INSERT INTO projects (name, is_default) VALUES ('默认项目', true);

ALTER TABLE teams ADD COLUMN project_id uuid REFERENCES projects(id);
ALTER TABLE missions ADD COLUMN project_id uuid REFERENCES projects(id);
ALTER TABLE runs ADD COLUMN project_id uuid REFERENCES projects(id);
ALTER TABLE conversations ADD COLUMN project_id uuid REFERENCES projects(id);
UPDATE teams SET project_id = (SELECT id FROM projects WHERE is_default);
UPDATE missions SET project_id = (SELECT id FROM projects WHERE is_default);
UPDATE runs SET project_id = (SELECT id FROM projects WHERE is_default);
UPDATE conversations SET project_id = (SELECT id FROM projects WHERE is_default);
ALTER TABLE teams ALTER COLUMN project_id SET NOT NULL;
ALTER TABLE missions ALTER COLUMN project_id SET NOT NULL;
ALTER TABLE runs ALTER COLUMN project_id SET NOT NULL;
ALTER TABLE conversations ALTER COLUMN project_id SET NOT NULL;

-- Team names are unique within a project (a cloned team keeps its name).
ALTER TABLE teams DROP CONSTRAINT teams_name_key;
ALTER TABLE teams ADD CONSTRAINT teams_project_name_key UNIQUE (project_id, name);

CREATE INDEX runs_project ON runs (project_id, created_at DESC);
CREATE INDEX missions_project ON missions (project_id, created_at DESC);

-- +goose Down
DROP INDEX missions_project;
DROP INDEX runs_project;
ALTER TABLE teams DROP CONSTRAINT teams_project_name_key;
ALTER TABLE teams ADD CONSTRAINT teams_name_key UNIQUE (name);
ALTER TABLE conversations DROP COLUMN project_id;
ALTER TABLE runs DROP COLUMN project_id;
ALTER TABLE missions DROP COLUMN project_id;
ALTER TABLE teams DROP COLUMN project_id;
DROP TABLE projects;
