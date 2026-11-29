-- +goose Up
-- Acceso desatendido: equipos inscritos con una clave pública Ed25519.
CREATE TABLE devices (
    id            uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    client_id     bigint      NOT NULL REFERENCES clients(id),
    public_key    bytea       NOT NULL UNIQUE CHECK (octet_length(public_key) = 32),
    hostname      text        NOT NULL CHECK (char_length(hostname) BETWEEN 1 AND 63),
    win_user      text        CHECK (win_user IS NULL OR char_length(win_user) <= 104),
    agent_version text        CHECK (agent_version IS NULL OR char_length(agent_version) <= 32),
    enrolled_by   bigint      REFERENCES operators(id) ON DELETE SET NULL,
    enrolled_at   timestamptz NOT NULL,
    last_seen_at  timestamptz,
    last_ip       text,
    revoked_at    timestamptz
);
CREATE INDEX devices_client ON devices (client_id);

-- Tokens de inscripción: un solo uso y vida corta; solo se guarda su SHA-256.
CREATE TABLE enrollment_tokens (
    id         bigserial   PRIMARY KEY,
    token_hash bytea       NOT NULL UNIQUE,
    client_id  bigint      NOT NULL REFERENCES clients(id) ON DELETE CASCADE,
    created_by bigint      NOT NULL REFERENCES operators(id),
    created_at timestamptz NOT NULL,
    expires_at timestamptz NOT NULL,
    used_at    timestamptz,
    device_id  uuid        REFERENCES devices(id)
);

-- Las sesiones de un equipo inscrito no tienen código.
ALTER TABLE support_sessions
    ALTER COLUMN code_hmac DROP NOT NULL,
    ADD COLUMN device_id uuid REFERENCES devices(id),
    ADD CONSTRAINT support_sessions_origin CHECK (code_hmac IS NOT NULL OR device_id IS NOT NULL);
CREATE INDEX support_sessions_device ON support_sessions (device_id, created_at DESC);

-- +goose Down
DROP INDEX support_sessions_device;
DELETE FROM support_sessions WHERE code_hmac IS NULL;
ALTER TABLE support_sessions
    DROP CONSTRAINT support_sessions_origin,
    DROP COLUMN device_id,
    ALTER COLUMN code_hmac SET NOT NULL;
DROP TABLE enrollment_tokens;
DROP TABLE devices;
