-- Imported settlement reports and their lines, matched to payments.
CREATE TABLE settlement_batches (
    id          TEXT        PRIMARY KEY,
    merchant_id TEXT        NOT NULL REFERENCES merchants (id) ON DELETE CASCADE,
    provider    TEXT        NOT NULL,
    filename    TEXT        NOT NULL DEFAULT '',
    imported_at TIMESTAMPTZ NOT NULL,
    line_count  INTEGER     NOT NULL,
    imported    INTEGER     NOT NULL,
    matched     INTEGER     NOT NULL,
    unmatched   INTEGER     NOT NULL,
    mismatched  INTEGER     NOT NULL
);

CREATE TABLE settlement_lines (
    id           TEXT        PRIMARY KEY,
    merchant_id  TEXT        NOT NULL REFERENCES merchants (id) ON DELETE CASCADE,
    batch_id     TEXT        NOT NULL REFERENCES settlement_batches (id) ON DELETE CASCADE,
    provider     TEXT        NOT NULL,
    type         TEXT        NOT NULL,
    reference    TEXT        NOT NULL DEFAULT '',
    provider_ref TEXT        NOT NULL DEFAULT '',
    gross        BIGINT      NOT NULL,
    fee          BIGINT      NOT NULL,
    tax          BIGINT      NOT NULL,
    net          BIGINT      NOT NULL,
    settled_at   TIMESTAMPTZ NOT NULL,
    payment_id   TEXT        REFERENCES payments (id),
    status       TEXT        NOT NULL,
    line_key     TEXT        NOT NULL,
    UNIQUE (merchant_id, line_key)
);

CREATE INDEX settlement_lines_merchant_settled_idx ON settlement_lines (merchant_id, settled_at DESC, id DESC);
CREATE INDEX settlement_lines_payment_idx ON settlement_lines (payment_id) WHERE payment_id IS NOT NULL;

-- Matching looks payments up by the provider's transaction id; reports look
-- them up by when they were paid.
CREATE INDEX payments_provider_ref_idx ON payments (merchant_id, provider, provider_ref) WHERE provider_ref <> '';
CREATE INDEX payments_merchant_paid_idx ON payments (merchant_id, paid_at) WHERE paid_at IS NOT NULL;
