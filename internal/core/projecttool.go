package core

import "time"

// ProjectTool is one install_tools call that installed something: Debian
// packages the agents of a project have besides what the host has.
type ProjectTool struct {
	ID        string   `json:"id"`
	ProjectID string   `json:"project_id"`
	Packages  []string `json:"packages"`  // as asked for
	Installed []string `json:"installed"` // name version, dependencies included
	Commands  []string `json:"commands"`
	Bytes     int64    `json:"bytes"`
	Why       string   `json:"why"`
	AgentID   string   `json:"agent_id"`
	// RunID or ConversationID: where it was asked for; "" once that is deleted.
	RunID          string    `json:"run_id,omitempty"`
	ConversationID string    `json:"conversation_id,omitempty"`
	CreatedAt      time.Time `json:"created_at"`
}
