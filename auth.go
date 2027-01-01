package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"
)

const sessionCookie = "gift_session"
const loginCookie = "gift_oidc"

// A session ends after this long without use, and after 7 days at most.
const sessionIdle = 12 * time.Hour

// How stale the recorded last use may get. Writing it on every request would be wasteful.
const sessionUseEvery = 5 * time.Minute

var errLoginSettingsChanged = errors.New("sign-in settings changed")
var errAccountDisabled = errors.New("account is disabled")
var errIdentityInUse = errors.New("SSO identity belongs to another account")

type authConfig struct {
	origin   string
	secure   bool
	attempts loginLimiter
}

func (a *app) configureAuth(ctx context.Context) error {
	// PUBLIC_ORIGIN is the name that earlier versions used.
	name := "PUBLIC_URL"
	address := env(name, "")
	if address == "" {
		name = "PUBLIC_ORIGIN"
		address = env(name, "http://127.0.0.1:8080")
	}
	a.auth.origin = strings.TrimRight(address, "/")
	origin, err := url.Parse(a.auth.origin)
	if err != nil || origin.Host == "" || origin.User != nil || origin.Path != "" || origin.RawQuery != "" || origin.Fragment != "" {
		return errors.New(name + " must be an address without a path, such as https://gifts.example.com")
	}
	a.auth.secure = origin.Scheme == "https"
	if !a.auth.secure && !(origin.Scheme == "http" && (origin.Hostname() == "localhost" || origin.Hostname() == "127.0.0.1" || origin.Hostname() == "::1")) {
		return errors.New(name + " must use HTTPS outside localhost")
	}
	if err := a.migrateLegacyAuth(ctx); err != nil {
		return err
	}
	if err := a.sealStoredSecret(ctx); err != nil {
		return err
	}
	_, err = a.db.ExecContext(ctx, `UPDATE users SET instance_admin=1
  WHERE id=(SELECT min(id) FROM users) AND NOT EXISTS(SELECT 1 FROM users WHERE instance_admin)`)
	return err
}

func discoverProvider(ctx context.Context, issuer string) (*oidc.Provider, error) {
	endpoint, err := url.Parse(issuer)
	if err != nil || endpoint.Scheme != "https" || endpoint.Hostname() == "" || endpoint.User != nil || endpoint.RawQuery != "" || endpoint.Fragment != "" {
		return nil, errors.New("issuer must be an HTTPS URL")
	}
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	provider, err := oidc.NewProvider(ctx, issuer)
	if err != nil {
		return nil, fmt.Errorf("OIDC discovery: %w", err)
	}
	var claims struct {
		Keys string `json:"jwks_uri"`
	}
	if err := provider.Claims(&claims); err != nil {
		return nil, err
	}
	config := provider.Endpoint()
	for _, raw := range []string{config.AuthURL, config.TokenURL, claims.Keys} {
		u, err := url.Parse(raw)
		if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Fragment != "" {
			return nil, errors.New("provider endpoints must use HTTPS")
		}
	}
	return provider, nil
}

func (a *app) oauthConfig(s loginSettings, provider *oidc.Provider) oauth2.Config {
	return oauth2.Config{
		ClientID: s.ClientID, ClientSecret: s.Secret, Endpoint: provider.Endpoint(),
		RedirectURL: a.auth.origin + oidcCallback, Scopes: strings.Split(s.Scopes, ","),
	}
}

func randomToken() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

func tokenHash(token string) string {
	digest := sha256.Sum256([]byte(token))
	return base64.RawURLEncoding.EncodeToString(digest[:])
}

// csrfToken is what a page must send with every change. The page cannot read the session
// cookie, so it has to ask for this, which another site cannot do.
func csrfToken(session string) string {
	return tokenHash("csrf " + session)
}

// csrfAllowed checks a change for that token. Signing in goes without, because the page may
// not have a session yet or may hold one that ended.
func csrfAllowed(r *http.Request) bool {
	switch r.Method + " " + r.URL.Path {
	case "POST /api/auth/login", "POST /api/auth/setup", "POST /api/auth/oidc/connect", "DELETE /api/auth/oidc/connect":
		return true
	}
	session, err := r.Cookie(sessionCookie)
	return err != nil || subtle.ConstantTimeCompare([]byte(r.Header.Get("X-CSRF-Token")), []byte(csrfToken(session.Value))) == 1
}

func passwordLengthAllowed(password string) bool {
	return len(password) <= 256 && utf8.RuneCountInString(password) >= 10
}

func passwordHash(password string) (string, error) {
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	digest, err := passwordDigest(password, salt)
	if err != nil {
		return "", err
	}
	return base64.RawStdEncoding.EncodeToString(append(salt, digest...)), nil
}

func validPassword(password, hash string) (bool, error) {
	data, _ := base64.RawStdEncoding.DecodeString(hash)
	configured := len(data) == 48
	if !configured {
		data = make([]byte, 48)
	}
	digest, err := passwordDigest(password, data[:16])
	return err == nil && subtle.ConstantTimeCompare(digest, data[16:]) == 1 && configured, err
}

func (a *app) cookie(w http.ResponseWriter, name, value string, age int) {
	http.SetCookie(w, &http.Cookie{Name: name, Value: value, Path: "/", MaxAge: age, HttpOnly: true, Secure: a.auth.secure, SameSite: http.SameSiteLaxMode})
}

type account struct {
	ID          int64  `json:"id"`
	Username    string `json:"username"`
	Admin       bool   `json:"admin"`
	HasPassword bool   `json:"hasPassword"`
	HasOIDC     bool   `json:"hasOidc"`
	DisplayName string `json:"displayName"`
	Email       string `json:"email"`
	HasAvatar   bool   `json:"hasAvatar"`
	Disabled    bool   `json:"disabled"`
	Created     *int64 `json:"created"`
	LastLogin   *int64 `json:"lastLogin"`
	// SessionExpires is set only for the account making the request.
	SessionExpires int64 `json:"-"`
}

const accountColumns = `users.id, username, instance_admin, password IS NOT NULL,
  EXISTS(SELECT 1 FROM identities WHERE user_id=users.id), display_name, email,
  EXISTS(SELECT 1 FROM account_preferences WHERE user_id=users.id AND avatar IS NOT NULL),
  disabled, created, last_login`

func (user *account) fields() []any {
	return []any{&user.ID, &user.Username, &user.Admin, &user.HasPassword, &user.HasOIDC, &user.DisplayName,
		&user.Email, &user.HasAvatar, &user.Disabled, &user.Created, &user.LastLogin}
}

func (a *app) currentUser(r *http.Request) (account, error) {
	var user account
	cookie, err := r.Cookie(sessionCookie)
	if err != nil {
		return user, sql.ErrNoRows
	}
	token, now := tokenHash(cookie.Value), time.Now()
	var used int64
	err = a.db.QueryRowContext(r.Context(), `SELECT `+accountColumns+`, expires, used FROM sessions JOIN users ON users.id=sessions.user_id
  WHERE token=? AND expires>? AND used>? AND NOT disabled`, token, now.Unix(), now.Add(-sessionIdle).Unix()).Scan(append(user.fields(), &user.SessionExpires, &used)...)
	// The log page refreshes by itself, which is not someone using the app.
	if err == nil && used <= now.Add(-sessionUseEvery).Unix() && r.URL.Path != "/api/admin/logs" {
		if _, err := a.db.ExecContext(r.Context(), `UPDATE sessions SET used=? WHERE token=?`, now.Unix(), token); err != nil {
			slog.Warn("Could not record that a session was used", "error", err)
		}
	}
	return user, err
}

func checkLoginRevision(tx *sql.Tx, expected int64) error {
	if expected < 0 {
		return nil
	}
	var current int64
	if err := tx.QueryRow(`SELECT COALESCE((SELECT revision FROM login_settings WHERE id=1),0)`).Scan(&current); err != nil {
		return err
	}
	if current != expected {
		return errLoginSettingsChanged
	}
	return nil
}

func (a *app) newSession(w http.ResponseWriter, r *http.Request, id, revision int64) error {
	token, err := randomToken()
	if err != nil {
		return err
	}
	tx, err := a.db.BeginTx(r.Context(), nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := checkLoginRevision(tx, revision); err != nil {
		return err
	}
	var disabled bool
	var username string
	if err := tx.QueryRow(`SELECT disabled,username FROM users WHERE id=?`, id).Scan(&disabled, &username); err != nil {
		return err
	}
	if disabled {
		return errAccountDisabled
	}
	oldToken := ""
	if old, err := r.Cookie(sessionCookie); err == nil {
		oldToken = tokenHash(old.Value)
	}
	now := time.Now()
	if _, err := tx.Exec(`DELETE FROM sessions WHERE expires<=? OR used<=? OR token=?`, now.Unix(), now.Add(-sessionIdle).Unix(), oldToken); err != nil {
		return err
	}
	age := 7 * 24 * time.Hour
	if _, err := tx.Exec(`INSERT INTO sessions(token,user_id,expires,used) VALUES (?,?,?,?)`, tokenHash(token), id, now.Add(age).Unix(), now.Unix()); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE users SET last_login=?, instance_admin=instance_admin OR NOT EXISTS(SELECT 1 FROM users WHERE instance_admin) WHERE id=?`, now.Unix(), id); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	slog.Info("Signed in", "username", username, "address", clientAddress(r))
	a.cookie(w, sessionCookie, token, int(age.Seconds()))
	return nil
}

func (a *app) registerAuth(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/auth/session", func(w http.ResponseWriter, r *http.Request) {
		user, err := a.currentUser(r)
		var active *account
		csrf := ""
		if err == nil {
			active = &user
			if cookie, err := r.Cookie(sessionCookie); err == nil {
				csrf = csrfToken(cookie.Value)
			}
		} else if !errors.Is(err, sql.ErrNoRows) {
			serverError(w, err)
			return
		}
		s, err := a.settings(r.Context())
		if err != nil {
			serverError(w, err)
			return
		}
		var setup bool
		var connect map[string]string
		if active == nil {
			if p, err := a.pendingLink(r, s); err == nil {
				connect = map[string]string{"username": p.username, "refusal": p.refusal()}
			} else if !errors.Is(err, sql.ErrNoRows) {
				serverError(w, err)
				return
			}
			if err := a.db.QueryRowContext(r.Context(), `SELECT NOT EXISTS(SELECT 1 FROM users)`).Scan(&setup); err != nil {
				serverError(w, err)
				return
			}
		}
		reply(w, 200, map[string]any{"user": active, "expiresAt": user.SessionExpires, "oidc": s.Enabled,
			"providerName": s.Name, "connect": connect, "setup": setup, "version": version, "sourceUrl": sourceURL, "csrfToken": csrf})
	})
	mux.HandleFunc("POST /api/auth/login", a.loginPassword)
	mux.HandleFunc("POST /api/auth/logout", func(w http.ResponseWriter, r *http.Request) {
		if cookie, err := r.Cookie(sessionCookie); err == nil {
			if _, err := a.db.ExecContext(r.Context(), `DELETE FROM sessions WHERE token=?`, tokenHash(cookie.Value)); err != nil {
				serverError(w, err)
				return
			}
		}
		a.cookie(w, sessionCookie, "", -1)
		w.WriteHeader(204)
	})
	mux.HandleFunc("GET /api/auth/oidc", a.startOIDC)
	mux.HandleFunc("POST /api/auth/oidc/link", a.startLink)
	mux.HandleFunc("POST /api/auth/oidc/connect", a.finishConnect)
	mux.HandleFunc("DELETE /api/auth/oidc/connect", a.cancelConnect)
	mux.HandleFunc("GET "+oidcCallback, a.finishOIDC)
}

func (a *app) loginPassword(w http.ResponseWriter, r *http.Request) {
	s, err := a.settings(r.Context())
	if err != nil {
		serverError(w, err)
		return
	}
	var input struct{ Username, Password string }
	if !decode(w, r, &input) {
		return
	}
	if !usernamePattern.MatchString(input.Username) || len(input.Password) > 256 {
		problem(w, 401, "Incorrect username or password")
		return
	}
	if !a.allowPasswordAttempt(r, input.Username) {
		slog.Warn("Sign-in blocked after too many attempts", "address", clientAddress(r))
		problem(w, 429, "Too many attempts. Try again in a minute.")
		return
	}
	var id int64
	var hash sql.NullString
	err = a.db.QueryRowContext(r.Context(), `SELECT id,password FROM users WHERE username=?`, input.Username).Scan(&id, &hash)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		serverError(w, err)
		return
	}
	valid, busy := validPassword(input.Password, hash.String)
	if busy != nil {
		serverError(w, busy)
		return
	}
	if !valid || err != nil {
		// Not the username: people sometimes type their password there.
		slog.Warn("Sign-in failed", "address", clientAddress(r))
		problem(w, 401, "Incorrect username or password")
		return
	}
	if err := a.newSession(w, r, id, s.Revision); errors.Is(err, errLoginSettingsChanged) {
		problem(w, 409, "Sign-in settings changed. Reload and try again.")
		return
	} else if errors.Is(err, errAccountDisabled) {
		problem(w, 403, "This account is disabled. Ask an administrator.")
		return
	} else if err != nil {
		serverError(w, err)
		return
	}
	a.auth.attempts.remember(input.Username, clientAddress(r))
	w.WriteHeader(204)
}

func (a *app) startOIDC(w http.ResponseWriter, r *http.Request) {
	s, err := a.settings(r.Context())
	if err != nil {
		serverError(w, err)
		return
	}
	if !s.Enabled {
		problem(w, 404, "Single sign-on is turned off")
		return
	}
	destination, err := a.oidcDestination(w, r, s, "")
	if err != nil {
		slog.Error("Could not reach the single sign-on provider", "error", err)
		problem(w, 502, "Could not start single sign-on. Check the provider settings.")
		return
	}
	http.Redirect(w, r, destination, http.StatusFound)
}

func (a *app) startLink(w http.ResponseWriter, r *http.Request) {
	s, err := a.settings(r.Context())
	if err != nil {
		serverError(w, err)
		return
	}
	if !s.Enabled {
		problem(w, 404, "Account linking is disabled")
		return
	}
	user, err := a.currentUser(r)
	if errors.Is(err, sql.ErrNoRows) {
		problem(w, 401, "Sign in to continue")
		return
	}
	if err != nil {
		serverError(w, err)
		return
	}
	var input struct{ Password string }
	if !decode(w, r, &input) {
		return
	}
	if _, ok := a.confirmAccountPassword(w, r, user, input.Password); !ok {
		return
	}
	cookie, _ := r.Cookie(sessionCookie)
	destination, err := a.oidcDestination(w, r, s, tokenHash(cookie.Value))
	if err != nil {
		slog.Error("Could not reach the single sign-on provider", "error", err)
		problem(w, 502, "Could not start single sign-on. Check the provider settings.")
		return
	}
	reply(w, 200, map[string]string{"url": destination})
}

func (a *app) unlinkOwnSSO(w http.ResponseWriter, r *http.Request, user account) {
	var input struct{ Password string }
	if !decode(w, r, &input) {
		return
	}
	if _, ok := a.confirmAccountPassword(w, r, user, input.Password); !ok {
		return
	}
	a.unlinkSSO(w, r, user)
}

// unlinkSSO removes your own SSO identities, provided you can still sign in with a password.
func (a *app) unlinkSSO(w http.ResponseWriter, r *http.Request, user account) {
	res, err := a.db.ExecContext(r.Context(), `DELETE FROM identities WHERE user_id=?
  AND EXISTS(SELECT 1 FROM users WHERE id=? AND password IS NOT NULL)`, user.ID, user.ID)
	if err != nil {
		serverError(w, err)
		return
	}
	removed, err := res.RowsAffected()
	if err != nil {
		serverError(w, err)
		return
	}
	if removed > 0 {
		slog.Info("Disconnected single sign-on", "username", user.Username, "by", user.Username)
		w.WriteHeader(204)
		return
	}
	var linked bool
	if err := a.db.QueryRowContext(r.Context(), `SELECT EXISTS(SELECT 1 FROM identities WHERE user_id=?)`, user.ID).Scan(&linked); err != nil {
		serverError(w, err)
		return
	}
	if linked {
		problem(w, 409, "SSO is the only way this account can sign in, so it cannot be unlinked.")
		return
	}
	problem(w, 404, "This account has no linked SSO sign-in.")
}

func (a *app) oidcDestination(w http.ResponseWriter, r *http.Request, s loginSettings, session string) (string, error) {
	provider, err := discoverProvider(r.Context(), s.Issuer)
	if err != nil {
		return "", err
	}
	config := a.oauthConfig(s, provider)
	state, err := randomToken()
	if err != nil {
		return "", err
	}
	nonce, err := randomToken()
	if err != nil {
		return "", err
	}
	verifier, err := randomToken()
	if err != nil {
		return "", err
	}
	a.cookie(w, loginCookie, strings.Join([]string{state, nonce, verifier, session, strconv.FormatInt(s.Revision, 10)}, "."), 600)
	options := []oauth2.AuthCodeOption{oidc.Nonce(nonce), oauth2.S256ChallengeOption(verifier)}
	if session != "" {
		options = append(options, oauth2.SetAuthURLParam("prompt", "login"))
	}
	return config.AuthCodeURL(state, options...), nil
}

func (a *app) finishOIDC(w http.ResponseWriter, r *http.Request) {
	s, err := a.settings(r.Context())
	if err != nil {
		serverError(w, err)
		return
	}
	if !s.Enabled {
		problem(w, 404, "Single sign-on is turned off")
		return
	}
	failure := "/?signin=failed"
	reason := "the reply did not match the request"
	redirectError := func() {
		slog.Warn("Single sign-on failed", "reason", reason)
		http.Redirect(w, r, failure, http.StatusSeeOther)
	}
	cookie, err := r.Cookie(loginCookie)
	a.cookie(w, loginCookie, "", -1)
	if err != nil {
		redirectError()
		return
	}
	parts := strings.Split(cookie.Value, ".")
	state, code := r.URL.Query().Get("state"), r.URL.Query().Get("code")
	if len(parts) != 5 || parts[4] != strconv.FormatInt(s.Revision, 10) || state == "" || code == "" || subtle.ConstantTimeCompare([]byte(parts[0]), []byte(state)) != 1 {
		redirectError()
		return
	}
	var linkUser account
	if parts[3] != "" {
		failure = "/settings/account?link=failed"
		session, err := r.Cookie(sessionCookie)
		if err != nil || subtle.ConstantTimeCompare([]byte(parts[3]), []byte(tokenHash(session.Value))) != 1 {
			redirectError()
			return
		}
		linkUser, err = a.currentUser(r)
		if err != nil {
			redirectError()
			return
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
	defer cancel()
	provider, err := discoverProvider(ctx, s.Issuer)
	if err != nil {
		reason = err.Error()
		redirectError()
		return
	}
	config := a.oauthConfig(s, provider)
	token, err := config.Exchange(ctx, code, oauth2.VerifierOption(parts[2]))
	if err != nil {
		reason = "the provider refused the sign-in code"
		var refused *oauth2.RetrieveError
		if errors.As(err, &refused) && refused.ErrorCode != "" {
			reason += ": " + refused.ErrorCode
		}
		redirectError()
		return
	}
	raw, _ := token.Extra("id_token").(string)
	identity, err := provider.Verifier(&oidc.Config{ClientID: s.ClientID}).Verify(ctx, raw)
	if err != nil || identity.Nonce != parts[1] || identity.Subject == "" {
		redirectError()
		return
	}
	var profile struct {
		Username string `json:"preferred_username"`
	}
	if err := identity.Claims(&profile); err != nil {
		redirectError()
		return
	}
	if linkUser.ID != 0 {
		err := a.linkIdentity(ctx, s.Revision, parts[3], linkUser.ID, identity.Issuer, identity.Subject)
		if errors.Is(err, errIdentityInUse) {
			failure = "/settings/account?link=used"
			redirectError()
			return
		}
		if errors.Is(err, sql.ErrNoRows) || errors.Is(err, errLoginSettingsChanged) {
			redirectError()
			return
		}
		if err != nil {
			serverError(w, err)
			return
		}
		slog.Info("Connected single sign-on", "username", linkUser.Username, "address", clientAddress(r))
		http.Redirect(w, r, "/settings/account?link=ok", http.StatusSeeOther)
		return
	}
	id, err := a.oidcAccount(ctx, s, identity.Issuer, identity.Subject, profile.Username)
	if errors.Is(err, errAccountExists) {
		if err := a.savePendingLink(w, r, id, s.Revision, identity.Issuer, identity.Subject); err != nil {
			serverError(w, err)
			return
		}
		// The page finds what is waiting through the session request.
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	if errors.Is(err, sql.ErrNoRows) || errors.Is(err, errLoginSettingsChanged) {
		reason = "no account here is linked to this sign-in, and new ones cannot be created"
		redirectError()
		return
	}
	if err != nil {
		serverError(w, err)
		return
	}
	if err := a.newSession(w, r, id, s.Revision); errors.Is(err, errLoginSettingsChanged) {
		redirectError()
		return
	} else if errors.Is(err, errAccountDisabled) {
		failure, reason = "/?signin=disabled", "the account is disabled"
		redirectError()
		return
	} else if err != nil {
		serverError(w, err)
		return
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

// linkIdentity attaches an SSO identity to a signed-in user who confirmed their password.
// Deleting an account blocks its identity from registering again; an explicit link lifts that block.
func (a *app) linkIdentity(ctx context.Context, revision int64, session string, userID int64, issuer, subject string) error {
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := checkLoginRevision(tx, revision); err != nil {
		return err
	}
	var active int
	if err := tx.QueryRow(`SELECT 1 FROM sessions WHERE token=? AND user_id=? AND expires>?`, session, userID, time.Now().Unix()).Scan(&active); err != nil {
		return err
	}
	if err := attachIdentity(tx, userID, issuer, subject); err != nil {
		return err
	}
	return tx.Commit()
}

func attachIdentity(tx *sql.Tx, userID int64, issuer, subject string) error {
	if _, err := tx.Exec(`INSERT INTO identities(issuer,subject,user_id) VALUES (?,?,?) ON CONFLICT(issuer,subject) DO NOTHING`, issuer, subject, userID); err != nil {
		return err
	}
	var owner int64
	if err := tx.QueryRow(`SELECT user_id FROM identities WHERE issuer=? AND subject=?`, issuer, subject).Scan(&owner); err != nil {
		return err
	}
	if owner != userID {
		return errIdentityInUse
	}
	_, err := tx.Exec(`DELETE FROM blocked_oidc_identities WHERE issuer=? AND subject=?`, issuer, subject)
	return err
}

// oidcAccount finds or creates the account for an SSO identity. If its username is taken by an
// account it is not connected to, it returns that account with errAccountExists.
func (a *app) oidcAccount(ctx context.Context, s loginSettings, issuer, subject, preferred string) (int64, error) {
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	if err := checkLoginRevision(tx, s.Revision); err != nil {
		return 0, err
	}
	var id int64
	err = tx.QueryRow(`SELECT user_id FROM identities WHERE issuer=? AND subject=?`, issuer, subject).Scan(&id)
	if err == nil {
		return id, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return 0, err
	}
	preferred = strings.TrimSpace(preferred)
	err = tx.QueryRow(`SELECT id FROM users WHERE username=?`, preferred).Scan(&id)
	if err == nil {
		return id, errAccountExists
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return 0, err
	}
	var blocked bool
	if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM blocked_oidc_identities WHERE issuer=? AND subject=?)`, issuer, subject).Scan(&blocked); err != nil {
		return 0, err
	}
	if blocked || !s.AutoRegister {
		return 0, sql.ErrNoRows
	}
	if usernamePattern.MatchString(preferred) {
		if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM blocked_oidc_usernames WHERE username=?)`, preferred).Scan(&blocked); err != nil {
			return 0, err
		}
		if blocked {
			return 0, sql.ErrNoRows
		}
	} else {
		preferred = "gift-user"
	}
	username := preferred
	for {
		result, err := tx.Exec(`INSERT INTO users(username,created) VALUES (?,unixepoch()) ON CONFLICT(username) DO NOTHING`, username)
		if err != nil {
			return 0, err
		}
		count, err := result.RowsAffected()
		if err != nil {
			return 0, err
		}
		if count == 1 {
			id, err = result.LastInsertId()
			if err != nil {
				return 0, err
			}
			break
		}
		suffix, err := randomToken()
		if err != nil {
			return 0, err
		}
		username = preferred[:min(31, len(preferred))] + "-" + suffix[:8]
	}
	if _, err := tx.Exec(`INSERT INTO identities VALUES (?,?,?)`, issuer, subject, id); err != nil {
		return 0, err
	}
	return id, tx.Commit()
}
