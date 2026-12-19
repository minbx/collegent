// Package module is how a feature joins Collegent. A module registers once
// (cmd/server/modules.go lists them) and the platform asks it, at fixed
// points, what it contributes: tools and prompt lines for each kind of
// agent, what it loads when a run starts, what is known about its tools,
// and its HTTP routes.
//
// A module implements only the interfaces it needs, the way Caddy modules
// do (Provisioner, Validator, CleanerUpper): the platform checks each
// registered module for ToolProvider, PromptProvider, RunLoader,
// TraitProvider and RouteProvider. New extension points are added here when
// a module first needs one, not before.
package module

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

// Module is a feature that joins the platform.
type Module interface {
	// ID names the module, e.g. "vault". It is also its place in the
	// platform's layouts (the order tools and prompt lines are given in).
	ID() string
}

// Requirer is a module that needs others to be registered too (Kconfig's
// select): the registry refuses to start without them.
type Requirer interface {
	Requires() []string
}

// Registry is the modules the platform runs with, in registration order.
// A nil *Registry has no modules.
type Registry struct {
	mods []Module
}

// NewRegistry checks that IDs are unique and every requirement is met.
func NewRegistry(mods ...Module) (*Registry, error) {
	seen := map[string]bool{}
	for _, m := range mods {
		id := m.ID()
		if id == "" {
			return nil, fmt.Errorf("module %T has no ID", m)
		}
		if seen[id] {
			return nil, fmt.Errorf("module %q is registered twice", id)
		}
		seen[id] = true
	}
	for _, m := range mods {
		if q, ok := m.(Requirer); ok {
			for _, need := range q.Requires() {
				if !seen[need] {
					return nil, fmt.Errorf("module %q needs module %q, which is not registered", m.ID(), need)
				}
			}
		}
	}
	return &Registry{mods: slices.Clone(mods)}, nil
}

// MustRegistry is NewRegistry for a fixed list known to be valid (tests).
func MustRegistry(mods ...Module) *Registry {
	r, err := NewRegistry(mods...)
	if err != nil {
		panic(err)
	}
	return r
}

// All returns the modules in registration order.
func (r *Registry) All() []Module {
	if r == nil {
		return nil
	}
	return r.mods
}

// Get returns the module with this ID.
func (r *Registry) Get(id string) (Module, bool) {
	for _, m := range r.All() {
		if m.ID() == id {
			return m, true
		}
	}
	return nil, false
}

// Each returns the registered modules that implement T, in registration
// order: module.Each[module.ToolProvider](reg).
func Each[T any](r *Registry) []T {
	var out []T
	for _, m := range r.All() {
		if t, ok := m.(T); ok {
			out = append(out, t)
		}
	}
	return out
}

// ErrBadRequest marks a request refused for what it asked: its message (see
// BadRequestText) is for the person who sent it.
var ErrBadRequest = errors.New("bad request")

// BadRequest is an ErrBadRequest with a message.
func BadRequest(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrBadRequest, fmt.Sprintf(format, a...))
}

// BadRequestText is the message of a BadRequest.
func BadRequestText(err error) string {
	return strings.TrimPrefix(err.Error(), ErrBadRequest.Error()+": ")
}
