-- +goose Up
-- Nombre que ve el cliente en la barra del agente (si está vacío, se usa el usuario).
ALTER TABLE operators ADD COLUMN display_name text
    CHECK (display_name IS NULL OR (char_length(display_name) BETWEEN 1 AND 40));

-- +goose Down
ALTER TABLE operators DROP COLUMN display_name;
