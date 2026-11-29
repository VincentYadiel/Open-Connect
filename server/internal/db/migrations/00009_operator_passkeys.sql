-- +goose Up
-- Passkeys (WebAuthn) de los operadores: segundo factor en lugar del TOTP.
-- credential guarda el webauthn.Credential completo (clave pública, contador de
-- firmas, banderas); no tiene secretos.
CREATE TABLE operator_passkeys (
    id            bigserial   PRIMARY KEY,
    operator_id   bigint      NOT NULL REFERENCES operators(id) ON DELETE CASCADE,
    credential_id bytea       NOT NULL UNIQUE,
    name          text        NOT NULL CHECK (char_length(name) BETWEEN 1 AND 40),
    credential    jsonb       NOT NULL,
    created_at    timestamptz NOT NULL,
    last_used_at  timestamptz
);
CREATE INDEX operator_passkeys_operator ON operator_passkeys (operator_id);

-- +goose Down
DROP TABLE operator_passkeys;
