-- +goose Up
-- Instaladores reutilizables por empresa: el mismo programa sirve para muchas PCs y
-- cada una queda en esa empresa. A diferencia de enrollment_tokens (un solo uso), el
-- token se guarda también cifrado, para volver a bajar el instalador o copiar su
-- enlace. Anularlo es borrar la fila; al borrar la empresa se van con ella.
CREATE TABLE company_installers (
    id           bigserial   PRIMARY KEY,
    company      text        NOT NULL REFERENCES companies (name) ON UPDATE CASCADE ON DELETE CASCADE,
    token_hash   bytea       NOT NULL UNIQUE,
    token_sealed bytea       NOT NULL,
    created_by   bigint      NOT NULL REFERENCES operators(id),
    created_at   timestamptz NOT NULL,
    expires_at   timestamptz,                                          -- NULL: no vence
    max_uses     integer     CHECK (max_uses IS NULL OR max_uses > 0), -- NULL: sin límite
    uses         integer     NOT NULL DEFAULT 0,
    last_used_at timestamptz
);
CREATE INDEX company_installers_company ON company_installers (company);

-- +goose Down
DROP TABLE company_installers;
