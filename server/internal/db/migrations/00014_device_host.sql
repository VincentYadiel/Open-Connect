-- +goose Up
-- Mudanza de dominio: por qué nombre del servidor se conectó cada equipo la última vez
-- (la consola muestra cuáles siguen en un nombre viejo).
ALTER TABLE devices ADD COLUMN last_host text CHECK (last_host IS NULL OR char_length(last_host) <= 253);

-- +goose Down
ALTER TABLE devices DROP COLUMN last_host;
