-- +goose Up
-- When each session was last used, so it can end after 12 hours without use.
ALTER TABLE sessions ADD COLUMN used INTEGER NOT NULL DEFAULT 0;
-- Nobody is signed out by the upgrade itself.
UPDATE sessions SET used=unixepoch();
