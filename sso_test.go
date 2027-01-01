package main

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/coreos/go-oidc/v3/oidc"
)

func TestScopesUpgrade(t *testing.T) {
	for issuer, want := range map[string]string{"https://id.example.test": "openid,profile", "": newProviderScopes} {
		path := filepath.Join(t.TempDir(), "christmas.db")
		db, err := openDatabase(path)
		if err != nil {
			t.Fatal(err)
		}
		// Back to how version 3 left it.
		if _, err := db.Exec(`ALTER TABLE login_settings DROP COLUMN scopes; ALTER TABLE sessions DROP COLUMN used; DELETE FROM goose_db_version WHERE version_id>=4`); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(`INSERT INTO login_settings(id,oidc_enabled,provider_name,issuer,client_id) VALUES (1,1,'Kept',?,'client')`, issuer); err != nil {
			t.Fatal(err)
		}
		db.Close()
		if db, err = openDatabase(path); err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		s, err := (&app{db: db}).settings(t.Context())
		if err != nil || s.Scopes != want || s.AutoRegister != (issuer != "") || s.Name != "Kept" || !s.Enabled {
			t.Fatalf("upgrade with issuer %q: %+v %v", issuer, s, err)
		}
		if copies, _ := filepath.Glob(path + ".before-v*"); len(copies) != 1 {
			t.Fatal("no copy was made before upgrading")
		}
	}
	if s, err := testApp(t).settings(t.Context()); err != nil || s.Scopes != newProviderScopes || s.AutoRegister {
		t.Fatalf("a new install starts with %+v: %v", s, err)
	}
}

func TestCleanScopes(t *testing.T) {
	for text, want := range map[string]string{
		"":                        "openid",
		"profile, email":          "openid,profile,email",
		"email,openid,,email":     "openid,email",
		"profile groups":          "openid,profile,groups",
		"api://gifts/read,a:b.c ": "openid,api://gifts/read,a:b.c",
	} {
		if got, ok := cleanScopes(text); !ok || got != want {
			t.Errorf("%q: got %q %v, want %q", text, got, ok, want)
		}
	}
	for _, text := range []string{`pro"file`, `pro\file`, "profilé", "a\nb", "a\x00"} {
		if got, ok := cleanScopes(text); ok {
			t.Errorf("%q was accepted as %q", text, got)
		}
	}
}

func TestScopesAreSavedAndSent(t *testing.T) {
	c := newConnectTest(t, true)
	owner := c.browser()
	c.send(owner, "POST", "/api/auth/login", `{"username":"owner","password":"`+connectPassword+`"}`, 204)
	provider := `"enabled":true,"name":"SSO","issuer":"` + c.provider.URL + `","clientId":"client"`
	sent := func() string {
		t.Helper()
		b := c.browser()
		b.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		w, err := b.Get(c.url + "/api/auth/oidc")
		if err != nil {
			t.Fatal(err)
		}
		w.Body.Close()
		to, _ := url.Parse(w.Header.Get("Location"))
		return to.Query().Get("scope")
	}
	if got := sent(); got != "openid profile" {
		t.Fatalf("an existing provider is asked for %q", got)
	}
	// Changing them needs no password. Leaving them out keeps them.
	c.send(owner, "PUT", "/api/admin/login", `{"revision":1,"scopes":"email, groups",`+provider+`}`, 204)
	c.send(owner, "PUT", "/api/admin/login", `{"revision":2,`+provider+`}`, 204)
	if got := sent(); got != "openid email groups" {
		t.Fatalf("asked for %q", got)
	}
	c.send(owner, "PUT", "/api/admin/login", `{"revision":3,"scopes":"bad\"scope",`+provider+`}`, 400)
	c.send(owner, "PUT", "/api/admin/login", `{"revision":3,"scopes":"`+strings.Repeat("a", 1001)+`",`+provider+`}`, 400)
	if got := c.send(owner, "GET", "/api/admin/login", "", 200); !strings.Contains(got, `"scopes":"openid,email,groups"`) {
		t.Fatal(got)
	}
	for _, name := range []string{"", "  "} {
		if got := c.send(owner, "PUT", "/api/admin/login", `{"revision":3,`+strings.Replace(provider, `"name":"SSO"`, `"name":"`+name+`"`, 1)+`}`, 400); !strings.Contains(got, "name on the button") {
			t.Fatal(got)
		}
	}
	// Even one that stays off needs its secret, and a new address needs it again.
	for _, missing := range []string{`"issuer":"https://new.example.test","clientId":"client"`, `"issuer":"` + c.provider.URL + `","clientId":"other"`, `"issuer":"","clientId":"client","clientSecret":"x"`} {
		if got := c.send(owner, "PUT", "/api/admin/login", `{"revision":3,"name":"SSO","current":"`+connectPassword+`",`+missing+`}`, 400); !strings.Contains(got, "client secret") {
			t.Fatal(got)
		}
	}
	// With its key file lost it can still be turned off.
	c.a.key = []byte(strings.Repeat("k", 32))
	c.send(owner, "PUT", "/api/admin/login", `{"revision":3,`+strings.Replace(provider, "true", "false", 1)+`}`, 204)
	// The next provider starts afresh.
	c.send(owner, "PUT", "/api/admin/login", `{"revision":4,"autoRegister":true}`, 204)
	if got := c.text(`SELECT scopes || auto_register FROM login_settings`); got != newProviderScopes+"0" {
		t.Fatalf("after removing it: %q", got)
	}
}

// tokenServer answers every token request with answer, and counts the ones that held the saved secret.
func tokenServer(t *testing.T, answer http.HandlerFunc) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var leaked atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		issuer := "https://" + r.Host
		if r.URL.Path == "/.well-known/openid-configuration" {
			reply(w, 200, map[string]any{"issuer": issuer, "authorization_endpoint": issuer + "/authorize", "token_endpoint": issuer + "/token", "jwks_uri": issuer + "/keys"})
			return
		}
		if _, secret, _ := r.BasicAuth(); secret == "saved-secret" || r.PostFormValue("client_secret") == "saved-secret" {
			leaked.Add(1)
		}
		answer(w, r)
	}))
	t.Cleanup(server.Close)
	return server, &leaked
}

func TestProviderTest(t *testing.T) {
	refuse := func(status int, code string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) { reply(w, status, map[string]string{"error": code}) }
	}
	// It knows client and saved-secret, and only takes them in the given way.
	strict := func(header bool) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			id, secret, ok := r.BasicAuth()
			if !header {
				id, secret, ok = r.PostFormValue("client_id"), r.PostFormValue("client_secret"), true
			}
			if ok && id == "client" && secret == "saved-secret" {
				refuse(400, "invalid_grant")(w, r)
				return
			}
			refuse(401, "invalid_client")(w, r)
		}
	}
	elsewhere, caught := tokenServer(t, refuse(400, "invalid_grant"))
	yes, no := true, false
	const saved = `"clientId":"client","clientSecret":""`
	for name, test := range map[string]struct {
		answer http.HandlerFunc
		body   string
		works  *bool
		reason string
	}{
		"saved secret in the header":  {strict(true), saved, &yes, ""},
		"saved secret in the form":    {strict(false), saved, &yes, ""},
		"unsaved wrong secret":        {strict(true), `"clientId":"client","clientSecret":"wrong"`, &no, "does not accept"},
		"other client, blank secret":  {strict(true), `"clientId":"other"`, nil, "Enter the client ID and secret"},
		"no client":                   {strict(true), ``, nil, "Enter the client ID and secret"},
		"client may not do this":      {refuse(400, "unauthorized_client"), saved, &no, "does not accept"},
		"401 without a code":          {func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(401) }, saved, &no, "does not accept"},
		"another complaint":           {refuse(400, "invalid_request"), saved, nil, "“invalid_request”"},
		"broken":                      {func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(500) }, saved, &no, "status 500"},
		"accepts anything":            {func(w http.ResponseWriter, r *http.Request) { reply(w, 200, map[string]string{"access_token": "x"}) }, saved, &no, "does not exist"},
		"not a token answer":          {func(w http.ResponseWriter, r *http.Request) { reply(w, 200, map[string]string{}) }, saved, &no, "makes no sense"},
		"hangs up":                    {func(w http.ResponseWriter, r *http.Request) { panic(http.ErrAbortHandler) }, saved, &no, "did not answer"},
		"sends the secret on":         {func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, elsewhere.URL+"/token", 307) }, saved, &no, "status 307"},
		"changed address, no secret":  {strict(true), `"issuer":"` + elsewhere.URL + `",` + saved, nil, "Enter the client ID and secret"},
		"changed address, own secret": {strict(true), `"issuer":"` + elsewhere.URL + `","clientId":"client","clientSecret":"typed"`, &yes, ""},
		"no provider there":           {strict(true), `"issuer":"https://127.0.0.1:1",` + saved, &no, "Could not find"},
		"not HTTPS":                   {strict(true), `"issuer":"http://127.0.0.1:1",` + saved, &no, "Could not find"},
	} {
		t.Run(name, func(t *testing.T) {
			a := testApp(t)
			previous := slog.Default()
			slog.SetDefault(slog.New(&logHandler{Handler: slog.NewTextHandler(io.Discard, nil), buffer: a.logs}))
			t.Cleanup(func() { slog.SetDefault(previous) })
			provider, used := tokenServer(t, test.answer)
			secret, err := a.seal("saved-secret")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := a.db.Exec(`INSERT INTO users(id,username,instance_admin) VALUES (1,'owner',1),(2,'member',0)`); err != nil {
				t.Fatal(err)
			}
			if _, err := a.db.Exec(`INSERT INTO login_settings(id,issuer,client_id,client_secret) VALUES (1,?,'client',?)`, provider.URL, secret); err != nil {
				t.Fatal(err)
			}
			handler := a.handler(t.TempDir())
			h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				handler.ServeHTTP(w, r.WithContext(oidc.ClientContext(r.Context(), provider.Client())))
			})
			login := func(id int64) *http.Cookie {
				w := httptest.NewRecorder()
				if err := a.newSession(w, httptest.NewRequest("GET", "/", nil), id, -1); err != nil {
					t.Fatal(err)
				}
				return sessionFrom(t, w)
			}
			body := test.body
			if !strings.Contains(body, `"issuer"`) {
				body = strings.TrimSuffix(`"issuer":"`+provider.URL+`",`+body, ",")
			}
			request(t, h, "POST", "/api/admin/login/test", "{"+body+"}", login(2), 403)
			w := request(t, h, "POST", "/api/admin/login/test", "{"+body+"}", login(1), 200)
			var got providerCheck
			if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
				t.Fatal(err)
			}
			if (got.Works == nil) != (test.works == nil) || got.Works != nil && *got.Works != *test.works || !strings.Contains(got.Reason, test.reason) || (got.Reason == "") != (test.reason == "") {
				t.Fatalf("got %s", w.Body)
			}
			if test.reason == "" && test.works == &yes {
				// A lost key file leaves a secret that cannot be read.
				a.key = []byte(strings.Repeat("k", 32))
				if !strings.Contains(test.body, `"clientSecret":"typed"`) {
					w := request(t, h, "POST", "/api/admin/login/test", "{"+body+"}", login(1), 200)
					if !strings.Contains(w.Body.String(), `"works":false,"reason":"The saved client secret can't be read any more`) {
						t.Fatal(w.Body)
					}
				}
			}
			if n := used.Load(); strings.Contains(test.body, "issuer") && n != 0 {
				t.Fatalf("the saved address was asked %d times", n)
			}
			for _, entry := range a.logs.recent(slog.LevelDebug) {
				if strings.Contains(entry.Message+entry.Detail, "saved-secret") {
					t.Fatalf("the log holds the secret: %+v", entry)
				}
			}
		})
	}
	if n := caught.Load(); n != 0 {
		t.Fatalf("the saved secret went to another address %d times", n)
	}
}

func TestAdminDisconnects(t *testing.T) {
	c := newConnectTest(t, true)
	previous := slog.Default()
	slog.SetDefault(slog.New(&logHandler{Handler: slog.NewTextHandler(io.Discard, nil), buffer: c.a.logs}))
	t.Cleanup(func() { slog.SetDefault(previous) })
	c.exec(`INSERT INTO identities VALUES ('https://id.example.test','one',1),('https://id.example.test','four',4);
		INSERT INTO pending_links VALUES ('waiting','https://id.example.test','more',5,1,unixepoch()+600),('other','https://id.example.test','alex',2,1,unixepoch()+600)`)
	login := func(name string) *http.Client {
		b := c.browser()
		c.send(b, "POST", "/api/auth/login", `{"username":"`+name+`","password":"`+connectPassword+`"}`, 204)
		return b
	}
	owner, alex, phone, laptop := login("owner"), login("Alex"), login("linked"), login("linked")
	state := func() string {
		return c.text(`SELECT (SELECT group_concat(user_id) FROM (SELECT user_id FROM identities ORDER BY user_id)) || ' ' ||
			(SELECT group_concat(user_id) FROM (SELECT user_id FROM sessions ORDER BY user_id)) || ' ' || (SELECT group_concat(user_id) FROM (SELECT user_id FROM pending_links ORDER BY user_id))`)
	}
	const before = "1,4,5 1,2,5,5 2,5"
	path := func(id string) string { return "/api/admin/users/" + id + "/sso" }
	c.send(c.browser(), "DELETE", path("5"), "", 401)
	c.send(alex, "DELETE", path("5"), "", 403)
	if got := c.send(owner, "DELETE", path("1"), "", 403); !strings.Contains(got, "Settings") {
		t.Fatal(got)
	}
	if got := c.send(owner, "DELETE", path("4"), "", 409); !strings.Contains(got, "Set a password first, or they can't get in.") {
		t.Fatal(got)
	}
	c.send(owner, "DELETE", path("2"), "", 404)
	c.send(owner, "DELETE", path("99"), "", 404)
	if got := state(); got != before {
		t.Fatalf("a refused request changed something: %s", got)
	}

	c.send(owner, "DELETE", path("5"), "", 204)
	if got := state(); got != "1,4 1,2 2" {
		t.Fatalf("afterwards: %s", got)
	}
	for _, b := range []*http.Client{phone, laptop} {
		c.send(b, "GET", "/api/lists", "", 401)
	}
	login("linked")
	logged := false
	for _, entry := range c.a.logs.recent(slog.LevelDebug) {
		logged = logged || entry.Message == "Disconnected single sign-on" && strings.Contains(entry.Detail, "username: linked\nby: owner")
	}
	if !logged {
		t.Fatal("it was not logged")
	}
}
