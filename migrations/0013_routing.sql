-- Each merchant's routing rules, as one JSON document, read on every
-- payment created without a provider.
CREATE TABLE routing_rules (
    merchant_id TEXT        PRIMARY KEY REFERENCES merchants (id) ON DELETE CASCADE,
    rules       JSONB       NOT NULL,
    updated_at  TIMESTAMPTZ NOT NULL
);

-- Providers that failed before the one that accepted the payment.
ALTER TABLE payments ADD COLUMN provider_attempts JSONB NOT NULL DEFAULT '[]';
