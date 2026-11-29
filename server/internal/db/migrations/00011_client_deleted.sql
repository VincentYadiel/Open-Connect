-- +goose Up
-- Eliminar una PC desde la consola: borrado lógico. Desaparece de las listas, pero
-- sus sesiones y equipos (revocados) quedan para el historial y la auditoría. El
-- nombre vuelve a estar libre: el índice único solo cuenta las PCs vigentes.
ALTER TABLE clients
    ADD COLUMN deleted_at timestamptz,
    ADD COLUMN deleted_by bigint REFERENCES operators(id) ON DELETE SET NULL;
DROP INDEX clients_company_name;
CREATE UNIQUE INDEX clients_company_name ON clients (lower(coalesce(company, '')), lower(name))
    WHERE deleted_at IS NULL;

-- +goose Down
-- Las eliminadas se renombran para que el índice completo no choque.
UPDATE clients SET name = left(name, 60) || ' (eliminada ' || id || ')' WHERE deleted_at IS NOT NULL;
DROP INDEX clients_company_name;
CREATE UNIQUE INDEX clients_company_name ON clients (lower(coalesce(company, '')), lower(name));
ALTER TABLE clients DROP COLUMN deleted_by, DROP COLUMN deleted_at;
