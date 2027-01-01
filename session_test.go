package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const memberPassword = "a-member-password"

// signedIn adds a person and signs them in through the handler.
func signedIn(t *testing.T, a *app, h http.Handler, username string) *http.Cookie {
	t.Helper()
	hash, err := passwordHash(memberPassword)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.Exec(`INSERT INTO users(username,password,instance_admin) VALUES (?,?,NOT EXISTS(SELECT 1 FROM users))`, username, hash); err != nil {
		t.Fatal(err)
	}
	return sessionFrom(t, request(t, h, "POST", "/api/auth/login", `{"username":"`+username+`","password":"`+memberPassword+`"}`, nil, 204))
}

func TestUnusedSessionsEnd(t *testing.T) {
	a := testApp(t)
	h := a.handler(t.TempDir())
	robin := signedIn(t, a, h, "robin")
	lastUse := func(ago time.Duration) {
		t.Helper()
		if _, err := a.db.Exec(`UPDATE sessions SET used=?`, time.Now().Add(-ago).Unix()); err != nil {
			t.Fatal(err)
		}
	}
	age := func() time.Duration {
		t.Helper()
		var used int64
		if err := a.db.QueryRow(`SELECT used FROM sessions`).Scan(&used); err != nil {
			t.Fatal(err)
		}
		return time.Since(time.Unix(used, 0))
	}

	lastUse(time.Minute)
	request(t, h, "GET", "/api/groups", "", robin, 200)
	if age() < 50*time.Second {
		t.Fatal("the last use was written again within minutes")
	}
	lastUse(11 * time.Hour)
	request(t, h, "GET", "/api/admin/logs", "", robin, 200)
	if age() < 10*time.Hour {
		t.Fatal("the log page refreshing by itself counted as use")
	}
	request(t, h, "GET", "/api/groups", "", robin, 200)
	if age() > time.Minute {
		t.Fatal("using the app did not keep the session")
	}
	lastUse(12*time.Hour + time.Minute)
	request(t, h, "GET", "/api/groups", "", robin, 401)

	// Use does not stretch a session past its 7 days.
	lastUse(0)
	request(t, h, "GET", "/api/groups", "", robin, 200)
	if _, err := a.db.Exec(`UPDATE sessions SET expires=unixepoch()-1`); err != nil {
		t.Fatal(err)
	}
	request(t, h, "GET", "/api/groups", "", robin, 401)
}

func TestUpgradeKeepsPeopleSignedIn(t *testing.T) {
	path := filepath.Join(t.TempDir(), "christmas.db")
	db, err := openDatabase(path)
	if err != nil {
		t.Fatal(err)
	}
	// Back to how version 4 left it.
	if _, err := db.Exec(`ALTER TABLE sessions DROP COLUMN used; DELETE FROM goose_db_version WHERE version_id>=5;
		INSERT INTO users(id,username) VALUES (1,'robin'); INSERT INTO sessions VALUES (?,1,unixepoch()+3600)`, tokenHash("open")); err != nil {
		t.Fatal(err)
	}
	db.Close()
	if db, err = openDatabase(path); err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	a := &app{db: db, auth: authConfig{origin: "https://gifts.test"}, logs: &logBuffer{}}
	request(t, a.handler(t.TempDir()), "GET", "/api/groups", "", &http.Cookie{Name: sessionCookie, Value: "open"}, 200)
}

// Each request passes the administrator check before either changes anything.
func TestAdminsCannotRemoveEachOther(t *testing.T) {
	a := testApp(t)
	h := a.handler(t.TempDir())
	signedIn(t, a, h, "robin")
	signedIn(t, a, h, "sam")
	if _, err := a.db.Exec(`UPDATE users SET instance_admin=1`); err != nil {
		t.Fatal(err)
	}
	robin, sam := account{ID: 1, Username: "robin", Admin: true}, account{ID: 2, Username: "sam", Admin: true}
	call := func(handler route, actor account, target, body string) int {
		r := httptest.NewRequest("PUT", "/", strings.NewReader(body))
		r.SetPathValue("user", target)
		w := httptest.NewRecorder()
		handler(w, r, actor)
		return w.Code
	}
	for name, second := range map[string]func() int{
		"demote": func() int { return call(a.updateAdminUser, sam, "1", `{"username":"robin"}`) },
		"disable": func() int {
			return call(a.updateAdminUser, sam, "1", `{"username":"robin","admin":true,"disabled":true}`)
		},
		"delete": func() int { return call(a.deleteAdminUser, sam, "1", `{"username":"robin"}`) },
	} {
		if code := call(a.updateAdminUser, robin, "2", `{"username":"sam"}`); code != 204 {
			t.Fatalf("%s: the first change got %d", name, code)
		}
		if code := second(); code != 409 {
			t.Errorf("%s: the last administrator was removed: %d", name, code)
		}
		if _, err := a.db.Exec(`UPDATE users SET instance_admin=1, disabled=0`); err != nil {
			t.Fatal(err)
		}
	}
}

func TestChangesNeedTheTokenOfTheSession(t *testing.T) {
	a := testApp(t)
	h := a.handler(t.TempDir())
	robin, sam := signedIn(t, a, h, "robin"), signedIn(t, a, h, "sam")
	tokenOf := func(cookie *http.Cookie) string {
		t.Helper()
		var session struct{ CSRFToken string }
		if err := json.Unmarshal(request(t, h, "GET", "/api/auth/session", "", cookie, 200).Body.Bytes(), &session); err != nil {
			t.Fatal(err)
		}
		return session.CSRFToken
	}
	if tokenOf(robin) == "" || tokenOf(robin) == tokenOf(sam) || tokenOf(nil) != "" {
		t.Fatal("each session needs a token of its own, and nobody else gets one")
	}
	send := func(path, body, token string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", path, strings.NewReader(body))
		r.Header.Set("Origin", "https://gifts.test")
		r.AddCookie(robin)
		if token != "" {
			r.Header.Set("X-CSRF-Token", token)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	const family = `{"name":"Family"}`
	for name, token := range map[string]string{"none": "", "made up": "x", "another person's": tokenOf(sam), "the cookie itself": robin.Value, "what the database holds": tokenHash(robin.Value)} {
		for _, path := range []string{"/api/groups", "/api/auth/logout"} {
			if w := send(path, family, token); w.Code != 403 || !strings.Contains(w.Body.String(), `"csrf"`) {
				t.Errorf("%s with %s token: %d %s", path, name, w.Code, w.Body)
			}
		}
	}
	if w := send("/api/groups", family, tokenOf(robin)); w.Code != 201 {
		t.Fatalf("the right token: %d %s", w.Code, w.Body)
	}
	// Signing in works from a page that holds an old cookie.
	if w := send("/api/auth/login", `{"username":"sam","password":"`+memberPassword+`"}`, ""); w.Code != 204 {
		t.Fatalf("signing in again: %d %s", w.Code, w.Body)
	}
}
