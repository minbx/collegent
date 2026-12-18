package store

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/store/dbgen"
)

type NewWallet struct {
	ProjectID, Name, Address, Source, TeamID, CreatedBy string
	KeySealed                                           []byte
	LimitTxUSD, LimitDayUSD                             float64
}

func (s *Store) CreateWallet(ctx context.Context, n NewWallet) (core.Wallet, error) {
	id, err := s.q.CreateWallet(ctx, dbgen.CreateWalletParams{
		ProjectID: n.ProjectID, Name: n.Name, Address: n.Address, KeySealed: n.KeySealed, Source: n.Source,
		TeamID: strPtr(n.TeamID), LimitTxUsd: n.LimitTxUSD, LimitDayUsd: n.LimitDayUSD, CreatedBy: n.CreatedBy,
	})
	if isUniqueViolation(err) {
		return core.Wallet{}, ErrConflict
	}
	if err != nil {
		return core.Wallet{}, err
	}
	return s.GetWallet(ctx, id)
}

func (s *Store) GetWallet(ctx context.Context, id string) (core.Wallet, error) {
	r, err := s.q.GetWallet(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) || isInvalidInput(err) {
		return core.Wallet{}, ErrNotFound
	}
	if err != nil {
		return core.Wallet{}, err
	}
	return toWallet(dbgen.ListWalletsRow(r)), nil
}

// ListWallets lists wallets, optionally of one project and/or one team.
func (s *Store) ListWallets(ctx context.Context, projectID, teamID string) ([]core.Wallet, error) {
	rows, err := s.q.ListWallets(ctx, dbgen.ListWalletsParams{ProjectID: strPtr(projectID), TeamID: strPtr(teamID)})
	if isInvalidInput(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	out := make([]core.Wallet, 0, len(rows))
	for _, r := range rows {
		out = append(out, toWallet(r))
	}
	return out, nil
}

func (s *Store) WalletKey(ctx context.Context, id string) ([]byte, error) {
	k, err := s.q.GetWalletKey(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) || isInvalidInput(err) {
		return nil, ErrNotFound
	}
	return k, err
}

// UpdateWallet saves name, team, status and limits.
func (s *Store) UpdateWallet(ctx context.Context, w core.Wallet) error {
	return s.q.UpdateWallet(ctx, dbgen.UpdateWalletParams{ID: w.ID, Name: w.Name, TeamID: strPtr(w.TeamID), Status: w.Status,
		LimitTxUsd: w.LimitTxUSD, LimitDayUsd: w.LimitDayUSD})
}

func toWallet(r dbgen.ListWalletsRow) core.Wallet {
	w := core.Wallet{ID: r.ID, ProjectID: r.ProjectID, Name: r.Name, Address: r.Address, Source: r.Source, TeamName: r.TeamName,
		Status: r.Status, LimitTxUSD: r.LimitTxUsd, LimitDayUSD: r.LimitDayUsd, CreatedBy: r.CreatedBy, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt}
	if r.TeamID != nil {
		w.TeamID = *r.TeamID
	}
	return w
}

type NewWalletTx struct {
	WalletID, Chain, Asset, Direction, Amount, Counterparty, Status, RequestedBy, Reason, Note string
	USD                                                                                        *float64
}

func f8(v *float64) pgtype.Float8 {
	if v == nil {
		return pgtype.Float8{}
	}
	return pgtype.Float8{Float64: *v, Valid: true}
}

func (s *Store) CreateWalletTx(ctx context.Context, n NewWalletTx) (string, error) {
	return s.q.CreateWalletTx(ctx, dbgen.CreateWalletTxParams{WalletID: n.WalletID, Chain: n.Chain, Asset: n.Asset, Direction: n.Direction,
		Amount: n.Amount, Usd: f8(n.USD), Counterparty: n.Counterparty, Status: n.Status, RequestedBy: n.RequestedBy, Reason: n.Reason, Note: n.Note})
}

type IncomingTx struct {
	WalletID, Chain, Asset, Amount, Counterparty, TxHash string
	Block                                                int64
	LogIndex                                             int32
	USD                                                  *float64
}

// RecordIncomingTx stores a transfer into a wallet once; it reports whether it was new.
func (s *Store) RecordIncomingTx(ctx context.Context, n IncomingTx) (bool, error) {
	c, err := s.q.RecordIncomingTx(ctx, dbgen.RecordIncomingTxParams{WalletID: n.WalletID, Chain: n.Chain, Asset: n.Asset, Amount: n.Amount,
		Usd: f8(n.USD), Counterparty: n.Counterparty, TxHash: n.TxHash, Block: pgtype.Int8{Int64: n.Block, Valid: true},
		LogIndex: pgtype.Int4{Int32: n.LogIndex, Valid: true}})
	return c > 0, err
}

func (s *Store) GetWalletTx(ctx context.Context, id string) (core.WalletTx, error) {
	r, err := s.q.GetWalletTx(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) || isInvalidInput(err) {
		return core.WalletTx{}, ErrNotFound
	}
	if err != nil {
		return core.WalletTx{}, err
	}
	return toWalletTx(dbgen.ListWalletTxsRow(r)), nil
}

// ListWalletTxs lists the newest transactions, filtered by any of project, wallet and status.
func (s *Store) ListWalletTxs(ctx context.Context, projectID, walletID, status string, limit int) ([]core.WalletTx, error) {
	rows, err := s.q.ListWalletTxs(ctx, dbgen.ListWalletTxsParams{Limit: int32(limit), ProjectID: strPtr(projectID), WalletID: strPtr(walletID), Status: pgtype.Text{String: status, Valid: status != ""}})
	if isInvalidInput(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	out := make([]core.WalletTx, 0, len(rows))
	for _, r := range rows {
		out = append(out, toWalletTx(r))
	}
	return out, nil
}

func (s *Store) WalletTxIDs(ctx context.Context, status string) ([]string, error) {
	return s.q.ListWalletTxsByStatus(ctx, status)
}

// SetWalletTxStatus moves a transaction from one status to another; false
// when it was no longer in the expected status.
func (s *Store) SetWalletTxStatus(ctx context.Context, id, from, to, note, by string) (bool, error) {
	n, err := s.q.SetWalletTxStatus(ctx, dbgen.SetWalletTxStatusParams{ID: id, FromStatus: from, Status: to, Note: note, DecidedBy: by})
	return n > 0, err
}

func (s *Store) SetWalletTxSubmitted(ctx context.Context, id, hash string) error {
	return s.q.SetWalletTxSubmitted(ctx, dbgen.SetWalletTxSubmittedParams{ID: id, TxHash: hash})
}

func (s *Store) SetWalletTxMined(ctx context.Context, id, status string, block int64, note string) error {
	b := pgtype.Int8{Int64: block, Valid: block > 0}
	return s.q.SetWalletTxMined(ctx, dbgen.SetWalletTxMinedParams{ID: id, Status: status, Block: b, Note: note})
}

func (s *Store) ExpireWalletTxs(ctx context.Context, before time.Time) (int64, error) {
	return s.q.ExpireWalletTxs(ctx, before)
}

// SameRunTransfers counts the outgoing transfers a run already asked for with
// the same recipient, asset and amount (smallest units) that are not failed,
// rejected or expired. runPrefix is "run:<id>/".
func (s *Store) SameRunTransfers(ctx context.Context, walletID, runPrefix, to, asset, amount string) (int64, error) {
	return s.q.CountSameRunTransfers(ctx, dbgen.CountSameRunTransfersParams{WalletID: walletID, RunPrefix: runPrefix, Counterparty: to, Asset: asset, Amount: amount})
}

func (s *Store) WalletSpentSince(ctx context.Context, walletID string, since time.Time) (float64, error) {
	return s.q.WalletSpentSince(ctx, dbgen.WalletSpentSinceParams{WalletID: walletID, CreatedAt: since})
}

func (s *Store) CountPendingWalletTxs(ctx context.Context) (int64, error) {
	return s.q.CountPendingWalletTxs(ctx)
}

func (s *Store) AddressKnown(ctx context.Context, projectID, address string) (bool, error) {
	b, err := s.q.AddressKnown(ctx, dbgen.AddressKnownParams{ProjectID: projectID, Address: address})
	return b.Valid && b.Bool, err
}

func (s *Store) AddKnownAddress(ctx context.Context, projectID, address, label, by string) error {
	return s.q.AddKnownAddress(ctx, dbgen.AddKnownAddressParams{ProjectID: projectID, Address: address, Label: label, ApprovedBy: by})
}

// ScanBlock is the last block scanned on a chain; ok false before the first scan.
func (s *Store) ScanBlock(ctx context.Context, chain string) (int64, bool, error) {
	b, err := s.q.GetScanBlock(ctx, chain)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, false, nil
	}
	return b, err == nil, err
}

func (s *Store) SetScanBlock(ctx context.Context, chain string, block int64) error {
	return s.q.SetScanBlock(ctx, dbgen.SetScanBlockParams{Chain: chain, LastBlock: block})
}

func toWalletTx(r dbgen.ListWalletTxsRow) core.WalletTx {
	t := core.WalletTx{ID: r.ID, WalletID: r.WalletID, WalletName: r.WalletName, WalletAddress: r.WalletAddress, ProjectID: r.ProjectID,
		TeamName: r.TeamName, Chain: r.Chain, Asset: r.Asset, Direction: r.Direction, Raw: r.Amount, Counterparty: r.Counterparty,
		TxHash: r.TxHash, Status: r.Status, RequestedBy: r.RequestedBy, Reason: r.Reason, Note: r.Note, DecidedBy: r.DecidedBy,
		CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt}
	if r.Usd.Valid {
		v := r.Usd.Float64
		t.USD = &v
	}
	if r.Block.Valid {
		v := r.Block.Int64
		t.Block = &v
	}
	return t
}
