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
var errAlreadyConnected = errors.New("account already has a single sign-on login")

// pendingLink is a first single sign-on whose username is already taken here. It is stored
// under the hash of a cookie, so only the browser that signed in can finish it.
type pendingLink struct {
	issuer, subject    string
	userID, revision   int64
	username, password string
	disabled, linked   bool
}

func (a *app) savePendingLink(w http.ResponseWriter, r *http.Request, userID, revision int64, issuer, subject string) error {
	token, err := randomToken()
	if err != nil {
		return err
	}
	now := time.Now()
	if _, err := a.db.ExecContext(r.Context(), `DELETE FROM pending_links WHERE expires<=? OR (issuer=? AND subject=?)`, now.Unix(), issuer, subject); err != nil {
		return err
	}
	if _, err := a.db.ExecContext(r.Context(), `INSERT INTO pending_links(token,issuer,subject,user_id,revision,expires) VALUES (?,?,?,?,?,?)`,
		tokenHash(token), issuer, subject, userID, revision, now.Add(connectAge).Unix()); err != nil {
		return err
	}
	a.cookie(w, connectCookie, token, int(connectAge.Seconds()))
	return nil
}

// pendingLink returns sql.ErrNoRows when this browser has nothing waiting.
func (a *app) pendingLink(r *http.Request, s loginSettings) (pendingLink, error) {
	var p pendingLink
	cookie, err := r.Cookie(connectCookie)
	if err != nil || !s.Enabled {
		return p, sql.ErrNoRows
	}
	err = a.db.QueryRowContext(r.Context(), `SELECT issuer,subject,user_id,revision,username,COALESCE(password,''),disabled,
  EXISTS(SELECT 1 FROM identities WHERE identities.user_id=users.id)
  FROM pending_links JOIN users ON users.id=user_id WHERE token=? AND expires>? AND revision=?`, tokenHash(cookie.Value), time.Now().Unix(), s.Revision).
		Scan(&p.issuer, &p.subject, &p.userID, &p.revision, &p.username, &p.password, &p.disabled, &p.linked)
	return p, err
}

// refusal says why a password cannot connect this account, or is empty when it can.
func (p pendingLink) refusal() string {
	switch {
	case p.disabled:
		return "It is disabled, so it cannot be connected. Ask an administrator to enable it."
	case p.linked:
		return "It is already connected to another single sign-on login. Ask an administrator to disconnect that one first."
	case p.password == "":
		return "It has no password, so it cannot be connected. Ask an administrator to set one."
	}
	return ""
}

func (a *app) finishConnect(w http.ResponseWriter, r *http.Request) {
	s, err := a.settings(r.Context())
	if err != nil {
		serverError(w, err)
		return
	}
	var input struct{ Password string }
	if !decode(w, r, &input) {
		return
	}
	expired := func() {
		a.cookie(w, connectCookie, "", -1)
		problem(w, http.StatusGone, "This took too long or was already used. Sign in with single sign-on again.")
	}
	p, err := a.pendingLink(r, s)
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
	if errors.Is(err, sql.ErrNoRows) || errors.Is(err, errLoginSettingsChanged) {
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
	slog.Info("Connected single sign-on", "username", p.username, "address", clientAddress(r))
	a.cookie(w, connectCookie, "", -1)
	if err := a.newSession(w, r, p.userID, p.revision); errors.Is(err, errLoginSettingsChanged) || errors.Is(err, errAccountDisabled) {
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
	if err := checkLoginRevision(tx, p.revision); err != nil {
		return err
	}
	// The row is gone if it was used, or if the account changed since the password was checked.
	var userID int64
	if err := tx.QueryRow(`DELETE FROM pending_links WHERE token=? AND expires>? RETURNING user_id`, token, time.Now().Unix()).Scan(&userID); err != nil {
		return err
	}
	var linked bool
	if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM identities WHERE user_id=?)`, userID).Scan(&linked); err != nil {
		return err
	}
	if linked {
		return errAlreadyConnected
	}
	if err := attachIdentity(tx, userID, p.issuer, p.subject); err != nil {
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
