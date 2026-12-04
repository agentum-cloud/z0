package main

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/policy"
	"github.com/agentum-cloud/z0/examples/orders/z0/schema"
)

// trial is the app main serves (the same options()), with ORDERS_DEV_LOGIN set or not; do sends a request as a bearer token ("" for none).
type trial struct {
	t   *testing.T
	app *z0.App
}

func newTrial(t *testing.T, login string) trial {
	t.Helper()
	database(t)
	t.Setenv("ORDERS_DEV_LOGIN", login)
	t.Setenv("Z0_LISTEN", "")
	opts, err := options()
	if err != nil {
		t.Fatal(err)
	}
	schemas, err := policy.Schemas(schema.All)
	if err != nil {
		t.Fatal(err)
	}
	app, err := z0.New(schemas, opts...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	return trial{t, app}
}

func (a trial) do(remote, token, method, path, body string, hdr ...string) (int, string, string) {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Host, req.RemoteAddr = "localhost", remote
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	w := httptest.NewRecorder()
	a.app.ServeHTTP(w, req)
	return w.Code, w.Body.String(), w.Header().Get("ETag")
}

const here = "127.0.0.1:5000"

// The trial login signs alice and bob in as persons, shows each their own records, and refuses what is not a direct caller on this machine.
func TestTheTrialLogin(t *testing.T) {
	a := newTrial(t, "1")
	if c, b, _ := a.do(here, "alice", "POST", "/customers", `{"name":"Acme"}`); c != 201 {
		t.Fatalf("alice creates: %d %s", c, b)
	}
	if c, b, _ := a.do(here, "alice", "GET", "/customers", ""); c != 200 || !strings.Contains(b, "Acme") {
		t.Errorf("alice lists: %d %s", c, b)
	}
	if c, b, _ := a.do(here, "bob", "GET", "/customers", ""); c != 200 || strings.Contains(b, "Acme") {
		t.Errorf("bob lists: %d %s", c, b)
	}
	for name, c := range map[string]struct {
		remote, token string
		hdr           []string
		want          int
	}{
		"no token":          {here, "", nil, 401},
		"an unknown user":   {here, "eve", nil, 401},
		"another machine":   {"192.0.2.1:5000", "alice", nil, 403},
		"a proxy on a host": {here, "alice", []string{"X-Forwarded-For", "203.0.113.9"}, 403},
		"Forwarded":         {here, "alice", []string{"Forwarded", "for=203.0.113.9"}, 403},
		"X-Real-IP":         {here, "alice", []string{"X-Real-IP", "203.0.113.9"}, 403},
	} {
		if got, _, _ := a.do(c.remote, c.token, "GET", "/customers", "", c.hdr...); got != c.want {
			t.Errorf("%s: %d, want %d", name, got, c.want)
		}
	}
}

// With no ORDERS_DEV_LOGIN there is no login at all: the name of a user opens nothing.
func TestTheTrialLoginIsOffByDefault(t *testing.T) {
	a := newTrial(t, "")
	for _, token := range []string{"alice", ""} {
		if c, b, _ := a.do(here, token, "GET", "/customers", ""); c != 403 {
			t.Errorf("token %q with no login configured: %d %s", token, c, b)
		}
	}
}

// The trial login refuses to start when the app would listen beyond this machine, and the memory store, which does not run the seed, is refused
// with the reason.
func TestTheTrialLoginRefusesToStartBeyondLoopback(t *testing.T) {
	for listen, ok := range map[string]bool{"": true, "127.0.0.1:9000": true, "localhost:9000": true, "[::1]:9000": true, ":9000": false, "0.0.0.0:9000": false, "[::]:9000": false, "192.0.2.1:9000": false, "9000": false} {
		if _, err := trialLogin(listen); (err == nil) != ok {
			t.Errorf("Z0_LISTEN=%q: %v", listen, err)
		}
	}
	t.Setenv("ORDERS_DEV_LOGIN", "1")
	t.Setenv("Z0_LISTEN", "0.0.0.0:8080")
	if _, err := options(); err == nil || !strings.Contains(err.Error(), "loopback") {
		t.Errorf("options with a public address: %v", err)
	}
	t.Setenv("Z0_LISTEN", "")
	t.Setenv("Z0_STORE", "memory")
	if _, err := options(); err == nil || !strings.Contains(err.Error(), "memory store") {
		t.Errorf("options on the memory store: %v", err)
	}
}

// A signed-in person drafts a change of the policy (everyone reads the products), the other approves and activates it, and the answers change: the
// demo can change its policy, which the lock-out test of the seed promised.
func TestTheTrialPeopleCanChangeThePolicy(t *testing.T) {
	a := newTrial(t, "1")
	if c, b, _ := a.do(here, "alice", "POST", "/products", `{"sku":"s1","title":"t","price":1}`); c != 201 {
		t.Fatalf("create: %d %s", c, b)
	}
	list := func() string { _, b, _ := a.do(here, "bob", "GET", "/products", ""); return b }
	if strings.Contains(list(), `"s1"`) {
		t.Fatal("bob sees alice's product before the change")
	}
	seed, err := os.ReadFile("policy/seed.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(seed, &doc); err != nil {
		t.Fatal(err)
	}
	doc["tables"] = append(doc["tables"].([]any), map[string]any{"key": "everyone-reads-products", "resource": "product",
		"hit": "PRIORITY", "outputs": []any{map[string]any{"name": "effect", "values": []any{"deny", "allow"}}}, "default": map[string]any{"effect": "deny"},
		"rows": []any{map[string]any{"key": "read", "then": map[string]any{"effect": "allow"}, "when": map[string]any{"field": "$request.action", "in": []any{"get", "list"}}}}})
	draft, _ := json.Marshal(map[string]any{"title": "everyone reads products", "reason": "a trial", "document": doc})
	c, out, _ := a.do(here, "alice", "POST", "/policy_versions", string(draft))
	var v struct{ ID string }
	if c != 201 || json.Unmarshal([]byte(out), &v) != nil {
		t.Fatalf("draft: %d %s", c, out)
	}
	move := func(who, name string) int {
		_, _, etag := a.do(here, who, "GET", "/policy_versions/"+v.ID, "")
		body := `{}`
		if name == "activate" {
			body = `{"acknowledge":["widens"]}` // the trial widens reads: the person who activates acknowledges it
		}
		c, out, _ := a.do(here, who, "POST", "/policy_versions/"+v.ID+"/"+name, body, "If-Match", etag)
		if c != 200 {
			t.Logf("%s: %s", name, out)
		}
		return c
	}
	if c := move("alice", "check"); c != 200 {
		t.Fatalf("check: %d", c)
	}
	if c, out, _ := a.do(here, "bob", "POST", "/policy_approvals", `{"policy_version_id":"`+v.ID+`","reason":"read it"}`); c != 201 {
		t.Fatalf("approve: %d %s", c, out)
	}
	if c := move("bob", "activate"); c != 200 {
		t.Fatalf("activate: %d", c)
	}
	if !strings.Contains(list(), `"s1"`) {
		t.Errorf("bob does not see the product after the change: %s", list())
	}
}
