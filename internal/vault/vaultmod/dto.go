package vaultmod

import "github.com/minbx/collegent/internal/core"

// The 金库 pages' request and response bodies (web/src/gen/vault.ts).

type VaultSettings struct {
	Chains  []core.Chain    `json:"chains"`
	Rules   core.VaultRules `json:"rules"`
	Presets []core.Chain    `json:"presets"` // built-in chains, to restore one
}

type ChainTestResult struct {
	OK    bool   `json:"ok"`
	Block uint64 `json:"block"`
	Error string `json:"error,omitempty"`
}

// CreateWalletRequest makes a wallet, or imports one when PrivateKey is set.
type CreateWalletRequest struct {
	ProjectID  string `json:"project_id"`
	Name       string `json:"name"`
	TeamID     string `json:"team_id,omitempty"`
	PrivateKey string `json:"private_key,omitempty"`
}

type ExportKeyRequest struct {
	Password string `json:"password"`
}

type ExportKeyResult struct {
	PrivateKey string `json:"private_key"`
}

// WalletTransferRequest: an admin sends money from a wallet in the web UI.
type WalletTransferRequest struct {
	Chain  string `json:"chain"`
	Asset  string `json:"asset"`
	Amount string `json:"amount"` // whole units, e.g. "2.5"
	To     string `json:"to"`
	Reason string `json:"reason"`
}

type TxDecision struct {
	Note string `json:"note"`
}

type VaultPending struct {
	Count int `json:"count"`
}
