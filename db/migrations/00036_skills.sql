-- +goose Up
-- Skills: a way of doing one kind of work, distilled from reviewed lessons and
-- handed to the agents of the projects that enable it. A lesson is what
-- happened once (an incident report); a skill is what to do next time (the
-- checklist the reports were boiled down to), and it is what gets shared.
-- The shape follows the Agent Skills format (agentskills.io/specification):
-- a name, a description that says what it does and when to use it, a
-- Markdown body, and files next to it (here references/lessons.md, the lessons
-- it rests on).
CREATE TABLE skills (
    id            uuid PRIMARY KEY DEFAULT uuidv7(),
    -- Agent Skills name: lowercase letters, digits and single hyphens, at most
    -- 64; empty while the draft is being written.
    name          text NOT NULL DEFAULT '',
    title         text NOT NULL DEFAULT '',
    description   text NOT NULL DEFAULT '' CHECK (char_length(description) <= 1024),
    body          text NOT NULL DEFAULT '',
    -- references/lessons.md as it was when the draft was written, so the skill
    -- keeps its grounds when a lesson is later archived or deleted.
    references_md text NOT NULL DEFAULT '',
    -- drafting: the model is writing it; pending: waiting for a person;
    -- active: reviewed, projects may enable it; failed: the draft failed;
    -- retired: taken out of use.
    status        text NOT NULL CHECK (status IN ('drafting', 'pending', 'active', 'failed', 'retired')),
    origin        text NOT NULL DEFAULT 'internal' CHECK (origin IN ('internal', 'imported')),
    -- what the person asked a skill about
    theme         text NOT NULL DEFAULT '',
    topics        text[] NOT NULL DEFAULT '{}',
    version       integer NOT NULL DEFAULT 1,
    error         text NOT NULL DEFAULT '',
    -- model, cost, the checks of each step's grounds
    meta          jsonb NOT NULL DEFAULT '{}',
    created_by    uuid REFERENCES users(id) ON DELETE SET NULL,
    created_at    timestamptz NOT NULL DEFAULT now(),
    updated_at    timestamptz NOT NULL DEFAULT now(),
    reviewed_at   timestamptz,
    reviewed_by   uuid REFERENCES users(id) ON DELETE SET NULL
);
-- One live skill per name: an agent asks for a skill by its name.
CREATE UNIQUE INDEX skills_live_name ON skills (name) WHERE name <> '' AND status IN ('pending', 'active');
CREATE INDEX skills_status ON skills (status, created_at DESC);

-- The reviewed lessons a skill was distilled from.
CREATE TABLE skill_sources (
    skill_id uuid NOT NULL REFERENCES skills(id) ON DELETE CASCADE,
    entry_id uuid NOT NULL REFERENCES kb_entries(id) ON DELETE CASCADE,
    PRIMARY KEY (skill_id, entry_id)
);
CREATE INDEX skill_sources_entry ON skill_sources (entry_id);

-- Which skills a project hands its agents. A project picks, the way each
-- airline decides which of CAST's safety enhancements it puts in place: the
-- list is sent with every model call, so it holds only what the project uses.
CREATE TABLE project_skills (
    project_id uuid NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    skill_id   uuid NOT NULL REFERENCES skills(id) ON DELETE CASCADE,
    enabled_by uuid REFERENCES users(id) ON DELETE SET NULL,
    enabled_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (project_id, skill_id)
);

-- Every skill_read by an agent: which skill, in which run, by whom. What the
-- runs that read a skill went on to achieve is measured from here.
CREATE TABLE skill_reads (
    id         bigserial PRIMARY KEY,
    skill_id   uuid NOT NULL REFERENCES skills(id) ON DELETE CASCADE,
    version    integer NOT NULL,
    project_id uuid REFERENCES projects(id) ON DELETE SET NULL,
    run_id     uuid REFERENCES runs(id) ON DELETE SET NULL,
    agent_id   text NOT NULL DEFAULT '',
    path       text NOT NULL DEFAULT 'SKILL.md',
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX skill_reads_skill ON skill_reads (skill_id, created_at DESC);
CREATE INDEX skill_reads_run ON skill_reads (run_id);

-- +goose Down
DROP TABLE skill_reads;
DROP TABLE project_skills;
DROP TABLE skill_sources;
DROP TABLE skills;
