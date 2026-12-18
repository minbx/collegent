-- +goose Up
-- How an endpoint is paid for: 'usage' (price × tokens) or 'subscription'
-- (a monthly fee; token prices then give the equivalent pay-as-you-go value).
ALTER TABLE endpoints
    ADD COLUMN billing text NOT NULL DEFAULT 'usage',
    ADD COLUMN monthly_fee double precision NOT NULL DEFAULT 0;

-- +goose Down
ALTER TABLE endpoints DROP COLUMN monthly_fee, DROP COLUMN billing;
