-- +goose Up
-- What the app asks the provider for. Installs that have a provider keep what was always asked before.
ALTER TABLE login_settings ADD COLUMN scopes TEXT NOT NULL DEFAULT 'openid,profile';
-- The next provider starts like a new one.
UPDATE login_settings SET scopes='openid,profile,email', auto_register=0 WHERE issuer='';
