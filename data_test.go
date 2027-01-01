package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

func TestExportHoldsOnlyYourOwnData(t *testing.T) {
	a := testApp(t)
	h := a.handler(t.TempDir())
	robin, sam := signedIn(t, a, h, "robin"), signedIn(t, a, h, "sam")
	request(t, h, "GET", "/api/account/export", "", nil, 401)

	// Robin plans a surprise for Sam, and shares another list with Sam.
	request(t, h, "POST", "/api/groups", `{"name":"Secret family"}`, robin, 201)
	request(t, h, "POST", "/api/lists", `{"groupId":1,"year":2025}`, robin, 201)
	request(t, h, "POST", "/api/lists", `{"groupId":1,"year":2026}`, robin, 201)
	request(t, h, "POST", "/api/lists/1/gifts", `{"recipient":"Sam","name":"Surprise telescope","priceCents":19900,"status":"Purchased","notes":"behind the boiler"}`, robin, 204)
	request(t, h, "POST", "/api/lists/2/gifts", `{"recipient":"Pat","name":"Shared kettle","priceCents":null,"status":"Idea"}`, robin, 204)
	request(t, h, "PUT", "/api/lists/2/shares", `{"username":"sam","role":"editor"}`, robin, 204)
	request(t, h, "PUT", "/api/account/tax", `{"ratePpm":82500}`, robin, 204)

	request(t, h, "POST", "/api/groups", `{"name":"Friends"}`, sam, 201)
	request(t, h, "POST", "/api/lists", `{"groupId":2,"year":2026}`, sam, 201)
	request(t, h, "POST", "/api/lists/3/gifts", `{"recipient":"Alex","name":"Puzzle","priceCents":1500,"status":"Purchased"}`, sam, 204)
	request(t, h, "POST", "/api/checklist/2025", `{"name":"Send cards","yearly":true}`, sam, 201)
	request(t, h, "PUT", "/api/checklist/2026/1", `{"done":true}`, sam, 204)

	export := func(cookie *http.Cookie) (string, exportedData) {
		t.Helper()
		w := request(t, h, "GET", "/api/account/export", "", cookie, 200)
		if kind := w.Header().Get("Content-Disposition"); !strings.HasPrefix(kind, "attachment; filename=") {
			t.Errorf("it opens instead of downloading: %q", kind)
		}
		var data exportedData
		if err := json.Unmarshal(w.Body.Bytes(), &data); err != nil {
			t.Fatal(err)
		}
		return w.Body.String(), data
	}
	text, data := export(sam)
	for _, secret := range []string{"telescope", "boiler", "kettle", "Secret family", "robin", "Pat"} {
		if strings.Contains(text, secret) {
			t.Errorf("Sam's export gives away %q", secret)
		}
	}
	if len(data.Lists) != 1 || data.Lists[0].Group != "Friends" || len(data.Lists[0].Gifts) != 1 || data.Lists[0].Gifts[0].Name != "Puzzle" ||
		len(data.Lists[0].History) != 1 || len(data.Checklist) != 1 || fmt.Sprint(data.Checklist[0].DoneIn) != "[2026]" {
		t.Errorf("Sam's export: %s", text)
	}
	text, data = export(robin)
	if len(data.Lists) != 2 || len(data.Lists[0].SharedWith) != 1 || data.Profile.TaxRatePPM == nil || strings.Contains(text, "Puzzle") {
		t.Errorf("Robin's export: %s", text)
	}
	for _, secret := range []string{memberPassword, "password", "token"} {
		if strings.Contains(text, secret) {
			t.Errorf("the export holds %q", secret)
		}
	}
}

func TestDeletingYourOwnAccount(t *testing.T) {
	a := testApp(t)
	h := a.handler(t.TempDir())
	robin, sam, alex := signedIn(t, a, h, "robin"), signedIn(t, a, h, "sam"), signedIn(t, a, h, "alex")
	if _, err := a.db.Exec(`INSERT INTO users(id,username) VALUES (9,'sso-only'); INSERT INTO sessions(token,user_id,expires,used) VALUES (?,9,unixepoch()+60,unixepoch())`, tokenHash("sso")); err != nil {
		t.Fatal(err)
	}
	refusal := func(cookie *http.Cookie) string {
		t.Helper()
		var answer struct{ Refusal string }
		if err := json.Unmarshal(request(t, h, "GET", "/api/account/deletion", "", cookie, 200).Body.Bytes(), &answer); err != nil {
			t.Fatal(err)
		}
		return answer.Refusal
	}
	const right = `{"password":"` + memberPassword + `"}`
	request(t, h, "DELETE", "/api/account", right, nil, 401)

	// The only administrator, someone with lists and someone without a password stay.
	request(t, h, "DELETE", "/api/account", right, robin, 409)
	request(t, h, "POST", "/api/groups", `{"name":"Family"}`, sam, 201)
	request(t, h, "DELETE", "/api/account", right, sam, 409)
	request(t, h, "DELETE", "/api/account", `{"password":""}`, &http.Cookie{Name: sessionCookie, Value: "sso"}, 403)
	for who, cookie := range map[string]*http.Cookie{"administrator": robin, "gift lists": sam, "no password": {Name: sessionCookie, Value: "sso"}} {
		if got := refusal(cookie); !strings.Contains(got, who) {
			t.Errorf("%s: %q", who, got)
		}
	}

	if got := refusal(alex); got != "" {
		t.Errorf("Alex may not leave: %q", got)
	}
	request(t, h, "DELETE", "/api/account", `{"password":"not-the-password"}`, alex, 400)
	request(t, h, "GET", "/api/groups", "", alex, 200)
	request(t, h, "DELETE", "/api/account", right, alex, 204)
	request(t, h, "GET", "/api/groups", "", alex, 401)
	var left int
	if err := a.db.QueryRow(`SELECT count(*) FROM users`).Scan(&left); err != nil || left != 3 {
		t.Fatalf("%d people are left: %v", left, err)
	}
}

func TestHistoryGoesBackPastTheFirstPage(t *testing.T) {
	a := testApp(t)
	h := a.handler(t.TempDir())
	robin, sam := signedIn(t, a, h, "robin"), signedIn(t, a, h, "sam")
	request(t, h, "POST", "/api/groups", `{"name":"Family"}`, robin, 201)
	request(t, h, "POST", "/api/lists", `{"groupId":1,"year":2026}`, robin, 201)
	if _, err := a.db.Exec(`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i<250)
		INSERT INTO gift_history(list_id,actor,action,recipient,items) SELECT 1,'robin','Updated','Pat','Gift '||i FROM n`); err != nil {
		t.Fatal(err)
	}
	seen, before := 0, ""
	for _, want := range []int{100, 100, 50, 0} {
		var page []giftEvent
		if err := json.Unmarshal(request(t, h, "GET", "/api/lists/1/history"+before, "", robin, 200).Body.Bytes(), &page); err != nil {
			t.Fatal(err)
		}
		if len(page) != want {
			t.Fatalf("after %d: %d entries, want %d", seen, len(page), want)
		}
		for _, event := range page {
			if event.Items != fmt.Sprintf("Gift %d", 250-seen) {
				t.Fatalf("entry %d is %s", seen, event.Items)
			}
			seen++
			before = fmt.Sprintf("?before=%d", event.ID)
		}
	}
	request(t, h, "GET", "/api/lists/1/history?before=x", "", robin, 400)
	request(t, h, "GET", "/api/lists/1/history?before=50", "", sam, 404)
}
