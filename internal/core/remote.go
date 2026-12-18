package core

// RemoteComputer is a machine agents of authorized teams can work on over
// SSH. Unlike sandboxes it is not isolated by the platform: commands run
// directly as the configured user, with whatever network access the
// machine has.
type RemoteComputer struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Host        string `json:"host"`
	Port        int    `json:"port"`
	User        string `json:"user"`
	BaseDir     string `json:"base_dir"`    // working directories live under it (relative = home)
	Description string `json:"description"` // what is special about it; shown to agents
	TimeoutSec  int    `json:"timeout_sec"` // per command
	MaxSessions int    `json:"max_sessions"`
	Enabled     bool   `json:"enabled"`

	// PublicKey is the platform's key for this computer (authorized_keys line).
	PublicKey string `json:"public_key"`
	// HostFingerprint is the trusted SSH host key; connections to a host
	// presenting another key are refused.
	HostFingerprint string `json:"host_fingerprint"`
	HostKeyType     string `json:"host_key_type,omitempty"` // e.g. ED25519
	// PendingFingerprint was seen on the last scan and awaits confirmation.
	PendingFingerprint string `json:"pending_fingerprint,omitempty"`
	PendingKeyType     string `json:"pending_key_type,omitempty"`
}

// Ready reports whether agents can use the computer.
func (c RemoteComputer) Ready() bool { return c.Enabled && c.HostFingerprint != "" }

// RemoteRef is a remote computer as recorded in a run's snapshot.
type RemoteRef struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Host        string `json:"host"`
	Description string `json:"description,omitempty"`
}
