-- +goose Up
-- Idioma de los avisos de cada webhook (español o inglés).
ALTER TABLE webhooks ADD COLUMN lang text NOT NULL DEFAULT 'es' CHECK (lang IN ('es', 'en'));

-- +goose Down
ALTER TABLE webhooks DROP COLUMN lang;
