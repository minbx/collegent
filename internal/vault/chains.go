package vault

import (
	"fmt"
	"net/url"
	"regexp"
	"strings"

	"github.com/ethereum/go-ethereum/common"

	"github.com/minbx/collegent/internal/core"
)

// Presets are the chains a new installation starts with. Every token
// contract was checked on chain (symbol and decimals) on 2026-11-12. Only
// tokens issued by Circle (USDC) or Tether (USDT, USD₮0) are listed;
// bridged look-alikes are not.
func Presets() []core.Chain {
	usdc := func(c string) core.ChainAsset {
		return core.ChainAsset{Symbol: "USDC", Contract: c, Decimals: 6, Stable: true}
	}
	usdt := func(c string) core.ChainAsset {
		return core.ChainAsset{Symbol: "USDT", Contract: c, Decimals: 6, Stable: true}
	}
	return []core.Chain{
		{ID: "base", Name: "Base", ChainID: 8453, RPCURL: "https://base-rpc.publicnode.com", ExplorerURL: "https://basescan.org",
			NativeSymbol: "ETH", Enabled: true, Assets: []core.ChainAsset{usdc("0x833589fCD6eDb6E08f4c7C32D4f71b54bdA02913")}},
		{ID: "ethereum", Name: "Ethereum", ChainID: 1, RPCURL: "https://ethereum-rpc.publicnode.com", ExplorerURL: "https://etherscan.io",
			NativeSymbol: "ETH", Enabled: true, Assets: []core.ChainAsset{
				usdc("0xA0b86991c6218b36c1d19D4a2e9Eb0cE3606eB48"), usdt("0xdAC17F958D2ee523a2206206994597C13D831ec7")}},
		{ID: "arbitrum", Name: "Arbitrum One", ChainID: 42161, RPCURL: "https://arb1.arbitrum.io/rpc", ExplorerURL: "https://arbiscan.io",
			NativeSymbol: "ETH", Enabled: true, Assets: []core.ChainAsset{
				usdc("0xaf88d065e77c8cC2239327C5EDb3A432268e5831"), usdt("0xFd086bC7CD5C481DCC9C85ebE478A1C0b69FCbb9")}},
		{ID: "polygon", Name: "Polygon", ChainID: 137, RPCURL: "https://polygon-bor-rpc.publicnode.com", ExplorerURL: "https://polygonscan.com",
			NativeSymbol: "POL", Enabled: true, Assets: []core.ChainAsset{
				usdc("0x3c499c542cEF5E3811e1192ce70d8cC03d5c3359"), usdt("0xc2132D05D31c914a87C6611C10748AEb04B58e8F")}},
		{ID: "base-sepolia", Name: "Base Sepolia（测试网）", ChainID: 84532, RPCURL: "https://base-sepolia-rpc.publicnode.com",
			ExplorerURL: "https://sepolia.basescan.org", NativeSymbol: "ETH", Testnet: true, Enabled: true,
			Assets: []core.ChainAsset{usdc("0x036CbD53842c5426634e7929541eC2318f3dCF7e")}},
	}
}

// DefaultRules are the rules until an admin changes them.
func DefaultRules() core.VaultRules {
	return core.VaultRules{AllowOutgoing: true, DefaultLimitTxUSD: 5, DefaultLimitDay: 20, ApprovalTTLHours: 24, ScanSeconds: 60}
}

var chainIDRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)

func httpURL(s string) bool {
	u, err := url.Parse(s)
	return err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Host != ""
}

// ValidateChains checks an edited chain list and normalises it (checksummed
// contracts, trimmed text).
func ValidateChains(in []core.Chain) ([]core.Chain, error) {
	out := make([]core.Chain, 0, len(in))
	seen := map[string]bool{}
	for _, c := range in {
		c.ID = strings.TrimSpace(c.ID)
		c.Name = strings.TrimSpace(c.Name)
		c.RPCURL = strings.TrimSpace(c.RPCURL)
		c.ExplorerURL = strings.TrimRight(strings.TrimSpace(c.ExplorerURL), "/")
		c.NativeSymbol = strings.TrimSpace(c.NativeSymbol)
		switch {
		case !chainIDRe.MatchString(c.ID):
			return nil, invalid("A chain ID may use only lowercase letters, digits and hyphens: %q", c.ID)
		case seen[c.ID]:
			return nil, invalid("Duplicate chain ID: %s", c.ID)
		case c.Name == "":
			return nil, invalid("Chain %s has no name", c.ID)
		case c.ChainID <= 0:
			return nil, invalid("The Chain ID of chain %s must be a positive integer", c.ID)
		case !httpURL(c.RPCURL):
			return nil, invalid("The RPC address of chain %s must start with http:// or https://", c.ID)
		case c.ExplorerURL != "" && !httpURL(c.ExplorerURL):
			return nil, invalid("The block explorer address of chain %s is invalid", c.ID)
		case c.NativeSymbol == "":
			return nil, invalid("Chain %s has no native coin symbol", c.ID)
		}
		seen[c.ID] = true
		syms := map[string]bool{strings.ToUpper(c.NativeSymbol): true}
		assets := make([]core.ChainAsset, 0, len(c.Assets))
		for _, a := range c.Assets {
			a.Symbol = strings.TrimSpace(a.Symbol)
			a.Contract = strings.TrimSpace(a.Contract)
			switch {
			case a.Symbol == "":
				return nil, invalid("An asset on chain %s has no symbol", c.ID)
			case syms[strings.ToUpper(a.Symbol)]:
				return nil, invalid("Duplicate asset symbol on chain %s: %s", c.ID, a.Symbol)
			case !common.IsHexAddress(a.Contract):
				return nil, invalid("The %[2]s contract address on chain %[1]s is invalid", c.ID, a.Symbol)
			case a.Decimals < 0 || a.Decimals > 36:
				return nil, invalid("The decimals of %[2]s on chain %[1]s must be between 0 and 36", c.ID, a.Symbol)
			}
			syms[strings.ToUpper(a.Symbol)] = true
			a.Contract = common.HexToAddress(a.Contract).Hex()
			assets = append(assets, a)
		}
		c.Assets = assets
		out = append(out, c)
	}
	return out, nil
}

// ValidateRules checks edited rules.
func ValidateRules(r core.VaultRules) error {
	switch {
	case r.DefaultLimitTxUSD < 0 || r.DefaultLimitDay < 0:
		return invalid("A limit cannot be negative")
	case r.ApprovalTTLHours < 1 || r.ApprovalTTLHours > 720:
		return invalid("The approval validity must be between 1 and 720 hours")
	case r.ScanSeconds < 15 || r.ScanSeconds > 3600:
		return invalid("The incoming-payment check interval must be between 15 and 3600 seconds")
	}
	return nil
}

func invalid(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(format, a...))
}
