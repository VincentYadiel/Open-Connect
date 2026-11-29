-- +goose Up
-- Alta desde la consola con contraseña temporal: la cuenta nace sin segundo factor
-- y con la contraseña marcada como temporal (vence en password_temp_until). En el
-- primer inicio de sesión la persona elige su contraseña y registra el TOTP.
ALTER TABLE operators ALTER COLUMN totp_secret_enc DROP NOT NULL;
ALTER TABLE operators ADD COLUMN password_temp_until timestamptz;

-- +goose Down
ALTER TABLE operators DROP COLUMN password_temp_until;
UPDATE operators SET totp_secret_enc = '\x'::bytea WHERE totp_secret_enc IS NULL;
ALTER TABLE operators ALTER COLUMN totp_secret_enc SET NOT NULL;
