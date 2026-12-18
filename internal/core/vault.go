package core

import "time"

// Chain is an EVM network the vault works with (admin-editable).
type Chain struct {
	ID           string       `json:"id"` // e.g. base
	Name         string       `json:"name"`
	ChainID      int64        `json:"chain_id"`
	RPCURL       string       `json:"rpc_url"`
	ExplorerURL  string       `json:"explorer_url"` // e.g. https://basescan.org
	NativeSymbol string       `json:"native_symbol"`
	Testnet      bool         `json:"testnet"`
	Enabled      bool         `json:"enabled"`
	Assets       []ChainAsset `json:"assets"` // tokens besides the native coin
}

// ChainAsset is an ERC-20 token on a chain.
type ChainAsset struct {
	Symbol   string `json:"symbol"`
	Contract string `json:"contract"`
	Decimals int    `json:"decimals"`
	// Stable: worth one US dollar (USDC, USDT), so amounts convert to USD.
	Stable bool `json:"stable"`
}

// VaultRules decide which transfers go ahead and which wait for a person.
type VaultRules struct {
	AllowOutgoing     bool    `json:"allow_outgoing"`
	DefaultLimitTxUSD float64 `json:"default_limit_tx_usd"`
	DefaultLimitDay   float64 `json:"default_limit_day_usd"`
	ApprovalTTLHours  int     `json:"approval_ttl_hours"`
	ScanSeconds       int     `json:"scan_seconds"` // how often incoming transfers are looked for
}

// Wallet is an EVM wallet the platform holds; the key never leaves the server.
type Wallet struct {
	ID          string    `json:"id"`
	ProjectID   string    `json:"project_id"`
	Name        string    `json:"name"`
	Address     string    `json:"address"`
	Source      string    `json:"source"` // created | imported
	TeamID      string    `json:"team_id"`
	TeamName    string    `json:"team_name"`
	Status      string    `json:"status"` // active | frozen
	LimitTxUSD  float64   `json:"limit_tx_usd"`
	LimitDayUSD float64   `json:"limit_day_usd"`
	CreatedBy   string    `json:"created_by"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

const (
	WalletActive  = "active"
	WalletFrozen  = "frozen"
	WalletCreated = "created"
	WalletImport  = "imported"
)

// Balance is one asset's balance of a wallet on one chain.
type Balance struct {
	Chain   string   `json:"chain"`
	Asset   string   `json:"asset"`
	Amount  string   `json:"amount"` // human units, e.g. "12.5"
	Raw     string   `json:"raw"`    // smallest unit
	USD     *float64 `json:"usd,omitempty"`
	Testnet bool     `json:"testnet"`
	Error   string   `json:"error,omitempty"`
}

// WalletTx is money moving in or out of a wallet, or a request to move it.
type WalletTx struct {
	ID            string    `json:"id"`
	WalletID      string    `json:"wallet_id"`
	WalletName    string    `json:"wallet_name"`
	WalletAddress string    `json:"wallet_address"`
	ProjectID     string    `json:"project_id"`
	TeamName      string    `json:"team_name"`
	Chain         string    `json:"chain"`
	Asset         string    `json:"asset"`
	Direction     string    `json:"direction"`     // in | out
	Amount        string    `json:"amount"`        // human units
	Raw           string    `json:"raw"`           // smallest unit
	USD           *float64  `json:"usd,omitempty"` // nominal for testnet coins
	Testnet       bool      `json:"testnet"`
	Counterparty  string    `json:"counterparty"`
	TxHash        string    `json:"tx_hash"`
	Block         *int64    `json:"block,omitempty"`
	Status        string    `json:"status"`
	RequestedBy   string    `json:"requested_by"` // run:<id>/<agent> | conversation:<id> | user:<id> | chain
	Reason        string    `json:"reason"`
	Note          string    `json:"note"`
	DecidedBy     string    `json:"decided_by"`
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`
}

const (
	TxPending   = "pending_approval"
	TxApproved  = "approved"
	TxSubmitted = "submitted"
	TxConfirmed = "confirmed"
	TxFailed    = "failed"
	TxRejected  = "rejected"
	TxExpired   = "expired"
	TxIn        = "in"
	TxOut       = "out"
)
