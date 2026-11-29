-- +goose Up
-- El programa del código también se instala: su token de inscripción recuerda la
-- sesión del código para entregársela al servicio (como SYSTEM) en cuanto quede en línea.
ALTER TABLE enrollment_tokens
    ADD COLUMN session_id uuid REFERENCES support_sessions(id) ON DELETE SET NULL;

-- +goose Down
ALTER TABLE enrollment_tokens DROP COLUMN session_id;
