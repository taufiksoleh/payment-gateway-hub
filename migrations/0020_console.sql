-- Web console: people, their roles at merchants, sessions and invites.
CREATE TABLE console_users (
    id            TEXT        PRIMARY KEY,
    email         TEXT        NOT NULL UNIQUE,
    name          TEXT        NOT NULL,
    password_hash TEXT        NOT NULL,
    totp_secret   TEXT        NOT NULL DEFAULT '', -- encrypted
    operator      BOOLEAN     NOT NULL DEFAULT false,
    created_at    TIMESTAMPTZ NOT NULL
);

CREATE TABLE console_memberships (
    user_id     TEXT        NOT NULL REFERENCES console_users (id) ON DELETE CASCADE,
    merchant_id TEXT        NOT NULL REFERENCES merchants (id) ON DELETE CASCADE,
    role        TEXT        NOT NULL,
    created_at  TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (user_id, merchant_id)
);

CREATE INDEX console_memberships_merchant_idx ON console_memberships (merchant_id);

CREATE TABLE console_sessions (
    token_hash  TEXT        PRIMARY KEY,
    user_id     TEXT        NOT NULL REFERENCES console_users (id) ON DELETE CASCADE,
    merchant_id TEXT        NOT NULL DEFAULT '',
    csrf        TEXT        NOT NULL,
    verified    BOOLEAN     NOT NULL,
    expires_at  TIMESTAMPTZ NOT NULL,
    created_at  TIMESTAMPTZ NOT NULL
);

CREATE INDEX console_sessions_user_idx ON console_sessions (user_id);

CREATE TABLE console_invites (
    token_hash  TEXT        PRIMARY KEY,
    merchant_id TEXT        NOT NULL REFERENCES merchants (id) ON DELETE CASCADE,
    email       TEXT        NOT NULL,
    role        TEXT        NOT NULL,
    invited_by  TEXT        NOT NULL,
    expires_at  TIMESTAMPTZ NOT NULL,
    accepted_at TIMESTAMPTZ,
    created_at  TIMESTAMPTZ NOT NULL
);

CREATE INDEX console_invites_merchant_idx ON console_invites (merchant_id);
