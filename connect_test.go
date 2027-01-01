package main

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
	"math/big"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
)

// fakeProvider signs in whoever it is told to, without asking.
type fakeProvider struct {
	*httptest.Server
	mu                sync.Mutex
	subject, username string
	codes             map[string]url.Values
}

func (p *fakeProvider) person(subject, username string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.subject, p.username = subject, username
}

func newFakeProvider(t *testing.T) *fakeProvider {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	p := &fakeProvider{codes: map[string]url.Values{}}
	encode := base64.RawURLEncoding.EncodeToString
	p.Server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p.mu.Lock()
		defer p.mu.Unlock()
		switch r.URL.Path {
		case "/.well-known/openid-configuration":
			reply(w, 200, map[string]any{"issuer": p.URL, "authorization_endpoint": p.URL + "/authorize", "token_endpoint": p.URL + "/token",
				"jwks_uri": p.URL + "/keys", "id_token_signing_alg_values_supported": []string{"RS256"}})
		case "/keys":
			reply(w, 200, map[string]any{"keys": []any{map[string]string{"kty": "RSA", "kid": "test", "alg": "RS256",
				"n": encode(key.N.Bytes()), "e": encode(big.NewInt(int64(key.E)).Bytes())}}})
		case "/authorize":
			q, code := r.URL.Query(), rand.Text()
			p.codes[code] = q
			http.Redirect(w, r, q.Get("redirect_uri")+"?"+url.Values{"state": {q.Get("state")}, "code": {code}}.Encode(), 302)
		case "/token":
			_ = r.ParseForm()
			q, verifier := p.codes[r.Form.Get("code")], sha256.Sum256([]byte(r.Form.Get("code_verifier")))
			delete(p.codes, r.Form.Get("code"))
			if q == nil || encode(verifier[:]) != q.Get("code_challenge") {
				problem(w, 400, "Invalid exchange")
				return
			}
			claims, _ := json.Marshal(map[string]any{"iss": p.URL, "sub": p.subject, "aud": "client", "exp": time.Now().Add(time.Minute).Unix(),
				"iat": time.Now().Unix(), "nonce": q.Get("nonce"), "preferred_username": p.username})
			payload := encode([]byte(`{"alg":"RS256","kid":"test"}`)) + "." + encode(claims)
			digest := sha256.Sum256([]byte(payload))
			signature, _ := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, digest[:])
			reply(w, 200, map[string]any{"access_token": "test", "token_type": "Bearer", "id_token": payload + "." + encode(signature)})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(p.Close)
	return p
}

const connectPassword = "existing-password"

// connectTest is a running app with its provider, and an account for each case.
type connectTest struct {
	*testing.T
	a        *app
	provider *fakeProvider
	url      string
}

func newConnectTest(t *testing.T, autoRegister bool) *connectTest {
	t.Helper()
	c := &connectTest{T: t, a: testApp(t), provider: newFakeProvider(t)}
	hash, err := passwordHash(connectPassword)
	if err != nil {
		t.Fatal(err)
	}
	secret, err := c.a.seal("secret")
	if err != nil {
		t.Fatal(err)
	}
	c.exec(`INSERT INTO users(id,username,password,instance_admin,disabled) VALUES (1,'owner',?,1,0),(2,'Alex',?,0,0),(3,'disabled',?,0,1),(4,'passwordless',NULL,0,0),(5,'linked',?,0,0)`, hash, hash, hash, hash)
	c.exec(`INSERT INTO identities VALUES ('https://id.example.test','old',5)`)
	c.exec(`INSERT INTO login_settings(id,oidc_enabled,auto_register,provider_name,issuer,client_id,client_secret) VALUES (1,1,?,'Example SSO',?,'client',?)`, autoRegister, c.provider.URL, secret)
	handler := c.a.handler(t.TempDir())
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handler.ServeHTTP(w, r.WithContext(oidc.ClientContext(r.Context(), c.provider.Client())))
	}))
	t.Cleanup(server.Close)
	c.url, c.a.auth.origin, c.a.auth.secure = server.URL, server.URL, false
	return c
}

func (c *connectTest) exec(query string, args ...any) {
	c.Helper()
	if _, err := c.a.db.Exec(query, args...); err != nil {
		c.Fatal(err)
	}
}

func (c *connectTest) text(query string) (value string) {
	c.Helper()
	if err := c.a.db.QueryRow(query).Scan(&value); err != nil {
		c.Fatal(err)
	}
	return value
}

func (c *connectTest) browser() *http.Client {
	jar, _ := cookiejar.New(nil)
	return &http.Client{Jar: jar, Transport: c.provider.Client().Transport}
}

func (c *connectTest) send(b *http.Client, method, path, body string, status int) string {
	c.Helper()
	r, _ := http.NewRequest(method, c.url+path, strings.NewReader(body))
	r.Header.Set("Origin", c.url)
	for _, cookie := range b.Jar.Cookies(r.URL) {
		if cookie.Name == sessionCookie && method != "GET" {
			r.Header.Set("X-CSRF-Token", csrfToken(cookie.Value))
		}
	}
	w, err := b.Do(r)
	if err != nil {
		c.Fatal(err)
	}
	defer w.Body.Close()
	data, _ := io.ReadAll(w.Body)
	if w.StatusCode != status {
		c.Fatalf("%s %s: got %d, want %d: %s", method, path, w.StatusCode, status, data)
	}
	return string(data)
}

type connectState struct {
	User    *account
	Connect *struct{ Username, Refusal string }
}

func (c *connectTest) state(b *http.Client) (s connectState) {
	c.Helper()
	if err := json.Unmarshal([]byte(c.send(b, "GET", "/api/auth/session", "", 200)), &s); err != nil {
		c.Fatal(err)
	}
	return s
}

// signIn goes all the way through the provider and back, and returns where it ended.
func (c *connectTest) signIn(b *http.Client) string {
	c.Helper()
	w, err := b.Get(c.url + "/api/auth/oidc")
	if err != nil {
		c.Fatal(err)
	}
	w.Body.Close()
	return w.Request.URL.RequestURI()
}

func (c *connectTest) connect(b *http.Client, password string, status int) string {
	c.Helper()
	return c.send(b, "POST", "/api/auth/oidc/connect", `{"password":"`+password+`"}`, status)
}

func (c *connectTest) waiting(b *http.Client, username, refusal string) {
	c.Helper()
	s := c.state(b)
	if s.User != nil || s.Connect == nil || s.Connect.Username != username || (refusal == "") != (s.Connect.Refusal == "") || !strings.Contains(s.Connect.Refusal, refusal) {
		c.Fatalf("got %+v %+v, want %s waiting with %q", s.User, s.Connect, username, refusal)
	}
}

func (c *connectTest) nothingWaiting(b *http.Client) {
	c.Helper()
	if s := c.state(b); s.User != nil || s.Connect != nil {
		c.Fatalf("got %+v %+v, want nobody signed in and nothing waiting", s.User, s.Connect)
	}
}

func (c *connectTest) unchanged() {
	c.Helper()
	if got := c.text(`SELECT (SELECT count(*) FROM users) || ' ' || (SELECT group_concat(subject || user_id) FROM identities)`); got != "5 old5" {
		c.Fatalf("accounts and links: %s", got)
	}
}

func TestConnectYourAccount(t *testing.T) {
	for _, auto := range []bool{true, false} {
		c := newConnectTest(t, auto)
		previous := slog.Default()
		slog.SetDefault(slog.New(&logHandler{Handler: slog.NewTextHandler(io.Discard, nil), buffer: c.a.logs}))
		t.Cleanup(func() { slog.SetDefault(previous) })
		c.provider.person("new-subject", "aLEX") // only the case differs
		b, other := c.browser(), c.browser()
		c.signIn(b)
		c.waiting(b, "Alex", "")
		c.unchanged()

		// Only the browser that signed in can finish it, and only with the right password.
		c.nothingWaiting(other)
		c.connect(other, connectPassword, 410)
		if got := c.connect(b, "wrong-password", 401); !strings.Contains(got, "Incorrect password") {
			t.Fatal(got)
		}
		c.connect(b, "", 400)
		c.unchanged()
		page, _ := url.Parse(c.url)
		saved := b.Jar.Cookies(page)
		c.connect(b, connectPassword, 204)
		if s := c.state(b); s.User == nil || s.User.Username != "Alex" || s.Connect != nil {
			t.Fatalf("after connecting: %+v", s)
		}

		// It works once, even with the old cookie put back.
		other.Jar.SetCookies(page, saved)
		c.connect(other, connectPassword, 410)

		// From now on single sign-on is enough, whatever the name at the provider.
		c.provider.person("new-subject", "renamed")
		again := c.browser()
		if at := c.signIn(again); at != "/" || c.state(again).User == nil || c.state(again).User.Username != "Alex" {
			t.Fatalf("next sign-in ended at %s", at)
		}
		if got := c.text(`SELECT count(*) FROM users`); got != "5" {
			t.Fatalf("%s accounts", got)
		}

		var logged string
		for _, entry := range c.a.logs.recent(slog.LevelDebug) {
			logged += entry.Message + "\n" + entry.Detail + "\n"
		}
		if !strings.Contains(logged, "Connected single sign-on\nusername: Alex\naddress: 127.0.0.1") {
			t.Fatalf("not logged:\n%s", logged)
		}
		secrets := []string{connectPassword, "wrong-password", "new-subject"}
		for _, cookie := range saved {
			secrets = append(secrets, cookie.Value)
		}
		for _, secret := range secrets {
			if strings.Contains(logged, secret) {
				t.Fatalf("the log holds a secret:\n%s", logged)
			}
		}
	}
}

func TestConnectRefusals(t *testing.T) {
	c := newConnectTest(t, true)
	for username, refusal := range map[string]string{"disabled": "disabled", "passwordless": "no password", "linked": "already connected"} {
		b := c.browser()
		c.provider.person("subject-of-"+username, username)
		c.signIn(b)
		c.waiting(b, username, refusal)
		if got := c.connect(b, connectPassword, 403); !strings.Contains(got, "Ask an administrator") {
			t.Fatal(got)
		}
		c.unchanged()
	}
}

func TestConnectCancelAndExpiry(t *testing.T) {
	c := newConnectTest(t, false)
	c.provider.person("new-subject", "Alex")
	start := func() *http.Client {
		b := c.browser()
		c.signIn(b)
		c.waiting(b, "Alex", "")
		return b
	}
	gone := func(b *http.Client) {
		t.Helper()
		c.nothingWaiting(b)
		c.connect(b, connectPassword, 410)
		c.unchanged()
	}

	b := start()
	c.send(b, "DELETE", "/api/auth/oidc/connect", "", 204)
	if got := c.text(`SELECT count(*) FROM pending_links`); got != "0" {
		t.Fatal("cancelling left it waiting")
	}
	gone(b)

	b = start()
	if got := c.text(`SELECT expires-unixepoch() BETWEEN 595 AND 600 FROM pending_links`); got != "1" {
		t.Fatal("it does not expire in 10 minutes")
	}
	c.exec(`UPDATE pending_links SET expires=unixepoch()`)
	gone(b)

	// It ends when the account or the provider changes.
	hash, err := passwordHash("another-password")
	if err != nil {
		t.Fatal(err)
	}
	for _, change := range []string{
		`UPDATE users SET password='` + hash + `' WHERE id=2`,
		`UPDATE users SET disabled=1 WHERE id=2; UPDATE users SET disabled=0 WHERE id=2`,
		`UPDATE users SET instance_admin=1 WHERE id=2`,
		`UPDATE users SET username='sam' WHERE id=2; UPDATE users SET username='Alex' WHERE id=2`,
		`UPDATE login_settings SET revision=revision+1`,
	} {
		b = start()
		c.exec(change)
		gone(b)
	}
	b = start()
	c.exec(`UPDATE login_settings SET oidc_enabled=0`)
	gone(b)
}

func TestConnectCountsAsSigningIn(t *testing.T) {
	c := newConnectTest(t, true)
	c.provider.person("new-subject", "Alex")
	b := c.browser()
	c.signIn(b)
	for range attemptsPerAddress {
		c.connect(b, "wrong-password", 401)
	}
	c.connect(b, connectPassword, 429)
	c.send(c.browser(), "POST", "/api/auth/login", `{"username":"Alex","password":"`+connectPassword+`"}`, 429)
	c.unchanged()

	// Guesses at one account from many addresses run out too.
	c.a.auth.attempts = loginLimiter{}
	for c.a.auth.attempts.allow(&c.a.auth.attempts.accounts, "alex", attemptsPerAccount) {
	}
	c.connect(b, connectPassword, 429)
	c.a.auth.attempts = loginLimiter{}
	c.connect(b, connectPassword, 204)
}

func TestConnectChecksAgainWhenFinishing(t *testing.T) {
	c := newConnectTest(t, true)
	c.provider.person("new-subject", "Alex")
	c.signIn(c.browser())
	token := c.text(`SELECT token FROM pending_links`)
	p := pendingLink{issuer: c.provider.URL, subject: "new-subject", userID: 2, revision: 1}
	c.exec(`INSERT INTO identities VALUES ('https://id.example.test','meanwhile',2)`)
	if err := c.a.connectPending(context.Background(), token, p); err != errAlreadyConnected {
		t.Fatalf("connected twice: %v", err)
	}
	c.exec(`DELETE FROM identities WHERE user_id=2; INSERT INTO identities VALUES (?,'new-subject',1)`, c.provider.URL)
	if err := c.a.connectPending(context.Background(), token, p); err != errIdentityInUse {
		t.Fatalf("took another account's login: %v", err)
	}
	c.exec(`DELETE FROM identities WHERE user_id=1`)
	results := make(chan error, 5)
	for range cap(results) {
		go func() { results <- c.a.connectPending(context.Background(), token, p) }()
	}
	won := 0
	for range cap(results) {
		if err := <-results; err == nil {
			won++
		} else if err != sql.ErrNoRows {
			t.Fatal(err)
		}
	}
	if won != 1 {
		t.Fatalf("used %d times", won)
	}
}

func TestFirstSignInWithOtherNames(t *testing.T) {
	c := newConnectTest(t, true)
	b := c.browser()
	c.provider.person("spaces", " alex\t")
	c.signIn(b)
	c.waiting(b, "Alex", "")
	c.unchanged()

	// A name that only resembles one is a different person, and never gets the other's account.
	for subject, username := range map[string]string{"lookalike": "Аlex", "control": "al\x00ex", "quote": "Alex' OR 1=1", "email": "alex@example.com", "empty": ""} {
		b := c.browser()
		c.provider.person(subject, username)
		c.signIn(b)
		if s := c.state(b); s.User == nil || !strings.HasPrefix(s.User.Username, "gift-user") {
			t.Fatalf("%q: %+v", username, s)
		}
	}
	c.provider.person("newcomer", "newcomer")
	b = c.browser()
	c.signIn(b)
	if s := c.state(b); s.User == nil || s.User.Username != "newcomer" {
		t.Fatalf("a free username: %+v", s)
	}

	// Someone deleted and added again has a blocked login, which their password unblocks.
	c.exec(`INSERT INTO blocked_oidc_identities(issuer,subject) VALUES (?,'returning')`, c.provider.URL)
	c.provider.person("returning", "nobody-here")
	if at := c.signIn(c.browser()); at != "/?signin=failed" {
		t.Fatalf("a blocked login ended at %s", at)
	}
	c.provider.person("returning", "alex")
	b = c.browser()
	c.signIn(b)
	c.connect(b, connectPassword, 204)

	// Without auto-join only a matching username gets further.
	c.exec(`UPDATE login_settings SET auto_register=0`)
	c.provider.person("stranger", "stranger")
	if at := c.signIn(c.browser()); at != "/?signin=failed" {
		t.Fatalf("a stranger ended at %s", at)
	}
}

func TestPendingLinksUpgrade(t *testing.T) {
	path := filepath.Join(t.TempDir(), "christmas.db")
	db, err := openDatabase(path)
	if err != nil {
		t.Fatal(err)
	}
	// Back to how version 2 left it.
	if _, err := db.Exec(`DROP TRIGGER drop_pending_links; DROP TABLE pending_links; ALTER TABLE login_settings DROP COLUMN scopes; ALTER TABLE sessions DROP COLUMN used; DELETE FROM goose_db_version WHERE version_id>=3;
		INSERT INTO users(id,username,password) VALUES (1,'owner','hash'); INSERT INTO identities VALUES ('https://id.example.test','one',1);`); err != nil {
		t.Fatal(err)
	}
	db.Close()
	if db, err = openDatabase(path); err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var ok bool
	if err := db.QueryRow(`SELECT username='owner' AND password='hash' AND EXISTS(SELECT 1 FROM identities WHERE user_id=1)
		AND NOT EXISTS(SELECT 1 FROM pending_links) FROM users`).Scan(&ok); err != nil || !ok {
		t.Fatalf("upgrade: %v", err)
	}
	if copies, _ := filepath.Glob(path + ".before-v*"); len(copies) != 1 {
		t.Fatal("no copy was made before upgrading")
	}
}
