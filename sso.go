package main

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"
)

const newProviderScopes = "openid,profile,email"

// cleanScopes returns the scopes separated by commas, with openid first because there is no
// sign-in without it. It reports false when one has a character that a scope cannot have.
func cleanScopes(text string) (string, bool) {
	scopes := []string{oidc.ScopeOpenID}
	for _, scope := range strings.FieldsFunc(text, func(c rune) bool { return c == ',' || c == ' ' || c == '\t' }) {
		if strings.ContainsFunc(scope, func(c rune) bool { return c <= ' ' || c > '~' || c == '"' || c == '\\' }) {
			return "", false
		}
		if !slices.Contains(scopes, scope) {
			scopes = append(scopes, scope)
		}
	}
	return strings.Join(scopes, ","), true
}

// providerCheck is what testing the settings found. Works is null when the address answers,
// but the client ID and secret could not be checked.
type providerCheck struct {
	Works  *bool  `json:"works"`
	Reason string `json:"reason"`
}

func (a *app) testLoginProvider(w http.ResponseWriter, r *http.Request, _ account) {
	var input struct {
		Provider                       int64 // The one being edited, or 0 for a new one.
		Issuer, ClientID, ClientSecret string
	}
	if !decode(w, r, &input) {
		return
	}
	saved, err := a.provider(r.Context(), input.Provider)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		serverError(w, err)
		return
	}
	s := loginProvider{Issuer: strings.TrimSpace(input.Issuer), ClientID: strings.TrimSpace(input.ClientID), Secret: input.ClientSecret}
	// The saved secret only ever goes to the address it was saved for.
	if s.Secret == "" && saved.ID != 0 && s.Issuer == saved.Issuer && s.ClientID == saved.ClientID {
		s.Secret = saved.Secret
		if s.Secret == "" {
			reply(w, 200, providerCheck{new(bool), "The saved client secret can't be read any more. Enter it again."})
			return
		}
	}
	check := a.checkProvider(r.Context(), s)
	if check.Works == nil || !*check.Works {
		slog.Warn("Single sign-on test did not succeed", "reason", check.Reason)
	}
	reply(w, 200, check)
}

// checkProvider tries the settings without anyone signing in. A made-up code shows whether the provider
// knows the client: it checks the client first, so only a complaint about the code means the rest is right.
func (a *app) checkProvider(ctx context.Context, s loginProvider) providerCheck {
	works, fails := true, false
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	provider, err := discoverProvider(ctx, s.Issuer)
	if err != nil {
		slog.Warn("Single sign-on test could not use the address", "error", err)
		return providerCheck{&fails, "Could not find an OpenID Connect provider at that address."}
	}
	if s.ClientID == "" || s.Secret == "" {
		return providerCheck{nil, "The address works. Enter the client ID and secret to check those too."}
	}
	// A redirect could take the secret to another server.
	client := http.Client{}
	if configured, ok := ctx.Value(oauth2.HTTPClient).(*http.Client); ok {
		client = *configured
	}
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	ctx = context.WithValue(ctx, oauth2.HTTPClient, &client)

	// Signing in works with either way of sending the secret, so the test tries both.
	var result providerCheck
	for _, style := range []oauth2.AuthStyle{oauth2.AuthStyleInHeader, oauth2.AuthStyleInParams} {
		config := a.oauthConfig(s, provider)
		config.Endpoint.AuthStyle = style
		_, err := config.Exchange(ctx, "made-up-test-code", oauth2.VerifierOption(oauth2.GenerateVerifier()))
		var refused *oauth2.RetrieveError
		var unreachable *url.Error
		switch {
		case err == nil:
			return providerCheck{&fails, "The sign-in address accepted a code that does not exist, so something is wrong with it."}
		case errors.As(err, &unreachable):
			return providerCheck{&fails, "The address works, but its sign-in address did not answer."}
		case !errors.As(err, &refused):
			return providerCheck{&fails, "The sign-in address gave an answer that makes no sense."}
		case refused.ErrorCode == "invalid_grant":
			return providerCheck{&works, ""}
		case refused.ErrorCode == "invalid_client" || refused.ErrorCode == "unauthorized_client" || refused.Response.StatusCode == 401:
			result = providerCheck{&fails, "The provider does not accept this client ID and secret."}
		case result.Reason != "":
			// The first way already said more.
		case refused.ErrorCode != "":
			code := []rune(refused.ErrorCode)
			result = providerCheck{nil, "The address works, but the client ID and secret could not be checked. The provider answered “" + string(code[:min(60, len(code))]) + "”."}
		default:
			result = providerCheck{&fails, "The sign-in address gave an answer that makes no sense, with status " + strconv.Itoa(refused.Response.StatusCode) + "."}
		}
	}
	return result
}

// disconnectUser removes one provider from someone else's account and signs them out everywhere. Your own is
// under Settings > Account, where it asks for your password.
func (a *app) disconnectUser(w http.ResponseWriter, r *http.Request, actor account) {
	id, ok := pathID(w, r, "user")
	if !ok {
		return
	}
	provider, ok := pathID(w, r, "provider")
	if !ok {
		return
	}
	if actor.ID == id {
		problem(w, 403, "Disconnect your own single sign-on under Settings > Account.")
		return
	}
	tx, err := a.db.BeginTx(r.Context(), nil)
	if err != nil {
		serverError(w, err)
		return
	}
	defer tx.Rollback()
	var user account
	err = tx.QueryRow(`SELECT `+accountColumns+` FROM users WHERE id=?`, id).Scan(user.fields()...)
	if errors.Is(err, sql.ErrNoRows) {
		problem(w, 404, "User not found")
		return
	}
	if err != nil {
		serverError(w, err)
		return
	}
	var name string
	err = tx.QueryRow(`SELECT p.name FROM `+currentConnections+` WHERE c.user_id=? AND p.id=?`, id, provider).Scan(&name)
	if errors.Is(err, sql.ErrNoRows) {
		problem(w, 404, notConnected)
		return
	}
	if err != nil {
		serverError(w, err)
		return
	}
	if !user.HasPassword {
		problem(w, 409, "Set a password first, or they can't get in.")
		return
	}
	if _, err := tx.Exec(`DELETE FROM sso_connections WHERE user_id=? AND provider_id=?`, id, provider); err != nil {
		serverError(w, err)
		return
	}
	for _, table := range []string{"pending_links", "sessions"} {
		if _, err := tx.Exec(`DELETE FROM `+table+` WHERE user_id=?`, id); err != nil {
			serverError(w, err)
			return
		}
	}
	if err := tx.Commit(); err != nil {
		serverError(w, err)
		return
	}
	slog.Info("Disconnected single sign-on", "username", user.Username, "provider", name, "by", actor.Username)
	w.WriteHeader(204)
}
