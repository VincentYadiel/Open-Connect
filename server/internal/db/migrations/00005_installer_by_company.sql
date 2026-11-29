-- +goose Up
-- Instalador por empresa: el equipo se inscribe en la PC con su propio nombre
-- (hostname), que se crea si no existe. El instalador por cliente sigue valiendo.
ALTER TABLE enrollment_tokens
    ALTER COLUMN client_id DROP NOT NULL,
    ADD COLUMN company text CHECK (company IS NULL OR char_length(company) BETWEEN 1 AND 80),
    ADD COLUMN by_hostname boolean NOT NULL DEFAULT false,
    ADD CONSTRAINT enrollment_tokens_target CHECK (client_id IS NOT NULL OR by_hostname);

-- +goose Down
DELETE FROM enrollment_tokens WHERE client_id IS NULL;
ALTER TABLE enrollment_tokens
    DROP CONSTRAINT enrollment_tokens_target,
    DROP COLUMN by_hostname,
    DROP COLUMN company,
    ALTER COLUMN client_id SET NOT NULL;
