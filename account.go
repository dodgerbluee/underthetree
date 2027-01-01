package main

import (
	"bytes"
	"database/sql"
	"errors"
	"image/jpeg"
	"io"
	"net/http"
	"net/mail"
	"strings"
	"unicode"
	"unicode/utf8"
)

func (a *app) accountAvatar(w http.ResponseWriter, r *http.Request, user account) {
	a.sendAvatar(w, r, user.ID)
}

func (a *app) sendAvatar(w http.ResponseWriter, r *http.Request, userID int64) {
	var avatar []byte
	err := a.db.QueryRowContext(r.Context(), `SELECT avatar FROM account_preferences WHERE user_id=? AND avatar IS NOT NULL`, userID).Scan(&avatar)
	if errors.Is(err, sql.ErrNoRows) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		serverError(w, err)
		return
	}
	w.Header().Set("Content-Type", "image/jpeg")
	_, _ = w.Write(avatar)
}

func (a *app) updateAvatar(w http.ResponseWriter, r *http.Request, user account) {
	var avatar any
	if r.Method == http.MethodPut {
		data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 64*1024))
		if err != nil {
			problem(w, 400, "Choose a valid avatar image.")
			return
		}
		config, err := jpeg.DecodeConfig(bytes.NewReader(data))
		if err != nil || config.Width != 128 || config.Height != 128 {
			problem(w, 400, "Choose a valid avatar image.")
			return
		}
		image, err := jpeg.Decode(bytes.NewReader(data))
		if err != nil {
			problem(w, 400, "Choose a valid avatar image.")
			return
		}
		var encoded bytes.Buffer
		if err := jpeg.Encode(&encoded, image, &jpeg.Options{Quality: 85}); err != nil {
			serverError(w, err)
			return
		}
		avatar = encoded.Bytes()
	}
	if _, err := a.db.ExecContext(r.Context(), `INSERT INTO account_preferences(user_id,avatar) VALUES(?,?)
 ON CONFLICT(user_id) DO UPDATE SET avatar=excluded.avatar`, user.ID, avatar); err != nil {
		serverError(w, err)
		return
	}
	w.WriteHeader(204)
}

// profileInput is what a person, or an administrator for them, can change about an account.
type profileInput struct {
	DisplayName string
	Username    string
	Email       string
}

func (p *profileInput) check() string {
	p.DisplayName, p.Username, p.Email = strings.TrimSpace(p.DisplayName), strings.TrimSpace(p.Username), strings.TrimSpace(p.Email)
	if !usernamePattern.MatchString(p.Username) {
		return "Use up to 40 letters, numbers, dots, dashes or underscores for the username, starting with a letter or number."
	}
	if utf8.RuneCountInString(p.DisplayName) > 80 || strings.ContainsFunc(p.DisplayName, unicode.IsControl) {
		return "Use a name of up to 80 characters."
	}
	if p.Email != "" {
		parsed, err := mail.ParseAddress(p.Email)
		if err != nil || parsed.Address != p.Email || len(p.Email) > 254 {
			return "Enter a valid email address, or leave it blank."
		}
	}
	return ""
}

func (a *app) updateProfile(w http.ResponseWriter, r *http.Request, user account) {
	var input struct {
		profileInput
		Password string
	}
	if !decode(w, r, &input) {
		return
	}
	if message := input.check(); message != "" {
		problem(w, 400, message)
		return
	}
	if input.Username != user.Username || input.Email != user.Email {
		if _, ok := a.confirmAccountPassword(w, r, user, input.Password); !ok {
			return
		}
	}
	var changed int64
	err := a.db.QueryRowContext(r.Context(), `UPDATE users SET username=?, display_name=?, email=? WHERE id=?
 AND NOT EXISTS (SELECT 1 FROM users WHERE username=? AND id<>?) RETURNING id`,
		input.Username, input.DisplayName, input.Email, user.ID, input.Username, user.ID).Scan(&changed)
	if errors.Is(err, sql.ErrNoRows) {
		problem(w, 409, "That username is already in use.")
		return
	}
	if err != nil {
		serverError(w, err)
		return
	}
	w.WriteHeader(204)
}

// confirmAccountPassword asks people for their own password before anything that could
// outlast a stolen session. An account without one is refused, never waved through.
func (a *app) confirmAccountPassword(w http.ResponseWriter, r *http.Request, user account, password string) (string, bool) {
	if !user.HasPassword {
		message := "Your account has no password to confirm this with. Ask an administrator to set one."
		if user.Admin {
			message = "Your account has no password to confirm this with. Ask another administrator to set one, or use the reset command."
		}
		problem(w, 403, message)
		return "", false
	}
	if password == "" {
		problem(w, 400, "Enter your current password.")
		return "", false
	}
	if len(password) > 256 {
		problem(w, 400, "Incorrect current password.")
		return "", false
	}
	if !a.allowConfirmation(r) {
		problem(w, 429, "Too many attempts. Try again in a minute.")
		return "", false
	}
	var stored sql.NullString
	if err := a.db.QueryRowContext(r.Context(), `SELECT password FROM users WHERE id=?`, user.ID).Scan(&stored); err != nil {
		serverError(w, err)
		return "", false
	}
	valid, err := validPassword(password, stored.String)
	if err != nil {
		serverError(w, err)
		return "", false
	}
	if !valid {
		problem(w, 400, "Incorrect current password.")
		return "", false
	}
	return stored.String, true
}

func (a *app) updatePassword(w http.ResponseWriter, r *http.Request, user account) {
	var input struct{ Current, Password string }
	if !decode(w, r, &input) {
		return
	}
	if !passwordLengthAllowed(input.Password) {
		problem(w, 400, "Use at least 10 characters and at most 256 bytes.")
		return
	}
	previous, ok := a.confirmAccountPassword(w, r, user, input.Current)
	if !ok {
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
	err = tx.QueryRow(`UPDATE users SET password=? WHERE id=? AND password=? RETURNING id`, hash, user.ID, previous).Scan(&changed)
	if errors.Is(err, sql.ErrNoRows) {
		problem(w, 409, "Your password changed. Sign in again.")
		return
	}
	if err != nil {
		serverError(w, err)
		return
	}
	finish(w, tx, endOtherSessions(tx, r, user.ID))
}

// endOtherSessions signs a user out everywhere except the browser making this request.
func endOtherSessions(tx *sql.Tx, r *http.Request, userID int64) error {
	current := ""
	if cookie, err := r.Cookie(sessionCookie); err == nil {
		current = tokenHash(cookie.Value)
	}
	_, err := tx.Exec(`DELETE FROM sessions WHERE user_id=? AND token<>?`, userID, current)
	return err
}
