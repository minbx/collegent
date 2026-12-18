package core

import "time"

// Plugin is an MCP server (Streamable HTTP) that adds tools for agents.
// The platform knows nothing about what a plugin does: it lists the tools
// the server offers and calls them, under the policy an admin set per tool.
type Plugin struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	URL         string `json:"url"`         // the MCP endpoint, e.g. http://ctfd-plugin:8080/mcp
	Description string `json:"description"` // what it is for; shown to agents
	Enabled     bool   `json:"enabled"`
	// HeaderNames are the connection headers stored for it (values are
	// sealed and never shown, e.g. Authorization, X-CTFd-Password).
	HeaderNames []string `json:"header_names"`
	// Tools as the plugin last listed them, with the policy set for each.
	Tools []PluginTool `json:"tools"`
	// Instructions the server gave when connecting; shown to agents.
	Instructions string     `json:"instructions,omitempty"`
	CheckedAt    *time.Time `json:"checked_at,omitempty"`
	CheckError   string     `json:"check_error,omitempty"`
}

// PluginTool is one tool a plugin offers.
type PluginTool struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	Schema      map[string]any `json:"schema"`
	// ReadOnly is the server's own hint; a hint only, never trusted for
	// anything but the default policy of a newly seen tool.
	ReadOnly bool         `json:"read_only"`
	Policy   PluginPolicy `json:"policy"`
}

// PluginPolicy is how agents may use a tool: auto (called right away),
// approve (a person approves each call on the run page) or off (not offered).
type PluginPolicy string

const (
	PolicyAuto    PluginPolicy = "auto"
	PolicyApprove PluginPolicy = "approve"
	PolicyOff     PluginPolicy = "off"
)

// Ready reports whether agents can use the plugin.
func (p Plugin) Ready() bool { return p.Enabled && p.CheckedAt != nil && p.CheckError == "" }

// PluginResult is what one plugin tool call returned: its text, whether the
// tool reported an error, and the files it sent (MCP image, audio and
// embedded resource content), which the platform saves for the team.
type PluginResult struct {
	Text  string
	IsErr bool
	Files []PluginFile
}

// PluginFile is one file a plugin tool returned. Name may have one folder
// before the file name ("7/chall.zip"), taken from the resource URI.
type PluginFile struct {
	Name     string
	MIMEType string
	Data     []byte
}

// PendingApproval is a plugin call on a run waiting for a person's decision.
type PendingApproval struct {
	RunID string                   `json:"run_id"`
	Agent string                   `json:"agent"`
	Since time.Time                `json:"since"`
	Ask   ApprovalRequestedPayload `json:"ask"`
}
