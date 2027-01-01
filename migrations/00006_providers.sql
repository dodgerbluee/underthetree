-- +goose Up
-- Any number of single sign-on providers. AUTOINCREMENT, so that a sign-in started with a removed
-- provider can never be finished with the next one.
CREATE TABLE sso_providers (
 id INTEGER PRIMARY KEY AUTOINCREMENT,
 identifier TEXT NOT NULL UNIQUE,
 name TEXT NOT NULL UNIQUE COLLATE NOCASE,
 revision INTEGER NOT NULL DEFAULT 1,
 enabled INTEGER NOT NULL DEFAULT 0,
 auto_register INTEGER NOT NULL DEFAULT 0,
 issuer TEXT NOT NULL,
 client_id TEXT NOT NULL,
 client_secret TEXT NOT NULL,
 scopes TEXT NOT NULL DEFAULT 'openid,profile,email'
);
-- The issuer is the address it was connected at. It counts only while the provider has that address.
CREATE TABLE sso_connections (
 provider_id INTEGER NOT NULL REFERENCES sso_providers(id) ON DELETE CASCADE,
 user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
 issuer TEXT NOT NULL,
 subject TEXT NOT NULL,
 connected INTEGER,
 last_used INTEGER,
 PRIMARY KEY (provider_id, user_id),
 UNIQUE (provider_id, issuer, subject)
);
CREATE INDEX sso_connections_user ON sso_connections(user_id);

-- A removed provider left its row with everything blank. Passing it through the table uses up an ID,
-- which is how the app knows not to import a provider from environment variables again.
INSERT INTO sso_providers(identifier,name,revision,enabled,auto_register,issuer,client_id,client_secret,scopes)
 SELECT 'sso', CASE trim(provider_name) WHEN '' THEN 'Single sign-on' ELSE provider_name END,
  revision, oidc_enabled, auto_register, issuer, client_id, client_secret, scopes FROM login_settings;
DELETE FROM sso_providers WHERE issuer='';

-- Google leaves https:// out of its answers, and older versions kept what it answered.
UPDATE OR REPLACE identities SET issuer='https://accounts.google.com' WHERE issuer='accounts.google.com';
UPDATE OR REPLACE blocked_oidc_identities SET issuer='https://accounts.google.com' WHERE issuer='accounts.google.com';
-- Should someone have several at the provider, the last one counts.
INSERT OR REPLACE INTO sso_connections(provider_id,user_id,issuer,subject)
 SELECT p.id, i.user_id, i.issuer, i.subject FROM identities i JOIN sso_providers p ON p.issuer=i.issuer ORDER BY i.rowid;
-- The others belong to providers that are gone. Without any settings, one from environment variables may
-- still have to be imported, so then the app moves what belongs to it and clears the rest when it starts.
DELETE FROM identities WHERE EXISTS(SELECT 1 FROM login_settings);
DROP TABLE login_settings;

-- These last 10 minutes, so none are worth moving.
DROP TABLE pending_links;
CREATE TABLE pending_links (
 token TEXT PRIMARY KEY,
 provider_id INTEGER NOT NULL REFERENCES sso_providers(id) ON DELETE CASCADE,
 revision INTEGER NOT NULL,
 subject TEXT NOT NULL,
 user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
 expires INTEGER NOT NULL
);
