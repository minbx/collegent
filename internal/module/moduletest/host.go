package moduletest

import (
	"context"

	"github.com/minbx/collegent/internal/config"
	"github.com/minbx/collegent/internal/module"
)

// Host is a module.Host with the given tool kinds and endpoints. Background
// work runs at once, before Background returns, so a test sees its effect.
type Host struct {
	Kinds map[string]module.ToolKind
	Eps   []config.Endpoint
}

func (h *Host) Traits() module.Traits { return Traits(h.Kinds) }

func (h *Host) Endpoint(id string) (config.Endpoint, bool) {
	for _, ep := range h.Eps {
		if ep.ID == id {
			return ep, true
		}
	}
	return config.Endpoint{}, false
}

func (h *Host) Endpoints() []config.Endpoint { return h.Eps }

func (h *Host) Background(fn func(ctx context.Context)) { fn(context.Background()) }

// Traits gives each tool its kind; none is read-only or risky.
type Traits map[string]module.ToolKind

func (t Traits) Kind(name string) module.ToolKind { return t[name] }
func (Traits) ReadOnly(string) bool               { return false }
func (Traits) Risky(string) bool                  { return false }
