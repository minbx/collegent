package main

import (
	"log/slog"

	"github.com/minbx/collegent/internal/audit/auditmod"
	"github.com/minbx/collegent/internal/dossier/dossiermod"
	"github.com/minbx/collegent/internal/kb/kbmod"
	"github.com/minbx/collegent/internal/lessons/lessonmod"
	"github.com/minbx/collegent/internal/module"
	"github.com/minbx/collegent/internal/plugins"
	"github.com/minbx/collegent/internal/plugins/pluginmod"
	"github.com/minbx/collegent/internal/remote"
	"github.com/minbx/collegent/internal/remote/remotemod"
	"github.com/minbx/collegent/internal/skills/skillmod"
	"github.com/minbx/collegent/internal/store"
	"github.com/minbx/collegent/internal/vault"
	"github.com/minbx/collegent/internal/vault/vaultmod"
)

// modules is every feature module the server runs with. Removing one is
// removing its line here; its tools, prompt lines, routes and run state go
// with it. The order is registration order, which only matters for modules
// the platform's layouts do not name (internal/orchestrator/modules.go).
func modules(st *store.Store, vaults *vault.Manager, remotes *remote.Manager, plugs *plugins.Manager, log *slog.Logger) (*module.Registry, error) {
	return module.NewRegistry(
		remotemod.New(remotes, st, log),
		pluginmod.New(plugs, st),
		skillmod.New(st, nil, log),
		vaultmod.New(vaults, log),
		dossiermod.New(st, log),
		lessonmod.New(st, log),
		auditmod.New(st, log),
		kbmod.New(st, log),
	)
}
