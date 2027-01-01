package main

import (
	"context"
	"strings"
	"testing"
)

func TestPublicAddress(t *testing.T) {
	for _, test := range []struct{ url, origin, want, problem string }{
		{"", "", "http://127.0.0.1:8080", ""},
		{"https://new.test/", "", "https://new.test", ""},
		{"", "https://old.test", "https://old.test", ""},
		{"https://new.test", "https://old.test", "https://new.test", ""},
		{"gifts.test", "", "", "PUBLIC_URL"},
		{"http://gifts.test", "", "", "PUBLIC_URL"},
		{"", "https://old.test/gifts", "", "PUBLIC_ORIGIN"},
	} {
		t.Setenv("PUBLIC_URL", test.url)
		t.Setenv("PUBLIC_ORIGIN", test.origin)
		if test.origin == "" && test.url == "" {
			t.Setenv("PUBLIC_ORIGIN", "http://127.0.0.1:8080")
		}
		a := testApp(t)
		err := a.configureAuth(context.Background())
		if test.problem != "" {
			if err == nil || !strings.HasPrefix(err.Error(), test.problem+" ") {
				t.Errorf("%+v: %v", test, err)
			}
		} else if err != nil || a.auth.origin != test.want {
			t.Errorf("%+v: %s %v", test, a.auth.origin, err)
		}
	}
}

func TestListenAddress(t *testing.T) {
	for address, ok := range map[string]bool{"0.0.0.0:8080": true, ":9000": true, "[::1]:80": true, "8080": false, "localhost": false, "0.0.0.0:eighty": false, "0.0.0.0:99999": false, "": false} {
		t.Setenv("ADDR", address)
		if _, err := listenAddress(); (err == nil) != ok || err != nil && !strings.HasPrefix(err.Error(), "ADDR ") {
			t.Errorf("%q: %v", address, err)
		}
	}
}
