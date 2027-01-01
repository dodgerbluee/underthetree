package main

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"net/http"
	"time"
)

const connectCookie = "gift_connect"
const connectAge = 10 * time.Minute

var errAccountExists = errors.New("an account with this username already exists")
var errAlreadyConnected = errors.New("account is already connected to this provider")

// pendingLink is a first single sign-on whose username is already taken here. It is stored
// under the hash of a cookie, so only the browser that signed in can finish it.
type pendingLink struct {
	provider           loginProvider // as it was when the sign-in started
	subject            string
	userID             int64
	username, password string
	disabled, linked   bool
}

func (a *app) savePendingLink(w http.ResponseWriter, r *http.Request, userID int64, s loginProvider, subject string) error {
	token, err := randomToken()
	if err != nil {
		return err
	}
	tx, err := a.db.BeginTx(r.Context(), nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := checkProviderUnchanged(tx, s.ID, s.Revision); err != nil {
		return err
	}
	now := time.Now()
	if _, err := tx.Exec(`DELETE FROM pending_links WHERE expires<=? OR (provider_id=? AND subject=?)`, now.Unix(), s.ID, subject); err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT INTO pending_links(token,provider_id,revision,subject,user_id,expires) VALUES (?,?,?,?,?,?)`,
		tokenHash(token), s.ID, s.Revision, subject, userID, now.Add(connectAge).Unix()); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	a.cookie(w, connectCookie, token, int(connectAge.Seconds()))
	return nil
}

// pendingLink returns sql.ErrNoRows when this browser has nothing waiting.
func (a *app) pendingLink(r *http.Request) (pendingLink, error) {
	var l pendingLink
	cookie, err := r.Cookie(connectCookie)
	if err != nil {
		return l, sql.ErrNoRows
	}
	err = a.db.QueryRowContext(r.Context(), `SELECT `+providerColumns+`,l.subject,l.user_id,username,COALESCE(password,''),disabled,
  EXISTS(SELECT 1 FROM sso_connections c WHERE c.user_id=users.id AND c.provider_id=p.id AND c.issuer=p.issuer)
  FROM pending_links l JOIN users ON users.id=l.user_id JOIN sso_providers p ON p.id=l.provider_id AND p.revision=l.revision AND p.enabled
  WHERE token=? AND expires>?`, tokenHash(cookie.Value), time.Now().Unix()).
		Scan(append(l.provider.fields(), &l.subject, &l.userID, &l.username, &l.password, &l.disabled, &l.linked)...)
	return l, err
}

// refusal says why a password cannot connect this account, or is empty when it can.
func (p pendingLink) refusal() string {
	switch {
	case p.disabled:
		return "It is disabled, so it cannot be connected. Ask an administrator to enable it."
	case p.linked:
		return "It is already connected to someone else at " + p.provider.Name + ". Ask an administrator to disconnect that one first."
	case p.password == "":
		return "It has no password, so it cannot be connected. Ask an administrator to set one."
	}
	return ""
}

func (a *app) finishConnect(w http.ResponseWriter, r *http.Request) {
	var input struct{ Password string }
	if !decode(w, r, &input) {
		return
	}
	expired := func() {
		a.cookie(w, connectCookie, "", -1)
		problem(w, http.StatusGone, "This took too long or was already used. Sign in with single sign-on again.")
	}
	p, err := a.pendingLink(r)
	if errors.Is(err, sql.ErrNoRows) {
		expired()
		return
	}
	if err != nil {
		serverError(w, err)
		return
	}
	if message := p.refusal(); message != "" {
		problem(w, 403, message)
		return
	}
	if input.Password == "" {
		problem(w, 400, "Enter the password for this account.")
		return
	}
	if len(input.Password) > 256 {
		problem(w, 401, "Incorrect password.")
		return
	}
	if !a.allowPasswordAttempt(r, p.username) {
		slog.Warn("Sign-in blocked after too many attempts", "address", clientAddress(r))
		problem(w, 429, "Too many attempts. Try again in a minute.")
		return
	}
	valid, err := validPassword(input.Password, p.password)
	if err != nil {
		serverError(w, err)
		return
	}
	if !valid {
		slog.Warn("Sign-in failed", "address", clientAddress(r))
		problem(w, 401, "Incorrect password.")
		return
	}
	cookie, _ := r.Cookie(connectCookie)
	err = a.connectPending(r.Context(), tokenHash(cookie.Value), p)
	if errors.Is(err, sql.ErrNoRows) || errors.Is(err, errProviderChanged) {
		expired()
		return
	}
	if errors.Is(err, errIdentityInUse) || errors.Is(err, errAlreadyConnected) {
		problem(w, 409, "This account or this single sign-on login was just connected to another. Ask an administrator.")
		return
	}
	if err != nil {
		serverError(w, err)
		return
	}
	slog.Info("Connected single sign-on", "username", p.username, "provider", p.provider.Name, "address", clientAddress(r))
	a.cookie(w, connectCookie, "", -1)
	if err := a.newSession(w, r, p.userID, &p.provider); errors.Is(err, errProviderChanged) || errors.Is(err, errAccountDisabled) {
		problem(w, 409, "The account is connected, but sign-in settings changed. Sign in again.")
		return
	} else if err != nil {
		serverError(w, err)
		return
	}
	a.auth.attempts.remember(p.username, clientAddress(r))
	w.WriteHeader(204)
}

// connectPending uses up the waiting sign-in and attaches it, or changes nothing.
func (a *app) connectPending(ctx context.Context, token string, p pendingLink) error {
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := checkProviderUnchanged(tx, p.provider.ID, p.provider.Revision); err != nil {
		return err
	}
	// The row is gone if it was used, or if the account changed since the password was checked.
	var userID int64
	if err := tx.QueryRow(`DELETE FROM pending_links WHERE token=? AND expires>? RETURNING user_id`, token, time.Now().Unix()).Scan(&userID); err != nil {
		return err
	}
	var linked bool
	if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM sso_connections WHERE user_id=? AND provider_id=? AND issuer=?)`, userID, p.provider.ID, p.provider.Issuer).Scan(&linked); err != nil {
		return err
	}
	if linked {
		return errAlreadyConnected
	}
	if err := attachIdentity(tx, userID, p.provider, p.subject); err != nil {
		return err
	}
	return tx.Commit()
}

func (a *app) cancelConnect(w http.ResponseWriter, r *http.Request) {
	if cookie, err := r.Cookie(connectCookie); err == nil {
		if _, err := a.db.ExecContext(r.Context(), `DELETE FROM pending_links WHERE token=?`, tokenHash(cookie.Value)); err != nil {
			serverError(w, err)
			return
		}
	}
	a.cookie(w, connectCookie, "", -1)
	w.WriteHeader(204)
}
