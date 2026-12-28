package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/internal/ownertest"
)

// rules is what alice, the owner, puts in force here and in e2e.sh.
//
//go:embed testdata/rules.json
var rules []byte

// The deploy declares the owner by Z0_OWNER, as every app does.
func init() { _ = os.Setenv("Z0_OWNER", alice) }

const (
	alice = "00000000-0000-4000-8000-0000000a11ce" // the owner, as realm.json fixes the ids
	bob   = "00000000-0000-4000-8000-000000000b0b"
	carol = "00000000-0000-4000-8000-0000000ca201"
	res   = "http://localhost:8181"
)

// TestTheRowsOfTheOwner runs what e2e.sh checks of the rows, with a verifier in place of Keycloak.
func TestTheRowsOfTheOwner(t *testing.T) {
	t.Parallel()
	// z0 checks a token that holds a name of the catalogue, so each token holds every scope of the app; orders:write is the
	// scope no operation names that the rows test: bob lacks it.
	writer, err := z0.Scopes(schemas) // Order declares orders:write (Scopes()), so the catalogue holds it
	if err != nil {
		t.Fatal(err)
	}
	app := slices.DeleteFunc(slices.Clone(writer), func(s string) bool { return s == "orders:write" })
	verify := func(_ context.Context, tok string) (z0.Principal, error) {
		p := map[string]z0.Principal{"alice": {Actor: alice, Scopes: writer}, "bob": {Actor: bob, Scopes: app}, "carol": {Actor: carol, Scopes: writer}}[tok]
		if p.Actor == "" {
			return p, z0.ErrInvalidToken
		}
		p.Audience = []string{res, res + "/mcp"}
		return p, nil
	}
	srv, err := z0.New(schemas, z0.WithAuth(res, verify, "http://localhost:8180/realms/z0"), pgOption(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Close)
	if err := ownertest.PutInForce(srv, ownertest.Bearer("alice"), rules); err != nil {
		t.Fatal(err)
	}
	do := func(method, path, tok, body string) (int, map[string]any) {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Host = "localhost"
		r.Header.Set("Authorization", "Bearer "+tok)
		if body != "" {
			r.Header.Set("Content-Type", "application/json")
		}
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, r)
		var m map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &m)
		return w.Code, m
	}
	for _, c := range []struct{ who, tok, user, org string }{{"alice", "alice", alice, "acme"}, {"bob", "bob", bob, "acme"}, {"carol", "carol", carol, "beta"}} {
		if st, _ := do("POST", "/memberships", "alice", `{"user_id":"`+c.user+`","org":"`+c.org+`"}`); st != 201 {
			t.Fatalf("the owner adds %s: %d", c.who, st)
		}
	}
	if st, _ := do("POST", "/memberships", "carol", `{"user_id":"`+carol+`","org":"acme"}`); st != 403 {
		t.Errorf("carol adds herself to acme: %d", st)
	}
	st, m := do("POST", "/orders", "alice", `{"number":"A-1","org":"acme"}`)
	if st != 201 {
		t.Fatalf("alice creates: %d %v", st, m)
	}
	id, _ := m["id"].(string)
	if st, _ := do("POST", "/orders", "alice", `{"number":"B-1","org":"beta"}`); st != 403 {
		t.Errorf("alice creates beta's: %d", st)
	}
	if st, m := do("GET", "/orders", "bob", ""); st != 200 || len(m["items"].([]any)) != 1 {
		t.Errorf("bob lists: %d %v", st, m)
	}
	if st, m := do("POST", "/orders", "bob", `{"number":"A-2","org":"acme"}`); st != 403 || m["code"] != "forbidden" {
		t.Errorf("bob creates: %d %v", st, m)
	}
	if st, m := do("GET", "/orders", "carol", ""); st != 200 || len(m["items"].([]any)) != 0 {
		t.Errorf("carol lists: %d %v", st, m)
	}
	if st, _ := do("GET", "/orders/"+id, "carol", ""); st != 404 {
		t.Errorf("carol gets acme's: %d", st)
	}
}
