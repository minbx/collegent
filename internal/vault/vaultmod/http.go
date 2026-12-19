package vaultmod

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/minbx/collegent/internal/auth"
	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/module"
	"github.com/minbx/collegent/internal/vault"
)

// Routes serves the 金库 pages: settings (chains, rules) and wallets,
// transactions and approvals. All are for admins.
func (m *Module) Routes(mux *http.ServeMux, h module.HTTP) {
	m.h = h
	mux.HandleFunc("GET /api/settings/vault", h.Admin(m.getVaultSettings))
	mux.HandleFunc("PUT /api/settings/vault/chains", h.Admin(m.putVaultChains))
	mux.HandleFunc("PUT /api/settings/vault/rules", h.Admin(m.putVaultRules))
	mux.HandleFunc("POST /api/settings/vault/test-chain", h.Admin(m.testVaultChain))
	mux.HandleFunc("GET /api/vault/wallets", h.Admin(m.listWallets))
	mux.HandleFunc("POST /api/vault/wallets", h.Admin(m.createWallet))
	mux.HandleFunc("GET /api/vault/wallets/{id}", h.Admin(m.getWallet))
	mux.HandleFunc("PUT /api/vault/wallets/{id}", h.Admin(m.updateWallet))
	mux.HandleFunc("GET /api/vault/wallets/{id}/balances", h.Admin(m.walletBalances))
	mux.HandleFunc("POST /api/vault/wallets/{id}/export", h.Admin(m.exportWalletKey))
	mux.HandleFunc("POST /api/vault/wallets/{id}/transfer", h.Admin(m.walletTransfer))
	mux.HandleFunc("GET /api/vault/txs", h.Admin(m.listWalletTxs))
	mux.HandleFunc("GET /api/vault/pending", h.Admin(m.vaultPending))
	mux.HandleFunc("POST /api/vault/txs/{id}/approve", h.Admin(m.decideWalletTx(true)))
	mux.HandleFunc("POST /api/vault/txs/{id}/reject", h.Admin(m.decideWalletTx(false)))
}

func (m *Module) vaultErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, vault.ErrInvalid):
		module.WriteErr(w, http.StatusBadRequest, strings.TrimPrefix(err.Error(), vault.ErrInvalid.Error()+": "))
	case errors.Is(err, vault.ErrNotFound):
		module.WriteErr(w, http.StatusNotFound, "Wallet not found")
	default:
		m.h.Internal(w, err)
	}
}

func (m *Module) getVaultSettings(w http.ResponseWriter, _ *http.Request, _ auth.User) {
	module.WriteJSON(w, http.StatusOK, VaultSettings{Chains: m.svc.Chains(), Rules: m.svc.Rules(), Presets: vault.Presets()})
}

func (m *Module) putVaultChains(w http.ResponseWriter, r *http.Request, _ auth.User) {
	var in []core.Chain
	if !module.DecodeBody(w, r, &in) {
		return
	}
	out, err := m.svc.SaveChains(r.Context(), in)
	if err != nil {
		m.vaultErr(w, err)
		return
	}
	module.WriteJSON(w, http.StatusOK, out)
}

func (m *Module) putVaultRules(w http.ResponseWriter, r *http.Request, _ auth.User) {
	var in core.VaultRules
	if !module.DecodeBody(w, r, &in) {
		return
	}
	out, err := m.svc.SaveRules(r.Context(), in)
	if err != nil {
		m.vaultErr(w, err)
		return
	}
	module.WriteJSON(w, http.StatusOK, out)
}

// testVaultChain checks a (possibly unsaved) chain's RPC.
func (m *Module) testVaultChain(w http.ResponseWriter, r *http.Request, _ auth.User) {
	var in core.Chain
	if !module.DecodeBody(w, r, &in) {
		return
	}
	cs, err := vault.ValidateChains([]core.Chain{in})
	if err != nil {
		m.vaultErr(w, err)
		return
	}
	block, err := m.svc.TestChain(r.Context(), cs[0])
	if err != nil {
		module.WriteJSON(w, http.StatusOK, ChainTestResult{Error: err.Error()})
		return
	}
	module.WriteJSON(w, http.StatusOK, ChainTestResult{OK: true, Block: block})
}

func (m *Module) listWallets(w http.ResponseWriter, r *http.Request, _ auth.User) {
	project, ok := m.h.ProjectFilter(w, r)
	if !ok {
		return
	}
	ws, err := m.svc.List(r.Context(), project, "")
	if err != nil {
		m.h.Internal(w, err)
		return
	}
	module.WriteJSON(w, http.StatusOK, ws)
}

func (m *Module) createWallet(w http.ResponseWriter, r *http.Request, u auth.User) {
	var in CreateWalletRequest
	if !module.DecodeBody(w, r, &in) {
		return
	}
	project, ok := m.h.ProjectFor(w, r, in.ProjectID)
	if !ok {
		return
	}
	wl, err := m.svc.Create(r.Context(), vault.CreateRequest{ProjectID: project, Name: in.Name, TeamID: in.TeamID, PrivateKey: in.PrivateKey, CreatedBy: u.ID})
	if err != nil {
		m.vaultErr(w, err)
		return
	}
	m.log.Info("wallet created", "wallet", wl.ID, "address", wl.Address, "source", wl.Source, "by", u.Username)
	module.WriteJSON(w, http.StatusCreated, wl)
}

func (m *Module) getWallet(w http.ResponseWriter, r *http.Request, _ auth.User) {
	wl, err := m.svc.Get(r.Context(), r.PathValue("id"))
	if err != nil {
		m.vaultErr(w, err)
		return
	}
	module.WriteJSON(w, http.StatusOK, wl)
}

func (m *Module) updateWallet(w http.ResponseWriter, r *http.Request, u auth.User) {
	var in core.Wallet
	if !module.DecodeBody(w, r, &in) {
		return
	}
	in.ID = r.PathValue("id")
	wl, err := m.svc.Update(r.Context(), in)
	if err != nil {
		m.vaultErr(w, err)
		return
	}
	m.log.Info("wallet updated", "wallet", wl.ID, "status", wl.Status, "team", wl.TeamID, "by", u.Username)
	module.WriteJSON(w, http.StatusOK, wl)
}

func (m *Module) walletBalances(w http.ResponseWriter, r *http.Request, _ auth.User) {
	wl, err := m.svc.Get(r.Context(), r.PathValue("id"))
	if err != nil {
		m.vaultErr(w, err)
		return
	}
	module.WriteJSON(w, http.StatusOK, m.svc.Balances(r.Context(), wl, r.URL.Query().Get("fresh") == "1"))
}

// exportWalletKey hands the private key to an admin who re-enters their password.
func (m *Module) exportWalletKey(w http.ResponseWriter, r *http.Request, u auth.User) {
	var in ExportKeyRequest
	if !module.DecodeBody(w, r, &in) {
		return
	}
	ok, err := m.h.ConfirmPassword(r.Context(), u, in.Password)
	if err != nil {
		m.h.Internal(w, err)
		return
	}
	if !ok {
		module.WriteErr(w, http.StatusForbidden, "Wrong password")
		return
	}
	key, err := m.svc.ExportKey(r.Context(), r.PathValue("id"))
	if err != nil {
		m.vaultErr(w, err)
		return
	}
	m.log.Warn("wallet key exported", "wallet", r.PathValue("id"), "by", u.Username)
	w.Header().Set("Cache-Control", "no-store")
	module.WriteJSON(w, http.StatusOK, ExportKeyResult{PrivateKey: key})
}

func (m *Module) listWalletTxs(w http.ResponseWriter, r *http.Request, _ auth.User) {
	project, ok := m.h.ProjectFilter(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	txs, err := m.svc.Txs(r.Context(), project, q.Get("wallet"), q.Get("status"), limit)
	if err != nil {
		m.h.Internal(w, err)
		return
	}
	module.WriteJSON(w, http.StatusOK, txs)
}

func (m *Module) vaultPending(w http.ResponseWriter, r *http.Request, _ auth.User) {
	n, err := m.svc.PendingCount(r.Context())
	if err != nil {
		m.h.Internal(w, err)
		return
	}
	module.WriteJSON(w, http.StatusOK, VaultPending{Count: int(n)})
}

// walletTransfer: an admin sends money from the web UI (their own approval).
func (m *Module) walletTransfer(w http.ResponseWriter, r *http.Request, u auth.User) {
	var in WalletTransferRequest
	if !module.DecodeBody(w, r, &in) {
		return
	}
	t, err := m.svc.Transfer(r.Context(), vault.TransferRequest{WalletID: r.PathValue("id"), Chain: in.Chain, Asset: in.Asset, Amount: in.Amount,
		To: in.To, Reason: in.Reason, RequestedBy: "user:" + u.ID, ByPerson: u.Username})
	if err != nil {
		m.vaultErr(w, err)
		return
	}
	module.WriteJSON(w, http.StatusOK, t)
}

func (m *Module) decideWalletTx(approve bool) func(http.ResponseWriter, *http.Request, auth.User) {
	return func(w http.ResponseWriter, r *http.Request, u auth.User) {
		var in TxDecision
		if !module.DecodeBody(w, r, &in) {
			return
		}
		var t core.WalletTx
		var err error
		if approve {
			t, err = m.svc.Approve(r.Context(), r.PathValue("id"), u.Username, in.Note)
		} else {
			t, err = m.svc.Reject(r.Context(), r.PathValue("id"), u.Username, in.Note)
		}
		if err != nil {
			m.vaultErr(w, err)
			return
		}
		module.WriteJSON(w, http.StatusOK, t)
	}
}
