-- +goose Up
-- Sesiones con una Mac (app de macOS, con código).
ALTER TABLE support_sessions DROP CONSTRAINT IF EXISTS support_sessions_platform_check;
ALTER TABLE support_sessions ADD CONSTRAINT support_sessions_platform_check
    CHECK (platform IN ('windows', 'android', 'macos'));

-- +goose Down
UPDATE support_sessions SET platform = 'windows' WHERE platform = 'macos';
ALTER TABLE support_sessions DROP CONSTRAINT IF EXISTS support_sessions_platform_check;
ALTER TABLE support_sessions ADD CONSTRAINT support_sessions_platform_check
    CHECK (platform IN ('windows', 'android'));
