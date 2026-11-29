-- +goose Up
-- Roles de la consola: el administrador gestiona usuarios, marca y configuración;
-- el técnico hace el trabajo de soporte. Los operadores que ya existían eran
-- todos iguales: quedan como administradores.
ALTER TABLE operators ADD COLUMN role text NOT NULL DEFAULT 'technician'
    CHECK (role IN ('admin', 'technician'));
UPDATE operators SET role = 'admin';

-- +goose Down
ALTER TABLE operators DROP COLUMN role;
