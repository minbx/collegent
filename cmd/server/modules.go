package main

import (
	"github.com/minbx/collegent/internal/module"
)

// modules is every feature module the server runs with. Removing one is
// removing its line here; its tools, prompt lines, routes and run state go
// with it. The order is registration order, which only matters for modules
// the platform's layouts do not name (internal/orchestrator/modules.go).
func modules() (*module.Registry, error) {
	return module.NewRegistry()
}
