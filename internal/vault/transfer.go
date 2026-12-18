package vault

import (
	"context"
	"crypto/ecdsa"
	"errors"
	"fmt"
	"math/big"
	"strings"
	"time"

	"github.com/ethereum/go-ethereum"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"

	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/store"
)

// TxStore is what transfers need beyond wallets.
type TxStore interface {
	CreateWalletTx(ctx context.Context, n store.NewWalletTx) (string, error)
	RecordIncomingTx(ctx context.Context, n store.IncomingTx) (bool, error)
	GetWalletTx(ctx context.Context, id string) (core.WalletTx, error)
	ListWalletTxs(ctx context.Context, projectID, walletID, status string, limit int) ([]core.WalletTx, error)
	WalletTxIDs(ctx context.Context, status string) ([]string, error)
	SetWalletTxStatus(ctx context.Context, id, from, to, note, by string) (bool, error)
	SetWalletTxSubmitted(ctx context.Context, id, hash string) error
	SetWalletTxMined(ctx context.Context, id, status string, block int64, note string) error
	ExpireWalletTxs(ctx context.Context, before time.Time) (int64, error)
	WalletSpentSince(ctx context.Context, walletID string, since time.Time) (float64, error)
	SameRunTransfers(ctx context.Context, walletID, runPrefix, to, asset, amount string) (int64, error)
	CountPendingWalletTxs(ctx context.Context) (int64, error)
	AddressKnown(ctx context.Context, projectID, address string) (bool, error)
	AddKnownAddress(ctx context.Context, projectID, address, label, by string) error
	ScanBlock(ctx context.Context, chain string) (int64, bool, error)
	SetScanBlock(ctx context.Context, chain string, block int64) error
}

var (
	transferSel   = crypto.Keccak256([]byte("transfer(address,uint256)"))[:4]
	transferTopic = common.BytesToHash(crypto.Keccak256([]byte("Transfer(address,address,uint256)")))
)

// TransferRequest asks to send money out of a wallet.
type TransferRequest struct {
	WalletID    string
	Chain       string
	Asset       string
	Amount      string // human units, e.g. "2.5"
	To          string
	Reason      string
	RequestedBy string // run:<id>/<agent> | conversation:<id> | user:<id>
	// ByPerson: an admin asked for it in the web UI, which is its own approval.
	ByPerson string
}

// asset resolves a symbol on a chain: the native coin or a listed token.
func asset(c core.Chain, symbol string) (core.ChainAsset, bool, error) {
	symbol = strings.TrimSpace(symbol)
	if strings.EqualFold(symbol, c.NativeSymbol) {
		return core.ChainAsset{Symbol: c.NativeSymbol, Decimals: 18}, true, nil
	}
	names := []string{c.NativeSymbol}
	for _, a := range c.Assets {
		if strings.EqualFold(a.Symbol, symbol) {
			return a, false, nil
		}
		names = append(names, a.Symbol)
	}
	return core.ChainAsset{}, false, invalid("%s has no %s; available: %s", c.Name, symbol, strings.Join(names, ", "))
}

// ParseAddress checks an address; mixed-case input must carry a valid checksum.
func ParseAddress(s string) (common.Address, error) {
	s = strings.TrimSpace(s)
	if !common.IsHexAddress(s) {
		return common.Address{}, invalid("Malformed address: %q", s)
	}
	a := common.HexToAddress(s)
	body := strings.TrimPrefix(strings.TrimPrefix(s, "0x"), "0X")
	if body != strings.ToLower(body) && body != strings.ToUpper(body) && a.Hex() != "0x"+body {
		return common.Address{}, invalid("The address fails its checksum (letter case); it may be mistyped: %s", s)
	}
	if a == (common.Address{}) {
		return common.Address{}, invalid("Cannot transfer to the zero address")
	}
	return a, nil
}

func (m *Manager) txStore() TxStore { return m.st }

// Transfer records a request to send money and decides it by the rules:
// it goes ahead now, waits for a person, or is refused (an error).
func (m *Manager) Transfer(ctx context.Context, req TransferRequest) (core.WalletTx, error) {
	m.reqMu.Lock()
	defer m.reqMu.Unlock()
	w, err := m.Get(ctx, req.WalletID)
	if err != nil {
		return core.WalletTx{}, err
	}
	rules := m.Rules()
	if !rules.AllowOutgoing {
		return core.WalletTx{}, invalid("The vault does not allow transfers out for now (an administrator turned them off in the rules)")
	}
	if w.Status != core.WalletActive {
		return core.WalletTx{}, invalid("Wallet \"%s\" is frozen and cannot send", w.Name)
	}
	c, ok := m.chain(strings.TrimSpace(req.Chain))
	if !ok || !c.Enabled {
		return core.WalletTx{}, invalid("No enabled chain %q", req.Chain)
	}
	a, native, err := asset(c, req.Asset)
	if err != nil {
		return core.WalletTx{}, err
	}
	amount, err := ParseUnits(req.Amount, a.Decimals)
	if err != nil {
		return core.WalletTx{}, err
	}
	if amount.Sign() <= 0 {
		return core.WalletTx{}, invalid("The amount must be greater than 0")
	}
	to, err := ParseAddress(req.To)
	if err != nil {
		return core.WalletTx{}, err
	}
	if to == common.HexToAddress(w.Address) {
		return core.WalletTx{}, invalid("A wallet cannot send to itself")
	}
	for _, t := range c.Assets {
		if to == common.HexToAddress(t.Contract) {
			return core.WalletTx{}, invalid("The recipient is the %s token contract; money sent there is lost for good", t.Symbol)
		}
	}
	if err := m.checkFunds(ctx, c, a, native, common.HexToAddress(w.Address), amount); err != nil {
		return core.WalletTx{}, err
	}

	// Value in USD. Testnet stablecoins carry their nominal value too, so
	// the limits can be tried out there; the record says it is a testnet
	// (WalletTx.Testnet) and nothing counts it as money.
	var limitUSD *float64
	if a.Stable {
		v, _ := new(big.Float).Quo(new(big.Float).SetInt(amount), new(big.Float).SetInt(pow10(a.Decimals))).Float64()
		limitUSD = &v
	}
	recordUSD := limitUSD
	ts := m.txStore()
	var wait []string
	known, err := ts.AddressKnown(ctx, w.ProjectID, to.Hex())
	if err != nil {
		return core.WalletTx{}, err
	}
	if !known {
		wait = append(wait, "第一次转给这个地址")
	}
	// A run carried on after an interruption may ask for the same transfer
	// again: its memory lost the round in which it asked. The chain cannot
	// take a transfer back, so the same recipient, asset and amount from the
	// same run waits for a person (who may well approve a real second one).
	if run, ok := strings.CutPrefix(req.RequestedBy, "run:"); ok {
		prefix := "run:" + strings.SplitN(run, "/", 2)[0] + "/"
		n, err := ts.SameRunTransfers(ctx, w.ID, prefix, to.Hex(), a.Symbol, amount.String())
		if err != nil {
			return core.WalletTx{}, err
		}
		if n > 0 {
			wait = append(wait, "这次任务之前已经提交过一笔收款方、币种、金额都相同的转账，可能是中断后重复提交")
		}
	}
	switch {
	case native:
		wait = append(wait, fmt.Sprintf("转出原生币 %s，无法换算成美元", c.NativeSymbol))
	case limitUSD == nil:
		wait = append(wait, fmt.Sprintf("%s 不是稳定币，无法换算成美元", a.Symbol))
	default:
		if *limitUSD > w.LimitTxUSD {
			wait = append(wait, fmt.Sprintf("超过单笔上限 $%.2f", w.LimitTxUSD))
		}
		spent, err := ts.WalletSpentSince(ctx, w.ID, time.Now().Add(-24*time.Hour))
		if err != nil {
			return core.WalletTx{}, err
		}
		if spent+*limitUSD > w.LimitDayUSD {
			wait = append(wait, fmt.Sprintf("超过 24 小时累计上限 $%.2f（已用 $%.2f）", w.LimitDayUSD, spent))
		}
	}

	status, note, decided := core.TxApproved, "", ""
	if req.ByPerson != "" {
		decided = req.ByPerson
		if err := ts.AddKnownAddress(ctx, w.ProjectID, to.Hex(), "", req.ByPerson); err != nil {
			return core.WalletTx{}, err
		}
	} else if len(wait) > 0 {
		status, note = core.TxPending, strings.Join(wait, "；")
	}
	id, err := ts.CreateWalletTx(ctx, store.NewWalletTx{WalletID: w.ID, Chain: c.ID, Asset: a.Symbol, Direction: core.TxOut,
		Amount: amount.String(), USD: recordUSD, Counterparty: to.Hex(), Status: status, RequestedBy: req.RequestedBy,
		Reason: strings.TrimSpace(req.Reason), Note: note})
	if err != nil {
		return core.WalletTx{}, err
	}
	if decided != "" {
		_, _ = ts.SetWalletTxStatus(ctx, id, core.TxApproved, core.TxApproved, "", decided)
	}
	m.log.Info("wallet transfer requested", "tx", id, "wallet", w.ID, "chain", c.ID, "asset", a.Symbol, "amount", amount.String(),
		"to", to.Hex(), "status", status, "by", req.RequestedBy)
	if status == core.TxApproved {
		m.kick()
	}
	return m.Tx(ctx, id)
}

// checkFunds refuses a transfer the wallet cannot pay for, before anyone
// is asked to approve it.
func (m *Manager) checkFunds(ctx context.Context, c core.Chain, a core.ChainAsset, native bool, from common.Address, amount *big.Int) error {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	cl, err := m.client(ctx, c)
	if err != nil {
		return invalid("%v", err)
	}
	gas, err := cl.BalanceAt(ctx, from, nil)
	if err != nil {
		return invalid("Could not read the balance on %s: %s", c.Name, shortErr(err))
	}
	if native {
		if gas.Cmp(amount) <= 0 {
			return invalid("Not enough %s: the balance is %s, and some must be kept for the fee", c.NativeSymbol, FormatUnits(gas, 18))
		}
		return nil
	}
	bal, err := tokenBalance(ctx, cl, common.HexToAddress(a.Contract), from)
	if err != nil {
		return invalid("Could not read the %s balance: %s", a.Symbol, shortErr(err))
	}
	if bal.Cmp(amount) < 0 {
		return invalid("Not enough %s: the balance is %s %s", a.Symbol, FormatUnits(bal, a.Decimals), a.Symbol)
	}
	if gas.Sign() == 0 {
		return invalid("The wallet has no %[2]s on %[1]s to pay the fee: send a little %[3]s to this address first", c.Name, c.NativeSymbol, c.NativeSymbol)
	}
	return nil
}

type caller interface {
	CallContract(ctx context.Context, msg ethereum.CallMsg, block *big.Int) ([]byte, error)
}

func tokenBalance(ctx context.Context, cl caller, contract, owner common.Address) (*big.Int, error) {
	data := append(append([]byte{}, balanceOfSel...), common.LeftPadBytes(owner.Bytes(), 32)...)
	res, err := cl.CallContract(ctx, ethereum.CallMsg{To: &contract, Data: data}, nil)
	if err != nil {
		return nil, err
	}
	if len(res) < 32 {
		return nil, errors.New("合约没有返回余额")
	}
	return new(big.Int).SetBytes(res[:32]), nil
}

func (m *Manager) Tx(ctx context.Context, id string) (core.WalletTx, error) {
	t, err := m.txStore().GetWalletTx(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return core.WalletTx{}, ErrNotFound
	}
	if err != nil {
		return core.WalletTx{}, err
	}
	return m.human(t), nil
}

// human fills Amount (human units) from the raw amount, and Testnet.
func (m *Manager) human(t core.WalletTx) core.WalletTx {
	dec := 18
	if c, ok := m.chain(t.Chain); ok {
		t.Testnet = c.Testnet
		if a, _, err := asset(c, t.Asset); err == nil {
			dec = a.Decimals
		}
	}
	v, ok := new(big.Int).SetString(t.Raw, 10)
	if ok {
		t.Amount = FormatUnits(v, dec)
	}
	return t
}

func (m *Manager) Txs(ctx context.Context, projectID, walletID, status string, limit int) ([]core.WalletTx, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	ts, err := m.txStore().ListWalletTxs(ctx, projectID, walletID, status, limit)
	if err != nil {
		return nil, err
	}
	for i := range ts {
		ts[i] = m.human(ts[i])
	}
	return ts, nil
}

func (m *Manager) Spent24h(ctx context.Context, walletID string) (float64, error) {
	return m.txStore().WalletSpentSince(ctx, walletID, time.Now().Add(-24*time.Hour))
}

func (m *Manager) PendingCount(ctx context.Context) (int64, error) {
	return m.txStore().CountPendingWalletTxs(ctx)
}

// Approve lets a waiting transfer go ahead; the address becomes known.
func (m *Manager) Approve(ctx context.Context, id, by, note string) (core.WalletTx, error) {
	t, err := m.Tx(ctx, id)
	if err != nil {
		return core.WalletTx{}, err
	}
	if t.Status != core.TxPending {
		return core.WalletTx{}, invalid("This request is no longer waiting for approval (%s)", t.Status)
	}
	if time.Since(t.CreatedAt) > time.Duration(m.Rules().ApprovalTTLHours)*time.Hour {
		_, _ = m.txStore().SetWalletTxStatus(ctx, id, core.TxPending, core.TxExpired, "等待批准超时", "")
		return core.WalletTx{}, invalid("This request has expired")
	}
	ok, err := m.txStore().SetWalletTxStatus(ctx, id, core.TxPending, core.TxApproved, strings.TrimSpace(note), by)
	if err != nil {
		return core.WalletTx{}, err
	}
	if !ok {
		return core.WalletTx{}, invalid("Someone else has already handled this request")
	}
	if err := m.txStore().AddKnownAddress(ctx, t.ProjectID, t.Counterparty, "", by); err != nil {
		m.log.Warn("remember approved address", "err", err)
	}
	m.log.Info("wallet transfer approved", "tx", id, "by", by)
	m.kick()
	return m.Tx(ctx, id)
}

func (m *Manager) Reject(ctx context.Context, id, by, note string) (core.WalletTx, error) {
	note = strings.TrimSpace(note)
	if note == "" {
		note = "没有批准"
	}
	ok, err := m.txStore().SetWalletTxStatus(ctx, id, core.TxPending, core.TxRejected, note, by)
	if err != nil {
		return core.WalletTx{}, err
	}
	if !ok {
		return core.WalletTx{}, invalid("This request is no longer waiting for approval")
	}
	m.log.Info("wallet transfer rejected", "tx", id, "by", by)
	return m.Tx(ctx, id)
}

// ---- background work: sending, confirming, scanning, expiring ----

// Start runs the background loops until ctx ends.
func (m *Manager) Start(ctx context.Context) {
	// A transfer marked submitted without a hash was never broadcast (the
	// hash is saved before sending); one with a hash is watched again.
	if ids, err := m.txStore().WalletTxIDs(ctx, core.TxSubmitted); err == nil {
		for _, id := range ids {
			t, err := m.Tx(ctx, id)
			if err != nil {
				continue
			}
			if t.TxHash == "" {
				_ = m.txStore().SetWalletTxMined(ctx, id, core.TxFailed, 0, "服务器在发送前中断，没有发出")
				continue
			}
			go m.watch(ctx, t)
		}
	}
	go m.sendLoop(ctx)
	go m.scanLoop(ctx)
}

func (m *Manager) kick() {
	select {
	case m.wake <- struct{}{}:
	default:
	}
}

func (m *Manager) sendLoop(ctx context.Context) {
	t := time.NewTicker(30 * time.Second)
	defer t.Stop()
	for {
		ids, err := m.txStore().WalletTxIDs(ctx, core.TxApproved)
		if err != nil && ctx.Err() == nil {
			m.log.Warn("list approved transfers", "err", err)
		}
		for _, id := range ids {
			m.send(ctx, id)
		}
		select {
		case <-ctx.Done():
			return
		case <-m.wake:
		case <-t.C:
		}
	}
}

func (m *Manager) fail(ctx context.Context, id, from, note string) {
	if ok, err := m.txStore().SetWalletTxStatus(ctx, id, from, core.TxFailed, note, ""); err != nil || !ok {
		m.log.Warn("mark transfer failed", "tx", id, "err", err)
	}
	m.log.Warn("wallet transfer failed", "tx", id, "note", note)
}

// send signs and broadcasts one approved transfer.
func (m *Manager) send(ctx context.Context, id string) {
	t, err := m.Tx(ctx, id)
	if err != nil || t.Status != core.TxApproved {
		return
	}
	w, err := m.Get(ctx, t.WalletID)
	if err != nil {
		m.fail(ctx, id, core.TxApproved, "钱包不存在")
		return
	}
	if w.Status != core.WalletActive {
		m.fail(ctx, id, core.TxApproved, "钱包已冻结")
		return
	}
	if !m.Rules().AllowOutgoing {
		m.fail(ctx, id, core.TxApproved, "金库已关闭转出")
		return
	}
	c, ok := m.chain(t.Chain)
	if !ok || !c.Enabled {
		m.fail(ctx, id, core.TxApproved, "链没有启用")
		return
	}
	a, native, err := asset(c, t.Asset)
	if err != nil {
		m.fail(ctx, id, core.TxApproved, err.Error())
		return
	}
	key, err := m.key(ctx, w)
	if err != nil {
		m.fail(ctx, id, core.TxApproved, "无法解开钱包私钥")
		return
	}
	amount, _ := new(big.Int).SetString(t.Raw, 10)
	signed, err := m.build(ctx, c, a, native, key, common.HexToAddress(t.Counterparty), amount)
	if err != nil {
		m.fail(ctx, id, core.TxApproved, err.Error())
		return
	}
	// Record the hash before broadcasting, so a crash cannot send twice.
	if ok, err := m.txStore().SetWalletTxStatus(ctx, id, core.TxApproved, core.TxSubmitted, "", ""); err != nil || !ok {
		return
	}
	if err := m.txStore().SetWalletTxSubmitted(ctx, id, signed.Hash().Hex()); err != nil {
		m.log.Error("save transfer hash", "tx", id, "err", err)
		_ = m.txStore().SetWalletTxMined(ctx, id, core.TxFailed, 0, "保存交易哈希失败，没有发出")
		return
	}
	cl, err := m.client(ctx, c)
	if err == nil {
		sctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		err = cl.SendTransaction(sctx, signed)
		cancel()
	}
	if err != nil {
		_ = m.txStore().SetWalletTxMined(ctx, id, core.TxFailed, 0, "发送失败："+shortErr(err))
		m.log.Warn("wallet transfer send failed", "tx", id, "err", err)
		return
	}
	m.log.Info("wallet transfer sent", "tx", id, "hash", signed.Hash().Hex())
	t.TxHash, t.Status = signed.Hash().Hex(), core.TxSubmitted
	go m.watch(ctx, t)
}

// build makes and signs an EIP-1559 transaction, checking the wallet can pay the fee.
func (m *Manager) build(ctx context.Context, c core.Chain, a core.ChainAsset, native bool, key *ecdsa.PrivateKey, to common.Address, amount *big.Int) (*types.Transaction, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cl, err := m.client(ctx, c)
	if err != nil {
		return nil, err
	}
	pk := key
	from := crypto.PubkeyToAddress(pk.PublicKey)
	msg := ethereum.CallMsg{From: from}
	if native {
		msg.To, msg.Value = &to, amount
	} else {
		contract := common.HexToAddress(a.Contract)
		msg.To = &contract
		msg.Data = append(append(append([]byte{}, transferSel...), common.LeftPadBytes(to.Bytes(), 32)...), common.LeftPadBytes(amount.Bytes(), 32)...)
		bal, err := tokenBalance(ctx, cl, contract, from)
		if err != nil {
			return nil, fmt.Errorf("读取 %s 余额失败：%s", a.Symbol, shortErr(err))
		}
		if bal.Cmp(amount) < 0 {
			return nil, fmt.Errorf("%s 不够：余额 %s", a.Symbol, FormatUnits(bal, a.Decimals))
		}
	}
	nonce, err := cl.PendingNonceAt(ctx, from)
	if err != nil {
		return nil, fmt.Errorf("读取 nonce 失败：%s", shortErr(err))
	}
	tip, err := cl.SuggestGasTipCap(ctx)
	if err != nil {
		return nil, fmt.Errorf("读取手续费失败：%s", shortErr(err))
	}
	head, err := cl.HeaderByNumber(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("读取区块失败：%s", shortErr(err))
	}
	base := head.BaseFee
	if base == nil {
		base = big.NewInt(0)
	}
	feeCap := new(big.Int).Add(new(big.Int).Mul(base, big.NewInt(2)), tip)
	gas, err := cl.EstimateGas(ctx, msg)
	if err != nil {
		return nil, fmt.Errorf("预估手续费失败（交易可能会失败）：%s", shortErr(err))
	}
	gas = gas * 12 / 10
	need := new(big.Int).Mul(new(big.Int).SetUint64(gas), feeCap)
	if native {
		need.Add(need, amount)
	}
	have, err := cl.BalanceAt(ctx, from, nil)
	if err != nil {
		return nil, fmt.Errorf("读取余额失败：%s", shortErr(err))
	}
	if have.Cmp(need) < 0 {
		return nil, fmt.Errorf("%s 不够付手续费：需要约 %s，现有 %s", c.NativeSymbol, FormatUnits(need, 18), FormatUnits(have, 18))
	}
	tx := types.NewTx(&types.DynamicFeeTx{ChainID: big.NewInt(c.ChainID), Nonce: nonce, GasTipCap: tip, GasFeeCap: feeCap, Gas: gas,
		To: msg.To, Value: msg.Value, Data: msg.Data})
	return types.SignTx(tx, types.LatestSignerForChainID(big.NewInt(c.ChainID)), pk)
}

// watch waits for a sent transfer to be mined.
func (m *Manager) watch(ctx context.Context, t core.WalletTx) {
	c, ok := m.chain(t.Chain)
	if !ok {
		return
	}
	hash := common.HexToHash(t.TxHash)
	deadline := time.Now().Add(2 * time.Hour)
	tick := time.NewTicker(m.pollEvery)
	defer tick.Stop()
	for time.Now().Before(deadline) {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		cl, err := m.client(ctx, c)
		if err != nil {
			continue
		}
		rctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		r, err := cl.TransactionReceipt(rctx, hash)
		cancel()
		if err != nil {
			continue // not mined yet (or the node is unreachable)
		}
		status, note := core.TxConfirmed, ""
		if r.Status != types.ReceiptStatusSuccessful {
			status, note = core.TxFailed, "链上执行失败（交易被回滚），手续费已扣"
		}
		if err := m.txStore().SetWalletTxMined(ctx, t.ID, status, r.BlockNumber.Int64(), note); err != nil {
			m.log.Warn("save transfer receipt", "tx", t.ID, "err", err)
		}
		if status == core.TxConfirmed {
			_ = m.txStore().AddKnownAddress(ctx, t.ProjectID, t.Counterparty, "", "")
		}
		m.forget(t.WalletID)
		m.log.Info("wallet transfer mined", "tx", t.ID, "status", status, "block", r.BlockNumber)
		return
	}
	_ = m.txStore().SetWalletTxMined(ctx, t.ID, core.TxSubmitted, 0, "两小时内没有被打包，请在区块浏览器里查这笔交易")
}

func (m *Manager) forget(walletID string) {
	m.mu.Lock()
	delete(m.cache, walletID)
	m.mu.Unlock()
}

// scanLoop records incoming token transfers and expires old requests.
func (m *Manager) scanLoop(ctx context.Context) {
	for {
		m.scanOnce(ctx)
		if n, err := m.txStore().ExpireWalletTxs(ctx, time.Now().Add(-time.Duration(m.Rules().ApprovalTTLHours)*time.Hour)); err == nil && n > 0 {
			m.log.Info("wallet transfer requests expired", "count", n)
		}
		every := time.Duration(m.Rules().ScanSeconds) * time.Second
		select {
		case <-ctx.Done():
			return
		case <-time.After(every):
		}
	}
}

const (
	scanWindow = 1000 // blocks per eth_getLogs call
	// scanLag keeps the scan a few blocks behind the head: load-balanced
	// public nodes are not all equally up to date, and the newest blocks
	// may still be replaced.
	scanLag       = 3
	scanMaxBehind = 20000 // further behind than this, skip ahead
)

// scanOnce looks for ERC-20 transfers into any vault wallet since the last scan.
func (m *Manager) scanOnce(ctx context.Context) {
	ws, err := m.st.ListWallets(ctx, "", "")
	if err != nil || len(ws) == 0 {
		return
	}
	byAddr := map[common.Address]core.Wallet{}
	var topics []common.Hash
	for _, w := range ws {
		a := common.HexToAddress(w.Address)
		byAddr[a] = w
		topics = append(topics, common.BytesToHash(common.LeftPadBytes(a.Bytes(), 32)))
	}
	for _, c := range m.Chains() {
		if !c.Enabled || len(c.Assets) == 0 {
			continue
		}
		if err := m.scanChain(ctx, c, byAddr, topics); err != nil && ctx.Err() == nil {
			m.log.Warn("vault scan", "chain", c.ID, "err", err)
		}
	}
}

func (m *Manager) scanChain(ctx context.Context, c core.Chain, byAddr map[common.Address]core.Wallet, topics []common.Hash) error {
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	cl, err := m.client(ctx, c)
	if err != nil {
		return err
	}
	head, err := cl.BlockNumber(ctx)
	if err != nil {
		return err
	}
	if head <= scanLag {
		return nil
	}
	head -= scanLag
	ts := m.txStore()
	last, ok, err := ts.ScanBlock(ctx, c.ID)
	if err != nil {
		return err
	}
	if !ok || int64(head)-last > scanMaxBehind {
		// Start (or restart after a long gap) from the current block.
		return ts.SetScanBlock(ctx, c.ID, int64(head))
	}
	tokens := map[common.Address]core.ChainAsset{}
	var contracts []common.Address
	for _, a := range c.Assets {
		ca := common.HexToAddress(a.Contract)
		tokens[ca] = a
		contracts = append(contracts, ca)
	}
	for from := last + 1; from <= int64(head); from += scanWindow {
		to := min(from+scanWindow-1, int64(head))
		logs, err := cl.FilterLogs(ctx, ethereum.FilterQuery{FromBlock: big.NewInt(from), ToBlock: big.NewInt(to), Addresses: contracts,
			Topics: [][]common.Hash{{transferTopic}, nil, topics}})
		if err != nil && refusesOldBlocks(err) {
			// Public nodes serve only recent blocks. Rather than asking for the
			// same old range forever, carry on from now: transfers in the gap
			// are missing from the history, the balances are still right.
			m.log.Warn("vault scan: node refuses old blocks, skipping ahead", "chain", c.ID, "from", from, "head", head, "err", err)
			return ts.SetScanBlock(ctx, c.ID, int64(head))
		}
		if err != nil {
			return err
		}
		for _, l := range logs {
			if l.Removed || len(l.Topics) < 3 || len(l.Data) < 32 {
				continue
			}
			w, ok := byAddr[common.BytesToAddress(l.Topics[2].Bytes())]
			a, isToken := tokens[l.Address]
			if !ok || !isToken {
				continue
			}
			amount := new(big.Int).SetBytes(l.Data[:32])
			var usd *float64
			if a.Stable {
				v, _ := new(big.Float).Quo(new(big.Float).SetInt(amount), new(big.Float).SetInt(pow10(a.Decimals))).Float64()
				usd = &v
			}
			isNew, err := ts.RecordIncomingTx(ctx, store.IncomingTx{WalletID: w.ID, Chain: c.ID, Asset: a.Symbol, Amount: amount.String(), USD: usd,
				Counterparty: common.BytesToAddress(l.Topics[1].Bytes()).Hex(), TxHash: l.TxHash.Hex(), Block: int64(l.BlockNumber), LogIndex: int32(l.Index)})
			if err != nil {
				return err
			}
			if isNew {
				m.forget(w.ID)
				m.log.Info("wallet received", "wallet", w.ID, "chain", c.ID, "asset", a.Symbol, "amount", FormatUnits(amount, a.Decimals))
			}
		}
		if err := ts.SetScanBlock(ctx, c.ID, to); err != nil {
			return err
		}
	}
	return nil
}

// refusesOldBlocks tells a node's "that range is too old for me" apart
// from passing trouble.
func refusesOldBlocks(err error) bool {
	e := strings.ToLower(err.Error())
	for _, k := range []string{"archive", "pruned", "missing trie node", "403"} {
		if strings.Contains(e, k) {
			return true
		}
	}
	return false
}
