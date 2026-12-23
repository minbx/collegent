package module

import (
	"context"

	"github.com/minbx/collegent/internal/core"
)

// Computers is the module that gives a run's agents computers of their own
// and the team a shared directory (its NAS). The platform puts files there
// for the agents and clears up after a run through it; without such a
// module runs go on without computers.
type Computers interface {
	Module
	// Ready reports whether a run with these settings gets computers, and
	// records in snap what they run on.
	Ready(ctx context.Context, snap *core.ToolSnapshot) bool
	// ReadShared, WriteShared and DeleteShared work on a file under /nas as
	// one of the run's agents: the path it resolved to, and the bytes.
	ReadShared(ctx context.Context, r Run, agent, path string, max int) (string, []byte, error)
	WriteShared(ctx context.Context, r Run, agent, path string, data []byte) (string, error)
	DeleteShared(ctx context.Context, r Run, agent, path string) error
	// Attach puts a file the user gave with the task in the shared
	// directory (path under /nas) or, for a single agent, on its computer.
	Attach(ctx context.Context, r Run, team bool, path string, data []byte) error
	// CopyShared copies run from's shared directory into run to's: how many
	// files.
	CopyShared(ctx context.Context, from, to string) (int, error)
	// SearchShared finds files in the shared directories of the given runs;
	// Mission and Team are the caller's to fill in.
	SearchShared(ctx context.Context, runs []string, query string, limit int) ([]ArchivedFile, error)
	// Release gives up the computers of a run that stopped; its files stay.
	Release(ctx context.Context, runID string) error
}
