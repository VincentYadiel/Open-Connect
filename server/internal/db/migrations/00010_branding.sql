-- +goose Up
-- Marca propia: una sola fila con los datos editables (JSON de brand.Settings) y las
-- imágenes ya procesadas (logo PNG, fondo JPG, ícono .ico del agente).
CREATE TABLE branding (
    id         smallint    PRIMARY KEY DEFAULT 1 CHECK (id = 1),
    settings   jsonb       NOT NULL DEFAULT '{}'::jsonb,
    updated_at timestamptz,
    updated_by bigint      REFERENCES operators(id) ON DELETE SET NULL
);
INSERT INTO branding (id) VALUES (1);

CREATE TABLE brand_assets (
    kind         text        PRIMARY KEY CHECK (kind IN ('logo', 'background', 'icon')),
    content_type text        NOT NULL,
    data         bytea       NOT NULL,
    sha256       text        NOT NULL,
    updated_at   timestamptz NOT NULL
);

-- +goose Down
DROP TABLE brand_assets;
DROP TABLE branding;
