package main

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pressly/goose/v3"
)

// databaseAt makes a database as the given version left it, with rows.
func databaseAt(t *testing.T, version int64, rows string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "christmas.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	files, err := fs.Sub(migrationFiles, "migrations")
	if err != nil {
		t.Fatal(err)
	}
	provider, err := goose.NewProvider(goose.DialectSQLite3, db, files)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := provider.UpTo(t.Context(), version); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(rows); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestProvidersUpgrade(t *testing.T) {
	sealed, err := (&app{key: make([]byte, 32)}).seal("kept-secret")
	if err != nil {
		t.Fatal(err)
	}
	const people = `INSERT INTO users(id,username,password) VALUES (1,'owner','hash'),(2,'alex',NULL),(3,'sam','hash');`
	const connected = `INSERT INTO identities VALUES ('https://id.example.test','one',1),('https://id.example.test','two',2),
		('https://gone.example.test','one',3),('https://gone.example.test','two',1);`
	const settings = `INSERT INTO login_settings(id,revision,oidc_enabled,auto_register,provider_name,issuer,client_id,client_secret,scopes) VALUES `
	environment := map[string]string{"AUTH_MODE": "both", "OIDC_ISSUER": "https://id.example.test", "OIDC_CLIENT_ID": "from-env", "OIDC_CLIENT_SECRET": "env-secret"}
	for name, test := range map[string]struct {
		version     int64
		rows        string
		environment bool
		provider    string // identifier, name, revision, on, creates accounts, address, client, scopes, secret
		connections string
	}{
		"a provider with people": {4, people + connected + settings + `(1,7,1,0,'Home','https://id.example.test','client','` + sealed + `','openid,groups')`, false,
			"sso Home 7 true false https://id.example.test client openid,groups kept-secret", "1:one 2:two"},
		"one that is off": {4, people + connected + settings + `(1,2,0,1,'Home','https://id.example.test','client','` + sealed + `','openid')`, false,
			"sso Home 2 false true https://id.example.test client openid kept-secret", "1:one 2:two"},
		"a removed provider":           {4, people + connected + settings + `(1,3,0,0,'Single sign-on','','','','openid,profile,email')`, false, "", ""},
		"a removed one from variables": {4, people + connected + settings + `(1,3,0,0,'Single sign-on','','','','openid,profile,email')`, true, "", ""},
		"variables imported before": {4, people + connected + settings + `(1,1,1,1,'authentik','https://id.example.test','client','` + sealed + `','openid,profile')`, true,
			"sso authentik 1 true true https://id.example.test client openid,profile kept-secret", "1:one 2:two"},
		"variables never imported": {4, people + connected, true,
			"sso authentik 1 true true https://id.example.test from-env openid,profile env-secret", "1:one 2:two"},
		"no provider ever": {4, people, false, "", ""},
		"two connections, the last one counts": {4, people + `INSERT INTO identities VALUES ('https://id.example.test','zz-old',1),('https://id.example.test','aa-new',1);` + settings +
			`(1,1,1,1,'','https://id.example.test','client','` + sealed + `','openid')`, false,
			"sso Single sign-on 1 true true https://id.example.test client openid kept-secret", "1:aa-new"},
		"Google": {4, people + `INSERT INTO identities VALUES ('accounts.google.com','one',1);` + settings +
			`(1,1,1,1,'Google','https://accounts.google.com','client','` + sealed + `','openid')`, false,
			"sso Google 1 true true https://accounts.google.com client openid kept-secret", "1:one"},
		"from before pending links and scopes": {2, people + connected + `INSERT INTO login_settings(id,oidc_enabled,provider_name,issuer,client_id,client_secret) VALUES (1,1,'Home','https://id.example.test','client','plain-secret')`, false,
			"sso Home 1 true true https://id.example.test client openid,profile plain-secret", "1:one 2:two"},
	} {
		// Version 5 only added to sessions, so both start the same.
		versions := []int64{test.version}
		if test.version == 4 {
			versions = append(versions, 5)
		}
		for _, version := range versions {
			t.Run(fmt.Sprintf("%s from version %d", name, version), func(t *testing.T) {
				t.Setenv("PUBLIC_URL", "")
				t.Setenv("PUBLIC_ORIGIN", "https://gifts.test")
				for key, value := range environment {
					if !test.environment {
						value = ""
					}
					t.Setenv(key, value)
				}
				path := databaseAt(t, version, test.rows+`;INSERT INTO sessions(token,user_id,expires) VALUES ('`+tokenHash("open")+`',2,unixepoch()+3600);`)
				if version >= 5 {
					old, err := sql.Open("sqlite", path)
					if err != nil {
						t.Fatal(err)
					}
					if _, err := old.Exec(`UPDATE sessions SET used=unixepoch()`); err != nil {
						t.Fatal(err)
					}
					old.Close()
				}
				// Starting a second and third time changes nothing.
				for range 3 {
					db, err := openDatabase(path)
					if err != nil {
						t.Fatal(err)
					}
					a := &app{db: db, key: make([]byte, 32), logs: &logBuffer{}}
					if err := a.configureAuth(t.Context()); err != nil {
						t.Fatal(err)
					}
					var got string
					p, err := a.startedProvider(t.Context(), "")
					if err == sql.ErrNoRows {
						p, err = a.findProvider(t.Context(), `1`)
					}
					if err == nil {
						got = strings.Join([]string{p.Identifier, p.Name, text(p.Revision), text(p.Enabled), text(p.AutoRegister), p.Issuer, p.ClientID, p.Scopes, p.Secret}, " ")
						if !strings.HasPrefix(p.stored, sealedPrefix) {
							t.Fatal("the secret is readable in the database")
						}
					} else if err != sql.ErrNoRows {
						t.Fatal(err)
					}
					if got != test.provider {
						t.Fatalf("provider: got %q, want %q", got, test.provider)
					}
					var connections string
					var left, users int
					if err := db.QueryRow(`SELECT COALESCE((SELECT group_concat(user_id || ':' || subject, ' ') FROM
					(SELECT * FROM sso_connections WHERE connected IS NULL AND last_used IS NULL ORDER BY user_id)),''), (SELECT count(*) FROM identities), (SELECT count(*) FROM users)`).Scan(&connections, &left, &users); err != nil {
						t.Fatal(err)
					}
					if connections != test.connections || left != 0 || users != 3 {
						t.Fatalf("connections %q, want %q; %d left over; %d users", connections, test.connections, left, users)
					}
					request(t, a.handler(t.TempDir()), "GET", "/api/groups", "", &http.Cookie{Name: sessionCookie, Value: "open"}, 200)
					db.Close()
				}
				if copies, _ := filepath.Glob(path + ".before-v*"); len(copies) != 1 || !strings.HasSuffix(copies[0], ".before-v6") {
					t.Fatalf("copies made before upgrading: %v", copies)
				}
				if _, err := os.Stat(path); err != nil {
					t.Fatal(err)
				}
			})
		}
	}
}

func text(value any) string {
	data, _ := json.Marshal(value)
	return string(data)
}

// addSecond adds another provider, which answers with its own people.
func (c *connectTest) addSecond(owner *http.Client, name string) *fakeProvider {
	c.Helper()
	p := newFakeProvider(c.T)
	c.send(owner, "POST", "/api/admin/providers", `{"enabled":true,"autoRegister":true,"name":"`+name+`","issuer":"`+p.URL+`","clientId":"client","clientSecret":"second","current":"`+connectPassword+`"}`, 204)
	return p
}

func (c *connectTest) signedIn(name string) *http.Client {
	c.Helper()
	b := c.browser()
	c.send(b, "POST", "/api/auth/login", `{"username":"`+name+`","password":"`+connectPassword+`"}`, 204)
	return b
}

// through opens a page of the app and follows it to the provider and back.
func (c *connectTest) through(b *http.Client, address string) string {
	c.Helper()
	w, err := b.Get(address)
	if err != nil {
		c.Fatal(err)
	}
	w.Body.Close()
	return w.Request.URL.RequestURI()
}

func (c *connectTest) link(b *http.Client, identifier string) string {
	c.Helper()
	var to struct{ URL string }
	if err := json.Unmarshal([]byte(c.send(b, "POST", "/api/auth/oidc/link", `{"provider":"`+identifier+`","password":"`+connectPassword+`"}`, 200)), &to); err != nil {
		c.Fatal(err)
	}
	return c.through(b, to.URL)
}

func (c *connectTest) username(b *http.Client) string {
	c.Helper()
	if s := c.state(b); s.User != nil {
		return s.User.Username
	}
	return ""
}

func TestSeveralProviders(t *testing.T) {
	c := newConnectTest(t, true)
	owner := c.signedIn("owner")
	second := c.addSecond(owner, "Work login!")
	const first, work = "/api/auth/oidc?provider=sso", "/api/auth/oidc?provider=work-login"
	if got := c.send(c.browser(), "GET", "/api/auth/session", "", 200); !strings.Contains(got, `"providers":[{"id":1,"identifier":"sso","name":"Example SSO"},{"id":2,"identifier":"work-login","name":"Work login!"}]`) {
		t.Fatal(got)
	}

	// The same subject at two providers is two people.
	c.provider.person("same", "robin")
	second.person("same", "kim")
	robin, kim := c.browser(), c.browser()
	c.through(robin, c.url+first)
	c.through(kim, c.url+work)
	if a, b := c.username(robin), c.username(kim); a != "robin" || b != "kim" {
		t.Fatalf("signed in as %q and %q", a, b)
	}
	// Nor does a name that is taken let the second one in.
	second.person("another", "robin")
	b := c.browser()
	c.through(b, c.url+work)
	c.waiting(b, "robin", "no password")

	// Connecting a second one to an account keeps the first, and either signs in.
	linked := c.signedIn("linked")
	second.person("linked-at-work", "whatever")
	if at := c.link(linked, "work-login"); at != "/settings/account?link=ok" {
		t.Fatal(at)
	}
	c.provider.person("old", "whatever")
	for _, path := range []string{first, work} {
		b := c.browser()
		c.through(b, c.url+path)
		if got := c.username(b); got != "linked" {
			t.Fatalf("%s signed in %q", path, got)
		}
	}
	// "Connect your account" works for an account with another provider, too.
	c.exec(`DELETE FROM sso_connections WHERE provider_id=2 AND user_id=5`)
	second.person("linked-again", "linked")
	b = c.browser()
	c.through(b, c.url+work)
	c.waiting(b, "linked", "")
	c.connect(b, connectPassword, 204)
	if got := c.text(`SELECT group_concat(provider_id || subject || (connected IS NOT NULL) || (last_used IS NOT NULL)) FROM (SELECT * FROM sso_connections WHERE user_id=5 ORDER BY provider_id)`); got != "1old01,2linked-again11" {
		t.Fatal(got)
	}
	// Connecting the same one again replaces it. A login of someone else is refused.
	second.person("replacement", "x")
	c.link(linked, "work-login")
	if got := c.text(`SELECT group_concat(subject) FROM sso_connections WHERE user_id=5 AND provider_id=2 AND last_used IS NULL`); got != "replacement" {
		t.Fatal(got)
	}
	second.person("same", "x")
	if at := c.link(linked, "work-login"); at != "/settings/account?link=used" {
		t.Fatal(at)
	}

	// Disconnecting one leaves the other.
	s := c.state(linked)
	if len(s.User.Connections) != 2 || s.User.Connections[1].Name != "Work login!" {
		t.Fatalf("%+v", s.User.Connections)
	}
	c.send(linked, "DELETE", "/api/account/sso/2", `{"password":"`+connectPassword+`"}`, 204)
	if s := c.state(linked); len(s.User.Connections) != 1 || s.User.Connections[0].ProviderID != 1 {
		t.Fatalf("%+v", s.User.Connections)
	}
	c.link(linked, "sso")
	second.person("linked-at-work", "x")
	c.link(linked, "work-login")
	c.send(owner, "DELETE", "/api/admin/users/5/sso/1", "", 204)
	if got := c.text(`SELECT group_concat(provider_id) FROM sso_connections WHERE user_id=5`); got != "2" {
		t.Fatal(got)
	}
	if got := c.username(linked); got != "" {
		t.Fatalf("%s is still signed in", got)
	}
	// One that is off has no button and lets nobody in, but still shows as connected.
	c.exec(`UPDATE sso_providers SET enabled=0 WHERE id=2`)
	c.send(c.browser(), "GET", work, "", 404)
	linked = c.signedIn("linked")
	if s := c.state(linked); len(s.User.Connections) != 1 || s.User.Connections[0].Enabled {
		t.Fatalf("%+v", s.User.Connections)
	}
}

func TestAnswersCountForTheirOwnProviderOnly(t *testing.T) {
	c := newConnectTest(t, true)
	second := c.addSecond(c.signedIn("owner"), "Second")
	c.provider.person("one", "one")
	second.person("two", "two")
	// start goes to a provider, and returns the address it would send the browser back to.
	start := func(b *http.Client, identifier string) *url.URL {
		t.Helper()
		b.CheckRedirect = func(r *http.Request, _ []*http.Request) error {
			if r.URL.Path == oidcCallback {
				return http.ErrUseLastResponse
			}
			return nil
		}
		defer func() { b.CheckRedirect = nil }()
		w, err := b.Get(c.url + "/api/auth/oidc?provider=" + identifier)
		if err != nil {
			t.Fatal(err)
		}
		w.Body.Close()
		back, err := url.Parse(w.Header.Get("Location"))
		if err != nil || back.Path != oidcCallback {
			t.Fatalf("%v %v", back, err)
		}
		return back
	}
	with := func(back *url.URL, key, value string) string {
		q := back.Query()
		q.Set(key, value)
		return c.url + oidcCallback + "?" + q.Encode()
	}
	refused := func(b *http.Client, address string) {
		t.Helper()
		if at := c.through(b, address); at != "/?signin=failed" || c.username(b) != "" {
			t.Fatalf("ended at %s as %q", at, c.username(b))
		}
	}
	// A code from the second cannot finish what was started with the first.
	b := c.browser()
	code := start(c.browser(), "second").Query().Get("code")
	refused(b, with(start(b, "sso"), "code", code))
	// A provider that says who it is must be the one that was asked.
	refused(b, with(start(b, "sso"), "iss", second.URL))
	if at := c.through(b, with(start(b, "sso"), "iss", c.provider.URL)); at != "/" || c.username(b) != "one" {
		t.Fatal(at)
	}
	// What was started ends when that provider changes, and only then.
	one, two := c.browser(), c.browser()
	backOne, backTwo := start(one, "sso"), start(two, "second")
	c.exec(`UPDATE sso_providers SET revision=revision+1 WHERE id=1`)
	refused(one, backOne.String())
	c.exec(`UPDATE sso_providers SET enabled=0 WHERE id=1`)

	// The server, not only the page, refuses to connect to one that is off.
	alex := c.signedIn("Alex")
	link := func(identifier string, status int) string {
		t.Helper()
		return c.send(alex, "POST", "/api/auth/oidc/link", `{"provider":"`+identifier+`","password":"`+connectPassword+`"}`, status)
	}
	if got := link("sso", 404); !strings.Contains(got, "turned off") {
		t.Fatal(got)
	}
	c.exec(`UPDATE sso_providers SET enabled=1 WHERE id=1`)
	var to struct{ URL string }
	if err := json.Unmarshal([]byte(link("sso", 200)), &to); err != nil {
		t.Fatal(err)
	}
	c.exec(`UPDATE sso_providers SET enabled=0 WHERE id=1`)
	if at := c.through(alex, to.URL); at != "/settings/account?link=failed" || c.text(`SELECT count(*) FROM sso_connections WHERE user_id=2`) != "0" {
		t.Fatalf("connecting to one that was turned off ended at %s", at)
	}
	if at := c.through(two, backTwo.String()); at != "/" || c.username(two) != "two" {
		t.Fatal(at)
	}
}

func TestConnectionsBelongToAnAddress(t *testing.T) {
	c := newConnectTest(t, false)
	owner := c.signedIn("owner")
	moved := newFakeProvider(t)
	save := func(address string, revision string) {
		t.Helper()
		c.send(owner, "PUT", "/api/admin/providers/1", `{"revision":`+revision+`,"enabled":true,"name":"SSO","issuer":"`+address+`","clientId":"client","clientSecret":"secret","current":"`+connectPassword+`"}`, 204)
	}
	save(moved.URL, "1")
	c.provider.person("old", "nobody")
	moved.person("old", "nobody")
	if at := c.signIn(c.browser()); at != "/?signin=failed" {
		t.Fatalf("the new address vouched for an old connection: %s", at)
	}
	linked := c.signedIn("linked")
	if s := c.state(linked); s.User.HasOIDC || len(s.User.Connections) != 0 {
		t.Fatalf("still shown as connected: %+v", s.User)
	}
	if got := c.send(owner, "GET", "/api/admin/providers", "", 200); !strings.Contains(got, `"people":0`) {
		t.Fatal(got)
	}
	// Their password connects them again, and going back to the old address does not bring the old one back.
	moved.person("new", "linked")
	b := c.browser()
	c.signIn(b)
	c.connect(b, connectPassword, 204)
	save(c.provider.URL, "2")
	if at := c.signIn(c.browser()); at != "/?signin=failed" {
		t.Fatal(at)
	}
}

func TestRemovingAProvider(t *testing.T) {
	c := newConnectTest(t, true)
	previous := slog.Default()
	slog.SetDefault(slog.New(&logHandler{Handler: slog.NewTextHandler(io.Discard, nil), buffer: c.a.logs}))
	t.Cleanup(func() { slog.SetDefault(previous) })
	owner := c.signedIn("owner")
	second := c.addSecond(owner, "Second")
	c.exec(`INSERT INTO sso_connections(provider_id,user_id,issuer,subject) VALUES (1,4,?,'four'),(1,3,'https://earlier.example.test','three')`, c.provider.URL)
	c.exec(`INSERT INTO sso_connections(provider_id,user_id,issuer,subject) VALUES (2,5,?,'five')`, second.URL)
	linked := c.signedIn("linked")

	var list struct {
		Providers []struct{ People, Stranded int }
	}
	counts := func(want string) {
		t.Helper()
		if err := json.Unmarshal([]byte(c.send(owner, "GET", "/api/admin/providers", "", 200)), &list); err != nil {
			t.Fatal(err)
		}
		if got := text(list.Providers); got != want {
			t.Fatalf("got %s, want %s", got, want)
		}
	}
	counts(`[{"People":2,"Stranded":1},{"People":1,"Stranded":0}]`)
	// Another provider is a way in only while it is on.
	c.exec(`INSERT INTO sso_connections(provider_id,user_id,issuer,subject) VALUES (2,4,?,'four')`, second.URL)
	counts(`[{"People":2,"Stranded":0},{"People":2,"Stranded":0}]`)
	c.exec(`UPDATE sso_providers SET enabled=0 WHERE id=2`)
	counts(`[{"People":2,"Stranded":1},{"People":2,"Stranded":0}]`)
	c.exec(`UPDATE sso_providers SET enabled=1 WHERE id=2`)

	// Something half-finished with each, and a sign-in on its way.
	c.provider.person("new-subject", "Alex")
	second.person("new-subject", "Alex")
	waiting, other, started := c.browser(), c.browser(), c.browser()
	c.signIn(waiting)
	c.through(other, c.url+"/api/auth/oidc?provider=second")
	started.CheckRedirect = func(r *http.Request, _ []*http.Request) error {
		if r.URL.Path == oidcCallback {
			return http.ErrUseLastResponse
		}
		return nil
	}
	w, err := started.Get(c.url + "/api/auth/oidc?provider=sso")
	if err != nil {
		t.Fatal(err)
	}
	w.Body.Close()
	started.CheckRedirect = nil

	c.send(c.browser(), "DELETE", "/api/admin/providers/1", "", 401)
	c.send(linked, "DELETE", "/api/admin/providers/1", "", 403)
	c.send(owner, "DELETE", "/api/admin/providers/99", "", 404)
	c.send(owner, "DELETE", "/api/admin/providers/1", "", 204)
	if got := c.text(`SELECT (SELECT group_concat(provider_id || ':' || user_id) FROM (SELECT * FROM sso_connections ORDER BY user_id)) || ' ' ||
		(SELECT group_concat(provider_id) FROM pending_links) || ' ' || (SELECT count(*) FROM users WHERE password IS NOT NULL) || ' ' || (SELECT count(*) FROM users)`); got != "2:4,2:5 2 4 5" {
		t.Fatal(got)
	}
	if got := c.username(linked); got != "linked" {
		t.Fatal("an open session ended")
	}
	c.nothingWaiting(waiting)
	c.waiting(other, "Alex", "")
	logged := false
	for _, entry := range c.a.logs.recent(slog.LevelDebug) {
		logged = logged || entry.Message == "Single sign-on provider removed" && entry.Detail == "provider: Example SSO\nconnections deleted: 3\nby: owner"
	}
	if !logged {
		t.Fatal("it was not logged")
	}

	// The same provider added again connects nobody, and finishes nothing that was started before.
	c.send(owner, "POST", "/api/admin/providers", `{"enabled":true,"name":"Example SSO","issuer":"`+c.provider.URL+`","clientId":"client","clientSecret":"secret","current":"`+connectPassword+`"}`, 204)
	if at := c.through(started, w.Header.Get("Location")); at != "/?signin=failed" {
		t.Fatal(at)
	}
	c.nothingWaiting(waiting)
	c.provider.person("old", "nobody")
	if at := c.through(c.browser(), c.url+"/api/auth/oidc?provider=example-sso"); at != "/?signin=failed" {
		t.Fatal(at)
	}
	counts(`[{"People":2,"Stranded":1},{"People":0,"Stranded":0}]`)
}

func TestAdminKeepsAWayIn(t *testing.T) {
	c := newConnectTest(t, true)
	owner := c.signedIn("owner")
	second := c.addSecond(owner, "Second")
	c.exec(`UPDATE users SET password=NULL WHERE id=1`)
	c.exec(`INSERT INTO sso_connections(provider_id,user_id,issuer,subject) VALUES (1,1,?,'owner')`, c.provider.URL)
	off := `{"revision":1,"name":"Example SSO","issuer":"` + c.provider.URL + `","clientId":"client"}`
	for range 2 {
		if got := c.send(owner, "DELETE", "/api/admin/providers/1", "", 400); !strings.Contains(got, "only way to sign in") {
			t.Fatal(got)
		}
		c.send(owner, "PUT", "/api/admin/providers/1", off, 400)
		// One that is off is no way in.
		c.exec(`INSERT OR IGNORE INTO sso_connections(provider_id,user_id,issuer,subject) VALUES (2,1,?,'owner')`, second.URL)
		c.exec(`UPDATE sso_providers SET enabled=0 WHERE id=2`)
	}
	c.exec(`UPDATE sso_providers SET enabled=1 WHERE id=2`)
	c.send(owner, "PUT", "/api/admin/providers/1", off, 204)
	c.send(owner, "DELETE", "/api/admin/providers/1", "", 204)
	c.send(owner, "DELETE", "/api/admin/providers/2", "", 400)
}

func TestNamesAndIdentifiers(t *testing.T) {
	a := testApp(t)
	hash, err := passwordHash(connectPassword)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.Exec(`INSERT INTO users(id,username,password,instance_admin) VALUES (1,'owner',?,1)`, hash); err != nil {
		t.Fatal(err)
	}
	h := a.handler(t.TempDir())
	owner := sessionFrom(t, request(t, h, "POST", "/api/auth/login", `{"username":"owner","password":"`+connectPassword+`"}`, nil, 204))
	add := func(name string, status int) string {
		t.Helper()
		a.auth.attempts = loginLimiter{}
		return request(t, h, "POST", "/api/admin/providers", `{"name":"`+name+`","issuer":"https://id.example.test","clientId":"client","clientSecret":"secret","current":"`+connectPassword+`"}`, owner, status).Body.String()
	}
	for _, name := range []string{"Home login", "home  LOGIN!", "Ёлка", "Дом", "Callback"} {
		add(name, 204)
	}
	if got := add(" home LOGIN ", 409); !strings.Contains(got, "already has that name") {
		t.Fatal(got)
	}
	add("", 400)
	identifiers := func() (got string) {
		if err := a.db.QueryRow(`SELECT group_concat(identifier, ' ') FROM (SELECT identifier FROM sso_providers ORDER BY id)`).Scan(&got); err != nil {
			t.Fatal(err)
		}
		return got
	}
	const want = "home-login home-login-2 sso sso-2 callback"
	if got := identifiers(); got != want {
		t.Fatal(got)
	}
	const same = `,"issuer":"https://id.example.test","clientId":"client"}`
	request(t, h, "PUT", "/api/admin/providers/1", `{"revision":1,"name":"CALLBACK"`+same, owner, 409)
	request(t, h, "PUT", "/api/admin/providers/1", `{"revision":1,"name":"Other"`+same, owner, 204)
	request(t, h, "PUT", "/api/admin/providers/1", `{"revision":1,"name":"Late"`+same, owner, 409)
	request(t, h, "PUT", "/api/admin/providers/1", `{"revision":2,"name":"OTHER"`+same, owner, 204)
	if got := identifiers(); got != want {
		t.Fatalf("renaming changed it: %s", got)
	}
}
