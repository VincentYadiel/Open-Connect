-- +goose Up
-- Inventario de cada equipo (Windows, CPU, RAM, discos, antivirus, último arranque, IP
-- local), tal como lo mandó el agente, ya validado por el servidor.
ALTER TABLE devices ADD COLUMN inventory jsonb, ADD COLUMN inventory_at timestamptz;

-- +goose Down
ALTER TABLE devices DROP COLUMN inventory, DROP COLUMN inventory_at;
