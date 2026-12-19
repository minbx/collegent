package main

import (
	"log/slog"

	"github.com/minbx/collegent/internal/module"
	"github.com/minbx/collegent/internal/vault"
	"github.com/minbx/collegent/internal/vault/vaultmod"
)

// modules is every feature module the server runs with. Removing one is
// removing its line here; its tools, prompt lines, routes and run state go
// with it. The order is registration order, which only matters for modules
// the platform's layouts do not name (internal/orchestrator/modules.go).
func modules(vaults *vault.Manager, log *slog.Logger) (*module.Registry, error) {
	return module.NewRegistry(
		vaultmod.New(vaults, log),
	)
}
