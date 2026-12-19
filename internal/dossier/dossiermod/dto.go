package dossiermod

import (
	"github.com/minbx/collegent/internal/dossier"
)

// RunScores are the records and scores of one run, for its page.
type RunScores struct {
	Entries  []dossier.Entry `json:"entries"`
	CanScore bool            `json:"can_score"`
	Me       string          `json:"me"`
}

type DossierOverview struct {
	Models []*dossier.Model `json:"models"`
}

type DossierModelDetail struct {
	Model   *dossier.Model  `json:"model"`
	Entries []dossier.Entry `json:"entries"`
}

// ScoreRequest is one person's score of one model in one seat of a run.
// Dims maps a dimension (delivery/honesty/cooperation for members,
// dispatch/judgment/reporting for leaders) to 0 (poor), 1 (fair) or 2
// (good); a skipped dimension is left out.
type ScoreRequest struct {
	AgentID string         `json:"agent_id"`
	Model   string         `json:"model"`
	Dims    map[string]int `json:"dims"`
	Note    string         `json:"note"`
}

// RecordKindRequest corrects the kind of work of a member's record.
type RecordKindRequest struct {
	AgentID  string `json:"agent_id"`
	Model    string `json:"model"`
	DutyKind string `json:"duty_kind"`
}
