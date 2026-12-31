package main

import (
	"fmt"
	"net/http/httptest"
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
	if !a.allowPasswordAttempt(httptest.NewRequest("POST", "/", nil), "robin") {
		t.Error("sign-in stayed blocked after the queue emptied")
	}
}
