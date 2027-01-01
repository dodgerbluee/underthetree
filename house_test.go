package main

import (
	"bytes"
	"context"
	"database/sql"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// The tables as version 0.x created them, for upgrade tests.
func oldDatabase(t *testing.T, rows string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "christmas.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(schema + rows); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestUpgradeKeepsDataAndBacksUp(t *testing.T) {
	path := oldDatabase(t, `
		INSERT INTO users(id,username,password) VALUES (1,'first','hash-1'),(2,'boss','hash-2');
		INSERT INTO instance_admin(id,user_id) VALUES (1,2);
		INSERT INTO login_settings(id,password_enabled,oidc_enabled,issuer,client_id,client_secret) VALUES (1,0,1,'https://id.example.com','client','plain-secret');
		INSERT INTO account_preferences(user_id,theme,avatar) VALUES (2,'dark',x'01');
		INSERT INTO groups VALUES (1,2,'Family'); INSERT INTO lists VALUES (1,2,1,2026);
		INSERT INTO recipients VALUES (1,2,'Sam'); INSERT INTO gifts(id,list_id,owner,recipient_id,name,status) VALUES (1,1,2,1,'Book','Wrapped');`)
	db, err := openDatabase(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	a := &app{db: db, key: make([]byte, 32), logs: &logBuffer{}}
	if err := a.configureAuth(context.Background()); err != nil {
		t.Fatal(err)
	}
	var admins, name, password, gift string
	if err := db.QueryRow(`SELECT (SELECT group_concat(username) FROM users WHERE instance_admin), username, password,
		(SELECT name FROM gifts) FROM users WHERE id=1`).Scan(&admins, &name, &password, &gift); err != nil {
		t.Fatal(err)
	}
	if admins != "boss" || name != "first" || password != "hash-1" || gift != "Book" {
		t.Fatalf("after upgrade: %q %q %q %q", admins, name, password, gift)
	}
	s, err := a.provider(context.Background(), 1)
	if err != nil || s.Secret != "plain-secret" || !s.Enabled {
		t.Fatalf("sign-in settings were not kept: %v", err)
	}
	var stored string
	if err := db.QueryRow(`SELECT client_secret FROM sso_providers`).Scan(&stored); err != nil || strings.Contains(stored, "plain-secret") {
		t.Fatal("the client secret is still readable in the database")
	}
	if err := a.scrub(context.Background()); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{path, path + "-wal"} {
		if data, _ := os.ReadFile(file); bytes.Contains(data, []byte("plain-secret")) {
			t.Fatalf("the client secret is still readable in %s", filepath.Base(file))
		}
	}

	copies, _ := filepath.Glob(path + ".before-v*")
	if len(copies) != 1 {
		t.Fatalf("backups: %v", copies)
	}
	info, err := os.Stat(copies[0])
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("backup permissions: %v %v", info.Mode(), err)
	}
	old, err := sql.Open("sqlite", copies[0])
	if err != nil {
		t.Fatal(err)
	}
	defer old.Close()
	if err := old.QueryRow(`SELECT theme FROM account_preferences JOIN instance_admin USING(user_id)`).Scan(&name); err != nil || name != "dark" {
		t.Fatalf("backup is not the old database: %q %v", name, err)
	}

	// Opening it again changes nothing and makes no new copy.
	db.Close()
	again, err := openDatabase(path)
	if err != nil {
		t.Fatal(err)
	}
	again.Close()
	if copies, _ := filepath.Glob(path + ".before-v*"); len(copies) != 1 {
		t.Fatalf("backups after a second start: %v", copies)
	}
}

func TestSecretKey(t *testing.T) {
	used := false
	inUse := func() (bool, error) { return used, nil }
	path := filepath.Join(t.TempDir(), "secret.key")
	key, err := loadKey(path, inUse)
	if err != nil {
		t.Fatal(err)
	}
	again, err := loadKey(path, inUse)
	if err != nil || string(again) != string(key) {
		t.Fatalf("key changed between starts: %v", err)
	}
	a := &app{key: key}
	sealed, err := a.seal("hunter2")
	if err != nil {
		t.Fatal(err)
	}
	if plain, err := a.unseal(sealed); err != nil || plain != "hunter2" {
		t.Fatalf("got %q, %v", plain, err)
	}
	other := &app{key: make([]byte, 32)}
	if _, err := other.unseal(sealed); err == nil {
		t.Fatal("another key opened the secret")
	}
	if err := os.WriteFile(path, []byte("short"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadKey(path, inUse); err == nil {
		t.Fatal("a damaged key was accepted")
	}
	// A full disk can leave an empty file.
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	used = true
	if _, err := loadKey(path, inUse); err == nil {
		t.Fatal("a lost key was silently replaced")
	}
	used = false
	if key, err := loadKey(path, inUse); err != nil || len(key) != 32 {
		t.Fatalf("an empty key file stopped the app: %v", err)
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0600 || info.Size() != 32 {
		t.Fatalf("new key file: %v %v", info, err)
	}
}

func TestClientAddress(t *testing.T) {
	for _, test := range []struct{ peer, forwarded, want string }{
		{"203.0.113.5:1", "", "203.0.113.5"},
		{"203.0.113.5:1", "198.51.100.1", "203.0.113.5"}, // not a proxy of ours
		{"172.18.0.2:1", "198.51.100.1", "198.51.100.1"},
		{"172.18.0.2:1", "1.1.1.1, 198.51.100.1", "198.51.100.1"}, // the left is whatever the caller sent
		{"172.18.0.2:1", "198.51.100.1, 172.18.0.9", "198.51.100.1"},
		{"172.18.0.2:1", "192.168.1.20", "192.168.1.20"},
		{"172.18.0.2:1", "1.1.1.1, 192.168.1.20", "1.1.1.1"},
		{"172.18.0.2:1", "nonsense", "172.18.0.2"},
		{"[::ffff:172.18.0.2]:1", "2001:db8:1:2:3::4", "2001:db8:1:2::/64"},
	} {
		r := httptest.NewRequest("GET", "/", nil)
		r.RemoteAddr = test.peer
		if test.forwarded != "" {
			r.Header.Set("X-Forwarded-For", test.forwarded)
		}
		if got := clientAddress(r); got != test.want {
			t.Errorf("%s via %q: got %s, want %s", test.peer, test.forwarded, got, test.want)
		}
	}
}

func TestSignInLimits(t *testing.T) {
	a := testApp(t)
	h := a.handler(t.TempDir())
	try := func(address, username string) int {
		r := httptest.NewRequest("POST", "/api/auth/login", strings.NewReader(`{"username":"`+username+`","password":"wrong"}`))
		r.Header.Set("Origin", "https://gifts.test")
		r.RemoteAddr = "172.18.0.2:1"
		r.Header.Set("X-Forwarded-For", address)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code
	}
	for range attemptsPerAddress {
		if got := try("198.51.100.1", "alex"); got != 401 {
			t.Fatalf("got %d", got)
		}
	}
	if got := try("198.51.100.1", "sam"); got != 429 {
		t.Fatalf("one address was not limited: %d", got)
	}
	if got := try("198.51.100.2", "sam"); got != 401 {
		t.Fatalf("one person's mistakes blocked another: %d", got)
	}
	for i := attemptsPerAddress; i < attemptsPerAccount; i++ {
		a.auth.attempts.allow(&a.auth.attempts.accounts, "alex", attemptsPerAccount)
	}
	if got := try("198.51.100.3", "ALEX"); got != 429 {
		t.Fatalf("one account was not limited across addresses: %d", got)
	}
}

func TestManagingUsers(t *testing.T) {
	a := testApp(t)
	hash, err := passwordHash("managing-users")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.Exec(`INSERT INTO users(id,username,password,instance_admin) VALUES (1,'owner',?,1),(2,'alex',?,0)`, hash, hash); err != nil {
		t.Fatal(err)
	}
	h := a.handler(t.TempDir())
	login := func(name string, status int) *httptest.ResponseRecorder {
		return request(t, h, "POST", "/api/auth/login", `{"username":"`+name+`","password":"managing-users"}`, nil, status)
	}
	owner, alex := sessionFrom(t, login("owner", 204)), sessionFrom(t, login("alex", 204))
	const route = "/api/admin/users/"
	request(t, h, "PUT", route+"2", `{"username":"alex","admin":true}`, alex, 403)
	request(t, h, "GET", "/api/admin/logs", "", alex, 403)
	request(t, h, "PUT", route+"1", `{"username":"owner","admin":false}`, owner, 403)
	request(t, h, "PUT", route+"1", `{"username":"owner","admin":true,"disabled":true}`, owner, 403)
	request(t, h, "PUT", route+"2", `{"username":"OWNER"}`, owner, 409)
	request(t, h, "PUT", route+"2", `{"username":"alex","email":"not an address"}`, owner, 400)
	request(t, h, "PUT", route+"9", `{"username":"nobody"}`, owner, 404)

	// A new name leaves the person signed in. Disabling signs them out and keeps them out.
	request(t, h, "PUT", route+"2", `{"displayName":"Alex R","username":"alex","email":"alex@example.com"}`, owner, 204)
	if got := request(t, h, "GET", "/api/auth/session", "", alex, 200).Body.String(); !strings.Contains(got, `"displayName":"Alex R"`) {
		t.Fatal(got)
	}
	request(t, h, "PUT", route+"2", `{"username":"alex","disabled":true}`, owner, 204)
	request(t, h, "GET", "/api/lists", "", alex, 401)
	login("alex", 403)
	request(t, h, "PUT", route+"2", `{"username":"alex"}`, owner, 204)
	alex = sessionFrom(t, login("alex", 204))

	// Changing how you sign in needs your password. Changing your name does not.
	const profile = "/api/account/profile"
	request(t, h, "PUT", profile, `{"displayName":"Al","username":"alex"}`, alex, 204)
	request(t, h, "PUT", profile, `{"username":"al"}`, alex, 400)
	request(t, h, "PUT", profile, `{"username":"al","password":"managing-users"}`, alex, 204)

	// Changing your password keeps this device and signs out the others.
	other := sessionFrom(t, login("al", 204))
	request(t, h, "PUT", "/api/account/password", `{"current":"managing-users","password":"a-new-password"}`, alex, 204)
	request(t, h, "GET", "/api/lists", "", alex, 200)
	request(t, h, "GET", "/api/lists", "", other, 401)
}

func TestLastingAdminAccessNeedsYourPassword(t *testing.T) {
	hash, err := passwordHash("acting-admin-password")
	if err != nil {
		t.Fatal(err)
	}
	const users, providers, provider = "/api/admin/users", "/api/admin/providers", "/api/admin/providers/1"
	for name, change := range map[string]struct {
		method, path, body string
		done               int
	}{
		"create an administrator":  {"POST", users, `"username":"new","password":"a-new-password","admin":true`, 204},
		"make an administrator":    {"PUT", users + "/2", `"username":"alex","admin":true`, 204},
		"set a password in a form": {"PUT", users + "/2", `"username":"alex","password":"a-new-password"`, 204},
		"set a password":           {"PUT", users + "/2/password", `"password":"a-new-password"`, 204},
		"add a provider":           {"POST", providers, `"name":"Other","issuer":"https://other.example.test","clientId":"client","clientSecret":"secret"`, 204},
		"change provider address":  {"PUT", provider, `"revision":1,"name":"SSO","issuer":"https://other.example.test","clientId":"client","clientSecret":"secret"`, 204},
		"change provider client":   {"PUT", provider, `"revision":1,"name":"SSO","issuer":"https://127.0.0.1:1","clientId":"other","clientSecret":"secret"`, 204},
		"change provider secret":   {"PUT", provider, `"revision":1,"name":"SSO","issuer":"https://127.0.0.1:1","clientId":"client","clientSecret":"other"`, 204},
		// Nothing answers at this address, so the right password gets as far as that error.
		"turn provider on": {"PUT", provider, `"revision":1,"name":"SSO","issuer":"https://127.0.0.1:1","clientId":"client","enabled":true`, 400},
	} {
		t.Run(name, func(t *testing.T) {
			a := testApp(t)
			if _, err := a.db.Exec(`INSERT INTO users(id,username,password,instance_admin) VALUES (1,'owner',?,1),(2,'alex',?,0)`, hash, hash); err != nil {
				t.Fatal(err)
			}
			secret, err := a.seal("secret")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := a.db.Exec(`INSERT INTO sso_providers(identifier,name,issuer,client_id,client_secret) VALUES ('sso','SSO','https://127.0.0.1:1','client',?)`, secret); err != nil {
				t.Fatal(err)
			}
			h := a.handler(t.TempDir())
			login := func(name string) *http.Cookie {
				return sessionFrom(t, request(t, h, "POST", "/api/auth/login", `{"username":"`+name+`","password":"acting-admin-password"}`, nil, 204))
			}
			owner := login("owner")
			login("alex")
			state := func() (all string) {
				t.Helper()
				if err := a.db.QueryRow(`SELECT (SELECT count(*) FROM sessions) || group_concat(username || instance_admin || disabled || COALESCE(password,''))
					|| (SELECT group_concat(name || revision || enabled || issuer || client_id || client_secret) FROM sso_providers) FROM users`).Scan(&all); err != nil {
					t.Fatal(err)
				}
				return all
			}
			try := func(current string, status int, message string) {
				t.Helper()
				before := state()
				w := request(t, h, change.method, change.path, "{"+change.body+current+"}", owner, status)
				if !strings.Contains(w.Body.String(), message) {
					t.Fatalf("got %s, want %q", w.Body, message)
				}
				if status != 204 && state() != before {
					t.Fatal("a refused request changed something")
				}
			}
			const right = `,"current":"acting-admin-password"`
			try("", 400, "Enter your current password")
			try(`,"current":"wrong-password"`, 400, "Incorrect current password")

			for a.auth.attempts.allow(&a.auth.attempts.sessions, tokenHash(owner.Value), attemptsPerSession) {
			}
			// These are refused without hashing anything, which would wait here forever.
			for range cap(passwordSlots) {
				passwordSlots <- struct{}{}
			}
			try("", 400, "Enter your current password")
			try(right, 429, "Too many attempts")
			if _, err := a.db.Exec(`UPDATE users SET password=NULL WHERE id=1`); err != nil {
				t.Fatal(err)
			}
			try(right, 403, "Ask another administrator")
			for range cap(passwordSlots) {
				<-passwordSlots
			}

			if _, err := a.db.Exec(`UPDATE users SET password=? WHERE id=1`, hash); err != nil {
				t.Fatal(err)
			}
			a.auth.attempts = loginLimiter{}
			before := state()
			try(right, change.done, "")
			if change.done == 204 && state() == before {
				t.Fatal("the change was not saved")
			}
		})
	}

	// Ordinary accounts, demoting and disabling do not ask, nor does editing someone who is already an administrator.
	a := testApp(t)
	if _, err := a.db.Exec(`INSERT INTO users(id,username,password,instance_admin) VALUES (1,'owner',?,1),(2,'alex',?,1)`, hash, hash); err != nil {
		t.Fatal(err)
	}
	h := a.handler(t.TempDir())
	owner := sessionFrom(t, request(t, h, "POST", "/api/auth/login", `{"username":"owner","password":"acting-admin-password"}`, nil, 204))
	request(t, h, "POST", users, `{"username":"new","password":"a-new-password"}`, owner, 204)
	request(t, h, "PUT", users+"/2", `{"displayName":"Alex","username":"alex","admin":true}`, owner, 204)
	request(t, h, "PUT", users+"/2", `{"username":"alex","admin":true,"disabled":true}`, owner, 204)
	request(t, h, "PUT", users+"/2", `{"username":"alex"}`, owner, 204)

	// Adding a provider asks. Renaming it, turning it off and removing it do not.
	const added = `"name":"SSO","issuer":"https://id.example.test","clientId":"client","clientSecret":"secret"`
	request(t, h, "POST", providers, `{`+added+`}`, owner, 400)
	request(t, h, "POST", providers, `{`+added+`,"current":"acting-admin-password"}`, owner, 204)
	request(t, h, "PUT", provider, `{"revision":1,"name":"New name","issuer":"https://id.example.test","clientId":"client"}`, owner, 204)
	if _, err := a.db.Exec(`UPDATE sso_providers SET enabled=1`); err != nil {
		t.Fatal(err)
	}
	request(t, h, "PUT", provider, `{"revision":2,"name":"SSO","issuer":"https://id.example.test","clientId":"client"}`, owner, 204)
	request(t, h, "DELETE", provider, "", owner, 204)
}

func TestConfirmingIsLimitedPerSession(t *testing.T) {
	a := testApp(t)
	hash, err := passwordHash("confirming-password")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.Exec(`INSERT INTO users(id,username,password) VALUES (1,'alex',?)`, hash); err != nil {
		t.Fatal(err)
	}
	h := a.handler(t.TempDir())
	login := func() *http.Cookie {
		return sessionFrom(t, request(t, h, "POST", "/api/auth/login", `{"username":"alex","password":"confirming-password"}`, nil, 204))
	}
	stolen, own := login(), login()
	const profile, right = "/api/account/profile", `{"username":"alex","email":"alex@example.com","password":"confirming-password"}`
	for range attemptsPerSession {
		request(t, h, "PUT", profile, `{"username":"al","password":"wrong"}`, stolen, 400)
	}
	request(t, h, "PUT", profile, right, stolen, 429)
	request(t, h, "DELETE", "/api/account/sso/1", `{"password":"confirming-password"}`, stolen, 429)

	// Guesses at signing in do not count against an open session, nor the other way round.
	login()
	for a.auth.attempts.allow(&a.auth.attempts.accounts, "alex", attemptsPerAccount) {
	}
	for a.auth.attempts.allow(&a.auth.attempts.addresses, "192.0.2.1", attemptsPerAddress) {
	}
	request(t, h, "POST", "/api/auth/login", `{"username":"alex","password":"confirming-password"}`, nil, 429)
	request(t, h, "PUT", profile, right, own, 204)

	passwordsWaiting.Add(maxPasswordsWaiting)
	defer passwordsWaiting.Add(-maxPasswordsWaiting)
	request(t, h, "PUT", profile, `{"username":"al","password":"confirming-password"}`, own, 429)
}

func TestNothingToConfirmWith(t *testing.T) {
	a := testApp(t)
	if _, err := a.db.Exec(`INSERT INTO users(id,username,email) VALUES (1,'alex','alex@example.com');
		` + exampleProvider + `INSERT INTO sso_connections(provider_id,user_id,issuer,subject) VALUES(1,1,'https://id.example.test','one');`); err != nil {
		t.Fatal(err)
	}
	h := a.handler(t.TempDir())
	w := httptest.NewRecorder()
	if err := a.newSession(w, httptest.NewRequest("GET", "/", nil), 1, nil); err != nil {
		t.Fatal(err)
	}
	alex := sessionFrom(t, w)
	for _, admin := range []bool{false, true} {
		if _, err := a.db.Exec(`UPDATE users SET instance_admin=?`, admin); err != nil {
			t.Fatal(err)
		}
		want := "Ask an administrator"
		if admin {
			want = "Ask another administrator"
		}
		for _, change := range [][3]string{
			{"PUT", "/api/account/profile", `{"username":"al","email":"alex@example.com"}`},
			{"PUT", "/api/account/profile", `{"username":"alex","email":"al@example.com"}`},
			{"PUT", "/api/account/password", `{"current":"","password":"a-new-password"}`},
			{"POST", "/api/auth/oidc/link", `{"password":""}`},
			{"DELETE", "/api/account/sso/1", `{"password":""}`},
		} {
			if got := request(t, h, change[0], change[1], change[2], alex, 403).Body.String(); !strings.Contains(got, want) {
				t.Fatalf("%s %s: got %s", change[0], change[1], got)
			}
		}
	}
	request(t, h, "PUT", "/api/account/profile", `{"displayName":"Alex R","username":"alex","email":"alex@example.com"}`, alex, 204)
	var ok bool
	if err := a.db.QueryRow(`SELECT username='alex' AND email='alex@example.com' AND display_name='Alex R' AND password IS NULL
		AND EXISTS(SELECT 1 FROM sso_connections) FROM users`).Scan(&ok); err != nil || !ok {
		t.Fatalf("a refused request changed something, or the new name was not saved: %v", err)
	}
}

func TestPagesAndHealth(t *testing.T) {
	a := testApp(t)
	root := t.TempDir()
	for name, text := range map[string]string{"index.html": "<app>", "main-ABCDEFGH.js": "js"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	h := a.handler(root)
	for path, want := range map[string]string{"/": "<app>", "/settings/account": "<app>", "/main-ABCDEFGH.js": "js", "/healthz": "ok\n"} {
		if got := request(t, h, "GET", path, "", nil, 200).Body.String(); got != want {
			t.Errorf("%s: got %q", path, got)
		}
	}
	request(t, h, "GET", "/missing.js", "", nil, 404)
	request(t, h, "GET", "/api/missing", "", nil, 404)
	if got := request(t, h, "GET", "/main-ABCDEFGH.js", "", nil, 200).Header().Get("Cache-Control"); !strings.Contains(got, "immutable") {
		t.Errorf("hashed file caching: %q", got)
	}
	a.db.Close()
	request(t, h, "GET", "/healthz", "", nil, http.StatusServiceUnavailable)
}

func TestLogBufferKeepsNewest(t *testing.T) {
	b := &logBuffer{}
	for i := range logLimit + 10 {
		b.add(logEntry{Time: time.Unix(int64(i), 0)})
	}
	if got := b.recent(0); len(got) != logLimit || got[0].Time.Unix() != logLimit+9 {
		t.Fatalf("kept %d, newest %v", len(got), got[0].Time)
	}
}

func TestLogsShowWhatHappens(t *testing.T) {
	a := testApp(t)
	before := slog.Default()
	slog.SetDefault(slog.New(&logHandler{Handler: slog.NewTextHandler(io.Discard, nil), buffer: a.logs}))
	t.Cleanup(func() { slog.SetDefault(before) })
	h := a.handler(t.TempDir())
	admin := sessionFrom(t, request(t, h, "POST", "/api/auth/setup", `{"username":"greta","password":"testing-only-123"}`, nil, 204))
	request(t, h, "GET", "/api/admin/users", "", admin, 200)
	request(t, h, "GET", "/api/admin/users", "", nil, 401)
	request(t, h, "GET", "/api/"+strings.Repeat("x", 5000), "", nil, 404)
	request(t, h, "POST", "/api/groups", `{"name":"Secret surprise"}`, admin, 201)

	var seen []string
	for _, e := range a.logs.recent(slog.LevelDebug) {
		seen = append(seen, e.Message)
		if strings.Contains(e.Message+e.Detail, "surprise") {
			t.Errorf("the log gives away a list: %+v", e)
		}
	}
	want := []string{"POST /api/groups", "GET /api/" + strings.Repeat("x", 95) + "…", "GET /api/admin/users", "POST /api/auth/setup", "Signed in"}
	if !slices.Equal(seen, want) {
		t.Errorf("got %q, want %q", seen, want)
	}
}
