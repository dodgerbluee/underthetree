package main

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"
)

type loginSettings struct {
	Revision     int64  `json:"revision"`
	Enabled      bool   `json:"enabled"`
	AutoRegister bool   `json:"autoRegister"`
	Name         string `json:"name"`
	Issuer       string `json:"issuer"`
	ClientID     string `json:"clientId"`
	Scopes       string `json:"scopes"`
	Secret       string `json:"-"`
}

func (a *app) settings(ctx context.Context) (loginSettings, error) {
	s := loginSettings{Name: "Single sign-on", Scopes: newProviderScopes}
	err := a.db.QueryRowContext(ctx, `SELECT revision,oidc_enabled,auto_register,provider_name,issuer,client_id,client_secret,scopes
  FROM login_settings WHERE id=1`).Scan(&s.Revision, &s.Enabled, &s.AutoRegister, &s.Name, &s.Issuer, &s.ClientID, &s.Secret, &s.Scopes)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	if err != nil {
		return s, err
	}
	// Passwords must keep working when the key file is lost, so treat the secret as missing.
	if s.Secret, err = a.unseal(s.Secret); err != nil {
		slog.Error("Could not decrypt the single sign-on client secret. Enter it again in Admin > Sign-in.", "error", err)
		s.Secret = ""
	}
	return s, nil
}

// sealStoredSecret encrypts a client secret saved by an earlier version.
func (a *app) sealStoredSecret(ctx context.Context) error {
	var stored string
	err := a.db.QueryRowContext(ctx, `SELECT client_secret FROM login_settings WHERE id=1`).Scan(&stored)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && (stored == "" || strings.HasPrefix(stored, sealedPrefix))) {
		return nil
	}
	if err != nil {
		return err
	}
	sealed, err := a.seal(stored)
	if err != nil {
		return err
	}
	_, err = a.db.ExecContext(ctx, `UPDATE login_settings SET client_secret=? WHERE id=1`, sealed)
	return err
}

// Preserve deployments that already use environment-based sign-in.
func (a *app) migrateLegacyAuth(ctx context.Context) error {
	mode := env("AUTH_MODE", "")
	issuer, id, secret := env("OIDC_ISSUER", ""), env("OIDC_CLIENT_ID", ""), env("OIDC_CLIENT_SECRET", "")
	if (mode != "oidc" && mode != "both") || issuer == "" || id == "" || secret == "" {
		return nil
	}
	sealed, err := a.seal(secret)
	if err != nil {
		return err
	}
	_, err = a.db.ExecContext(ctx, `INSERT INTO login_settings(id,oidc_enabled,provider_name,issuer,client_id,client_secret)
  VALUES (1,1,'authentik',?,?,?) ON CONFLICT(id) DO NOTHING`, issuer, id, sealed)
	return err
}

func (a *app) setupAccount(w http.ResponseWriter, r *http.Request) {
	var input struct{ Username, Password string }
	if !decode(w, r, &input) {
		return
	}
	var open bool
	if err := a.db.QueryRowContext(r.Context(), `SELECT NOT EXISTS(SELECT 1 FROM users)`).Scan(&open); err != nil {
		serverError(w, err)
		return
	}
	if !open {
		problem(w, 409, "Setup is complete. Sign in to continue.")
		return
	}
	id, ok := a.createLocalUser(w, r, profileInput{Username: input.Username}, input.Password, false, true)
	if !ok {
		return
	}
	if err := a.newSession(w, r, id, -1); err != nil {
		serverError(w, err)
		return
	}
	w.WriteHeader(204)
}

func (a *app) createLocalUser(w http.ResponseWriter, r *http.Request, profile profileInput, password string, admin, setup bool) (int64, bool) {
	if message := profile.check(); message != "" {
		problem(w, 400, message)
		return 0, false
	}
	if !passwordLengthAllowed(password) {
		problem(w, 400, "Use a password of at least 10 characters and at most 256 bytes.")
		return 0, false
	}
	if !a.allowPasswordAttempt(r, "") {
		problem(w, 429, "Too many attempts. Try again in a minute.")
		return 0, false
	}
	hash, err := passwordHash(password)
	if err != nil {
		serverError(w, err)
		return 0, false
	}
	var id int64
	err = a.db.QueryRowContext(r.Context(), `INSERT INTO users(username,display_name,email,password,instance_admin,created)
  SELECT ?,?,?,?,?,unixepoch() WHERE NOT ? OR NOT EXISTS(SELECT 1 FROM users)
  ON CONFLICT(username) DO NOTHING RETURNING id`, profile.Username, profile.DisplayName, profile.Email, hash, admin || setup, setup).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		message := "That username is already in use."
		if setup {
			message = "Setup is complete. Sign in to continue."
		}
		problem(w, 409, message)
		return 0, false
	}
	if err != nil {
		serverError(w, err)
		return 0, false
	}
	return id, true
}

func (a *app) requireAdmin(handler route) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		user, err := a.currentUser(r)
		if errors.Is(err, sql.ErrNoRows) {
			problem(w, 401, "Sign in to continue")
			return
		}
		if err != nil {
			serverError(w, err)
			return
		}
		if !user.Admin {
			problem(w, 403, "Administrator access required")
			return
		}
		handler(w, r, user)
	}
}

func (a *app) registerAdmin(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/auth/setup", a.setupAccount)
	mux.HandleFunc("GET /api/admin/login", a.requireAdmin(a.adminLoginSettings))
	mux.HandleFunc("PUT /api/admin/login", a.requireAdmin(a.saveLoginSettings))
	mux.HandleFunc("POST /api/admin/login/test", a.requireAdmin(a.testLoginProvider))
	mux.HandleFunc("GET /api/admin/users", a.requireAdmin(a.listAdminUsers))
	mux.HandleFunc("GET /api/admin/logs", a.requireAdmin(a.listLogs))
	mux.HandleFunc("GET /api/admin/users/{user}/avatar", a.requireAdmin(func(w http.ResponseWriter, r *http.Request, _ account) {
		if id, ok := pathID(w, r, "user"); ok {
			a.sendAvatar(w, r, id)
		}
	}))
	mux.HandleFunc("PUT /api/admin/users/{user}", a.requireAdmin(a.updateAdminUser))
	mux.HandleFunc("DELETE /api/admin/users/{user}", a.requireAdmin(a.deleteAdminUser))
	mux.HandleFunc("PUT /api/admin/users/{user}/password", a.requireAdmin(a.resetUserPassword))
	mux.HandleFunc("DELETE /api/admin/users/{user}/sso", a.requireAdmin(a.disconnectUser))
	mux.HandleFunc("POST /api/admin/users", a.requireAdmin(func(w http.ResponseWriter, r *http.Request, actor account) {
		var input struct {
			profileInput
			Password, Current string
			Admin             bool
		}
		if !decode(w, r, &input) {
			return
		}
		if input.Admin {
			if _, ok := a.confirmAccountPassword(w, r, actor, input.Current); !ok {
				return
			}
		}
		if _, ok := a.createLocalUser(w, r, input.profileInput, input.Password, input.Admin, false); ok {
			slog.Info("User added", "username", input.Username)
			w.WriteHeader(204)
		}
	}))
}

const oidcCallback = "/api/auth/oidc/callback"

func (a *app) adminLoginSettings(w http.ResponseWriter, r *http.Request, _ account) {
	s, err := a.settings(r.Context())
	if err != nil {
		serverError(w, err)
		return
	}
	reply(w, 200, struct {
		loginSettings
		HasSecret   bool   `json:"hasSecret"`
		CallbackURL string `json:"callbackUrl"`
	}{s, s.Secret != "", a.auth.origin + oidcCallback})
}

func (a *app) saveLoginSettings(w http.ResponseWriter, r *http.Request, user account) {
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
	s.Name, s.Issuer, s.ClientID = strings.TrimSpace(s.Name), strings.TrimSpace(s.Issuer), strings.TrimSpace(s.ClientID)
	if len(s.Name) > 80 || len(s.Issuer) > 2000 || len(s.ClientID) > 1000 || len(s.ClientSecret) > 4000 || s.Scopes != nil && len(*s.Scopes) > 1000 {
		problem(w, 400, "Provider settings are too long")
		return
	}
	previous, err := a.settings(r.Context())
	if err != nil {
		serverError(w, err)
		return
	}
	if previous.Revision != s.Revision {
		problem(w, 409, "These settings changed since you opened them. Close this and try again.")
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
	if s.ClientSecret == "" {
		if s.Issuer == previous.Issuer && s.ClientID == previous.ClientID {
			s.ClientSecret = previous.Secret
		}
	}
	// Whoever controls the provider decides who signs in. Renaming, turning off and removing it do not ask.
	removing := s.Issuer == "" && s.ClientID == "" && s.ClientSecret == ""
	if removing {
		s.Name, s.AutoRegister, scopes = "Single sign-on", false, newProviderScopes
	}
	if s.Name == "" {
		problem(w, 400, "Enter the name on the button.")
		return
	}
	moved := s.Issuer != previous.Issuer || s.ClientID != previous.ClientID || s.ClientSecret != previous.Secret
	if s.Enabled && !previous.Enabled || moved && !removing {
		if _, ok := a.confirmAccountPassword(w, r, user, s.Current); !ok {
			return
		}
	}
	// One whose saved secret cannot be read any more can still be renamed or turned off.
	if moved && !removing && (s.Issuer == "" || s.ClientID == "" || s.ClientSecret == "") {
		problem(w, 400, "Enter the address, client ID and client secret.")
		return
	}
	if s.Enabled {
		if s.ClientID == "" || s.ClientSecret == "" {
			problem(w, 400, "Enter the client ID and client secret.")
			return
		}
		if _, err := discoverProvider(r.Context(), s.Issuer); err != nil {
			problem(w, 400, "Could not find an OpenID Connect provider at that issuer address.")
			return
		}
	}
	if !s.Enabled {
		var hasPassword bool
		err := a.db.QueryRowContext(r.Context(), `SELECT password IS NOT NULL FROM users WHERE id=?`, user.ID).Scan(&hasPassword)
		if err != nil {
			serverError(w, err)
			return
		}
		if !hasPassword {
			problem(w, 400, "You have no password to sign in with. Ask another administrator to set one before turning off single sign-on.")
			return
		}
	}
	sealed, err := a.seal(s.ClientSecret)
	if err != nil {
		serverError(w, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	res, err := a.db.ExecContext(ctx, `INSERT INTO login_settings(id,oidc_enabled,auto_register,provider_name,issuer,client_id,client_secret,scopes)
  SELECT 1,?,?,?,?,?,?,? WHERE ?=0 OR EXISTS(SELECT 1 FROM login_settings WHERE id=1 AND revision=?)
  ON CONFLICT(id) DO UPDATE SET revision=login_settings.revision+1,
   oidc_enabled=excluded.oidc_enabled,auto_register=excluded.auto_register,provider_name=excluded.provider_name,
   issuer=excluded.issuer,client_id=excluded.client_id,client_secret=excluded.client_secret,scopes=excluded.scopes
  WHERE login_settings.revision=?`, s.Enabled, s.AutoRegister, s.Name, s.Issuer, s.ClientID, sealed, scopes, s.Revision, s.Revision, s.Revision)
	if err != nil {
		serverError(w, err)
		return
	}
	changed, err := res.RowsAffected()
	if err != nil {
		serverError(w, err)
		return
	}
	if changed == 0 {
		problem(w, 409, "These settings changed since you opened them. Close this and try again.")
		return
	}
	w.WriteHeader(204)
}
