package orchestrator

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/eventbus"
	"github.com/minbx/collegent/internal/tools"
	"github.com/minbx/collegent/internal/vault"
)

type fakeVault struct {
	wallets   []core.Wallet
	transfers []vault.TransferRequest
	updates   []core.Wallet
}

func (f *fakeVault) Chains() []core.Chain { return vault.Presets() }
func (f *fakeVault) List(_ context.Context, project, team string) ([]core.Wallet, error) {
	var out []core.Wallet
	for _, w := range f.wallets {
		if (project == "" || w.ProjectID == project) && (team == "" || w.TeamID == team) {
			out = append(out, w)
		}
	}
	return out, nil
}
func (f *fakeVault) Get(_ context.Context, id string) (core.Wallet, error) {
	for _, w := range f.wallets {
		if w.ID == id {
			return w, nil
		}
	}
	return core.Wallet{}, vault.ErrNotFound
}
func (f *fakeVault) Balances(_ context.Context, w core.Wallet, _ bool) []core.Balance {
	return []core.Balance{{Chain: "base", Asset: "ETH", Raw: "0", Amount: "0"}, {Chain: "base", Asset: "USDC", Raw: "2500000", Amount: "2.5"}}
}
func (f *fakeVault) Spent24h(context.Context, string) (float64, error) { return 1, nil }
func (f *fakeVault) Transfer(_ context.Context, req vault.TransferRequest) (core.WalletTx, error) {
	f.transfers = append(f.transfers, req)
	status, note := core.TxApproved, ""
	if req.Amount == "100" {
		status, note = core.TxPending, "超过单笔上限 $5.00"
	}
	return core.WalletTx{ID: "01234567-aaaa-bbbb-cccc-0000deadbeef", WalletID: req.WalletID, Chain: req.Chain, Asset: req.Asset, Amount: req.Amount,
		Counterparty: req.To, Status: status, Note: note, CreatedAt: time.Now()}, nil
}
func (f *fakeVault) Txs(context.Context, string, string, string, int) ([]core.WalletTx, error) {
	return []core.WalletTx{{ID: "01234567-aaaa-bbbb-cccc-00000000feed", WalletName: "红队金库", Direction: core.TxIn, Chain: "base", Asset: "USDC",
		Amount: "3", Counterparty: "0x2222222222222222222222222222222222222222", Status: core.TxConfirmed, CreatedAt: time.Now()}}, nil
}
func (f *fakeVault) Create(_ context.Context, req vault.CreateRequest) (core.Wallet, error) {
	w := core.Wallet{ID: "w-new", ProjectID: req.ProjectID, Name: req.Name, TeamID: req.TeamID, Address: "0x3333333333333333333333333333333333333333", Status: core.WalletActive}
	f.wallets = append(f.wallets, w)
	return w, nil
}
func (f *fakeVault) Update(_ context.Context, w core.Wallet) (core.Wallet, error) {
	f.updates = append(f.updates, w)
	return w, nil
}

const (
	redAddr  = "0x1111111111111111111111111111111111111111"
	blueAddr = "0x2222222222222222222222222222222222222222"
)

func newFakeVault() *fakeVault {
	return &fakeVault{wallets: []core.Wallet{
		{ID: "w-red", ProjectID: "p1", Name: "红队金库", TeamID: "t-red", TeamName: "红队", Address: redAddr, Status: core.WalletActive, LimitTxUSD: 5, LimitDayUSD: 20},
		{ID: "w-blue", ProjectID: "p1", Name: "蓝队金库", TeamID: "t-blue", TeamName: "蓝队", Address: blueAddr, Status: core.WalletActive},
	}}
}

func callTool(t *testing.T, ts []tools.Tool, name string, in any) (string, error) {
	t.Helper()
	for _, tl := range ts {
		if tl.Spec().Name == name {
			raw, _ := json.Marshal(in)
			return tl.Call(context.Background(), tools.Env{}, raw)
		}
	}
	t.Fatalf("no tool %s", name)
	return "", nil
}

func names(ts []tools.Tool) string {
	var n []string
	for _, tl := range ts {
		n = append(n, tl.Spec().Name)
	}
	return strings.Join(n, ",")
}

func TestTeamWalletTools(t *testing.T) {
	r := newTestRunner(newMemStore(), eventbus.New())
	fv := newFakeVault()
	r.vault = fv
	if got := r.vaultTools(&runState{r: r, teamID: "t-red", project: "p1"}, "m", true); got != nil {
		t.Fatal("tools given to a team that had no wallet at start")
	}
	rs := &runState{r: r, id: "run-1", teamID: "t-red", project: "p1", hasWallet: true}
	if got := names(r.vaultTools(rs, "member-1", false)); got != "wallet_info" {
		t.Fatalf("member tools: %s", got)
	}
	lt := r.vaultTools(rs, "leader", true)
	if got := names(lt); got != "wallet_info,wallet_history,wallet_transfer" {
		t.Fatalf("leader tools: %s", got)
	}
	info, err := callTool(t, lt, "wallet_info", struct{}{})
	if err != nil || !strings.Contains(info, redAddr) || strings.Contains(info, blueAddr) || !strings.Contains(info, `"2.5"`) || !strings.Contains(info, "其余资产余额为 0") {
		t.Fatalf("wallet_info: %s %v", info, err)
	}
	// Another team's wallet appears anonymously in the history.
	hist, _ := callTool(t, lt, "wallet_history", map[string]any{})
	if !strings.Contains(hist, "本项目的另一个钱包") || strings.Contains(hist, "蓝队") {
		t.Fatalf("history leaks: %s", hist)
	}
	out, err := callTool(t, lt, "wallet_transfer", map[string]any{"chain": "base", "asset": "USDC", "amount": "1", "to": blueAddr, "reason": "买数据"})
	if err != nil || !strings.Contains(out, "正在发送") {
		t.Fatalf("transfer: %s %v", out, err)
	}
	req := fv.transfers[0]
	if req.WalletID != "w-red" || req.RequestedBy != "run:run-1/leader" || req.ByPerson != "" {
		t.Fatalf("request %+v", req)
	}
	out, _ = callTool(t, lt, "wallet_transfer", map[string]any{"chain": "base", "asset": "USDC", "amount": "100", "to": blueAddr, "reason": "x"})
	if !strings.Contains(out, "需要人工批准") || !strings.Contains(out, "超过单笔上限") {
		t.Fatalf("pending reply: %s", out)
	}
	// A handle needs a multi-team mission.
	if _, err := callTool(t, lt, "wallet_transfer", map[string]any{"chain": "base", "asset": "USDC", "amount": "1", "to": "K7", "reason": "x"}); err == nil {
		t.Fatal("handle accepted outside a mission")
	}
	if l := walletLine(true, false); !strings.Contains(l, "向队长") || strings.Contains(l, "wallet_transfer 申请") {
		t.Fatalf("member note: %s", l)
	}
}

func TestHandleToWallet(t *testing.T) {
	r := newTestRunner(newMemStore(), eventbus.New())
	r.vault = newFakeVault()
	h := &hub{r: r, mission: core.Mission{Mode: core.ModeCollab}, teams: map[string]*teamRun{}, who: map[string]addr{}}
	h.teams["run-blue"] = &teamRun{rs: &runState{id: "run-blue", teamID: "t-blue", project: "p1"}}
	h.who["K7"] = addr{"run-blue", "leader"}
	got, err := h.walletOf(context.Background(), "@k7")
	if err != nil || got != blueAddr {
		t.Fatalf("%s %v", got, err)
	}
	if _, err := h.walletOf(context.Background(), "Z9"); err == nil {
		t.Fatal("unknown handle resolved")
	}
}

func TestCommanderWalletTransferByTeamName(t *testing.T) {
	st := newMemStore()
	r := newTestRunner(st, eventbus.New())
	fv := newFakeVault()
	r.vault = fv
	cm := &ChatManager{r: r, st: newChatStore()}
	ts := cm.vaultTools("conv-1", &chatState{project: "p1"})
	out, err := callTool(t, ts, "wallet_transfer", map[string]any{"wallet": "红队金库", "chain": "base", "asset": "USDC", "amount": "2", "to": "蓝队", "reason": "拨款"})
	if err != nil || !strings.Contains(out, "正在发送") {
		t.Fatalf("%s %v", out, err)
	}
	if req := fv.transfers[0]; req.To != blueAddr || req.RequestedBy != "conversation:conv-1" {
		t.Fatalf("request %+v", req)
	}
	// Freezing needs no approval.
	if out, err := callTool(t, ts, "freeze_wallet", map[string]any{"wallet": "蓝队金库", "frozen": true}); err != nil || !strings.Contains(out, "已冻结") {
		t.Fatalf("freeze: %s %v", out, err)
	}
	if fv.updates[0].Status != core.WalletFrozen {
		t.Fatalf("not frozen: %+v", fv.updates[0])
	}
}
