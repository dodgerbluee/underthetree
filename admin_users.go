package main

import (
	"database/sql"
	"errors"
	"net/http"
)

func (a *app) listAdminUsers(w http.ResponseWriter, r *http.Request, _ account) {
	rows, err := a.db.QueryContext(r.Context(), `SELECT id, username,
		EXISTS(SELECT 1 FROM instance_admin WHERE user_id=users.id),
		password IS NOT NULL,
		EXISTS(SELECT 1 FROM identities WHERE user_id=users.id)
		FROM users ORDER BY username`)
	users, err := collect(rows, err, func(row *sql.Rows, user *account) error {
		return row.Scan(&user.ID, &user.Username, &user.Admin, &user.HasPassword, &user.HasOIDC)
	})
	result(w, users, err)
}

func (a *app) deleteAdminUser(w http.ResponseWriter, r *http.Request, actor account) {
	id, ok := pathID(w, r, "user")
	if !ok {
		return
	}
	var input struct{ Username string }
	if !decode(w, r, &input) {
		return
	}
	tx, err := a.db.BeginTx(r.Context(), nil)
	if err != nil {
		serverError(w, err)
		return
	}
	defer tx.Rollback()
	var username string
	var admin, ownsData bool
	err = tx.QueryRow(`SELECT username, EXISTS(SELECT 1 FROM instance_admin WHERE user_id=users.id),
		EXISTS(SELECT 1 FROM groups WHERE owner=users.id) OR EXISTS(SELECT 1 FROM recipients WHERE owner=users.id)
		FROM users WHERE id=?`, id).Scan(&username, &admin, &ownsData)
	if errors.Is(err, sql.ErrNoRows) {
		problem(w, 404, "User not found")
		return
	}
	if err != nil {
		serverError(w, err)
		return
	}
	if input.Username != username {
		problem(w, 409, "The username changed. Refresh the users list before deleting it.")
		return
	}
	if admin || actor.ID == id {
		problem(w, 403, "The instance administrator cannot be deleted")
		return
	}
	if ownsData {
		problem(w, 409, "This account owns gift data. Its lists and recipients must be handled before the account can be deleted.")
		return
	}
	if _, err := tx.Exec(`INSERT INTO blocked_oidc_identities(issuer,subject)
		SELECT issuer,subject FROM identities WHERE user_id=? ON CONFLICT DO NOTHING`, id); err != nil {
		serverError(w, err)
		return
	}
	if _, err := tx.Exec(`INSERT INTO blocked_oidc_usernames(username) VALUES (?) ON CONFLICT DO NOTHING`, username); err != nil {
		serverError(w, err)
		return
	}
	_, err = tx.Exec(`DELETE FROM users WHERE id=?`, id)
	finish(w, tx, err)
}

// resetUserPassword sets a user's password and signs them out everywhere. It also gives SSO-only accounts a password.
func (a *app) resetUserPassword(w http.ResponseWriter, r *http.Request, actor account) {
	id, ok := pathID(w, r, "user")
	if !ok {
		return
	}
	var input struct{ Password string }
	if !decode(w, r, &input) {
		return
	}
	if !passwordLengthAllowed(input.Password) {
		problem(w, 400, "Use at least 10 characters and at most 256 bytes.")
		return
	}
	if actor.ID == id && actor.HasPassword {
		problem(w, 403, "Change your own password under Settings > User Details.")
		return
	}
	hash, err := passwordHash(input.Password)
	if err != nil {
		serverError(w, err)
		return
	}
	tx, err := a.db.BeginTx(r.Context(), nil)
	if err != nil {
		serverError(w, err)
		return
	}
	defer tx.Rollback()
	var changed int64
	err = tx.QueryRow(`UPDATE users SET password=? WHERE id=? RETURNING id`, hash, id).Scan(&changed)
	if errors.Is(err, sql.ErrNoRows) {
		problem(w, 404, "User not found")
		return
	}
	if err != nil {
		serverError(w, err)
		return
	}
	// Keep the administrator signed in when they add a password to their own account.
	current := ""
	if cookie, err := r.Cookie(sessionCookie); err == nil {
		current = tokenHash(cookie.Value)
	}
	_, err = tx.Exec(`DELETE FROM sessions WHERE user_id=? AND token<>?`, id, current)
	finish(w, tx, err)
}
