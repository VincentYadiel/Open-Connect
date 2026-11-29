-- +goose Up
-- Clientes del técnico, agrupados por empresa (opcional).
CREATE TABLE clients (
    id         bigserial PRIMARY KEY,
    company    text CHECK (company IS NULL OR char_length(company) BETWEEN 1 AND 80),
    name       text NOT NULL CHECK (char_length(name) BETWEEN 1 AND 80),
    notes      text CHECK (notes IS NULL OR char_length(notes) <= 1000),
    created_by bigint REFERENCES operators(id) ON DELETE SET NULL,
    created_at timestamptz NOT NULL
);
-- Sin duplicados por empresa + nombre (sin distinguir mayúsculas).
CREATE UNIQUE INDEX clients_company_name ON clients (lower(coalesce(company, '')), lower(name));

ALTER TABLE support_sessions
    ADD COLUMN client_id bigint REFERENCES clients(id) ON DELETE SET NULL,
    ADD COLUMN note text CHECK (note IS NULL OR char_length(note) <= 200);
CREATE INDEX support_sessions_client ON support_sessions (client_id, created_at DESC);

-- +goose Down
DROP INDEX support_sessions_client;
ALTER TABLE support_sessions DROP COLUMN note, DROP COLUMN client_id;
DROP TABLE clients;
