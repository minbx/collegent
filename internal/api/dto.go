package api

import (
	"github.com/minbx/collegent/internal/auth"
	"github.com/minbx/collegent/internal/core"
)

// ---- auth & users ----

type AuthStatus struct {
	NeedsSetup bool       `json:"needs_setup"`
	User       *auth.User `json:"user,omitempty"`
}

type SetupRequest struct {
	Token    string `json:"token"`
	Username string `json:"username"`
	Password string `json:"password"`
}

type LoginRequest struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

type CreateUserRequest struct {
	Username string    `json:"username"`
	Password string    `json:"password"`
	Role     auth.Role `json:"role"`
}

type UpdateUserRequest struct {
	Role     auth.Role `json:"role"`
	Disabled bool      `json:"disabled"`
	Password string    `json:"password,omitempty"` // empty = unchanged
}

type ChangePasswordRequest struct {
	Current string `json:"current"`
	New     string `json:"new"`
}

// ---- endpoints ----

type ModelInfo struct {
	ID          string  `json:"id"`
	Protocol    string  `json:"protocol,omitempty"`
	PriceInput  float64 `json:"price_input"`
	PriceOutput float64 `json:"price_output"`
	Vision      bool    `json:"vision"`
	// Effort is the model's own thinking level ('' = the provider's
	// default); EffortLevels the levels a conversation may choose instead
	// (empty: the model has no such setting).
	Effort       string   `json:"effort,omitempty"`
	EffortLevels []string `json:"effort_levels"`
}

// EndpointInfo is the run-form view of an endpoint.
type EndpointInfo struct {
	ID            string      `json:"id"`
	Name          string      `json:"name"`
	Protocol      string      `json:"protocol"`
	Available     bool        `json:"available"`
	Models        []ModelInfo `json:"models"`
	CanListModels bool        `json:"can_list_models"`
	// EffortLevels are for a model typed in by name (not in Models).
	EffortLevels []string `json:"effort_levels"`
}

type ModelSettings struct {
	ID        string `json:"id"`
	Protocol  string `json:"protocol"`
	BaseURL   string `json:"base_url"`
	MaxTokens int64  `json:"max_tokens"`
	// ContextTokens: the model's context window (0 = not known).
	ContextTokens int64   `json:"context_tokens,omitempty"`
	Effort        string  `json:"effort"`
	Reasoning     string  `json:"reasoning_field"`
	Vision        bool    `json:"vision"`
	PriceIn       float64 `json:"price_input"`
	PriceOut      float64 `json:"price_output"`
	PriceRead     float64 `json:"price_cache_read"`
}

// EndpointSettings is the admin view of an endpoint (never includes the key).
type EndpointSettings struct {
	ID              string            `json:"id"`
	Name            string            `json:"name"`
	Protocol        string            `json:"protocol"`
	BaseURL         string            `json:"base_url"`
	Headers         map[string]string `json:"headers"`
	MaxConcurrency  int               `json:"max_concurrency"`
	FirstParty      bool              `json:"first_party"`
	RefusalFallback bool              `json:"refusal_fallback"`
	SessionHeader   string            `json:"session_header"`
	Billing         string            `json:"billing"`     // usage | subscription
	MonthlyFee      float64           `json:"monthly_fee"` // USD, subscriptions
	Models          []ModelSettings   `json:"models"`
	HasKey          bool              `json:"has_key"`
	KeyHint         string            `json:"key_hint"`
}

type SaveEndpointRequest struct {
	Endpoint EndpointSettings `json:"endpoint"`
	// KeyAction: "keep" (default), "set" (use APIKey) or "clear".
	KeyAction string `json:"key_action"`
	APIKey    string `json:"api_key,omitempty"`
}

// ModelSuggestion is one model offered by the provider's /models listing,
// pre-filled from its metadata when the provider publishes any.
type ModelSuggestion struct {
	Model     ModelSettings `json:"model"`
	Supported bool          `json:"supported"`
	Note      string        `json:"note,omitempty"`
}

type TestEndpointRequest struct {
	Model string `json:"model"`
}

type TestEndpointResult struct {
	OK        bool   `json:"ok"`
	ToolCall  bool   `json:"tool_call"` // the model called the test tool correctly
	LatencyMS int64  `json:"latency_ms"`
	Text      string `json:"text"`
	Error     string `json:"error,omitempty"`
	// Vision: whether the model read a test picture correctly (nil: not
	// tried because the connection failed).
	Vision     *bool  `json:"vision,omitempty"`
	VisionText string `json:"vision_text,omitempty"` // its answer, or the error
}

// ---- tools ----

// ToolsOverview is everything the admin tools page shows except statistics.
type ToolsOverview struct {
	Settings core.ToolSettings    `json:"settings"`
	Backends []core.SearchBackend `json:"backends"`
	Catalog  []core.ToolInfo      `json:"catalog"`
	Sandbox  SandboxStatus        `json:"sandbox"`
}

// SandboxStatus is the state of the sandbox service.
type SandboxStatus struct {
	Available bool   `json:"available"`
	Runtime   string `json:"runtime"`
	GVisor    bool   `json:"gvisor"`
	Image     string `json:"image"`
	ImageOK   bool   `json:"image_ok"`
	Active    int    `json:"active"`
	Error     string `json:"error,omitempty"`
}

// FileEntry is a file in a run's sandboxes: agents/<agent>/… or nas/….
type FileEntry struct {
	Path     string `json:"path"`
	Dir      bool   `json:"dir"`
	Size     int64  `json:"size"`
	Modified string `json:"modified"`
}

type SaveSearchBackendRequest struct {
	Backend core.SearchBackend `json:"backend"`
	// KeyAction: "keep" (default), "set" (use APIKey) or "clear".
	KeyAction string `json:"key_action"`
	APIKey    string `json:"api_key,omitempty"`
}

type TestSearchRequest struct {
	Query string `json:"query"`
}

type SearchHit struct {
	Title     string `json:"title"`
	URL       string `json:"url"`
	Snippet   string `json:"snippet"`
	Published string `json:"published,omitempty"`
}

type TestSearchResult struct {
	OK        bool        `json:"ok"`
	LatencyMS int64       `json:"latency_ms"`
	Results   []SearchHit `json:"results"`
	Error     string      `json:"error,omitempty"`
}

type ToolStatsResponse struct {
	Days  int             `json:"days"`
	Stats []core.ToolStat `json:"stats"`
}

// ---- missions, whiteboards, knowledge base ----

type MissionRun struct {
	ID       string         `json:"id"`
	Kind     core.RunKind   `json:"kind"`
	TeamName string         `json:"team_name,omitempty"`
	Model    string         `json:"model"`
	Status   core.RunStatus `json:"status"`
}

type MissionSummary struct {
	Mission core.Mission `json:"mission"`
	Runs    []MissionRun `json:"runs"`
	Notes   int          `json:"notes"` // whiteboard items across its teams
}

// Board is one run's whiteboard plus its agents' private memos.
type Board struct {
	Run     core.Run          `json:"run"`
	Agents  map[string]string `json:"agents"` // agent ID -> name
	Notes   []core.Note       `json:"notes"`
	Memos   []core.Memo       `json:"memos"`
	Sources []core.Source     `json:"sources"`
}

type MissionDetail struct {
	Mission  core.Mission          `json:"mission"`
	Boards   []Board               `json:"boards"`
	Messages []core.MissionMessage `json:"messages"` // between teams (collab/split)
}

type KBHit struct {
	Entry core.KBEntry `json:"entry"`
	Score float64      `json:"score"`
}

// ---- remote computers ----

type RemoteGrant struct {
	TeamID     string `json:"team_id"`
	TeamName   string `json:"team_name"`
	ComputerID string `json:"computer_id"`
}

// PluginOverview is the plugins page: the plugins and which teams may use them.
type PluginOverview struct {
	Plugins []core.Plugin `json:"plugins"`
	Grants  []PluginGrant `json:"grants"`
}

type PluginGrant struct {
	TeamID   string `json:"team_id"`
	TeamName string `json:"team_name"`
	PluginID string `json:"plugin_id"`
}

// PluginInput saves a plugin. Headers: a value sets the header, null or ""
// removes it, a header not named keeps its stored value (values are never
// sent back to the browser).
type PluginInput struct {
	core.Plugin `tstype:",extends"`
	Headers     map[string]*string `json:"headers,omitempty" tstype:"{ [key: string]: string | null }"`
}

type PluginPolicyInput struct {
	Policy core.PluginPolicy `json:"policy"`
}

type RemoteOverview struct {
	Computers []core.RemoteComputer `json:"computers"`
	Grants    []RemoteGrant         `json:"grants"`
}

type TrustRequest struct {
	Fingerprint string `json:"fingerprint"`
}

type RemoteTestResult struct {
	OK     bool   `json:"ok"`
	Output string `json:"output"`
	Error  string `json:"error,omitempty"`
}

// ---- vault ----

type VaultSettings struct {
	Chains  []core.Chain    `json:"chains"`
	Rules   core.VaultRules `json:"rules"`
	Presets []core.Chain    `json:"presets"` // built-in chains, to restore one
}

type ChainTestResult struct {
	OK    bool   `json:"ok"`
	Block uint64 `json:"block"`
	Error string `json:"error,omitempty"`
}

// CreateWalletRequest makes a wallet, or imports one when PrivateKey is set.
type CreateWalletRequest struct {
	ProjectID  string `json:"project_id"`
	Name       string `json:"name"`
	TeamID     string `json:"team_id,omitempty"`
	PrivateKey string `json:"private_key,omitempty"`
}

type ExportKeyRequest struct {
	Password string `json:"password"`
}

type ExportKeyResult struct {
	PrivateKey string `json:"private_key"`
}

// WalletTransferRequest: an admin sends money from a wallet in the web UI.
type WalletTransferRequest struct {
	Chain  string `json:"chain"`
	Asset  string `json:"asset"`
	Amount string `json:"amount"` // whole units, e.g. "2.5"
	To     string `json:"to"`
	Reason string `json:"reason"`
}

type TxDecision struct {
	Note string `json:"note"`
}

type VaultPending struct {
	Count int `json:"count"`
}

// ---- prompts ----

type PromptVariant struct {
	Match string `json:"match"`
	Text  string `json:"text"`
}

type PromptPlaceholder struct {
	Key  string `json:"key"`
	Desc string `json:"desc"`
}

// PromptRole is one role's prompt settings: Text empty = built-in.
type PromptRole struct {
	Role         string              `json:"role"`
	Label        string              `json:"label"`
	Description  string              `json:"description"`
	Builtin      string              `json:"builtin"`
	Placeholders []PromptPlaceholder `json:"placeholders"`
	Text         string              `json:"text"`
	Variants     []PromptVariant     `json:"variants"`
}

type SavePromptRequest struct {
	Text     string          `json:"text"`
	Variants []PromptVariant `json:"variants"`
	Reason   string          `json:"reason,omitempty"` // kept in the version history
}

// PromptPreviewRequest previews a (possibly unsaved) configuration for a model.
type PromptPreviewRequest struct {
	Text     string          `json:"text"`
	Variants []PromptVariant `json:"variants"`
	Endpoint string          `json:"endpoint"`
	Model    string          `json:"model"`
}

type PromptPreview struct {
	Variant string   `json:"variant"` // builtin | default | the matching pattern
	Text    string   `json:"text"`
	Unknown []string `json:"unknown"` // placeholders this role does not fill
}

// PromptLayerRole is one role in a project's or team's prompt editor.
type PromptLayerRole struct {
	Role         string               `json:"role"`
	Label        string               `json:"label"`
	Description  string               `json:"description"`
	Placeholders []PromptPlaceholder  `json:"placeholders"`
	Override     *core.PromptOverride `json:"override,omitempty"` // this layer's own text
	Inherited    string               `json:"inherited"`          // what applies without it
	// InheritedFrom: "project", "default" (all projects) or "builtin".
	InheritedFrom   string `json:"inherited_from"`
	DefaultVariants int    `json:"default_variants"`
}

// SavePromptLayerRequest sets (or, with Reset, drops) a layer's template.
type SavePromptLayerRequest struct {
	ProjectID string `json:"project_id"`
	TeamID    string `json:"team_id,omitempty"`
	Role      string `json:"role"`
	Text      string `json:"text"`
	Reason    string `json:"reason,omitempty"`
	Reset     bool   `json:"reset,omitempty"`
}

// ---- teams ----

type TeamInput struct {
	Name   string          `json:"name"`
	Config core.TeamConfig `json:"config"`
	// ProjectID: the project a new team goes into (default project if
	// empty); a team cannot move later — clone it instead.
	ProjectID string `json:"project_id,omitempty"`
}

type ProjectInput struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

type CloneTeamInput struct {
	ProjectID string `json:"project_id"`
	Name      string `json:"name,omitempty"` // default: the same name (with 副本 in the same project)
}

// ---- conversations ----

// ConversationInput changes a conversation; fields left out stay as they are.
type ConversationInput struct {
	Title *string `json:"title,omitempty"`
	// ProjectID: the project a new conversation belongs to (create only).
	ProjectID string `json:"project_id,omitempty"`
	// Endpoint and Model choose the model the conversation continues on.
	Endpoint string `json:"endpoint,omitempty"`
	Model    string `json:"model,omitempty"`
	// Effort: how hard the Commander thinks from the next message on; ""
	// goes back to the model's own setting. Absent = unchanged.
	Effort *string `json:"effort,omitempty"`
}

// CommanderStatus is the app-wide model setting for the Commander.
type CommanderStatus struct {
	Endpoint     string `json:"endpoint"`
	EndpointName string `json:"endpoint_name"`
	Model        string `json:"model"`
	Configured   bool   `json:"configured"`
	Available    bool   `json:"available"` // the endpoint has an API key
}

type SendMessageRequest struct {
	Text        string   `json:"text"`
	Attachments []string `json:"attachments,omitempty"` // IDs from the upload endpoint
}

// QueuedMessage is a message waiting for the Commander's current reply to end.
type QueuedMessage struct {
	ID     string `json:"id"`
	Text   string `json:"text"`
	By     string `json:"by"`
	Notice bool   `json:"notice"`
}

type QueuedMessages struct {
	Items []QueuedMessage `json:"items"`
}

// SetQueueRequest replaces the waiting messages: order is priority, edited
// texts are applied, and IDs left out are removed.
type SetQueueRequest struct {
	Items []QueuedMessage `json:"items"`
}

type ApprovalDecision struct {
	Approve bool   `json:"approve"`
	Comment string `json:"comment"`
}

// ---- runs ----

type StartRunRequest struct {
	Prompt   string `json:"prompt"`
	Title    string `json:"title,omitempty"`   // short title for lists; written by the model when empty
	TeamID   string `json:"team_id,omitempty"` // team run when set
	Endpoint string `json:"endpoint,omitempty"`
	Model    string `json:"model,omitempty"`
	// ProjectID for a single-agent run (a team run is in its team's project).
	ProjectID string `json:"project_id,omitempty"`
	// Acceptance: what done means (1-8 checkable conditions). Without them the
	// team sets its own before assigning work.
	Acceptance []string `json:"acceptance,omitempty"`
	// BudgetMinutes: how much time the work is worth; the team is told and
	// reminded to wrap up when it is spent. 0 = the platform's run limit.
	BudgetMinutes int `json:"budget_minutes,omitempty"`
	// NoteFields: the fields the team's whiteboard notes may fill in for this
	// kind of work (e.g. entity, registration number, source type).
	NoteFields []string `json:"note_fields,omitempty"`
}

type RunDetail struct {
	Run        core.Run         `json:"run"`
	Sources    []core.Source    `json:"sources"`
	Notes      []core.Note      `json:"notes"`
	Milestones []core.Milestone `json:"milestones"`
}

type ErrorResponse struct {
	Error string `json:"error"`
}

// WSMessage is what the WebSocket sends: either an event or a control
// message telling the client to reconnect from LastID.
type WSMessage struct {
	Kind   string      `json:"kind"` // "event" | "synced" (history sent) | "resync"
	Event  *core.Event `json:"event,omitempty"`
	LastID int64       `json:"last_id,omitempty"`
	// On "synced" for a conversation opened with ?tail=: the first event
	// sent, and whether older events exist (fetched page by page with
	// GET /api/conversations/{id}/history?before=).
	FirstID int64 `json:"first_id,omitempty"`
	More    bool  `json:"more,omitempty"`
}

// ConversationHistory is a page of older events: whole exchanges, each
// starting at a user message, oldest first.
type ConversationHistory struct {
	Events  []core.Event `json:"events"`
	FirstID int64        `json:"first_id"`
	More    bool         `json:"more"`
}

// ReplayData is what the sandbox map needs to replay a project's past: its
// runs, its missions and their events, slimmed to what a timeline shows
// (no model replies, thinking, tool output or system prompts).
type ReplayData struct {
	Runs     []core.Run     `json:"runs"`
	Missions []core.Mission `json:"missions"`
	Events   []core.Event   `json:"events"`
}

// PauseRunRequest: why an operator pauses a run. The reason is required: a
// paused run records why it stopped, and the UI shows it until it carries on.
type PauseRunRequest struct {
	Reason string `json:"reason"`
}

// ResumeRunRequest: optional extra instructions for the leader of a run
// that carries on.
type ResumeRunRequest struct {
	Note string `json:"note,omitempty"`
}

// ReplaceMemberRequest gives a member's seat in a team run to another model.
type ReplaceMemberRequest struct {
	Member   string `json:"member"`
	Endpoint string `json:"endpoint,omitempty"`
	Model    string `json:"model"`
	Reason   string `json:"reason,omitempty"`
	Note     string `json:"note,omitempty"`      // an ended run: extra instructions as it carries on
	AlsoTeam bool   `json:"also_team,omitempty"` // the team uses the new model from now on too
}

type ReplaceMemberResult struct {
	Member      string                `json:"member"`
	From        core.AgentModelChoice `json:"from"`
	To          core.AgentModelChoice `json:"to"`
	Live        bool                  `json:"live"`
	TeamUpdated bool                  `json:"team_updated"`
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

// StartAuditRequest asks the auditor to review a finished run; empty
// endpoint/model use the project's auditor setting.
type StartAuditRequest struct {
	Endpoint string `json:"endpoint,omitempty"`
	Model    string `json:"model,omitempty"`
}

// ---- run limits ----

// RunLimits is the web-editable pair of per-run limits
// (internal/runlimits.Limits).
type RunLimits struct {
	MaxTurns       int `json:"max_turns"`
	LeaderMaxTurns int `json:"leader_max_turns"`
	// TurnsUnlimited: runs ignore both turn limits and stop only at the time
	// limit; a conversation reply with the Commander keeps LeaderMaxTurns.
	TurnsUnlimited     bool `json:"turns_unlimited"`
	TimeoutMinutes     int  `json:"timeout_minutes"`
	AttachmentTTLHours int  `json:"attachment_ttl_hours"`
	// What a start does with interrupted runs: auto | ask | off, and how long
	// after the interruption auto still applies.
	RestartResume       string `json:"restart_resume"`
	ResumeWithinMinutes int    `json:"resume_within_minutes"`
}

// AttachmentTTL is how long unsent uploads are kept (internal/runlimits).
type AttachmentTTL struct {
	AttachmentTTLHours int `json:"attachment_ttl_hours"`
}
