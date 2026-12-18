// Package vault holds EVM wallets for teams: keys sealed on the server,
// balances read from public RPC nodes, transfers signed here and only after
// the rules (or a person) allow them. Agents never see a key.
package vault

import (
	"context"
	"crypto/ecdsa"
	"errors"
	"fmt"
	"log/slog"
	"math/big"
	"strings"
	"sync"
	"time"

	"github.com/ethereum/go-ethereum"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/ethclient"

	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/secret"
	"github.com/minbx/collegent/internal/store"
)

var (
	ErrInvalid  = errors.New("invalid")
	ErrNotFound = errors.New("not found")
)

const (
	keyChains = "vault_chains"
	keyRules  = "vault_rules"
)

// Store is what the vault needs from the database.
type Store interface {
	GetSetting(ctx context.Context, key string, v any) error
	PutSetting(ctx context.Context, key string, v any) error
	CreateWallet(ctx context.Context, n store.NewWallet) (core.Wallet, error)
	GetWallet(ctx context.Context, id string) (core.Wallet, error)
	ListWallets(ctx context.Context, projectID, teamID string) ([]core.Wallet, error)
	WalletKey(ctx context.Context, id string) ([]byte, error)
	UpdateWallet(ctx context.Context, w core.Wallet) error
	GetTeam(ctx context.Context, id string) (core.Team, error)
	TxStore
}

type Manager struct {
	st  Store
	box *secret.Box
	log *slog.Logger

	mu      sync.Mutex
	chains  []core.Chain
	rules   core.VaultRules
	clients map[string]*ethclient.Client // by chain ID, for the configured RPC URL
	rpcOf   map[string]string
	cache   map[string]cachedBalances // by wallet ID

	reqMu     sync.Mutex    // transfer requests are decided one at a time (daily limits)
	wake      chan struct{} // an approved transfer is waiting to be sent
	pollEvery time.Duration // how often a sent transfer's receipt is checked
}

type cachedBalances struct {
	at  time.Time
	val []core.Balance
}

const balanceTTL = 30 * time.Second

func New(ctx context.Context, st Store, box *secret.Box, log *slog.Logger) (*Manager, error) {
	m := &Manager{st: st, box: box, log: log, clients: map[string]*ethclient.Client{}, rpcOf: map[string]string{}, cache: map[string]cachedBalances{},
		wake: make(chan struct{}, 1), pollEvery: 4 * time.Second}
	if err := st.GetSetting(ctx, keyChains, &m.chains); errors.Is(err, store.ErrNotFound) {
		m.chains = Presets()
	} else if err != nil {
		return nil, err
	}
	m.rules = DefaultRules()
	if err := st.GetSetting(ctx, keyRules, &m.rules); err != nil && !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}
	return m, nil
}

func (m *Manager) Chains() []core.Chain {
	m.mu.Lock()
	defer m.mu.Unlock()
	return clone(m.chains)
}

func clone(cs []core.Chain) []core.Chain {
	out := make([]core.Chain, len(cs))
	for i, c := range cs {
		c.Assets = append([]core.ChainAsset(nil), c.Assets...)
		out[i] = c
	}
	return out
}

func (m *Manager) chain(id string) (core.Chain, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, c := range m.chains {
		if c.ID == id {
			c.Assets = append([]core.ChainAsset(nil), c.Assets...)
			return c, true
		}
	}
	return core.Chain{}, false
}

func (m *Manager) SaveChains(ctx context.Context, in []core.Chain) ([]core.Chain, error) {
	cs, err := ValidateChains(in)
	if err != nil {
		return nil, err
	}
	if err := m.st.PutSetting(ctx, keyChains, cs); err != nil {
		return nil, err
	}
	m.mu.Lock()
	m.chains = cs
	m.cache = map[string]cachedBalances{}
	m.mu.Unlock()
	return clone(cs), nil
}

func (m *Manager) Rules() core.VaultRules {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.rules
}

func (m *Manager) SaveRules(ctx context.Context, r core.VaultRules) (core.VaultRules, error) {
	if err := ValidateRules(r); err != nil {
		return core.VaultRules{}, err
	}
	if err := m.st.PutSetting(ctx, keyRules, r); err != nil {
		return core.VaultRules{}, err
	}
	m.mu.Lock()
	m.rules = r
	m.mu.Unlock()
	return r, nil
}

// client returns an RPC client for the chain, re-dialling when its URL changed.
func (m *Manager) client(ctx context.Context, c core.Chain) (*ethclient.Client, error) {
	m.mu.Lock()
	cl, ok := m.clients[c.ID]
	if ok && m.rpcOf[c.ID] == c.RPCURL {
		m.mu.Unlock()
		return cl, nil
	}
	m.mu.Unlock()
	nc, err := ethclient.DialContext(ctx, c.RPCURL)
	if err != nil {
		return nil, fmt.Errorf("连接 %s 的 RPC 失败：%w", c.Name, err)
	}
	m.mu.Lock()
	if old, ok := m.clients[c.ID]; ok {
		old.Close()
	}
	m.clients[c.ID], m.rpcOf[c.ID] = nc, c.RPCURL
	m.mu.Unlock()
	return nc, nil
}

func (m *Manager) Close() {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, c := range m.clients {
		c.Close()
	}
	m.clients = map[string]*ethclient.Client{}
}

// TestChain connects to a chain's RPC and checks it is the network it claims.
func (m *Manager) TestChain(ctx context.Context, c core.Chain) (uint64, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	cl, err := ethclient.DialContext(ctx, c.RPCURL)
	if err != nil {
		return 0, err
	}
	defer cl.Close()
	id, err := cl.ChainID(ctx)
	if err != nil {
		return 0, err
	}
	if id.Int64() != c.ChainID {
		return 0, fmt.Errorf("这个 RPC 是 Chain ID %d 的网络，不是配置的 %d", id.Int64(), c.ChainID)
	}
	return cl.BlockNumber(ctx)
}

// ---- wallets ----

// CreateRequest makes a new wallet, or imports one when PrivateKey is set.
type CreateRequest struct {
	ProjectID  string
	Name       string
	TeamID     string
	PrivateKey string
	CreatedBy  string
}

func (m *Manager) Create(ctx context.Context, req CreateRequest) (core.Wallet, error) {
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" || len([]rune(req.Name)) > 40 {
		return core.Wallet{}, invalid("The wallet name is required, at most 40 characters")
	}
	if req.ProjectID == "" {
		return core.Wallet{}, invalid("No project given")
	}
	if err := m.checkTeam(ctx, req.TeamID, req.ProjectID); err != nil {
		return core.Wallet{}, err
	}
	var key *ecdsa.PrivateKey
	source := core.WalletCreated
	if k := strings.TrimSpace(req.PrivateKey); k != "" {
		var err error
		key, err = crypto.HexToECDSA(strings.TrimPrefix(strings.TrimPrefix(k, "0x"), "0X"))
		if err != nil {
			return core.Wallet{}, invalid("Malformed private key: it must be 64 hex digits")
		}
		source = core.WalletImport
	} else {
		var err error
		if key, err = crypto.GenerateKey(); err != nil {
			return core.Wallet{}, err
		}
	}
	addr := crypto.PubkeyToAddress(key.PublicKey).Hex()
	sealed, err := m.box.Seal(common.Bytes2Hex(crypto.FromECDSA(key)), aad(addr))
	if err != nil {
		return core.Wallet{}, err
	}
	r := m.Rules()
	w, err := m.st.CreateWallet(ctx, store.NewWallet{ProjectID: req.ProjectID, Name: req.Name, Address: addr, KeySealed: sealed,
		Source: source, TeamID: req.TeamID, CreatedBy: req.CreatedBy, LimitTxUSD: r.DefaultLimitTxUSD, LimitDayUSD: r.DefaultLimitDay})
	if errors.Is(err, store.ErrConflict) {
		return core.Wallet{}, invalid("This wallet is already in the vault (%s)", addr)
	}
	return w, err
}

func aad(address string) string { return "wallet:" + strings.ToLower(address) }

func (m *Manager) checkTeam(ctx context.Context, teamID, projectID string) error {
	if teamID == "" {
		return nil
	}
	t, err := m.st.GetTeam(ctx, teamID)
	if errors.Is(err, store.ErrNotFound) {
		return invalid("Team not found")
	}
	if err != nil {
		return err
	}
	if t.ProjectID != projectID {
		return invalid("Team \"%s\" is not in this wallet's project", t.Name)
	}
	return nil
}

func (m *Manager) Get(ctx context.Context, id string) (core.Wallet, error) {
	w, err := m.st.GetWallet(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return core.Wallet{}, ErrNotFound
	}
	return w, err
}

func (m *Manager) List(ctx context.Context, projectID, teamID string) ([]core.Wallet, error) {
	return m.st.ListWallets(ctx, projectID, teamID)
}

// Update changes a wallet's name, team, status and limits.
func (m *Manager) Update(ctx context.Context, in core.Wallet) (core.Wallet, error) {
	w, err := m.Get(ctx, in.ID)
	if err != nil {
		return core.Wallet{}, err
	}
	in.Name = strings.TrimSpace(in.Name)
	switch {
	case in.Name == "" || len([]rune(in.Name)) > 40:
		return core.Wallet{}, invalid("The wallet name is required, at most 40 characters")
	case in.Status != core.WalletActive && in.Status != core.WalletFrozen:
		return core.Wallet{}, invalid("The status must be active or frozen")
	case in.LimitTxUSD < 0 || in.LimitDayUSD < 0:
		return core.Wallet{}, invalid("A limit cannot be negative")
	}
	if err := m.checkTeam(ctx, in.TeamID, w.ProjectID); err != nil {
		return core.Wallet{}, err
	}
	w.Name, w.TeamID, w.Status, w.LimitTxUSD, w.LimitDayUSD = in.Name, in.TeamID, in.Status, in.LimitTxUSD, in.LimitDayUSD
	if err := m.st.UpdateWallet(ctx, w); err != nil {
		return core.Wallet{}, err
	}
	return m.Get(ctx, w.ID)
}

// ExportKey returns the wallet's private key (hex, 0x-prefixed). Callers
// check the person's password first and record the export.
func (m *Manager) ExportKey(ctx context.Context, id string) (string, error) {
	w, err := m.Get(ctx, id)
	if err != nil {
		return "", err
	}
	key, err := m.key(ctx, w)
	if err != nil {
		return "", err
	}
	return "0x" + common.Bytes2Hex(crypto.FromECDSA(key)), nil
}

func (m *Manager) key(ctx context.Context, w core.Wallet) (*ecdsa.PrivateKey, error) {
	sealed, err := m.st.WalletKey(ctx, w.ID)
	if err != nil {
		return nil, err
	}
	hexKey, err := m.box.Open(sealed, aad(w.Address))
	if err != nil {
		return nil, fmt.Errorf("decrypt wallet key: %w", err)
	}
	key, err := crypto.HexToECDSA(hexKey)
	if err != nil {
		return nil, err
	}
	if crypto.PubkeyToAddress(key.PublicKey).Hex() != w.Address {
		return nil, errors.New("wallet key does not match its address")
	}
	return key, nil
}

// ---- balances ----

var balanceOfSel = crypto.Keccak256([]byte("balanceOf(address)"))[:4]

// Balances reads the wallet's balances on every enabled chain (cached for
// half a minute; fresh forces a read).
func (m *Manager) Balances(ctx context.Context, w core.Wallet, fresh bool) []core.Balance {
	m.mu.Lock()
	if c, ok := m.cache[w.ID]; ok && !fresh && time.Since(c.at) < balanceTTL {
		m.mu.Unlock()
		return c.val
	}
	m.mu.Unlock()

	addr := common.HexToAddress(w.Address)
	var chains []core.Chain
	for _, c := range m.Chains() {
		if c.Enabled {
			chains = append(chains, c)
		}
	}
	results := make([][]core.Balance, len(chains))
	var wg sync.WaitGroup
	for i, c := range chains {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results[i] = m.chainBalances(ctx, c, addr)
		}()
	}
	wg.Wait()
	var out []core.Balance
	for _, r := range results {
		out = append(out, r...)
	}
	m.mu.Lock()
	m.cache[w.ID] = cachedBalances{at: time.Now(), val: out}
	m.mu.Unlock()
	return out
}

func (m *Manager) chainBalances(ctx context.Context, c core.Chain, addr common.Address) []core.Balance {
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	out := []core.Balance{{Chain: c.ID, Asset: c.NativeSymbol, Testnet: c.Testnet}}
	for _, a := range c.Assets {
		out = append(out, core.Balance{Chain: c.ID, Asset: a.Symbol, Testnet: c.Testnet})
	}
	fail := func(err error) []core.Balance {
		for i := range out {
			out[i].Error = shortErr(err)
		}
		return out
	}
	cl, err := m.client(ctx, c)
	if err != nil {
		return fail(err)
	}
	if v, err := cl.BalanceAt(ctx, addr, nil); err != nil {
		out[0].Error = shortErr(err)
	} else {
		out[0].Raw, out[0].Amount = v.String(), FormatUnits(v, 18)
	}
	for i, a := range c.Assets {
		b := &out[i+1]
		contract := common.HexToAddress(a.Contract)
		data := append(append([]byte{}, balanceOfSel...), common.LeftPadBytes(addr.Bytes(), 32)...)
		res, err := cl.CallContract(ctx, ethereum.CallMsg{To: &contract, Data: data}, nil)
		if err != nil || len(res) < 32 {
			if err == nil {
				err = errors.New("合约没有返回余额")
			}
			b.Error = shortErr(err)
			continue
		}
		v := new(big.Int).SetBytes(res[:32])
		b.Raw, b.Amount = v.String(), FormatUnits(v, a.Decimals)
		if a.Stable && !c.Testnet {
			usd, _ := new(big.Float).Quo(new(big.Float).SetInt(v), new(big.Float).SetInt(pow10(a.Decimals))).Float64()
			b.USD = &usd
		}
	}
	return out
}

func shortErr(err error) string {
	s := err.Error()
	if len(s) > 160 {
		s = s[:160] + "…"
	}
	return s
}

func pow10(n int) *big.Int { return new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(n)), nil) }

// FormatUnits renders an amount in the smallest unit as a decimal string.
func FormatUnits(v *big.Int, decimals int) string {
	neg := v.Sign() < 0
	s := new(big.Int).Abs(v).String()
	if decimals > 0 {
		if len(s) <= decimals {
			s = strings.Repeat("0", decimals-len(s)+1) + s
		}
		s = s[:len(s)-decimals] + "." + s[len(s)-decimals:]
		s = strings.TrimRight(strings.TrimRight(s, "0"), ".")
	}
	if neg {
		s = "-" + s
	}
	return s
}

// ParseUnits turns a decimal string ("12.5") into the smallest unit.
func ParseUnits(s string, decimals int) (*big.Int, error) {
	s = strings.TrimSpace(s)
	whole, frac, _ := strings.Cut(s, ".")
	if whole == "" && frac == "" {
		return nil, invalid("The amount is required")
	}
	if len(frac) > decimals {
		return nil, invalid("The amount may have at most %d decimals", decimals)
	}
	digits := whole + frac + strings.Repeat("0", decimals-len(frac))
	for _, r := range digits {
		if r < '0' || r > '9' {
			return nil, invalid("Malformed amount: %q", s)
		}
	}
	v, _ := new(big.Int).SetString(digits, 10)
	return v, nil
}
