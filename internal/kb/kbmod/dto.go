package kbmod

import (
	"encoding/json"

	"github.com/minbx/collegent/internal/core"

	"github.com/minbx/collegent/internal/store"
)

// KBEntrySummary is one row of the list: metadata only, no body.
type KBEntrySummary struct {
	Ref         string          `json:"ref"`
	Title       string          `json:"title"`
	Kind        string          `json:"kind"`
	Scope       string          `json:"scope"`
	ProjectID   string          `json:"project_id"`
	TeamID      string          `json:"team_id,omitempty"`
	TokenCount  int             `json:"token_count"`
	Status      string          `json:"status"`
	SourceCount int             `json:"source_count"`
	CreatedAt   string          `json:"created_at"`
	Meta        json.RawMessage `json:"meta,omitempty"`
	SharedAt    string          `json:"shared_at,omitempty"`
	ReviewedAt  string          `json:"reviewed_at,omitempty"`
	Topics      []string        `json:"topics,omitempty"` // CWE View-699 ids (00035)
	// Usage: how often agents met the entry (kb_access_log); absent when
	// nobody has yet.
	Usage *store.KBUsage `json:"usage,omitempty"`
}

// KBEntryList is the list response. Truncated says "there are more rows than
// this page shows", computed from total rather than guessed from len(entries).
type KBEntryList struct {
	Entries   []KBEntrySummary `json:"entries"`
	Total     int              `json:"total"`
	Truncated bool             `json:"truncated"`
	Limit     int              `json:"limit"`
	Offset    int              `json:"offset"`
}

// KBEntryDetail is the detail response: the whole row including the body, the
// sources it was built from, and whether anything behind it has gone missing.
type KBEntryDetail struct {
	Entry    KBEntryFull   `json:"entry"`
	Sources  []KBSourceRef `json:"sources"`
	Degraded bool          `json:"degraded"`
	Usage    store.KBUsage `json:"usage"`
}

// KBEntryFull is one kb_entries row as this screen shows it.
type KBEntryFull struct {
	Ref          string          `json:"ref"`
	ID           string          `json:"id"`
	Title        string          `json:"title"`
	Kind         string          `json:"kind"`
	Scope        string          `json:"scope"`
	ProjectID    string          `json:"project_id"`
	TeamID       string          `json:"team_id,omitempty"`
	AgentID      string          `json:"agent_id,omitempty"`
	OwnerUserID  string          `json:"owner_user_id,omitempty"`
	RunID        string          `json:"run_id,omitempty"`
	MissionID    string          `json:"mission_id,omitempty"`
	Body         string          `json:"body"`
	TokenCount   int             `json:"token_count"`
	Status       string          `json:"status"`
	Searchable   bool            `json:"searchable"`
	DedupeKey    string          `json:"dedupe_key,omitempty"`
	FoldedInto   string          `json:"folded_into,omitempty"`
	SupersededBy string          `json:"superseded_by,omitempty"`
	CompressedAt string          `json:"compressed_at,omitempty"`
	Meta         json.RawMessage `json:"meta,omitempty"`
	CreatedAt    string          `json:"created_at"`
	UpdatedAt    string          `json:"updated_at"`
	SharedAt     string          `json:"shared_at,omitempty"`
	ReviewedAt   string          `json:"reviewed_at,omitempty"`
	Topics       []string        `json:"topics,omitempty"`
}

// KBSourceRef is one recorded source of an entry.
type KBSourceRef struct {
	Kind string `json:"kind"`
	Ref  string `json:"ref"`
	Live bool   `json:"live"`
}

// KBShareRequest shares a project-level entry with every project, or takes it
// back.
type KBShareRequest struct {
	Shared bool `json:"shared"`
}

// KBTopic is one topic of the vocabulary, for labels and links.
type KBTopic struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Zh    string `json:"zh"`
	Group string `json:"group,omitempty"`
	Vocab string `json:"vocab"`
	Href  string `json:"href"`
}

// KBHit is one archived whiteboard note found by /api/kb/search.
type KBHit struct {
	Entry core.KBEntry `json:"entry"`
	Score float64      `json:"score"`
}
