-- +goose Up
-- Sesiones con un teléfono Android (app de la etapa de Android): solo ver y controlar.
ALTER TABLE support_sessions ADD COLUMN platform text NOT NULL DEFAULT 'windows'
    CHECK (platform IN ('windows', 'android'));

-- +goose Down
ALTER TABLE support_sessions DROP COLUMN platform;
