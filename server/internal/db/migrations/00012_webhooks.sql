-- +goose Up
-- Avisos por webhook: generales (operator_id NULL, los configura un administrador,
-- reciben todos los avisos) y uno opcional por usuario (sus inicios de sesión
-- nuevos). La URL lleva secretos: se guarda cifrada; url_hint es lo que se muestra.
CREATE TABLE webhooks (
    id            bigserial   PRIMARY KEY,
    operator_id   bigint      REFERENCES operators(id) ON DELETE CASCADE,
    name          text        NOT NULL CHECK (char_length(name) BETWEEN 1 AND 60),
    kind          text        NOT NULL CHECK (kind IN ('slack', 'teams', 'discord', 'json')),
    url_enc       bytea       NOT NULL,
    url_hint      text        NOT NULL,
    created_at    timestamptz NOT NULL,
    last_ok_at    timestamptz,
    last_error    text,
    last_error_at timestamptz
);
CREATE UNIQUE INDEX webhooks_one_per_user ON webhooks (operator_id) WHERE operator_id IS NOT NULL;

-- Orígenes conocidos de cada usuario para reconocer un inicio de sesión nuevo:
-- navegador normalizado («Chrome en Windows») y red (/24 o /48), no la IP exacta.
-- Las sesiones se borran al día de vencer; esto se guarda 365 días desde el último uso.
CREATE TABLE operator_login_origins (
    operator_id bigint      NOT NULL REFERENCES operators(id) ON DELETE CASCADE,
    kind        text        NOT NULL CHECK (kind IN ('browser', 'network')),
    value       text        NOT NULL,
    first_seen  timestamptz NOT NULL,
    last_seen   timestamptz NOT NULL,
    PRIMARY KEY (operator_id, kind, value)
);

-- +goose Down
DROP TABLE operator_login_origins;
DROP TABLE webhooks;
