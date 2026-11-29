-- +goose Up
-- Cierre por inactividad: cada sesión de consola guarda su última actividad real
-- (acciones y la señal de la consola; el sondeo automático no cuenta).
ALTER TABLE operator_sessions ADD COLUMN last_activity_at timestamptz;
UPDATE operator_sessions SET last_activity_at = created_at;
ALTER TABLE operator_sessions ALTER COLUMN last_activity_at SET NOT NULL;

-- Ajustes que edita un administrador desde la consola (JSON por clave).
CREATE TABLE settings (
    key        text        PRIMARY KEY,
    value      jsonb       NOT NULL,
    updated_at timestamptz NOT NULL,
    updated_by bigint      REFERENCES operators(id) ON DELETE SET NULL
);

-- +goose Down
DROP TABLE settings;
ALTER TABLE operator_sessions DROP COLUMN last_activity_at;
