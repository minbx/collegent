package api

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/minbx/collegent/internal/auth"
	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/vault"
)

func (s *Server) vaultErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, vault.ErrInvalid):
		writeErr(w, http.StatusBadRequest, strings.TrimPrefix(err.Error(), vault.ErrInvalid.Error()+": "))
	case errors.Is(err, vault.ErrNotFound):
		writeErr(w, http.StatusNotFound, "Wallet not found")
	default:
		s.internal(w, err)
	}
}

func (s *Server) getVaultSettings(w http.ResponseWriter, _ *http.Request, _ auth.User) {
	writeJSON(w, http.StatusOK, VaultSettings{Chains: s.Vault.Chains(), Rules: s.Vault.Rules(), Presets: vault.Presets()})
}

func (s *Server) putVaultChains(w http.ResponseWriter, r *http.Request, _ auth.User) {
	var in []core.Chain
	if !decodeBody(w, r, &in) {
		return
	}
	out, err := s.Vault.SaveChains(r.Context(), in)
	if err != nil {
		s.vaultErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) putVaultRules(w http.ResponseWriter, r *http.Request, _ auth.User) {
	var in core.VaultRules
	if !decodeBody(w, r, &in) {
		return
	}
	out, err := s.Vault.SaveRules(r.Context(), in)
	if err != nil {
		s.vaultErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// testVaultChain checks a (possibly unsaved) chain's RPC.
func (s *Server) testVaultChain(w http.ResponseWriter, r *http.Request, _ auth.User) {
	var in core.Chain
	if !decodeBody(w, r, &in) {
		return
	}
	cs, err := vault.ValidateChains([]core.Chain{in})
	if err != nil {
		s.vaultErr(w, err)
		return
	}
	block, err := s.Vault.TestChain(r.Context(), cs[0])
	if err != nil {
		writeJSON(w, http.StatusOK, ChainTestResult{Error: err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, ChainTestResult{OK: true, Block: block})
}

func (s *Server) listWallets(w http.ResponseWriter, r *http.Request, _ auth.User) {
	project, ok := s.projectFilter(w, r)
	if !ok {
		return
	}
	ws, err := s.Vault.List(r.Context(), project, "")
	if err != nil {
		s.internal(w, err)
		return
	}
	writeJSON(w, http.StatusOK, ws)
}

func (s *Server) createWallet(w http.ResponseWriter, r *http.Request, u auth.User) {
	var in CreateWalletRequest
	if !decodeBody(w, r, &in) {
		return
	}
	project, ok := s.projectFor(w, r, in.ProjectID)
	if !ok {
		return
	}
	wl, err := s.Vault.Create(r.Context(), vault.CreateRequest{ProjectID: project, Name: in.Name, TeamID: in.TeamID, PrivateKey: in.PrivateKey, CreatedBy: u.ID})
	if err != nil {
		s.vaultErr(w, err)
		return
	}
	s.Log.Info("wallet created", "wallet", wl.ID, "address", wl.Address, "source", wl.Source, "by", u.Username)
	writeJSON(w, http.StatusCreated, wl)
}

func (s *Server) getWallet(w http.ResponseWriter, r *http.Request, _ auth.User) {
	wl, err := s.Vault.Get(r.Context(), r.PathValue("id"))
	if err != nil {
		s.vaultErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, wl)
}

func (s *Server) updateWallet(w http.ResponseWriter, r *http.Request, u auth.User) {
	var in core.Wallet
	if !decodeBody(w, r, &in) {
		return
	}
	in.ID = r.PathValue("id")
	wl, err := s.Vault.Update(r.Context(), in)
	if err != nil {
		s.vaultErr(w, err)
		return
	}
	s.Log.Info("wallet updated", "wallet", wl.ID, "status", wl.Status, "team", wl.TeamID, "by", u.Username)
	writeJSON(w, http.StatusOK, wl)
}

func (s *Server) walletBalances(w http.ResponseWriter, r *http.Request, _ auth.User) {
	wl, err := s.Vault.Get(r.Context(), r.PathValue("id"))
	if err != nil {
		s.vaultErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, s.Vault.Balances(r.Context(), wl, r.URL.Query().Get("fresh") == "1"))
}

// exportWalletKey hands the private key to an admin who re-enters their password.
func (s *Server) exportWalletKey(w http.ResponseWriter, r *http.Request, u auth.User) {
	var in ExportKeyRequest
	if !decodeBody(w, r, &in) {
		return
	}
	rec, err := s.Store.GetUserByUsername(r.Context(), u.Username)
	if err != nil {
		s.internal(w, err)
		return
	}
	if !auth.CheckPassword(rec.PasswordHash, in.Password) {
		writeErr(w, http.StatusForbidden, "Wrong password")
		return
	}
	key, err := s.Vault.ExportKey(r.Context(), r.PathValue("id"))
	if err != nil {
		s.vaultErr(w, err)
		return
	}
	s.Log.Warn("wallet key exported", "wallet", r.PathValue("id"), "by", u.Username)
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, ExportKeyResult{PrivateKey: key})
}

func (s *Server) listWalletTxs(w http.ResponseWriter, r *http.Request, _ auth.User) {
	project, ok := s.projectFilter(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	txs, err := s.Vault.Txs(r.Context(), project, q.Get("wallet"), q.Get("status"), limit)
	if err != nil {
		s.internal(w, err)
		return
	}
	writeJSON(w, http.StatusOK, txs)
}

func (s *Server) vaultPending(w http.ResponseWriter, r *http.Request, _ auth.User) {
	n, err := s.Vault.PendingCount(r.Context())
	if err != nil {
		s.internal(w, err)
		return
	}
	writeJSON(w, http.StatusOK, VaultPending{Count: int(n)})
}

// walletTransfer: an admin sends money from the web UI (their own approval).
func (s *Server) walletTransfer(w http.ResponseWriter, r *http.Request, u auth.User) {
	var in WalletTransferRequest
	if !decodeBody(w, r, &in) {
		return
	}
	t, err := s.Vault.Transfer(r.Context(), vault.TransferRequest{WalletID: r.PathValue("id"), Chain: in.Chain, Asset: in.Asset, Amount: in.Amount,
		To: in.To, Reason: in.Reason, RequestedBy: "user:" + u.ID, ByPerson: u.Username})
	if err != nil {
		s.vaultErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, t)
}

func (s *Server) decideWalletTx(approve bool) func(http.ResponseWriter, *http.Request, auth.User) {
	return func(w http.ResponseWriter, r *http.Request, u auth.User) {
		var in TxDecision
		if !decodeBody(w, r, &in) {
			return
		}
		var t core.WalletTx
		var err error
		if approve {
			t, err = s.Vault.Approve(r.Context(), r.PathValue("id"), u.Username, in.Note)
		} else {
			t, err = s.Vault.Reject(r.Context(), r.PathValue("id"), u.Username, in.Note)
		}
		if err != nil {
			s.vaultErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, t)
	}
}
