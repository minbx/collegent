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

// Starter starts work of its own once the server is up (catching up on
// what happened before it existed, say). Start may take long; each runs on
// its own.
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
