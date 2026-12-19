// Package vaultmod joins the vault (internal/vault) to the platform: the
// wallet tools of team members, leaders and the Commander, the note in their
// prompts, the traits of those tools and the 金库 pages' routes.
package vaultmod

import (
	"context"
	"log/slog"

	"github.com/minbx/collegent/internal/module"
	"github.com/minbx/collegent/internal/prompts"
	"github.com/minbx/collegent/internal/tools"
)

type Module struct {
	svc Service
	log *slog.Logger
	h   module.HTTP // set by Routes
}

func New(svc Service, log *slog.Logger) *Module {
	if log == nil {
		log = slog.Default()
	}
	return &Module{svc: svc, log: log}
}

func (m *Module) ID() string { return "vault" }

// hasWallet: whether the run's team had a wallet when the run started (or
// was resumed); only then do its agents get the tools and the note.
type hasWallet struct{}

func (m *Module) LoadRun(ctx context.Context, r module.Run) {
	if r.TeamID() == "" {
		return
	}
	ws, err := m.svc.List(ctx, r.ProjectID(), r.TeamID())
	r.SetValue(hasWallet{}, err == nil && len(ws) > 0)
}

func has(r module.Run) bool {
	v, _ := r.Value(hasWallet{}).(bool)
	return v
}

func (m *Module) Tools(_ context.Context, s module.Seat) []tools.Tool {
	switch s.Role {
	case prompts.Member, prompts.Leader:
		if !has(s.Run) {
			return nil
		}
		return m.teamTools(s.Run, s.AgentID, s.Role == prompts.Leader)
	case prompts.Commander:
		return m.commanderTools(s)
	}
	return nil
}

func (m *Module) PromptLine(s module.Seat) string {
	if s.Role != prompts.Member && s.Role != prompts.Leader {
		return ""
	}
	return walletLine(has(s.Run), s.Role == prompts.Leader)
}

func (m *Module) ToolTraits() []module.ToolTrait {
	const audit = "动了金库"
	return []module.ToolTrait{
		{Name: "wallet_info", Group: "vault", Catalog: "查看团队钱包的地址、各链余额和转账上限。", ReadOnly: true, Audit: audit},
		{Name: "wallet_history", Group: "vault-leader", Catalog: "查看团队钱包的收支和待批准的申请。", ReadOnly: true, Audit: audit},
		{Name: "wallet_transfer", Group: "vault-leader", Catalog: "申请从团队钱包转账；超限、新地址、原生币要人工批准。", Risky: true, Progress: "申请了一笔转账", Audit: audit},
		{Name: "list_wallets", Group: "commander", Catalog: "列出本项目的钱包和余额。", ReadOnly: true},
		{Name: "create_wallet", Group: "commander", Catalog: "新建钱包，交给团队或留作项目金库。"},
		{Name: "assign_wallet", Group: "commander", Catalog: "把钱包交给团队或收回。"},
		{Name: "freeze_wallet", Group: "commander", Catalog: "冻结钱包（解冻总是先请你确认）。"},
	}
}

var (
	_ module.ToolProvider   = (*Module)(nil)
	_ module.PromptProvider = (*Module)(nil)
	_ module.RunLoader      = (*Module)(nil)
	_ module.TraitProvider  = (*Module)(nil)
	_ module.RouteProvider  = (*Module)(nil)
)
