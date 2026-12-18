package vault

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/big"
	"strings"
	"testing"
	"time"

	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/secret"
	"github.com/minbx/collegent/internal/store"
)

type fakeStore struct {
	settings map[string]any
	wallets  map[string]core.Wallet
	keys     map[string][]byte
	teams    map[string]core.Team
	n        int
	txs      []*core.WalletTx
	book     map[string]bool // project|lower(address)
	scan     map[string]int64
}

func newFake() *fakeStore {
	return &fakeStore{settings: map[string]any{}, wallets: map[string]core.Wallet{}, keys: map[string][]byte{},
		teams: map[string]core.Team{"t1": {ID: "t1", Name: "红队", ProjectID: "p1"}, "t2": {ID: "t2", Name: "蓝队", ProjectID: "p2"}},
		book:  map[string]bool{}, scan: map[string]int64{}}
}

func (f *fakeStore) GetSetting(_ context.Context, key string, v any) error {
	got, ok := f.settings[key]
	if !ok {
		return store.ErrNotFound
	}
	switch p := v.(type) {
	case *[]core.Chain:
		*p = got.([]core.Chain)
	case *core.VaultRules:
		*p = got.(core.VaultRules)
	}
	return nil
}
func (f *fakeStore) PutSetting(_ context.Context, key string, v any) error {
	f.settings[key] = v
	return nil
}
func (f *fakeStore) CreateWallet(_ context.Context, n store.NewWallet) (core.Wallet, error) {
	for _, w := range f.wallets {
		if w.Address == n.Address {
			return core.Wallet{}, store.ErrConflict
		}
	}
	f.n++
	id := "w" + string(rune('0'+f.n))
	w := core.Wallet{ID: id, ProjectID: n.ProjectID, Name: n.Name, Address: n.Address, Source: n.Source, TeamID: n.TeamID,
		Status: core.WalletActive, LimitTxUSD: n.LimitTxUSD, LimitDayUSD: n.LimitDayUSD, CreatedBy: n.CreatedBy}
	f.wallets[id], f.keys[id] = w, n.KeySealed
	return w, nil
}
func (f *fakeStore) GetWallet(_ context.Context, id string) (core.Wallet, error) {
	w, ok := f.wallets[id]
	if !ok {
		return core.Wallet{}, store.ErrNotFound
	}
	return w, nil
}
func (f *fakeStore) ListWallets(context.Context, string, string) ([]core.Wallet, error) {
	return nil, nil
}
func (f *fakeStore) WalletKey(_ context.Context, id string) ([]byte, error) { return f.keys[id], nil }
func (f *fakeStore) UpdateWallet(_ context.Context, w core.Wallet) error {
	f.wallets[w.ID] = w
	return nil
}
func (f *fakeStore) GetTeam(_ context.Context, id string) (core.Team, error) {
	t, ok := f.teams[id]
	if !ok {
		return core.Team{}, store.ErrNotFound
	}
	return t, nil
}

func newManager(t *testing.T) (*Manager, *fakeStore) {
	t.Helper()
	box, err := secret.New(strings.Repeat("k", 32))
	if err != nil {
		t.Fatal(err)
	}
	st := newFake()
	m, err := New(context.Background(), st, box, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	return m, st
}

func TestUnits(t *testing.T) {
	for _, c := range []struct {
		raw  string
		dec  int
		want string
	}{{"0", 6, "0"}, {"1", 6, "0.000001"}, {"12500000", 6, "12.5"}, {"1000000000000000000", 18, "1"}, {"42", 0, "42"}} {
		v, _ := new(big.Int).SetString(c.raw, 10)
		if got := FormatUnits(v, c.dec); got != c.want {
			t.Errorf("FormatUnits(%s,%d)=%s want %s", c.raw, c.dec, got, c.want)
		}
		back, err := ParseUnits(c.want, c.dec)
		if err != nil || back.Cmp(v) != 0 {
			t.Errorf("ParseUnits(%s,%d)=%v,%v want %s", c.want, c.dec, back, err, c.raw)
		}
	}
	for _, bad := range []string{"", "1.0000001", "-1", "1e5", "abc", "1.2.3", " . "} {
		if _, err := ParseUnits(bad, 6); err == nil {
			t.Errorf("ParseUnits(%q) accepted", bad)
		}
	}
	if v, err := ParseUnits(".5", 6); err != nil || v.Int64() != 500000 {
		t.Errorf(".5 → %v %v", v, err)
	}
}

func TestValidateChains(t *testing.T) {
	cs, err := ValidateChains(Presets())
	if err != nil || len(cs) != len(Presets()) {
		t.Fatalf("presets invalid: %v", err)
	}
	c := Presets()[0]
	c.Assets[0].Contract = strings.ToLower(c.Assets[0].Contract)
	out, err := ValidateChains([]core.Chain{c})
	if err != nil || out[0].Assets[0].Contract != Presets()[0].Assets[0].Contract {
		t.Fatalf("contract not checksummed: %v %v", out, err)
	}
	bad := []func(*core.Chain){
		func(c *core.Chain) { c.ID = "Base" },
		func(c *core.Chain) { c.ChainID = 0 },
		func(c *core.Chain) { c.RPCURL = "ftp://x" },
		func(c *core.Chain) { c.Assets[0].Contract = "0x123" },
		func(c *core.Chain) { c.Assets[0].Symbol = "eth" },
		func(c *core.Chain) { c.Assets = append(c.Assets, c.Assets[0]) },
	}
	for i, f := range bad {
		c := Presets()[0]
		f(&c)
		if _, err := ValidateChains([]core.Chain{c}); !errors.Is(err, ErrInvalid) {
			t.Errorf("case %d accepted", i)
		}
	}
	if _, err := ValidateChains([]core.Chain{Presets()[0], Presets()[0]}); err == nil {
		t.Error("duplicate chain IDs accepted")
	}
}

func TestCreateImportExport(t *testing.T) {
	m, st := newManager(t)
	ctx := context.Background()
	w, err := m.Create(ctx, CreateRequest{ProjectID: "p1", Name: "红队金库", TeamID: "t1", CreatedBy: "u1"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(w.Address, "0x") || len(w.Address) != 42 || w.Source != core.WalletCreated || w.LimitTxUSD != 5 || w.LimitDayUSD != 20 {
		t.Fatalf("wallet %+v", w)
	}
	if strings.Contains(string(st.keys[w.ID]), "0x") {
		t.Fatal("key stored in clear")
	}
	key, err := m.ExportKey(ctx, w.ID)
	if err != nil || len(key) != 66 {
		t.Fatalf("export %q %v", key, err)
	}
	// Importing the exported key elsewhere is refused (same address), and a
	// wallet imported from a known key gets that key's address.
	if _, err := m.Create(ctx, CreateRequest{ProjectID: "p1", Name: "again", PrivateKey: key}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("duplicate import: %v", err)
	}
	const hardhat0 = "0xac0974bec39a17e36ba4a6b4d238ff944bacb478cbed5efcae784d7bf4f2ff80"
	imp, err := m.Create(ctx, CreateRequest{ProjectID: "p1", Name: "imported", PrivateKey: hardhat0})
	if err != nil || imp.Address != "0xf39Fd6e51aad88F6F4ce6aB8827279cffFb92266" || imp.Source != core.WalletImport {
		t.Fatalf("import %+v %v", imp, err)
	}
	// A sealed key cannot be moved to another wallet row.
	st.keys[imp.ID] = st.keys[w.ID]
	if _, err := m.ExportKey(ctx, imp.ID); err == nil {
		t.Fatal("key of another wallet opened")
	}
	for _, req := range []CreateRequest{
		{ProjectID: "p1", Name: ""},
		{ProjectID: "p1", Name: "x", TeamID: "t2"},
		{ProjectID: "p1", Name: "x", TeamID: "nope"},
		{ProjectID: "p1", Name: "x", PrivateKey: "0x1234"},
	} {
		if _, err := m.Create(ctx, req); !errors.Is(err, ErrInvalid) {
			t.Errorf("%+v accepted: %v", req, err)
		}
	}
}

func TestUpdate(t *testing.T) {
	m, _ := newManager(t)
	ctx := context.Background()
	w, _ := m.Create(ctx, CreateRequest{ProjectID: "p1", Name: "a"})
	w.Status, w.TeamID, w.LimitTxUSD = core.WalletFrozen, "t1", 1
	got, err := m.Update(ctx, w)
	if err != nil || got.Status != core.WalletFrozen || got.TeamID != "t1" || got.LimitTxUSD != 1 {
		t.Fatalf("%+v %v", got, err)
	}
	w.TeamID = "t2"
	if _, err := m.Update(ctx, w); !errors.Is(err, ErrInvalid) {
		t.Fatal("team of another project accepted")
	}
	w.TeamID, w.Status = "", "gone"
	if _, err := m.Update(ctx, w); !errors.Is(err, ErrInvalid) {
		t.Fatal("bad status accepted")
	}
}

// ---- transactions (TxStore) ----

func (f *fakeStore) CreateWalletTx(_ context.Context, n store.NewWalletTx) (string, error) {
	id := fmt.Sprintf("tx-%03d", len(f.txs)+1)
	w := f.wallets[n.WalletID]
	f.txs = append(f.txs, &core.WalletTx{ID: id, WalletID: n.WalletID, WalletName: w.Name, ProjectID: w.ProjectID, Chain: n.Chain, Asset: n.Asset,
		Direction: n.Direction, Raw: n.Amount, USD: n.USD, Counterparty: n.Counterparty, Status: n.Status, RequestedBy: n.RequestedBy,
		Reason: n.Reason, Note: n.Note, CreatedAt: time.Now()})
	return id, nil
}
func (f *fakeStore) RecordIncomingTx(_ context.Context, n store.IncomingTx) (bool, error) {
	for _, t := range f.txs {
		if t.Direction == core.TxIn && t.TxHash == n.TxHash && t.Chain == n.Chain {
			return false, nil
		}
	}
	f.txs = append(f.txs, &core.WalletTx{ID: fmt.Sprintf("tx-%03d", len(f.txs)+1), WalletID: n.WalletID, Chain: n.Chain, Asset: n.Asset,
		Direction: core.TxIn, Raw: n.Amount, USD: n.USD, Counterparty: n.Counterparty, TxHash: n.TxHash, Status: core.TxConfirmed, CreatedAt: time.Now()})
	return true, nil
}
func (f *fakeStore) tx(id string) *core.WalletTx {
	for _, t := range f.txs {
		if t.ID == id {
			return t
		}
	}
	return nil
}
func (f *fakeStore) GetWalletTx(_ context.Context, id string) (core.WalletTx, error) {
	if t := f.tx(id); t != nil {
		return *t, nil
	}
	return core.WalletTx{}, store.ErrNotFound
}
func (f *fakeStore) ListWalletTxs(_ context.Context, project, wallet, status string, _ int) ([]core.WalletTx, error) {
	var out []core.WalletTx
	for _, t := range f.txs {
		if (wallet == "" || t.WalletID == wallet) && (status == "" || t.Status == status) {
			out = append(out, *t)
		}
	}
	return out, nil
}
func (f *fakeStore) WalletTxIDs(_ context.Context, status string) ([]string, error) {
	var out []string
	for _, t := range f.txs {
		if t.Status == status {
			out = append(out, t.ID)
		}
	}
	return out, nil
}
func (f *fakeStore) SetWalletTxStatus(_ context.Context, id, from, to, note, by string) (bool, error) {
	t := f.tx(id)
	if t == nil || t.Status != from {
		return false, nil
	}
	t.Status, t.Note = to, note
	if by != "" {
		t.DecidedBy = by
	}
	return true, nil
}
func (f *fakeStore) SetWalletTxSubmitted(_ context.Context, id, hash string) error {
	f.tx(id).Status, f.tx(id).TxHash = core.TxSubmitted, hash
	return nil
}
func (f *fakeStore) SetWalletTxMined(_ context.Context, id, status string, _ int64, note string) error {
	f.tx(id).Status, f.tx(id).Note = status, note
	return nil
}
func (f *fakeStore) ExpireWalletTxs(_ context.Context, before time.Time) (int64, error) {
	var n int64
	for _, t := range f.txs {
		if t.Status == core.TxPending && t.CreatedAt.Before(before) {
			t.Status = core.TxExpired
			n++
		}
	}
	return n, nil
}
func (f *fakeStore) SameRunTransfers(_ context.Context, wallet, runPrefix, to, asset, amount string) (int64, error) {
	var n int64
	for _, t := range f.txs {
		if t.WalletID == wallet && t.Direction == core.TxOut && strings.HasPrefix(t.RequestedBy, runPrefix) &&
			strings.EqualFold(t.Counterparty, to) && t.Asset == asset && t.Raw == amount &&
			t.Status != core.TxFailed && t.Status != core.TxRejected && t.Status != core.TxExpired {
			n++
		}
	}
	return n, nil
}

func (f *fakeStore) WalletSpentSince(_ context.Context, wallet string, since time.Time) (float64, error) {
	var s float64
	for _, t := range f.txs {
		if t.WalletID == wallet && t.Direction == core.TxOut && t.USD != nil && t.CreatedAt.After(since) &&
			(t.Status == core.TxApproved || t.Status == core.TxSubmitted || t.Status == core.TxConfirmed) {
			s += *t.USD
		}
	}
	return s, nil
}
func (f *fakeStore) CountPendingWalletTxs(context.Context) (int64, error) {
	ids, _ := f.WalletTxIDs(context.Background(), core.TxPending)
	return int64(len(ids)), nil
}
func (f *fakeStore) AddressKnown(_ context.Context, project, address string) (bool, error) {
	if f.book[project+"|"+strings.ToLower(address)] {
		return true, nil
	}
	for _, w := range f.wallets {
		if w.ProjectID == project && strings.EqualFold(w.Address, address) {
			return true, nil
		}
	}
	return false, nil
}
func (f *fakeStore) AddKnownAddress(_ context.Context, project, address, _, _ string) error {
	f.book[project+"|"+strings.ToLower(address)] = true
	return nil
}
func (f *fakeStore) ScanBlock(_ context.Context, chain string) (int64, bool, error) {
	b, ok := f.scan[chain]
	return b, ok, nil
}
func (f *fakeStore) SetScanBlock(_ context.Context, chain string, block int64) error {
	f.scan[chain] = block
	return nil
}
