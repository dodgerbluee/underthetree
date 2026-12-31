-- +goose Up
ALTER TABLE users ADD COLUMN display_name TEXT NOT NULL DEFAULT '';
ALTER TABLE users ADD COLUMN email TEXT NOT NULL DEFAULT '';
ALTER TABLE users ADD COLUMN instance_admin INTEGER NOT NULL DEFAULT 0;
ALTER TABLE users ADD COLUMN disabled INTEGER NOT NULL DEFAULT 0;
ALTER TABLE users ADD COLUMN created INTEGER;
ALTER TABLE users ADD COLUMN last_login INTEGER;
UPDATE users SET instance_admin=1 WHERE id IN (SELECT user_id FROM instance_admin);
DROP TABLE instance_admin;
-- Password sign-in is always on, so a broken SSO provider cannot lock everyone out.
ALTER TABLE login_settings DROP COLUMN password_enabled;
-- Light or dark is remembered by each device.
ALTER TABLE account_preferences DROP COLUMN theme;
