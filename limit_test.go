package main

import (
	"fmt"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestJunkAttemptsNeitherResetNorBlockAnAccount(t *testing.T) {
	a := &app{}
	attempt := func(address, username string) bool {
		r := httptest.NewRequest("POST", "/api/auth/login", nil)
		r.RemoteAddr = "172.18.0.2:1"
		r.Header.Set("X-Forwarded-For", address)
		return a.allowPasswordAttempt(r, username)
	}
	for i := range attemptsPerAccount {
		if !attempt(fmt.Sprintf("198.51.%d.1", i), "robin") {
			t.Fatalf("attempt %d was refused early", i)
		}
	}
	if attempt("203.0.113.1", "Robin") {
		t.Fatal("a new address got past the account limit")
	}
	for i := range 6000 {
		attempt(fmt.Sprintf("100.64.%d.%d", i/250, i%250), fmt.Sprintf("junk%d", i))
	}
	if attempt("203.0.113.2", "robin") {
		t.Fatal("junk attempts reset the account limit")
	}
	a.auth.attempts.remember("robin", "203.0.113.7")
	if !attempt("203.0.113.7", "Robin") {
		t.Fatal("guesses by strangers locked out the owner")
	}
	if attempt("203.0.113.8", "robin") {
		t.Fatal("a stranger got the owner's exemption")
	}
	refused := 0
	for i := range 100 {
		if !attempt(fmt.Sprintf("192.0.2.%d", i), fmt.Sprintf("person%d", i)) {
			refused++
		}
	}
	if refused > 2 {
		t.Fatalf("junk attempts blocked %d of 100 other people", refused)
	}
}

func TestPasswordHashingIsCapped(t *testing.T) {
	for range cap(passwordSlots) {
		passwordSlots <- struct{}{}
	}
	var done sync.WaitGroup
	for range maxPasswordsWaiting {
		done.Go(func() { passwordDigest("a long password", make([]byte, 16)) })
	}
	for deadline := time.Now().Add(5 * time.Second); passwordsWaiting.Load() < maxPasswordsWaiting; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("hashing did not wait for a free slot")
		}
	}
	a := &app{}
	if a.allowPasswordAttempt(httptest.NewRequest("POST", "/", nil), "robin") {
		t.Error("the queue has no limit")
	}
	for range cap(passwordSlots) {
		<-passwordSlots
	}
	done.Wait()
	if passwordsWaiting.Load() != 0 {
		t.Errorf("%d are still counted as waiting", passwordsWaiting.Load())
	}
	if !a.allowPasswordAttempt(httptest.NewRequest("POST", "/", nil), "robin") {
		t.Error("sign-in stayed blocked after the queue emptied")
	}
}

// 80 people sign in at once, each from their own address, so only the queue can refuse them.
func TestBurstOfSignInsIsRefusedNotQueued(t *testing.T) {
	a := testApp(t)
	h := a.handler(t.TempDir())
	hash, err := passwordHash(memberPassword)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.Exec(`INSERT INTO users(username,password,instance_admin) VALUES ('robin',?,1)`, hash); err != nil {
		t.Fatal(err)
	}
	for range cap(passwordSlots) {
		passwordSlots <- struct{}{}
	}
	const people = 80
	start, codes := make(chan struct{}), make(chan int, people)
	for i := range people {
		go func() {
			<-start
			r := httptest.NewRequest("POST", "/api/auth/login", strings.NewReader(fmt.Sprintf(`{"username":"person%d","password":"%s"}`, i, memberPassword)))
			r.RemoteAddr = fmt.Sprintf("198.51.%d.1:1", i)
			r.Header.Set("Origin", "https://gifts.test")
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			codes <- w.Code
		}()
	}
	close(start)
	// With every slot taken, all but the queue must be answered at once.
	for i := range people - maxPasswordsWaiting {
		select {
		case code := <-codes:
			if code != 429 {
				t.Errorf("a refused sign-in got %d", code)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("only %d of %d were refused; %d are waiting", i, people-maxPasswordsWaiting, passwordsWaiting.Load())
		}
	}
	for range cap(passwordSlots) {
		<-passwordSlots
	}
	for range maxPasswordsWaiting {
		if code := <-codes; code != 401 {
			t.Errorf("a waiting sign-in got %d", code)
		}
	}
	request(t, h, "POST", "/api/auth/login", `{"username":"robin","password":"`+memberPassword+`"}`, nil, 204)
}
