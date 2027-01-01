package main

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// loginProvider is a place people can sign in with besides their password.
type loginProvider struct {
	ID           int64  `json:"id"`
	Identifier   string `json:"identifier"`
	Revision     int64  `json:"revision"`
	Enabled      bool   `json:"enabled"`
	AutoRegister bool   `json:"autoRegister"`
	Name         string `json:"name"`
	Issuer       string `json:"issuer"`
	ClientID     string `json:"clientId"`
	Scopes       string `json:"scopes"`
	Secret       string `json:"-"`
	stored       string // The secret as it is in the database.
}

const providerColumns = `p.id,p.identifier,p.revision,p.enabled,p.auto_register,p.name,p.issuer,p.client_id,p.scopes,p.client_secret`

func (p *loginProvider) fields() []any {
	return []any{&p.ID, &p.Identifier, &p.Revision, &p.Enabled, &p.AutoRegister, &p.Name, &p.Issuer, &p.ClientID, &p.Scopes, &p.stored}
}

// open decrypts the secret. Passwords must keep working when the key file is lost, so one
// that cannot be read counts as missing.
func (a *app) open(p *loginProvider) {
	var err error
	if p.Secret, err = a.unseal(p.stored); err != nil {
		slog.Error("Could not decrypt a single sign-on client secret. Enter it again in Admin > Sign-in.", "provider", p.Name, "error", err)
		p.Secret = ""
	}
}

// provider finds one by its ID, or returns sql.ErrNoRows.
func (a *app) provider(ctx context.Context, id int64) (loginProvider, error) {
	return a.findProvider(ctx, `p.id=?`, id)
}

func (a *app) findProvider(ctx context.Context, where string, args ...any) (loginProvider, error) {
	var p loginProvider
	err := a.db.QueryRowContext(ctx, `SELECT `+providerColumns+` FROM sso_providers p WHERE `+where+` ORDER BY p.id LIMIT 1`, args...).Scan(p.fields()...)
	if err == nil {
		a.open(&p)
	}
	return p, err
}

// startedProvider finds the one that a request wants to sign in with. Links from before there
// could be several name none, and mean the first.
func (a *app) startedProvider(ctx context.Context, identifier string) (loginProvider, error) {
	return a.findProvider(ctx, `p.enabled AND (p.identifier=? OR ?='')`, identifier, identifier)
}

// checkProviderUnchanged fails with errProviderChanged once the provider a sign-in started
// with was changed, turned off or removed.
func checkProviderUnchanged(tx *sql.Tx, id, revision int64) error {
	var same bool
	if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM sso_providers WHERE id=? AND revision=? AND enabled)`, id, revision).Scan(&same); err != nil {
		return err
	}
	if !same {
		return errProviderChanged
	}
	return nil
}

// connection is a provider that an account can sign in with. The dates are unknown for
// connections from before they were recorded.
type connection struct {
	ProviderID int64  `json:"providerId"`
	Name       string `json:"name"`
	Enabled    bool   `json:"enabled"`
	Connected  *int64 `json:"connected"`
	LastUsed   *int64 `json:"lastUsed"`
}

// currentConnections leaves out the ones made while the provider had another address.
const currentConnections = `sso_connections c JOIN sso_providers p ON p.id=c.provider_id AND p.issuer=c.issuer`

// connections lists them by account, for one account or for everyone when userID is 0.
func (a *app) connections(ctx context.Context, userID int64) (map[int64][]connection, error) {
	rows, err := a.db.QueryContext(ctx, `SELECT c.user_id,p.id,p.name,p.enabled,c.connected,c.last_used FROM `+currentConnections+`
  WHERE ?=0 OR c.user_id=? ORDER BY p.id`, userID, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	found := map[int64][]connection{}
	for rows.Next() {
		var user int64
		var c connection
		if err := rows.Scan(&user, &c.ProviderID, &c.Name, &c.Enabled, &c.Connected, &c.LastUsed); err != nil {
			return nil, err
		}
		found[user] = append(found[user], c)
	}
	return found, rows.Err()
}

// otherWayIn is the SQL for whether someone in users can sign in without the given provider.
func otherWayIn(provider string) string {
	return `(password IS NOT NULL OR EXISTS(SELECT 1 FROM ` + currentConnections + ` WHERE c.user_id=users.id AND p.enabled AND p.id<>` + provider + `))`
}

// keepsWayIn refuses, with an answer, to let administrators close their own only way in.
func keepsWayIn(w http.ResponseWriter, tx *sql.Tx, user account, provider int64) bool {
	var keeps bool
	if err := tx.QueryRow(`SELECT `+otherWayIn("?")+` FROM users WHERE id=?`, provider, user.ID).Scan(&keeps); err != nil {
		serverError(w, err)
		return false
	}
	if !keeps {
		problem(w, 400, "This is your only way to sign in. Ask another administrator to set a password for you first.")
	}
	return keeps
}

// sealStoredSecrets encrypts client secrets saved by an earlier version or read from the environment.
func (a *app) sealStoredSecrets(ctx context.Context) error {
	rows, err := a.db.QueryContext(ctx, `SELECT `+providerColumns+` FROM sso_providers p WHERE client_secret<>'' AND client_secret NOT LIKE ?`, sealedPrefix+"%")
	providers, err := collect(rows, err, func(row *sql.Rows, p *loginProvider) error { return row.Scan(p.fields()...) })
	if err != nil {
		return err
	}
	for _, p := range providers {
		sealed, err := a.seal(p.stored)
		if err != nil {
			return err
		}
		if _, err := a.db.ExecContext(ctx, `UPDATE sso_providers SET client_secret=? WHERE id=?`, sealed, p.ID); err != nil {
			return err
		}
	}
	return nil
}

// migrateLegacyAuth imports the provider of deployments that still use environment variables.
// That happens once: sqlite_sequence remembers that there was a provider, even after its removal.
func (a *app) migrateLegacyAuth(ctx context.Context) error {
	mode := env("AUTH_MODE", "")
	issuer, id, secret := env("OIDC_ISSUER", ""), env("OIDC_CLIENT_ID", ""), env("OIDC_CLIENT_SECRET", "")
	sealed, err := a.seal(secret)
	if err != nil {
		return err
	}
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if (mode == "oidc" || mode == "both") && issuer != "" && id != "" && secret != "" {
		if _, err := tx.Exec(`INSERT INTO sso_providers(identifier,name,enabled,auto_register,issuer,client_id,client_secret,scopes)
   SELECT 'sso','authentik',1,1,?,?,?,'openid,profile' WHERE NOT EXISTS(SELECT 1 FROM sqlite_sequence WHERE name='sso_providers' AND seq>0)`, issuer, id, sealed); err != nil {
			return err
		}
	}
	// The upgrade to version 6 leaves connections here when it cannot know yet whether their provider stays.
	if _, err := tx.Exec(`INSERT OR IGNORE INTO sso_connections(provider_id,user_id,issuer,subject)
  SELECT p.id,i.user_id,i.issuer,i.subject FROM identities i JOIN sso_providers p ON p.issuer=i.issuer ORDER BY i.rowid DESC`); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM identities`); err != nil {
		return err
	}
	return tx.Commit()
}

func (a *app) listProviders(w http.ResponseWriter, r *http.Request, _ account) {
	type row struct {
		loginProvider
		HasSecret bool `json:"hasSecret"`
		// How many people are connected, and how many of them have no other way to sign in.
		People   int `json:"people"`
		Stranded int `json:"stranded"`
	}
	rows, err := a.db.QueryContext(r.Context(), `SELECT `+providerColumns+`,
  (SELECT count(*) FROM sso_connections c WHERE c.provider_id=p.id AND c.issuer=p.issuer),
  (SELECT count(*) FROM sso_connections mine JOIN users ON users.id=mine.user_id WHERE mine.provider_id=p.id AND mine.issuer=p.issuer AND NOT `+otherWayIn("mine.provider_id")+`)
  FROM sso_providers p ORDER BY p.id`)
	providers, err := collect(rows, err, func(from *sql.Rows, p *row) error { return from.Scan(append(p.fields(), &p.People, &p.Stranded)...) })
	if err != nil {
		serverError(w, err)
		return
	}
	for i := range providers {
		a.open(&providers[i].loginProvider)
		providers[i].HasSecret = providers[i].Secret != ""
	}
	reply(w, 200, map[string]any{"callbackUrl": a.auth.origin + oidcCallback, "providers": providers})
}

var notInIdentifier = regexp.MustCompile(`[^a-z0-9]+`)

// newIdentifier makes the part of a sign-in link that says which provider. It never changes afterwards.
func newIdentifier(tx *sql.Tx, name string) (string, error) {
	base := strings.Trim(notInIdentifier.ReplaceAllString(strings.ToLower(name), "-"), "-")
	if base == "" {
		base = "sso"
	}
	for i := 1; ; i++ {
		identifier := base
		if i > 1 {
			identifier += "-" + strconv.Itoa(i)
		}
		var taken bool
		if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM sso_providers WHERE identifier=?)`, identifier).Scan(&taken); err != nil || !taken {
			return identifier, err
		}
	}
}

func (a *app) addProvider(w http.ResponseWriter, r *http.Request, user account) {
	a.saveProvider(w, r, user, loginProvider{Scopes: newProviderScopes})
}

func (a *app) changeProvider(w http.ResponseWriter, r *http.Request, user account) {
	id, ok := pathID(w, r, "provider")
	if !ok {
		return
	}
	previous, err := a.provider(r.Context(), id)
	if errors.Is(err, sql.ErrNoRows) {
		problem(w, 404, "That provider was removed.")
		return
	}
	if err != nil {
		serverError(w, err)
		return
	}
	a.saveProvider(w, r, user, previous)
}

const providerChanged = "These settings changed since you opened them. Close this and try again."

// saveProvider changes previous, or adds a provider when that one has no ID.
func (a *app) saveProvider(w http.ResponseWriter, r *http.Request, user account, previous loginProvider) {
	var s struct {
		Revision                             int64
		Enabled, AutoRegister                bool
		Name, Issuer, ClientID, ClientSecret string
		Current                              string
		Scopes                               *string // Left out keeps them.
	}
	if !decode(w, r, &s) {
		return
	}
	adding := previous.ID == 0
	s.Name, s.Issuer, s.ClientID = strings.TrimSpace(s.Name), strings.TrimSpace(s.Issuer), strings.TrimSpace(s.ClientID)
	if len(s.Name) > 80 || len(s.Issuer) > 2000 || len(s.ClientID) > 1000 || len(s.ClientSecret) > 4000 || s.Scopes != nil && len(*s.Scopes) > 1000 {
		problem(w, 400, "Provider settings are too long")
		return
	}
	if previous.Revision != s.Revision {
		problem(w, 409, providerChanged)
		return
	}
	scopes := previous.Scopes
	if s.Scopes != nil {
		var ok bool
		if scopes, ok = cleanScopes(*s.Scopes); !ok {
			problem(w, 400, "Scopes are words such as profile, separated by commas.")
			return
		}
	}
	if s.ClientSecret == "" && s.Issuer == previous.Issuer && s.ClientID == previous.ClientID {
		s.ClientSecret = previous.Secret
	}
	if s.Name == "" {
		problem(w, 400, "Enter the name on the button.")
		return
	}
	// Whoever controls the provider decides who signs in. Renaming, turning off and removing it do not ask.
	moved := adding || s.Issuer != previous.Issuer || s.ClientID != previous.ClientID || s.ClientSecret != previous.Secret
	if moved || s.Enabled && !previous.Enabled {
		if _, ok := a.confirmAccountPassword(w, r, user, s.Current); !ok {
			return
		}
	}
	// One whose saved secret cannot be read any more can still be renamed or turned off.
	if (moved || s.Enabled) && (s.Issuer == "" || s.ClientID == "" || s.ClientSecret == "") {
		problem(w, 400, "Enter the address, client ID and client secret.")
		return
	}
	if s.Enabled {
		if _, err := discoverProvider(r.Context(), s.Issuer); err != nil {
			problem(w, 400, "Could not find an OpenID Connect provider at that issuer address.")
			return
		}
	}
	sealed := previous.stored
	if s.ClientSecret != previous.Secret {
		var err error
		if sealed, err = a.seal(s.ClientSecret); err != nil {
			serverError(w, err)
			return
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		serverError(w, err)
		return
	}
	defer tx.Rollback()
	if !s.Enabled && previous.Enabled && !keepsWayIn(w, tx, user, previous.ID) {
		return
	}
	var taken bool
	if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM sso_providers WHERE name=? AND id<>?)`, s.Name, previous.ID).Scan(&taken); err != nil {
		serverError(w, err)
		return
	}
	if taken {
		problem(w, 409, "Another provider already has that name on its button.")
		return
	}
	if adding {
		var identifier string
		if identifier, err = newIdentifier(tx, s.Name); err != nil {
			serverError(w, err)
			return
		}
		_, err = tx.Exec(`INSERT INTO sso_providers(identifier,enabled,auto_register,name,issuer,client_id,client_secret,scopes) VALUES (?,?,?,?,?,?,?,?)`,
			identifier, s.Enabled, s.AutoRegister, s.Name, s.Issuer, s.ClientID, sealed, scopes)
	} else {
		var id int64
		err = tx.QueryRow(`UPDATE sso_providers SET revision=revision+1,enabled=?,auto_register=?,name=?,issuer=?,client_id=?,client_secret=?,scopes=?
   WHERE id=? AND revision=? RETURNING id`, s.Enabled, s.AutoRegister, s.Name, s.Issuer, s.ClientID, sealed, scopes, previous.ID, s.Revision).Scan(&id)
	}
	if errors.Is(err, sql.ErrNoRows) {
		problem(w, 409, providerChanged)
		return
	}
	if err == nil {
		err = tx.Commit()
	}
	if err != nil {
		serverError(w, err)
		return
	}
	message := "Single sign-on provider changed"
	if adding {
		message = "Single sign-on provider added"
	}
	slog.Info(message, "provider", s.Name, "on", s.Enabled, "by", user.Username)
	w.WriteHeader(204)
}

// removeProvider deletes it with everyone's connections, finished or not. Accounts, passwords
// and open sessions stay.
func (a *app) removeProvider(w http.ResponseWriter, r *http.Request, user account) {
	id, ok := pathID(w, r, "provider")
	if !ok {
		return
	}
	tx, err := a.db.BeginTx(r.Context(), nil)
	if err != nil {
		serverError(w, err)
		return
	}
	defer tx.Rollback()
	if !keepsWayIn(w, tx, user, id) {
		return
	}
	// Half-finished connections go with the row. Half-finished sign-ins name it, so they end too.
	res, err := tx.Exec(`DELETE FROM sso_connections WHERE provider_id=?`, id)
	if err != nil {
		serverError(w, err)
		return
	}
	connections, err := res.RowsAffected()
	if err != nil {
		serverError(w, err)
		return
	}
	var name string
	err = tx.QueryRow(`DELETE FROM sso_providers WHERE id=? RETURNING name`, id).Scan(&name)
	if errors.Is(err, sql.ErrNoRows) {
		problem(w, 404, "That provider was removed.")
		return
	}
	if err == nil {
		err = tx.Commit()
	}
	if err != nil {
		serverError(w, err)
		return
	}
	slog.Info("Single sign-on provider removed", "provider", name, "connections deleted", connections, "by", user.Username)
	w.WriteHeader(204)
}
