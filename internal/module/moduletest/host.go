package moduletest

import (
	"context"

	"github.com/minbx/collegent/internal/config"
	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/module"
)

// Host is a module.Host with the given tool kinds and endpoints. Background
// work runs at once, before Background returns, so a test sees its effect.
type Host struct {
	Kinds map[string]module.ToolKind
	Eps   []config.Endpoint
	// Reply is every model's answer (AskErr its error); Asked what it was asked.
	Reply  string
	AskErr error
	Asked  []module.Ask
	// Events are what was emitted.
	Events []core.Event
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

func (h *Host) Ask(_ context.Context, a module.Ask) (module.Answer, error) {
	h.Asked = append(h.Asked, a)
	if h.AskErr != nil {
		return module.Answer{}, h.AskErr
	}
	return module.Answer{Text: h.Reply, Usage: core.Usage{InputTokens: 10, OutputTokens: 5}, CostUSD: 0.01}, nil
}

func (h *Host) Emit(_ context.Context, ev core.Event) error {
	h.Events = append(h.Events, ev)
	return nil
}

// Traits gives each tool its kind; none is read-only or risky.
type Traits map[string]module.ToolKind

func (t Traits) Kind(name string) module.ToolKind { return t[name] }
func (Traits) ReadOnly(string) bool               { return false }
func (Traits) Risky(string) bool                  { return false }
