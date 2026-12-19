package module

import (
	"context"

	"github.com/minbx/collegent/internal/config"
	"github.com/minbx/collegent/internal/core"
)

// Host is what the platform lends a module outside any run: what it knows
// about tools and models, and a place for work that outlives a request. A
// module that needs it is a Binder.
type Host interface {
	// Traits are what is known about every tool, the platform's and the
	// modules'.
	Traits() Traits
	// Endpoint finds a configured model endpoint; Endpoints lists them.
	Endpoint(id string) (config.Endpoint, bool)
	Endpoints() []config.Endpoint
	// Background runs fn on its own. The server waits for it when it shuts
	// down; ctx is cancelled when the shutdown begins.
	Background(fn func(ctx context.Context))
	// Ask makes one call to a model, outside any run: no tools, one reply.
	Ask(ctx context.Context, a Ask) (Answer, error)
	// Emit records an event of a run and shows it to those watching.
	Emit(ctx context.Context, ev core.Event) error
}

// Ask is one call to a model.
type Ask struct {
	Name     string // who asks, in errors: 「教训整理」
	Purpose  string // in errors when Name is empty: "lesson"
	Endpoint string
	Model    string
	// MaxTokens caps the reply (0: the model's own setting).
	MaxTokens int
	System    string
	Input     string
}

// Answer is the model's reply and what it cost.
type Answer struct {
	Text    string
	Usage   core.Usage
	CostUSD float64
}

// Traits answers for a tool by name.
type Traits interface {
	Kind(name string) ToolKind
	ReadOnly(name string) bool
	Risky(name string) bool
}

// Binder is given the Host once, when the platform starts, before any run
// or request.
type Binder interface {
	Module
	Bind(h Host)
}

// Starter is started once, before the server takes requests: to clean up
// after a server that stopped, or catch up on what happened before the
// module existed. Work that takes long belongs in Host.Background.
type Starter interface {
	Module
	Start(ctx context.Context)
}

// RunEnd is a run that has ended for good: not paused, not cut off by a
// server shutdown.
type RunEnd struct {
	RunID  string
	Team   bool // a team's run (not one agent alone, not an audit)
	Status core.RunStatus
}

// RunEnder is told when a run ends for good, on the path that ends it: work
// that takes time belongs in Host.Background.
type RunEnder interface {
	Module
	RunEnded(ctx context.Context, e RunEnd)
}

// MissionEnder is told when a task (a mission: all its runs) has ended, on
// the path that ended it.
type MissionEnder interface {
	Module
	MissionEnded(ctx context.Context, missionID string)
}
