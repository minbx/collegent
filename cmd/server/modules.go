package main

import (
	"context"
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
	"github.com/minbx/collegent/internal/sandbox"
	"github.com/minbx/collegent/internal/sandbox/sandboxmod"
	"github.com/minbx/collegent/internal/skills/skillmod"
	"github.com/minbx/collegent/internal/store"
	"github.com/minbx/collegent/internal/toolcfg"
	"github.com/minbx/collegent/internal/vault"
	"github.com/minbx/collegent/internal/vault/vaultmod"
)

// modules is every feature module the server runs with. Removing one is
// removing its line here; its tools, prompt lines, routes and run state go
// with it. The order is registration order, which only matters for modules
// the platform's layouts do not name (internal/orchestrator/modules.go).
func modules(st *store.Store, boxes *sandbox.Client, toolCfg *toolcfg.Manager, vaults *vault.Manager, remotes *remote.Manager, plugs *plugins.Manager, log *slog.Logger) (*module.Registry, error) {
	return module.NewRegistry(
		sandboxmod.New(boxes, nativeHost{remotes}, st, toolCfg.Settings, log),
		sandboxmod.NewImages(boxes),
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

// nativeHost lets native-mode sandboxes run their commands on a remote
// computer: the two features meet only here.
type nativeHost struct{ m *remote.Manager }

func (h nativeHost) ExecIn(ctx context.Context, computer, run string, c sandboxmod.HostCommand) (sandboxmod.HostResult, error) {
	tag := remote.RunTag(run) // so what it leaves running can be ended with the run
	res, err := h.m.ExecIn(ctx, computer, remote.Native{Workspace: c.Workspace, NAS: c.NAS, Hide: c.Hide, Tools: c.Tools, Home: c.Home,
		Command: tag + c.Command, Fallback: tag + c.Fallback, TimeoutSec: c.TimeoutSec})
	return sandboxmod.HostResult{ExitCode: res.ExitCode, Stdout: res.Stdout, Stderr: res.Stderr, TimedOut: res.TimedOut, Truncated: res.Truncated,
		DurationMS: res.DurationMS, Warnings: res.Warnings}, err
}

func (h nativeHost) Reap(ctx context.Context, computer, run string) (int, error) {
	return h.m.Reap(ctx, computer, run)
}
