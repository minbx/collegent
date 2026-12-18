-- +goose Up
-- Topic tags from a controlled vocabulary (internal/kb/topics_cwe.go: the
-- groupings of MITRE's CWE View-699). The model that writes a lesson tags it,
-- and an agent that searches can name the topics of its own problem: both
-- pick from the same list, the way MEDLINE indexers and PubMed searchers both
-- use MeSH, so they meet even when their words differ.
ALTER TABLE kb_entries ADD COLUMN topics text[] NOT NULL DEFAULT '{}';
CREATE INDEX kb_entries_topics ON kb_entries USING gin (topics);

-- +goose Down
DROP INDEX kb_entries_topics;
ALTER TABLE kb_entries DROP COLUMN topics;
