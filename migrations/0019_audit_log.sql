-- Who changed what: every successful change made through the API or the
-- console. Never updated; old rows can be archived by operators.
CREATE TABLE audit_log (
    id          TEXT        PRIMARY KEY,
    merchant_id TEXT        NOT NULL DEFAULT '',
    actor       TEXT        NOT NULL,
    action      TEXT        NOT NULL,
    target      TEXT        NOT NULL,
    status      INTEGER     NOT NULL,
    request_id  TEXT        NOT NULL DEFAULT '',
    created_at  TIMESTAMPTZ NOT NULL
);

CREATE INDEX audit_log_merchant_created_idx ON audit_log (merchant_id, created_at DESC, id DESC);
