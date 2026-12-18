package core

import "time"

// Conversation is a chat with the Commander.
type Conversation struct {
	ID        string `json:"id"`
	ProjectID string `json:"project_id"`
	Title     string `json:"title"`
	// TitleSource: "" none yet, "auto" first message (placeholder),
	// "model" written by the Commander's model, "user" set by hand.
	TitleSource string `json:"title_source"`
	// TitledTurns is the number of user messages the title was written from.
	TitledTurns int    `json:"-"`
	Endpoint    string `json:"endpoint"`
	Model       string `json:"model"`
	// Effort is how hard the Commander thinks in this conversation: '' = the
	// model's own setting, else sent as effort / reasoning_effort.
	Effort    string    `json:"effort"`
	Status    string    `json:"status"` // idle | working
	Usage     Usage     `json:"usage"`
	CostUSD   float64   `json:"cost_usd"`
	CreatedBy string    `json:"created_by,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

const (
	ConversationIdle    = "idle"
	ConversationWorking = "working"
)

const RoleCommander AgentRole = "commander"

const (
	EvChatUser         EventType = "chat.user"
	EvChatTurnFinished EventType = "chat.turn_finished"
	// chat.titled records a title written by the model and what it cost.
	EvChatTitled        EventType = "chat.titled"
	EvApprovalRequested EventType = "approval.requested"
	EvApprovalResolved  EventType = "approval.resolved"
)

type ChatUserPayload struct {
	Attachments []Attachment `json:"attachments,omitempty"`
	Text        string       `json:"text"`
	By          string       `json:"by"` // username
	// Notice marks a message the platform posted (e.g. a mission ended),
	// not something a person wrote.
	Notice bool `json:"notice,omitempty"`
}

type ChatTurnFinishedPayload struct {
	Error       string `json:"error,omitempty"`
	Interrupted bool   `json:"interrupted,omitempty"`
}

// ApprovalRequestedPayload is a Commander action waiting for a human
// decision (autonomy level L2).
type ApprovalRequestedPayload struct {
	ApprovalID string `json:"approval_id"`
	Action     string `json:"action"` // tool name, e.g. start_run, delete_team
	Title      string `json:"title"`  // one-line summary of what will happen
	Detail     string `json:"detail,omitempty"`
	Reason     string `json:"reason,omitempty"`
	// Initiative is true when the Commander proposed the action itself
	// (rather than being told to); false for always-confirm actions.
	Initiative bool `json:"initiative"`
	// Deprecated fields kept for events recorded before generalisation.
	TeamName string `json:"team_name,omitempty"`
	Prompt   string `json:"prompt,omitempty"`
}

type ApprovalResolvedPayload struct {
	ApprovalID string   `json:"approval_id"`
	Approved   bool     `json:"approved"`
	Comment    string   `json:"comment,omitempty"`
	By         string   `json:"by,omitempty"`
	RunID      string   `json:"run_id,omitempty"`
	RunIDs     []string `json:"run_ids,omitempty"`
	Expired    bool     `json:"expired,omitempty"`
}

// CommanderModel is the model the Commander uses (an app-wide setting).
type CommanderModel struct {
	Endpoint string `json:"endpoint"`
	Model    string `json:"model"`
}

// ChatTitledPayload: a title written by the model, for the conversation or
// (Mission set) for a mission dispatched from it.
type ChatTitledPayload struct {
	Mission string  `json:"mission,omitempty"`
	Title   string  `json:"title"`
	Usage   Usage   `json:"usage"`
	CostUSD float64 `json:"cost_usd"`
}

const (
	TitleNone  = ""
	TitleAuto  = "auto"
	TitleModel = "model"
	TitleUser  = "user"
)

// Attachment is a file or image attached to a message to the Commander.
type Attachment struct {
	ID             string    `json:"id"`
	ConversationID string    `json:"conversation_id"`
	Name           string    `json:"name"`
	MIME           string    `json:"mime"`
	Size           int64     `json:"size"`
	Kind           string    `json:"kind"`       // image | file
	Info           string    `json:"info"`       // what the file is, or why it could not be read
	TextChars      int       `json:"text_chars"` // characters extracted for the model
	CreatedAt      time.Time `json:"created_at"`
}

const (
	AttachImage = "image"
	AttachFile  = "file"
)

// Project groups teams, missions and conversations. Agents of a project
// search only its knowledge base.
type Project struct {
	ID            string    `json:"id"`
	Name          string    `json:"name"`
	Description   string    `json:"description"`
	IsDefault     bool      `json:"is_default"`
	CreatedAt     time.Time `json:"created_at"`
	Teams         int       `json:"teams"`
	Missions      int       `json:"missions"`
	Conversations int       `json:"conversations"`
}
