-- Payment links, and the customer-facing status page token on payments.
CREATE TABLE payment_links (
    id             TEXT        PRIMARY KEY,
    merchant_id    TEXT        NOT NULL REFERENCES merchants (id) ON DELETE CASCADE,
    amount         BIGINT      NOT NULL,
    description    TEXT        NOT NULL,
    channels       JSONB       NOT NULL,
    provider       TEXT        NOT NULL DEFAULT '',
    single_use     BOOLEAN     NOT NULL,
    expires_at     TIMESTAMPTZ,
    deactivated_at TIMESTAMPTZ,
    created_at     TIMESTAMPTZ NOT NULL
);

CREATE INDEX payment_links_merchant_created_idx ON payment_links (merchant_id, created_at DESC, id DESC);

ALTER TABLE payments ADD COLUMN link_id TEXT REFERENCES payment_links (id);
ALTER TABLE payments ADD COLUMN status_token TEXT NOT NULL DEFAULT '';

CREATE INDEX payments_link_idx ON payments (link_id) WHERE link_id IS NOT NULL;
CREATE UNIQUE INDEX payments_status_token_idx ON payments (status_token) WHERE status_token <> '';
