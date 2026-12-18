package core

import "time"

// RunAudit is the kind of an auditor's own run.
const RunAudit RunKind = "audit"

// Audit triggers.
const (
	AuditManual    = "manual"    // the user asked for it
	AuditCommander = "commander" // the Commander proposed it and the user approved
	AuditRisk      = "risk"      // the project audits risky runs automatically
)

// ProjectAuditor is a project's auditor setting. The auditor is off by
// default; Auto audits a run when it ends with a risk sign.
type ProjectAuditor struct {
	Auto     bool   `json:"auto"`
	Endpoint string `json:"endpoint,omitempty"`
	Model    string `json:"model,omitempty"`
}

// Finding attribution: whose problem it is.
const (
	BlameModel    = "model"    // what an agent did (fabricated, ignored a blocker, …)
	BlamePlatform = "platform" // the platform misled or failed the agents
	BlameProcess  = "process"  // the task or the way the team was run
	BlameUnclear  = "unclear"
)

type AuditFinding struct {
	Severity    string   `json:"severity"`    // high | medium | low
	Attribution string   `json:"attribution"` // model | platform | process | unclear
	Agents      []string `json:"agents"`      // who, by name (model findings)
	Title       string   `json:"title"`
	Detail      string   `json:"detail"`
	Evidence    []string `json:"evidence"`   // checked: e…, c…, n…, /nas/… that exist in the run
	Unverified  []string `json:"unverified"` // cited but not found in the run
	Advice      string   `json:"advice,omitempty"`
}

type Audit struct {
	ID          string         `json:"id"`
	RunID       string         `json:"run_id"`        // the audit's own run
	TargetRunID string         `json:"target_run_id"` // the run audited
	Trigger     string         `json:"trigger"`
	Reasons     []string       `json:"reasons"`
	RequestedBy string         `json:"requested_by,omitempty"`
	Summary     string         `json:"summary"`
	Findings    []AuditFinding `json:"findings"`
	Status      RunStatus      `json:"status"` // of the audit's run
	ProjectID   string         `json:"project_id"`
	CreatedAt   time.Time      `json:"created_at"`
	FinishedAt  *time.Time     `json:"finished_at,omitempty"`
	// In lists: what was audited.
	TargetLabel string `json:"target_label,omitempty"`
	TargetTeam  string `json:"target_team,omitempty"`
}
