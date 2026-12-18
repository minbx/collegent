-- +goose Up
-- The vault: EVM wallets held by the platform for teams (or for a project,
-- for the Commander to allocate from). The private key is sealed with the
-- app secret and never leaves the server.
CREATE TABLE wallets (
    id            uuid PRIMARY KEY DEFAULT uuidv7(),
    project_id    uuid NOT NULL REFERENCES projects(id) ON DELETE RESTRICT,
    name          text NOT NULL,
    address       text NOT NULL UNIQUE, -- checksummed 0x…
    key_sealed    bytea NOT NULL,
    source        text NOT NULL,        -- created | imported
    team_id       uuid REFERENCES teams(id) ON DELETE SET NULL,
    status        text NOT NULL DEFAULT 'active', -- active | frozen
    limit_tx_usd  double precision NOT NULL,
    limit_day_usd double precision NOT NULL,
    created_by    text NOT NULL,        -- user ID, or "commander"
    created_at    timestamptz NOT NULL DEFAULT now(),
    updated_at    timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX wallets_project ON wallets (project_id);
CREATE INDEX wallets_team ON wallets (team_id);

-- Money in and out. amount is in the asset's smallest unit (decimal text).
CREATE TABLE wallet_txs (
    id            uuid PRIMARY KEY DEFAULT uuidv7(),
    wallet_id     uuid NOT NULL REFERENCES wallets(id) ON DELETE CASCADE,
    chain         text NOT NULL,        -- chain config ID, e.g. base
    asset         text NOT NULL,        -- symbol, e.g. USDC
    direction     text NOT NULL,        -- in | out
    amount        numeric(78, 0) NOT NULL,
    usd           double precision,     -- value when recorded, if known
    counterparty  text NOT NULL DEFAULT '',
    tx_hash       text NOT NULL DEFAULT '',
    block         bigint,
    log_index     integer,
    -- pending_approval | approved | submitted | confirmed | failed | rejected | expired
    status        text NOT NULL,
    requested_by  text NOT NULL DEFAULT '', -- run:<id>/<agent> | conversation:<id> | user:<id> | chain
    reason        text NOT NULL DEFAULT '',
    note          text NOT NULL DEFAULT '', -- why it waits / fails, or the approver's comment
    decided_by    text NOT NULL DEFAULT '',
    created_at    timestamptz NOT NULL DEFAULT now(),
    updated_at    timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX wallet_txs_wallet ON wallet_txs (wallet_id, created_at DESC);
CREATE INDEX wallet_txs_status ON wallet_txs (status);
-- An incoming transfer is recorded once per log.
CREATE UNIQUE INDEX wallet_txs_incoming ON wallet_txs (chain, tx_hash, log_index) WHERE direction = 'in' AND log_index IS NOT NULL;

-- Addresses a project has paid before (or approved), so the first payment
-- to a new address always waits for a person.
CREATE TABLE address_book (
    project_id   uuid NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    address      text NOT NULL,
    label        text NOT NULL DEFAULT '',
    approved_by  text NOT NULL DEFAULT '',
    created_at   timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (project_id, address)
);

-- How far the incoming-transfer scanner has read each chain.
CREATE TABLE vault_scan (
    chain       text PRIMARY KEY,
    last_block  bigint NOT NULL,
    updated_at  timestamptz NOT NULL DEFAULT now()
);

-- +goose Down
DROP TABLE vault_scan;
DROP TABLE address_book;
DROP TABLE wallet_txs;
DROP TABLE wallets;
