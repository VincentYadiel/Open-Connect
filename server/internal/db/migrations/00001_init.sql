-- +goose Up
CREATE TABLE operators (
    id              bigserial PRIMARY KEY,
    username        text        NOT NULL UNIQUE CHECK (username ~ '^[a-z0-9._-]{3,32}$'),
    password_hash   text        NOT NULL,
    totp_secret_enc bytea       NOT NULL,
    totp_last_step  bigint      NOT NULL DEFAULT 0,
    created_at      timestamptz NOT NULL DEFAULT now(),
    disabled_at     timestamptz
);

CREATE TABLE operator_sessions (
    id          bigserial PRIMARY KEY,
    token_hash  bytea       NOT NULL UNIQUE,
    operator_id bigint      NOT NULL REFERENCES operators(id) ON DELETE CASCADE,
    created_at  timestamptz NOT NULL,
    expires_at  timestamptz NOT NULL,
    revoked_at  timestamptz,
    ip          text,
    user_agent  text
);
CREATE INDEX operator_sessions_expires ON operator_sessions (expires_at);

-- Estados: pending (código sin canjear) → redeemed → agent_connected → consented → active → ended.
-- expired: el código o el ticket vencieron sin usarse.
CREATE TABLE support_sessions (
    id                 uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    code_hmac          bytea       NOT NULL,
    code_expires_at    timestamptz NOT NULL,
    code_used_at       timestamptz,
    state              text        NOT NULL DEFAULT 'pending'
        CHECK (state IN ('pending','redeemed','agent_connected','consented','active','ended','expired')),
    created_by         bigint      NOT NULL REFERENCES operators(id),
    created_at         timestamptz NOT NULL,
    agent_connected_at timestamptz,
    consented_at       timestamptz,
    active_at          timestamptz,
    ended_at           timestamptz,
    end_reason         text,
    agent_hostname     text,
    agent_username     text
);
-- Un código solo puede estar activo una vez. Los vencidos se pasan a 'expired' antes de crear uno nuevo.
CREATE UNIQUE INDEX support_sessions_active_code ON support_sessions (code_hmac) WHERE state = 'pending';
CREATE INDEX support_sessions_created ON support_sessions (created_at DESC);

CREATE TABLE agent_tickets (
    id         bigserial PRIMARY KEY,
    token_hash bytea       NOT NULL UNIQUE,
    session_id uuid        NOT NULL REFERENCES support_sessions(id) ON DELETE CASCADE,
    created_at timestamptz NOT NULL,
    expires_at timestamptz NOT NULL,
    used_at    timestamptz
);

CREATE TABLE ws_tokens (
    id         bigserial PRIMARY KEY,
    token_hash bytea       NOT NULL UNIQUE,
    session_id uuid        NOT NULL REFERENCES support_sessions(id) ON DELETE CASCADE,
    created_at timestamptz NOT NULL,
    expires_at timestamptz NOT NULL,
    used_at    timestamptz
);

CREATE TABLE audit_events (
    id          bigserial PRIMARY KEY,
    at          timestamptz NOT NULL,
    type        text        NOT NULL,
    actor       text        NOT NULL,
    operator_id bigint      REFERENCES operators(id) ON DELETE SET NULL,
    session_id  uuid        REFERENCES support_sessions(id) ON DELETE SET NULL,
    ip          text,
    meta        jsonb       NOT NULL DEFAULT '{}'::jsonb
);
CREATE INDEX audit_events_at ON audit_events (at);
CREATE INDEX audit_events_session ON audit_events (session_id);

-- +goose Down
DROP TABLE audit_events;
DROP TABLE ws_tokens;
DROP TABLE agent_tickets;
DROP TABLE support_sessions;
DROP TABLE operator_sessions;
DROP TABLE operators;
