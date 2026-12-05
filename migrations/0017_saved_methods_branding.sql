-- Customers' payment methods saved at the provider for later charges.
CREATE TABLE saved_payment_methods (
    id                TEXT        PRIMARY KEY,
    merchant_id       TEXT        NOT NULL REFERENCES merchants (id) ON DELETE CASCADE,
    customer_ref      TEXT        NOT NULL,
    provider          TEXT        NOT NULL,
    method            TEXT        NOT NULL,
    channel           TEXT        NOT NULL,
    token             TEXT        NOT NULL,
    source_payment_id TEXT        NOT NULL REFERENCES payments (id),
    revoked_at        TIMESTAMPTZ,
    created_at        TIMESTAMPTZ NOT NULL
);

CREATE INDEX saved_payment_methods_merchant_idx ON saved_payment_methods (merchant_id, created_at DESC, id DESC);

-- The saved method a payment saved or charged. No foreign key: the
-- payment is written before the method it saves.
ALTER TABLE payments ADD COLUMN saved_method_id TEXT NOT NULL DEFAULT '';

-- Checkout branding.
ALTER TABLE merchants ADD COLUMN brand_color TEXT NOT NULL DEFAULT '';
ALTER TABLE merchants ADD COLUMN logo_url TEXT NOT NULL DEFAULT '';
