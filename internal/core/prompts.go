package core

import "time"

// PromptOverride is a project's or a team's own template for a role.
type PromptOverride struct {
	Role      string    `json:"role"`
	Text      string    `json:"text"`
	UpdatedBy string    `json:"updated_by"`
	UpdatedAt time.Time `json:"updated_at"`
}

// PromptVersion is one saved change to a prompt layer or a member's duty.
type PromptVersion struct {
	ID        string    `json:"id"`
	Role      string    `json:"role"`
	Seat      string    `json:"seat"` // member name for duties; "" for templates
	Text      string    `json:"text"` // "" = back to inheriting / duty cleared
	Author    string    `json:"author"`
	Reason    string    `json:"reason"`
	CreatedAt time.Time `json:"created_at"`
}

// PromptVariant is a template used instead of the default for matching models.
type PromptVariant struct {
	Match string `json:"match"`
	Text  string `json:"text"`
}

// DefaultPromptVersion is one saved state of an admin default role
// configuration (管理 › 提示词).
type DefaultPromptVersion struct {
	ID        string          `json:"id"`
	Role      string          `json:"role"`
	Text      string          `json:"text"` // "" = the built-in template
	Variants  []PromptVariant `json:"variants"`
	Author    string          `json:"author"`
	Reason    string          `json:"reason"`
	CreatedAt time.Time       `json:"created_at"`
}
