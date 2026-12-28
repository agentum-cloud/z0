package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/examples/orders/z0/schema"
	"github.com/agentum-cloud/z0/internal/ownertest"
)

const aud = "https://orders.test"

// verify maps a token to a principal of each kind; a request with no token is a visitor or unsigned.
func verify(_ context.Context, tok string) (z0.Principal, error) {
	var scopes []string
	for _, r := range []string{"customers", "orders", "products"} {
		for _, a := range []string{"read", "list", "create", "update", "patch", "delete", "restore", "erase"} {
			scopes = append(scopes, r+":"+a)
		}
	}
	p := z0.Principal{Actor: tok, Scopes: append(scopes, "orders:pay", "orders:ship", "orders:cancel"), Audience: []string{aud}}
	switch tok {
	case "ann", "bob", "carol":
		p.Kind = z0.KindPerson
	case "bot":
		p.Kind = z0.KindAgent
	case "svc":
		p.Kind = z0.KindService
	case "unk": // a verifier that leaves the kind empty
	case "alice": // the owner, whose token is of a login and of no list of scopes: she puts the rules in force and makes no record
		p.Kind, p.Scopes = z0.KindPerson, nil
	default:
		return z0.Principal{}, z0.ErrInvalidToken
	}
	return p, nil
}

func call(t *testing.T, base, tok, method, path, body string) (int, []byte) {
	t.Helper()
	r, _ := http.NewRequest(method, base+path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	if tok != "" {
		r.Header.Set("Authorization", "Bearer "+tok)
	}
	resp, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var b bytes.Buffer
	_, _ = b.ReadFrom(resp.Body)
	return resp.StatusCode, b.Bytes()
}

// etag is the version of a record as its owner reads it now, for the If-Match of the next change ("1" when the owner can no longer read it).
func etag(t *testing.T, base, owner, path string) string {
	t.Helper()
	r, _ := http.NewRequest("GET", base+path+"?include_deleted=true", nil)
	r.Header.Set("Authorization", "Bearer "+owner)
	resp, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if e := resp.Header.Get("ETag"); resp.StatusCode == 200 && e != "" {
		return e
	}
	return `"1"`
}

// change is a PATCH, a DELETE, a restore or a pay with the If-Match the record has now.
func change(t *testing.T, base, tok, owner, method, path, body string) int {
	t.Helper()
	r, _ := http.NewRequest(method, base+path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("If-Match", etag(t, base, owner, strings.TrimSuffix(strings.TrimSuffix(path, "/restore"), "/pay")))
	if tok != "" {
		r.Header.Set("Authorization", "Bearer "+tok)
	}
	resp, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	return resp.StatusCode
}

func idOf(t *testing.T, body []byte) string {
	t.Helper()
	var r struct{ ID string }
	if err := json.Unmarshal(body, &r); err != nil || r.ID == "" {
		t.Fatalf("no id in %s", body)
	}
	return r.ID
}

// visible lists the names (or numbers) a caller sees, sorted, or the status when the list is refused.
func visible(t *testing.T, base, tok, res, key string) string {
	code, out := call(t, base, tok, "GET", "/"+res+"?limit=200", "")
	if code != 200 {
		return fmt.Sprint(code)
	}
	var page struct{ Items []map[string]any }
	if err := json.Unmarshal(out, &page); err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, it := range page.Items {
		names = append(names, fmt.Sprint(it[key]))
	}
	slices.Sort(names)
	return strings.Join(names, ",")
}

// scenario runs the same requests for every kind of caller on the three resources and returns one line for each answer.
func scenario(t *testing.T, base string) []string {
	var lines []string
	say := func(f string, a ...any) { lines = append(lines, fmt.Sprintf(f, a...)) }
	callers := []string{"ann", "bob", "bot", "svc", "unk", ""}
	last := []string{"bob", "bot", "svc", "unk", "", "ann"} // the owner deletes last, so the others meet a live record
	name := func(c string) string {
		if c == "" {
			return "visitor"
		}
		return c
	}
	for _, res := range []struct{ plural, key, patch string }{{"customers", "name", `{"name":"changed"}`}, {"products", "sku", `{"title":"changed"}`}, {"orders", "number", `{"total":1}`}} {
		body := func(n, cust string) string {
			switch res.plural {
			case "products":
				return `{"sku":"` + n + `","title":"t","price":1}`
			case "orders":
				return `{"number":"` + n + `","customer_id":"` + cust + `"}`
			}
			return `{"name":"` + n + `"}`
		}
		// the customer an order names is made by each caller in turn, so that an order is judged on its own rule
		cust := map[string]string{}
		for _, c := range callers {
			code, out := call(t, base, c, "POST", "/customers", `{"name":"c-`+name(c)+`"}`)
			say("%s create customer for %s: %d", name(c), res.plural, code)
			if code == 201 {
				cust[c] = idOf(t, out)
			}
		}
		ids := map[string]string{}
		for _, c := range callers {
			code, out := call(t, base, c, "POST", "/"+res.plural, body(res.plural[:3]+"-"+name(c), cust[c]))
			say("%s create %s: %d", name(c), res.plural, code)
			if code == 201 {
				ids[c] = idOf(t, out)
			}
		}
		code, _ := call(t, base, "bob", "POST", "/"+res.plural, body(res.plural[:3]+"-x", cust["ann"])) // names the customer of another caller
		say("bob create %s naming ann's customer: %d", res.plural, code)
		for _, c := range callers {
			say("%s list %s: %s", name(c), res.plural, visible(t, base, c, res.plural, res.key))
			for _, o := range []string{"ann", "bob", "bot"} {
				if ids[o] == "" {
					continue
				}
				code, _ := call(t, base, c, "GET", "/"+res.plural+"/"+ids[o], "")
				say("%s get %s of %s: %d", name(c), res.plural, o, code)
				say("%s patch %s of %s: %d", name(c), res.plural, o, change(t, base, c, o, "PATCH", "/"+res.plural+"/"+ids[o], res.patch))
			}
		}
		for _, c := range last {
			for _, o := range []string{"ann", "bob"} {
				if ids[o] == "" {
					continue
				}
				say("%s delete %s of %s: %d", name(c), res.plural, o, change(t, base, c, o, "DELETE", "/"+res.plural+"/"+ids[o], ""))
				say("%s restore %s of %s: %d", name(c), res.plural, o, change(t, base, c, o, "POST", "/"+res.plural+"/"+ids[o]+"/restore", ""))
			}
		}
		if res.plural != "orders" {
			continue
		}
		for _, c := range []string{"bot", "svc", "unk", "", "bob"} { // bob, who may, pays last, so the others meet a new order
			say("%s pay orders of bot: %d", name(c), change(t, base, c, "bot", "POST", "/orders/"+ids["bot"]+"/pay", ""))
		}
	}
	return lines
}

// newApp is the app the golden runs against.
func newApp(t *testing.T) string {
	t.Helper()
	pool := database(t)
	app, err := z0.New(schema.All, z0.WithPool(pool), z0.WithAuth(aud, verify, "https://idp.test"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	if err := ownertest.PutInForce(app, ownertest.Bearer("alice"), rules); err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(app)
	t.Cleanup(ts.Close)
	return ts.URL
}

// TestAnswersAreThoseOfTheGoldenFile: every kind of caller gets the answers of testdata/rules.json recorded in the golden file (a signed-in
// caller has the records they created; a person also reads and pays every order, but no order they wrote). Z0_GOLDEN=1 records.
func TestAnswersAreThoseOfTheGoldenFile(t *testing.T) {
	t.Parallel()
	got := strings.Join(scenario(t, newApp(t)), "\n") + "\n"
	if os.Getenv("Z0_GOLDEN") != "" {
		if err := os.WriteFile("testdata/golden.txt", []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile("testdata/golden.txt")
	if err != nil {
		t.Fatal(err)
	}
	if got != string(want) {
		gl, wl := strings.Split(got, "\n"), strings.Split(string(want), "\n")
		for i := range gl {
			if i >= len(wl) || gl[i] != wl[i] {
				t.Fatalf("line %d: got %q, want %q", i+1, gl[i], wl[min(i, len(wl)-1)])
			}
		}
		t.Fatalf("got %d lines, want %d", len(gl), len(wl))
	}
}
