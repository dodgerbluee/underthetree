-- +goose Up
-- A first single sign-on that matches an existing username waits here for that account's password.
CREATE TABLE pending_links (
 token TEXT PRIMARY KEY,
 issuer TEXT NOT NULL,
 subject TEXT NOT NULL,
 user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
 revision INTEGER NOT NULL,
 expires INTEGER NOT NULL
);
-- It must not outlive the name, password, role or enabled state it was made for.
-- +goose StatementBegin
CREATE TRIGGER drop_pending_links AFTER UPDATE ON users
WHEN OLD.username IS NOT NEW.username OR OLD.password IS NOT NEW.password
 OR OLD.instance_admin IS NOT NEW.instance_admin OR OLD.disabled IS NOT NEW.disabled
BEGIN
 DELETE FROM pending_links WHERE user_id = NEW.id;
END;
-- +goose StatementEnd
