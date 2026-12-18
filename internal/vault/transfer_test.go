package vault

import (
	"context"
	"encoding/json"
	"errors"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"

	"github.com/minbx/collegent/internal/core"
)

// fakeNode answers the few JSON-RPC calls balance checks make.
type fakeNode struct {
	native *big.Int // every address's native balance
	token  *big.Int // every address's token balance
}

func (n *fakeNode) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID     json.RawMessage `json:"id"`
		Method string          `json:"method"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	var result any
	switch req.Method {
	case "eth_chainId":
		result = "0x14a34"
	case "eth_blockNumber":
		result = "0x10"
	case "eth_getBalance":
		result = hexutil.EncodeBig(n.native)
	case "eth_call":
		result = hexutil.Encode(common.LeftPadBytes(n.token.Bytes(), 32))
	default:
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "error": map[string]any{"code": -32601, "message": "no " + req.Method}})
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result})
}

const otherAddr = "0x2222222222222222222222222222222222222222"

// setup: one testnet chain served by a fake node, one wallet in project p1.
func setup(t *testing.T, node *fakeNode) (*Manager, *fakeStore, core.Wallet) {
	t.Helper()
	srv := httptest.NewServer(node)
	t.Cleanup(srv.Close)
	m, st := newManager(t)
	c := Presets()[4] // base-sepolia
	c.RPCURL = srv.URL
	if _, err := m.SaveChains(context.Background(), []core.Chain{c}); err != nil {
		t.Fatal(err)
	}
	w, err := m.Create(context.Background(), CreateRequest{ProjectID: "p1", Name: "红队金库", TeamID: "t1"})
	if err != nil {
		t.Fatal(err)
	}
	return m, st, w
}

func usdc(n int64) *big.Int { return big.NewInt(n * 1_000_000) }

func TestTransferRules(t *testing.T) {
	node := &fakeNode{native: big.NewInt(1e15), token: usdc(100)}
	m, st, w := setup(t, node)
	ctx := context.Background()
	req := func(amount, to string) TransferRequest {
		return TransferRequest{WalletID: w.ID, Chain: "base-sepolia", Asset: "usdc", Amount: amount, To: to, Reason: "test", RequestedBy: "run:r/leader"}
	}

	// New address → waits, whatever the amount.
	tx, err := m.Transfer(ctx, req("1", otherAddr))
	if err != nil || tx.Status != core.TxPending || !strings.Contains(tx.Note, "第一次") || tx.Amount != "1" || tx.Asset != "USDC" {
		t.Fatalf("new address: %+v %v", tx, err)
	}
	if !tx.Testnet {
		t.Fatal("testnet transfer not marked")
	}
	// Approving makes the address known; the next small one goes ahead.
	if _, err := m.Approve(ctx, tx.ID, "u-admin", "ok"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Approve(ctx, tx.ID, "u-admin", ""); !errors.Is(err, ErrInvalid) {
		t.Fatal("approved twice")
	}
	tx2, err := m.Transfer(ctx, req("2", otherAddr))
	if err != nil || tx2.Status != core.TxApproved {
		t.Fatalf("known address within limits: %+v %v", tx2, err)
	}
	// Over the per-transfer limit ($5).
	tx3, _ := m.Transfer(ctx, req("6", otherAddr))
	if tx3.Status != core.TxPending || !strings.Contains(tx3.Note, "单笔上限") {
		t.Fatalf("over tx limit: %+v", tx3)
	}
	// Day limit $20, counted on testnet as if real: 1+2 used (+5 each).
	// (three runs: the same transfer twice from one run waits, see below)
	for i := range 3 {
		rq := req("5", otherAddr)
		rq.RequestedBy = "run:r" + string(rune('a'+i)) + "/leader"
		if x, _ := m.Transfer(ctx, rq); x.Status != core.TxApproved {
			t.Fatalf("within day limit: %+v", x)
		}
	}
	tx4, _ := m.Transfer(ctx, req("5", otherAddr))
	if tx4.Status != core.TxPending || !strings.Contains(tx4.Note, "24 小时") {
		t.Fatalf("over day limit: %+v", tx4)
	}
	// Native coin always waits.
	tx5, err := m.Transfer(ctx, TransferRequest{WalletID: w.ID, Chain: "base-sepolia", Asset: "ETH", Amount: "0.0001", To: otherAddr})
	if err != nil || tx5.Status != core.TxPending || !strings.Contains(tx5.Note, "原生币") {
		t.Fatalf("native: %+v %v", tx5, err)
	}
	// A person's own transfer in the web UI is its own approval.
	tx6, _ := m.Transfer(ctx, TransferRequest{WalletID: w.ID, Chain: "base-sepolia", Asset: "USDC", Amount: "50", To: "0x3333333333333333333333333333333333333333", ByPerson: "u-admin"})
	if tx6.Status != core.TxApproved || st.tx(tx6.ID).DecidedBy != "u-admin" {
		t.Fatalf("by person: %+v", tx6)
	}
	if n, _ := m.PendingCount(ctx); n != 3 {
		t.Fatalf("pending %d", n)
	}
	if _, err := m.Reject(ctx, tx3.ID, "u-admin", ""); err != nil || st.tx(tx3.ID).Status != core.TxRejected {
		t.Fatalf("reject: %v", err)
	}
}

// A run that carries on after an interruption may ask for the same transfer
// again (its memory lost the round). The chain cannot take money back, so a
// repeat from the same run waits for a person; another run, another amount,
// or a transfer that failed before does not count.
func TestRepeatedTransferInOneRunWaits(t *testing.T) {
	node := &fakeNode{native: big.NewInt(1e15), token: usdc(100)}
	m, st, w := setup(t, node)
	ctx := context.Background()
	send := func(amount, run string) core.WalletTx {
		t.Helper()
		tx, err := m.Transfer(ctx, TransferRequest{WalletID: w.ID, Chain: "base-sepolia", Asset: "usdc", Amount: amount, To: otherAddr,
			Reason: "pay", RequestedBy: "run:" + run + "/member-1"})
		if err != nil {
			t.Fatal(err)
		}
		return tx
	}
	first := send("1", "r1") // new address: waits, then approved
	if _, err := m.Approve(ctx, first.ID, "u-admin", "ok"); err != nil {
		t.Fatal(err)
	}
	again := send("1", "r1")
	if again.Status != core.TxPending || !strings.Contains(again.Note, "重复提交") {
		t.Fatalf("the same transfer again from the same run should wait: %+v", again)
	}
	if x := send("1", "r2"); x.Status != core.TxApproved {
		t.Fatalf("another run is not a repeat: %+v", x)
	}
	if x := send("2", "r1"); x.Status != core.TxApproved {
		t.Fatalf("another amount is not a repeat: %+v", x)
	}
	st.tx(again.ID).Status = core.TxRejected
	st.tx(first.ID).Status = core.TxFailed
	if x := send("1", "r1"); x.Status != core.TxApproved {
		t.Fatalf("rejected and failed ones do not count: %+v", x)
	}
}

func TestTransferRefusals(t *testing.T) {
	node := &fakeNode{native: big.NewInt(0), token: usdc(3)}
	m, _, w := setup(t, node)
	ctx := context.Background()
	base := TransferRequest{WalletID: w.ID, Chain: "base-sepolia", Asset: "USDC", Amount: "1", To: otherAddr}
	cases := map[string]func(*TransferRequest){
		"has no DOGE":       func(r *TransferRequest) { r.Asset = "DOGE" },
		"No enabled chain":  func(r *TransferRequest) { r.Chain = "base" },
		"greater than 0":    func(r *TransferRequest) { r.Amount = "0" },
		"Malformed address": func(r *TransferRequest) { r.To = "0x1234" },
		"zero address":      func(r *TransferRequest) { r.To = "0x0000000000000000000000000000000000000000" },
		"send to itself":    func(r *TransferRequest) { r.To = w.Address },
		"token contract":    func(r *TransferRequest) { r.To = Presets()[4].Assets[0].Contract },
		"checksum":          func(r *TransferRequest) { r.To = "0x036cbD53842c5426634e7929541eC2318f3dCF7e" },
		"Not enough USDC":   func(r *TransferRequest) { r.Amount = "4" },
		"to pay the fee":    func(r *TransferRequest) {},
	}
	for want, f := range cases {
		r := base
		f(&r)
		if _, err := m.Transfer(ctx, r); !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", want, err)
		}
	}
	// Frozen wallet, and the global switch.
	node.native = big.NewInt(1e15)
	w.Status = core.WalletFrozen
	if _, err := m.Update(ctx, w); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Transfer(ctx, base); err == nil || !strings.Contains(err.Error(), "frozen") {
		t.Errorf("frozen: %v", err)
	}
	w.Status = core.WalletActive
	_, _ = m.Update(ctx, w)
	r := DefaultRules()
	r.AllowOutgoing = false
	_, _ = m.SaveRules(ctx, r)
	if _, err := m.Transfer(ctx, base); err == nil || !strings.Contains(err.Error(), "does not allow transfers out") {
		t.Errorf("switch off: %v", err)
	}
}

func TestBalancesFromNode(t *testing.T) {
	m, _, w := setup(t, &fakeNode{native: big.NewInt(1_500_000_000_000_000_000), token: usdc(7)})
	bs := m.Balances(context.Background(), w, true)
	if len(bs) != 2 || bs[0].Amount != "1.5" || bs[1].Amount != "7" || bs[1].USD != nil || !bs[1].Testnet {
		t.Fatalf("%+v", bs)
	}
}
