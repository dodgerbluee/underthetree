package main

import (
	"database/sql"
	"errors"
	"log/slog"
	"net/http"
)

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
	if err := a.newSession(w, r, id, nil); err != nil {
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
	mux.HandleFunc("GET /api/admin/providers", a.requireAdmin(a.listProviders))
	mux.HandleFunc("POST /api/admin/providers", a.requireAdmin(a.addProvider))
	mux.HandleFunc("PUT /api/admin/providers/{provider}", a.requireAdmin(a.changeProvider))
	mux.HandleFunc("DELETE /api/admin/providers/{provider}", a.requireAdmin(a.removeProvider))
	mux.HandleFunc("POST /api/admin/providers/test", a.requireAdmin(a.testLoginProvider))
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
	mux.HandleFunc("DELETE /api/admin/users/{user}/sso/{provider}", a.requireAdmin(a.disconnectUser))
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
