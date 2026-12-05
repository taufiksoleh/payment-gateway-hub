-- Merchants' fee schedules per provider, and each payment's estimated fee.
CREATE TABLE fee_schedules (
    merchant_id TEXT        NOT NULL REFERENCES merchants (id) ON DELETE CASCADE,
    provider    TEXT        NOT NULL,
    rules       JSONB       NOT NULL,
    tax_bps     BIGINT      NOT NULL,
    updated_at  TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (merchant_id, provider)
);

ALTER TABLE payments ADD COLUMN estimated_fee BIGINT;

-- Payment links can mark the channel that costs the merchant least.
ALTER TABLE payment_links ADD COLUMN suggest_cheapest BOOLEAN NOT NULL DEFAULT false;
