-- +goose Up
-- Las empresas pasan a existir por sí mismas (antes eran solo un texto en cada PC):
-- se pueden crear vacías, renombrar y borrar si no tienen PCs. Las PCs, los
-- instaladores y las sesiones con código siguen guardando el nombre, ahora atado a
-- la tabla: renombrar se propaga solo (ON UPDATE CASCADE) y borrar una empresa deja
-- sin empresa lo que quedara apuntándola (PCs eliminadas, códigos sin usar).
CREATE TABLE companies (
    id         bigserial   PRIMARY KEY,
    name       text        NOT NULL UNIQUE CHECK (char_length(name) BETWEEN 1 AND 80),
    created_by bigint      REFERENCES operators(id) ON DELETE SET NULL,
    created_at timestamptz NOT NULL
);
-- Sin duplicados sin distinguir mayúsculas.
CREATE UNIQUE INDEX companies_name_lower ON companies (lower(name));

-- Las empresas que ya existían como texto. Si una aparece escrita de varias formas
-- («Acme» y «ACME»), queda la de su PC vigente más antigua.
INSERT INTO companies (name, created_at)
SELECT DISTINCT ON (lower(company)) company, created_at FROM (
    SELECT company, created_at, deleted_at IS NOT NULL AS gone FROM clients WHERE company IS NOT NULL
    UNION ALL
    SELECT company, created_at, true FROM enrollment_tokens WHERE company IS NOT NULL
) x
ORDER BY lower(company), gone, created_at;
UPDATE clients c SET company = k.name FROM companies k
    WHERE lower(c.company) = lower(k.name) AND c.company <> k.name;
UPDATE enrollment_tokens t SET company = k.name FROM companies k
    WHERE lower(t.company) = lower(k.name) AND t.company <> k.name;

ALTER TABLE clients ADD CONSTRAINT clients_company_fk
    FOREIGN KEY (company) REFERENCES companies (name) ON UPDATE CASCADE ON DELETE SET NULL;
ALTER TABLE enrollment_tokens ADD CONSTRAINT enrollment_tokens_company_fk
    FOREIGN KEY (company) REFERENCES companies (name) ON UPDATE CASCADE ON DELETE SET NULL;

-- Una sesión con código sin PC elegida puede llevar la empresa: la PC que se instale
-- con ese código queda en ella (con su nombre de Windows).
ALTER TABLE support_sessions
    ADD COLUMN company text REFERENCES companies (name) ON UPDATE CASCADE ON DELETE SET NULL;

-- +goose Down
ALTER TABLE support_sessions DROP COLUMN company;
ALTER TABLE enrollment_tokens DROP CONSTRAINT enrollment_tokens_company_fk;
ALTER TABLE clients DROP CONSTRAINT clients_company_fk;
DROP TABLE companies;
