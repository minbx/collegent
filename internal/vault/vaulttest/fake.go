// Package vaulttest has a vault for tests of what uses one
// (vaultmod.Service): wallets in memory, transfers recorded, nothing sent.
package vaulttest

import (
	"context"
	"time"

	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/vault"
)

type Fake struct {
	Wallets   []core.Wallet
	Transfers []vault.TransferRequest
	Updates   []core.Wallet
}

const (
	RedAddr  = "0x1111111111111111111111111111111111111111"
	BlueAddr = "0x2222222222222222222222222222222222222222"
)

// New has two teams' wallets in project p1: 红队 (t-red) and 蓝队 (t-blue).
func New() *Fake {
	return &Fake{Wallets: []core.Wallet{
		{ID: "w-red", ProjectID: "p1", Name: "红队金库", TeamID: "t-red", TeamName: "红队", Address: RedAddr, Status: core.WalletActive, LimitTxUSD: 5, LimitDayUSD: 20},
		{ID: "w-blue", ProjectID: "p1", Name: "蓝队金库", TeamID: "t-blue", TeamName: "蓝队", Address: BlueAddr, Status: core.WalletActive},
	}}
}

func (f *Fake) Chains() []core.Chain { return vault.Presets() }

func (f *Fake) List(_ context.Context, project, team string) ([]core.Wallet, error) {
	var out []core.Wallet
	for _, w := range f.Wallets {
		if (project == "" || w.ProjectID == project) && (team == "" || w.TeamID == team) {
			out = append(out, w)
		}
	}
	return out, nil
}

func (f *Fake) Get(_ context.Context, id string) (core.Wallet, error) {
	for _, w := range f.Wallets {
		if w.ID == id {
			return w, nil
		}
	}
	return core.Wallet{}, vault.ErrNotFound
}

func (f *Fake) Balances(_ context.Context, w core.Wallet, _ bool) []core.Balance {
	return []core.Balance{{Chain: "base", Asset: "ETH", Raw: "0", Amount: "0"}, {Chain: "base", Asset: "USDC", Raw: "2500000", Amount: "2.5"}}
}

func (f *Fake) Spent24h(context.Context, string) (float64, error) { return 1, nil }

// Transfer is sent at once, except an amount of 100, which waits for approval.
func (f *Fake) Transfer(_ context.Context, req vault.TransferRequest) (core.WalletTx, error) {
	f.Transfers = append(f.Transfers, req)
	status, note := core.TxApproved, ""
	if req.Amount == "100" {
		status, note = core.TxPending, "超过单笔上限 $5.00"
	}
	return core.WalletTx{ID: "01234567-aaaa-bbbb-cccc-0000deadbeef", WalletID: req.WalletID, Chain: req.Chain, Asset: req.Asset, Amount: req.Amount,
		Counterparty: req.To, Status: status, Note: note, CreatedAt: time.Now()}, nil
}

func (f *Fake) Txs(context.Context, string, string, string, int) ([]core.WalletTx, error) {
	return []core.WalletTx{{ID: "01234567-aaaa-bbbb-cccc-00000000feed", WalletName: "红队金库", Direction: core.TxIn, Chain: "base", Asset: "USDC",
		Amount: "3", Counterparty: BlueAddr, Status: core.TxConfirmed, CreatedAt: time.Now()}}, nil
}

func (f *Fake) Create(_ context.Context, req vault.CreateRequest) (core.Wallet, error) {
	w := core.Wallet{ID: "w-new", ProjectID: req.ProjectID, Name: req.Name, TeamID: req.TeamID, Address: "0x3333333333333333333333333333333333333333", Status: core.WalletActive}
	f.Wallets = append(f.Wallets, w)
	return w, nil
}

func (f *Fake) Update(_ context.Context, w core.Wallet) (core.Wallet, error) {
	f.Updates = append(f.Updates, w)
	return w, nil
}

func (f *Fake) Rules() core.VaultRules { return vault.DefaultRules() }

func (f *Fake) SaveChains(_ context.Context, in []core.Chain) ([]core.Chain, error) { return in, nil }

func (f *Fake) SaveRules(_ context.Context, r core.VaultRules) (core.VaultRules, error) {
	return r, nil
}

func (f *Fake) TestChain(context.Context, core.Chain) (uint64, error) { return 1, nil }

func (f *Fake) ExportKey(context.Context, string) (string, error) { return "0xkey", nil }

func (f *Fake) PendingCount(context.Context) (int64, error) { return 0, nil }

func (f *Fake) Approve(_ context.Context, id, by, note string) (core.WalletTx, error) {
	return core.WalletTx{ID: id, Status: core.TxApproved, Note: note}, nil
}

func (f *Fake) Reject(_ context.Context, id, by, note string) (core.WalletTx, error) {
	return core.WalletTx{ID: id, Status: core.TxRejected, Note: note}, nil
}
