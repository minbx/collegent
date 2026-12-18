// Package core defines the domain model shared by every other package.
// Types here are also exported to the web frontend through tygo, so keep
// them plain data (no methods with side effects, no unexported fields that
// matter on the wire).
package core

import (
	"encoding/json"
	"time"
)

// EventType names one kind of immutable event in the event log.
type EventType string

const (
	// Run lifecycle.
	EvRunCreated  EventType = "run.created"
	EvRunFinished EventType = "run.finished"
	// run.resumed: a finished run was reopened and carries on.
	EvRunResumed EventType = "run.resumed"
	// run.interrupted: the process went away (deploy, restart) while the run
	// was going. Not an ending: the run stays running and is recovered.
	EvRunInterrupted EventType = "run.interrupted"
	// agent.replaced: a member's seat was given to another model.
	EvAgentReplaced EventType = "agent.replaced"

	// Agent lifecycle.
	EvAgentStarted EventType = "agent.started"
	EvAgentError   EventType = "agent.error"

	// LLM interaction. llm.delta is ephemeral: it is pushed to live
	// subscribers but never persisted; llm.completed carries the full text.
	EvLLMRequested EventType = "llm.requested"
	EvLLMDelta     EventType = "llm.delta"
	EvLLMCompleted EventType = "llm.completed"

	// Tools.
	EvToolCalled EventType = "tool.called"
	EvToolResult EventType = "tool.result"

	// Knowledge base.
	// EvKBMissionSummary is the mission-end roll-up into the project scope:
	// the payload carries the entry ref (ok) or the error (failed).
	EvKBMissionSummary EventType = "kb.mission_summary"
	// EvKBLesson is the mission-end lesson (00034): the entry ref and how
	// many lessons the platform's check supported, the skip reason, or the
	// error; with the model call's usage and cost.
	EvKBLesson EventType = "kb.lesson"
)

// Event is one entry of the append-only event log.
type Event struct {
	// ID is assigned by the store; 0 for ephemeral events (llm.delta).
	ID    int64     `json:"id"`
	TS    time.Time `json:"ts"`
	RunID string    `json:"run_id,omitempty"`
	// ConversationID is set instead of RunID for chat events.
	ConversationID string          `json:"conversation_id,omitempty"`
	AgentID        string          `json:"agent_id,omitempty"`
	ParentID       int64           `json:"parent_id,omitempty"`
	Type           EventType       `json:"type"`
	Payload        json.RawMessage `json:"payload" tstype:"unknown"`
}

// ---- Payloads (one struct per EventType) ----

type RunCreatedPayload struct {
	Kind     RunKind     `json:"kind"`
	Endpoint string      `json:"endpoint,omitempty"`
	Model    string      `json:"model,omitempty"`
	Prompt   string      `json:"prompt"`
	TeamName string      `json:"team_name,omitempty"`
	Agents   []TeamAgent `json:"agents"`
}

// RunKind distinguishes a single agent from a team run.
type RunKind string

const (
	RunSolo RunKind = "solo"
	RunTeam RunKind = "team"
)

type RunInterruptedPayload struct {
	Reason string `json:"reason"`
	Turns  int    `json:"turns"` // model calls made before the interruption
}

type RunResumedPayload struct {
	By    string    `json:"by"`             // who asked: a username, or "主智能体"
	After RunStatus `json:"after"`          // how the run had ended
	Note  string    `json:"note,omitempty"` // extra instructions for the leader
}

type AgentReplacedPayload struct {
	Agent  string           `json:"agent"` // agent ID (the seat)
	Name   string           `json:"name"`
	From   AgentModelChoice `json:"from"`
	To     AgentModelChoice `json:"to"`
	Reason string           `json:"reason,omitempty"`
	By     string           `json:"by"`   // a username, or "主智能体"
	Live   bool             `json:"live"` // while the run was going (else it carried on)
}

// AgentModelChoice is the endpoint and model of a seat.
type AgentModelChoice struct {
	Endpoint string `json:"endpoint"`
	Model    string `json:"model"`
}

type AgentStartedPayload struct {
	Agent  TeamAgent `json:"agent"`
	Tools  []string  `json:"tools"`
	System string    `json:"system"`
	// PromptVariant names the template used: builtin, default, the model
	// pattern of a variant, or team / project for their own templates.
	PromptVariant string `json:"prompt_variant,omitempty"`
}

type AgentErrorPayload struct {
	Message string `json:"message"`
	// Retrying: the call failed in a way worth another try (a stalled
	// stream) and is being retried; not the end of the agent's work.
	Retrying bool `json:"retrying,omitempty"`
}

type LLMRequestedPayload struct {
	Turn int `json:"turn"`
}

// DeltaKind distinguishes visible text from thinking/reasoning text.
type DeltaKind string

const (
	DeltaText     DeltaKind = "text"
	DeltaThinking DeltaKind = "thinking"
)

type LLMDeltaPayload struct {
	Turn int       `json:"turn"`
	Kind DeltaKind `json:"kind"`
	Text string    `json:"text"`
}

// StopReason is the provider-neutral reason a model turn ended.
type StopReason string

const (
	StopEndTurn   StopReason = "end_turn"
	StopToolUse   StopReason = "tool_use"
	StopMaxTokens StopReason = "max_tokens"
	StopRefusal   StopReason = "refusal"
	StopOther     StopReason = "other"
)

type Usage struct {
	InputTokens      int64 `json:"input_tokens"`
	OutputTokens     int64 `json:"output_tokens"`
	CacheReadTokens  int64 `json:"cache_read_tokens"`
	CacheWriteTokens int64 `json:"cache_write_tokens"`
}

func (u *Usage) Add(o Usage) {
	u.InputTokens += o.InputTokens
	u.OutputTokens += o.OutputTokens
	u.CacheReadTokens += o.CacheReadTokens
	u.CacheWriteTokens += o.CacheWriteTokens
}

type ToolCall struct {
	ID    string          `json:"id"`
	Name  string          `json:"name"`
	Input json.RawMessage `json:"input" tstype:"unknown"`
}

type LLMCompletedPayload struct {
	Turn       int        `json:"turn"`
	Endpoint   string     `json:"endpoint,omitempty"` // which model answered (for cost reports)
	Model      string     `json:"model,omitempty"`
	Text       string     `json:"text"`
	Thinking   string     `json:"thinking,omitempty"`
	ToolCalls  []ToolCall `json:"tool_calls"`
	Stop       StopReason `json:"stop"`
	StopDetail string     `json:"stop_detail,omitempty"`
	Usage      Usage      `json:"usage"`
	CostUSD    float64    `json:"cost_usd"`
	DurationMS int64      `json:"duration_ms"`
}

type ToolCalledPayload struct {
	CallID string          `json:"call_id"`
	Name   string          `json:"name"`
	Input  json.RawMessage `json:"input" tstype:"unknown"`
}

type ToolResultPayload struct {
	CallID     string `json:"call_id"`
	Name       string `json:"name"`
	Content    string `json:"content"`
	IsError    bool   `json:"is_error"`
	DurationMS int64  `json:"duration_ms"`
	// Meta carries tool-specific details for statistics, e.g. "backend".
	Meta map[string]string `json:"meta,omitempty"`
}

// RunStatus is the lifecycle state of a run.
type RunStatus string

const (
	RunRunning   RunStatus = "running"
	RunSucceeded RunStatus = "succeeded"
	RunFailed    RunStatus = "failed"
	RunRefused   RunStatus = "refused"
	RunCancelled RunStatus = "cancelled"
	RunPaused    RunStatus = "paused"    // stopped on purpose; can be resumed
	RunExhausted RunStatus = "exhausted" // hit the turn limit
)

type RunFinishedPayload struct {
	Status    RunStatus `json:"status"`
	FinalText string    `json:"final_text"`
	Error     string    `json:"error,omitempty"`
	Usage     Usage     `json:"usage"`
	CostUSD   float64   `json:"cost_usd"`
	Turns     int       `json:"turns"`
}

// Run is a single-agent run (the M0 unit of work; later milestones add
// missions, teams and assignments on top of the same event log).
type Run struct {
	ID         string        `json:"id"`
	ProjectID  string        `json:"project_id"`
	Kind       RunKind       `json:"kind"`
	CreatedAt  time.Time     `json:"created_at"`
	FinishedAt *time.Time    `json:"finished_at,omitempty"`
	Status     RunStatus     `json:"status"`
	Endpoint   string        `json:"endpoint"`
	Model      string        `json:"model"`
	Prompt     string        `json:"prompt"`
	Label      string        `json:"label"`           // the mission's short title; "" until written
	Stage      string        `json:"stage,omitempty"` // part in a review mission
	TeamID     string        `json:"team_id,omitempty"`
	TeamName   string        `json:"team_name,omitempty"`
	Team       *TeamConfig   `json:"team,omitempty"` // snapshot taken at start
	ContestID  string        `json:"contest_id,omitempty"`
	MissionID  string        `json:"mission_id,omitempty"`
	Tools      *ToolSnapshot `json:"tools,omitempty"` // snapshot taken at start
	FinalText  string        `json:"final_text"`
	Report     *TeamReport   `json:"report,omitempty"`
	// Progress is where a run that was cut off stopped (migration 25); nil
	// for a run that is still going, or one that ended normally.
	Progress    *ProgressSnapshot `json:"progress_snapshot,omitempty"`
	Error       string            `json:"error"`
	PauseReason string            `json:"pause_reason,omitempty"` // why an operator paused it; cleared on resume
	Usage       Usage             `json:"usage"`
	CostUSD     float64           `json:"cost_usd"`
	// ActiveMS is the time spent working in finished stretches, pauses and restarts left out; ActiveSince is when
	// the stretch going now began.
	ActiveMS    int64      `json:"active_ms"`
	ActiveSince *time.Time `json:"active_since,omitempty"`
}

// Source is a fetched web page that agents can cite by ID.
type Source struct {
	ID        string    `json:"id"`
	RunID     string    `json:"run_id"`
	URL       string    `json:"url"`
	Title     string    `json:"title"`
	FetchedAt time.Time `json:"fetched_at"`
	Chars     int       `json:"chars"`
}
