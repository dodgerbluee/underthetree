package main

import (
	"database/sql"
	"errors"
	"log/slog"
	"net/http"
)

func (a *app) listAdminUsers(w http.ResponseWriter, r *http.Request, _ account) {
	rows, err := a.db.QueryContext(r.Context(), `SELECT `+accountColumns+` FROM users ORDER BY username`)
	users, err := collect(rows, err, func(row *sql.Rows, user *account) error { return row.Scan(user.fields()...) })
	if err != nil {
		serverError(w, err)
		return
	}
	connections, err := a.connections(r.Context(), 0)
	for i := range users {
		users[i].Connections = append([]connection{}, connections[users[i].ID]...)
	}
	result(w, users, err)
}

const lastAdminMessage = "Someone has to stay an administrator. Reload the page and try again."

// adminRemains is checked after a change and before it is committed. Nobody can remove their
// own role, but two administrators could remove each other's at the same moment.
func adminRemains(tx *sql.Tx) (remains bool, err error) {
	err = tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM users WHERE instance_admin AND NOT disabled)`).Scan(&remains)
	return remains, err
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
	var ownsData bool
	err = tx.QueryRow(`SELECT username,
		EXISTS(SELECT 1 FROM groups WHERE owner=users.id) OR EXISTS(SELECT 1 FROM recipients WHERE owner=users.id)
		FROM users WHERE id=?`, id).Scan(&username, &ownsData)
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
	if actor.ID == id {
		problem(w, 403, "You cannot delete your own account.")
		return
	}
	if ownsData {
		problem(w, 409, "This person has gift lists, which would be lost. Disable the account instead.")
		return
	}
	if _, err := tx.Exec(`INSERT INTO blocked_oidc_identities(issuer,subject)
		SELECT issuer,subject FROM sso_connections WHERE user_id=? ON CONFLICT DO NOTHING`, id); err != nil {
		serverError(w, err)
		return
	}
	if _, err := tx.Exec(`INSERT INTO blocked_oidc_usernames(username) VALUES (?) ON CONFLICT DO NOTHING`, username); err != nil {
		serverError(w, err)
		return
	}
	if _, err := tx.Exec(`DELETE FROM users WHERE id=?`, id); err != nil {
		serverError(w, err)
		return
	}
	if remains, err := adminRemains(tx); err != nil {
		serverError(w, err)
		return
	} else if !remains {
		problem(w, 409, lastAdminMessage)
		return
	}
	if err := tx.Commit(); err != nil {
		serverError(w, err)
		return
	}
	slog.Info("User deleted", "username", username)
	w.WriteHeader(204)
}

// resetUserPassword sets a user's password and signs them out everywhere. It also gives other SSO-only accounts a password.
func (a *app) resetUserPassword(w http.ResponseWriter, r *http.Request, actor account) {
	id, ok := pathID(w, r, "user")
	if !ok {
		return
	}
	var input struct{ Password, Current string }
	if !decode(w, r, &input) {
		return
	}
	if !passwordLengthAllowed(input.Password) {
		problem(w, 400, "Use at least 10 characters and at most 256 bytes.")
		return
	}
	if actor.ID == id && actor.HasPassword {
		problem(w, 403, "Change your own password under Settings > Account.")
		return
	}
	if _, ok := a.confirmAccountPassword(w, r, actor, input.Current); !ok {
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
	finish(w, tx, endOtherSessions(tx, r, id))
}

// updateAdminUser saves everything in the edit user form. A blank password keeps the current one.
func (a *app) updateAdminUser(w http.ResponseWriter, r *http.Request, actor account) {
	id, ok := pathID(w, r, "user")
	if !ok {
		return
	}
	var input struct {
		profileInput
		Password, Current string
		Admin, Disabled   bool
	}
	if !decode(w, r, &input) {
		return
	}
	if message := input.check(); message != "" {
		problem(w, 400, message)
		return
	}
	if actor.ID == id && (input.Disabled || !input.Admin) {
		problem(w, 403, "You cannot disable your own account or remove your own administrator role.")
		return
	}
	if input.Password != "" {
		if actor.ID == id && actor.HasPassword {
			problem(w, 403, "Change your own password under Settings > Account.")
			return
		}
		if !passwordLengthAllowed(input.Password) {
			problem(w, 400, "Use a password of at least 10 characters and at most 256 bytes.")
			return
		}
	}
	var admin bool
	err := a.db.QueryRowContext(r.Context(), `SELECT instance_admin FROM users WHERE id=?`, id).Scan(&admin)
	if errors.Is(err, sql.ErrNoRows) {
		problem(w, 404, "User not found")
		return
	}
	if err != nil {
		serverError(w, err)
		return
	}
	confirm := input.Password != "" || input.Admin && !admin
	if confirm {
		if _, ok := a.confirmAccountPassword(w, r, actor, input.Current); !ok {
			return
		}
	}
	var hash sql.NullString
	if input.Password != "" {
		value, err := passwordHash(input.Password)
		if err != nil {
			serverError(w, err)
			return
		}
		hash = sql.NullString{String: value, Valid: true}
	}
	tx, err := a.db.BeginTx(r.Context(), nil)
	if err != nil {
		serverError(w, err)
		return
	}
	defer tx.Rollback()
	var before account
	err = tx.QueryRow(`SELECT `+accountColumns+` FROM users WHERE id=?`, id).Scan(before.fields()...)
	if errors.Is(err, sql.ErrNoRows) {
		problem(w, 404, "User not found")
		return
	}
	if err != nil {
		serverError(w, err)
		return
	}
	// Someone else may have removed the role since it was read above.
	if input.Admin && !before.Admin && !confirm {
		problem(w, 409, "This person changed. Reload the page and try again.")
		return
	}
	var changed int64
	err = tx.QueryRow(`UPDATE users SET username=?, display_name=?, email=?, instance_admin=?, disabled=?, password=COALESCE(?,password)
		WHERE id=? AND NOT EXISTS(SELECT 1 FROM users WHERE username=? AND id<>?) RETURNING id`,
		input.Username, input.DisplayName, input.Email, input.Admin, input.Disabled, hash, id, input.Username, id).Scan(&changed)
	if errors.Is(err, sql.ErrNoRows) {
		problem(w, 409, "That username is already in use.")
		return
	}
	if err != nil {
		serverError(w, err)
		return
	}
	if remains, err := adminRemains(tx); err != nil {
		serverError(w, err)
		return
	} else if !remains {
		problem(w, 409, lastAdminMessage)
		return
	}
	if hash.Valid || input.Disabled != before.Disabled || input.Admin != before.Admin {
		if err := endOtherSessions(tx, r, id); err != nil {
			serverError(w, err)
			return
		}
	}
	if err := tx.Commit(); err != nil {
		serverError(w, err)
		return
	}
	slog.Info("User changed", "username", input.Username, "administrator", input.Admin, "disabled", input.Disabled, "new password", hash.Valid)
	w.WriteHeader(204)
}
