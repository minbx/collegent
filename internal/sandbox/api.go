// Package sandbox gives research agents an isolated computer: one
// container per agent and run (no network, no privileges, resource
// limits, gVisor when installed) with a private /workspace and, for team
// members, the team's shared /nas. The sandbox service (cmd/sandbox) is
// the only component that talks to Docker; the main server calls it
// through Client.
package sandbox

import "time"

// Access says what an agent may do.
type Access string

const (
	AccessMember  Access = "member"   // own /workspace + team /nas, may run commands
	AccessSolo    Access = "solo"     // own /workspace only, may run commands
	AccessNASRead Access = "nas-read" // team leader: read the team /nas, nothing else
)

// Limits are the per-container resources, taken from the run's tool
// settings snapshot.
type Limits struct {
	MemoryMB      int `json:"memory_mb"`
	CPUs          int `json:"cpus"` // whole CPUs, 1–4
	TimeoutSec    int `json:"timeout_sec"`
	DiskMB        int `json:"disk_mb"`
	MaxContainers int `json:"max_containers"`
}

// Who identifies the agent a request is for.
type Who struct {
	Run    string `json:"run"`
	Agent  string `json:"agent"`
	Access Access `json:"access"`
	// Project is whose tools its computer has (tools.go); "": none.
	Project string `json:"project,omitempty"`
	// Home: the agent needs a home directory (native mode; in containers it
	// is /tmp).
	Home bool `json:"home,omitempty"`
}

// HomesDir has the agents' home directories, in the run's directory beside
// their workspaces. They are not among the run's files.
const HomesDir = "homes"

type ExecRequest struct {
	Who
	Limits  Limits `json:"limits"`
	Command string `json:"command"`
}

type ExecResult struct {
	ExitCode   int    `json:"exit_code"`
	Stdout     string `json:"stdout"`
	Stderr     string `json:"stderr"`
	TimedOut   bool   `json:"timed_out,omitempty"`
	Truncated  bool   `json:"truncated,omitempty"`
	DurationMS int64  `json:"duration_ms"`
	Runtime    string `json:"runtime"`
	Warning    string `json:"warning,omitempty"`
}

type WriteRequest struct {
	Who
	Limits Limits `json:"limits"`
	Path   string `json:"path"`
	Data   []byte `json:"data"` // base64 in JSON
}

// DeleteRequest removes a file from the team NAS.
type DeleteRequest struct {
	Who
	Path string `json:"path"`
}

type ReadRequest struct {
	Who
	Path     string `json:"path"`
	MaxBytes int    `json:"max_bytes"`
	// Raw returns the bytes (binary files too) instead of text; a file
	// larger than MaxBytes is refused rather than cut.
	Raw bool `json:"raw,omitempty"`
}

type ReadResult struct {
	Path      string `json:"path"`
	Size      int64  `json:"size"`
	Binary    bool   `json:"binary"`
	Text      string `json:"text,omitempty"`
	Truncated bool   `json:"truncated,omitempty"`
	Data      []byte `json:"data,omitempty"` // Raw reads
}

type ListRequest struct {
	Who
	Path string `json:"path"`
}

type Entry struct {
	Path     string    `json:"path"`
	Dir      bool      `json:"dir"`
	Size     int64     `json:"size"`
	Modified time.Time `json:"modified"`
}

// ImportRequest copies a file from another run's team /nas (a finished
// mission, checked by the caller) into the agent's /workspace/kb/.
type ImportRequest struct {
	Who
	Limits  Limits `json:"limits"`
	FromRun string `json:"from_run"`
	Path    string `json:"path"` // path inside that run's /nas
	// To is where the copy goes, as the agent sees paths ("": /workspace/kb/<name>).
	To string `json:"to,omitempty"`
}

type SearchRequest struct {
	Runs  []string `json:"runs"`
	Query string   `json:"query"`
	Limit int      `json:"limit"`
}

type SearchHit struct {
	Run     string  `json:"run"`
	Path    string  `json:"path"` // inside the run's /nas
	Score   float64 `json:"score"`
	Excerpt string  `json:"excerpt"`
}

type Status struct {
	Available bool   `json:"available"`
	Runtime   string `json:"runtime"` // runsc (gVisor) or runc
	GVisor    bool   `json:"gvisor"`
	Image     string `json:"image"`
	ImageOK   bool   `json:"image_ok"`
	Active    int    `json:"active"`
	Error     string `json:"error,omitempty"`
}
