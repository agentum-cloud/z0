package main

import (
	_ "embed"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/examples/orders/z0/schema"
	"github.com/agentum-cloud/z0/internal/ownertest"
	"github.com/jackc/pgx/v5/pgxpool"
)

// env is the environment a test gives options (its getenv); a name it lacks is empty.
type env map[string]string

func (e env) get(k string) string { return e[k] }

// rules is what alice puts in force in these tests: somebody wrote it for this shop, so it says more than the ready-made ones.
//
//go:embed testdata/rules.json
var rules []byte

// trial is the app main serves (the same options()), with ORDERS_DEV_LOGIN set or not and the rules in force; do sends a request as a bearer token ("" for none).
type trial struct {
	t   *testing.T
	app *z0.App
}

func newTrial(t *testing.T, login string) trial {
	t.Helper()
	app, err := openedApp(database(t), login)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	return trial{t, app}
}

// openedApp is trialApp once alice has put the rules in force, for which she signs in by the trial login.
func openedApp(pool *pgxpool.Pool, login string) (*z0.App, error) {
	app, err := trialApp(pool, "1")
	if err != nil {
		return nil, err
	}
	if err := ownertest.PutInForce(app, ownertest.Bearer("alice"), rules); err != nil || login != "1" {
		app.Close()
		if err != nil {
			return nil, err
		}
		return trialApp(pool, login)
	}
	return app, nil
}

// trialApp is the app main serves on pool, with ORDERS_DEV_LOGIN set to login.
func trialApp(pool *pgxpool.Pool, login string) (*z0.App, error) {
	opts, err := options(env{"ORDERS_DEV_LOGIN": login}.get)
	if err != nil {
		return nil, err
	}
	return z0.New(schema.All, append(opts, z0.WithPool(pool))...)
}

func (a trial) do(remote, token, method, path, body string, hdr ...string) (int, string, string) {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Host, req.RemoteAddr = "localhost", remote
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for i := 0; i+1 < len(hdr); i += 2 {
		if i > 0 && hdr[i] == hdr[i-2] {
			req.Header.Add(hdr[i], hdr[i+1])
			continue
		}
		req.Header.Set(hdr[i], hdr[i+1])
	}
	w := httptest.NewRecorder()
	a.app.ServeHTTP(w, req)
	return w.Code, w.Body.String(), w.Header().Get("ETag")
}

const here = "127.0.0.1:5000"

// The trial login signs alice and bob in as persons, shows each their own records, and refuses what is not a direct caller on this machine.
func TestTheTrialLogin(t *testing.T) {
	t.Parallel()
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
		"no token":           {here, "", nil, 401},
		"an unknown user":    {here, "eve", nil, 401},
		"another machine":    {"192.0.2.1:5000", "alice", nil, 403},
		"a proxy on a host":  {here, "alice", []string{"X-Forwarded-For", "203.0.113.9"}, 403},
		"an empty line":      {here, "alice", []string{"X-Forwarded-For", "", "X-Forwarded-For", "203.0.113.9"}, 403},
		"an empty Forwarded": {here, "alice", []string{"Forwarded", ""}, 403},
		"an empty X-Real-IP": {here, "alice", []string{"X-Real-IP", ""}, 403},
		"Forwarded":          {here, "alice", []string{"Forwarded", "for=203.0.113.9"}, 403},
		"X-Real-IP":          {here, "alice", []string{"X-Real-IP", "203.0.113.9"}, 403},
	} {
		if got, _, _ := a.do(c.remote, c.token, "GET", "/customers", "", c.hdr...); got != c.want {
			t.Errorf("%s: %d, want %d", name, got, c.want)
		}
	}
}

// The trial is closed, to its owners too, until one of them has put a rule in force; and what is in force then stays over a second start, a resource that an owner
// closed again too.
func TestTheTrialIsClosedUntilAnOwnerChooses(t *testing.T) {
	t.Parallel()
	pool := database(t)
	start := func() trial {
		t.Helper()
		app, err := trialApp(pool, "1")
		if err != nil {
			t.Fatal(err)
		}
		return trial{t, app}
	}
	a := start()
	for _, p := range people {
		for _, path := range []string{"/customers", "/orders", "/products"} {
			if c, b, _ := a.do(here, p.ID, "GET", path, ""); c != 403 {
				t.Errorf("%s lists %s in a new shop: %d %s", p.ID, path, c, b)
			}
		}
		if c, b, _ := a.do(here, p.ID, "POST", "/customers", `{"name":"Acme"}`); c != 403 {
			t.Errorf("%s makes a customer in a new shop: %d %s", p.ID, c, b)
		}
	}
	var made int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM decisions WHERE resource IN ('customer', 'order', 'product')`).Scan(&made); err != nil || made != 0 {
		t.Errorf("a new shop has %d rules of its own (%v)", made, err)
	}
	if err := ownertest.PutInForce(a.app, ownertest.Bearer("alice"), rules); err != nil {
		t.Fatal(err)
	}
	if c, b, _ := a.do(here, "alice", "POST", "/customers", `{"name":"Acme"}`); c != 201 {
		t.Errorf("alice makes a customer: %d %s", c, b)
	}
	decision, c, out := draft(t, a, "bob", "product", func([]any) []any { return []any{} })
	if c != 201 {
		t.Fatalf("draft: %d %s", c, out)
	}
	if c, b := activate(t, a, "bob", decision, out); c != 200 {
		t.Fatalf("activate: %d %s", c, b)
	}
	inForce := func() (out string) {
		t.Helper()
		if err := pool.QueryRow(t.Context(), `SELECT string_agg(concat(resource, ' ', active_version_id, ' ', version), ', ' ORDER BY resource) FROM decisions`).Scan(&out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	before := inForce()
	a.app.Close()
	a = start()
	defer a.app.Close()
	if now := inForce(); now != before {
		t.Errorf("the second start: %s, want %s", now, before)
	}
	for path, want := range map[string]int{"/customers": 200, "/products": 403} {
		if c, b, _ := a.do(here, "alice", "GET", path, ""); c != want {
			t.Errorf("alice lists %s after a second start: %d %s, want %d", path, c, b, want)
		}
	}
}

// With no ORDERS_DEV_LOGIN there is no login at all: the name of a user opens nothing.
func TestTheTrialLoginIsOffByDefault(t *testing.T) {
	t.Parallel()
	a := newTrial(t, "")
	for _, token := range []string{"alice", ""} {
		if c, b, _ := a.do(here, token, "GET", "/customers", ""); c != 403 {
			t.Errorf("token %q with no login configured: %d %s", token, c, b)
		}
	}
}

// The screens and their login are there with ORDERS_DEV_LOGIN alone. The page of the login offers the three people, signs in the one who is chosen and
// nobody else, and leads to a page of the app and to no other place; as the bearer token does, the session serves a direct caller on this machine alone.
func TestTheScreensComeWithTheTrialLogin(t *testing.T) {
	t.Parallel()
	off := newTrial(t, "")
	for _, path := range []string{"/app", "/login", "/login?as=alice", "/logout"} {
		if c, b, _ := off.do(here, "", "GET", path, ""); c != 404 {
			t.Errorf("GET %s with no trial login: %d %s", path, c, b)
		}
	}
	a := newTrial(t, "1")
	ask := func(method, remote, path, session string, hdr ...string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "http://localhost"+path, nil)
		r.RemoteAddr = remote
		r.Header.Set("Sec-Fetch-Mode", "navigate")
		r.Header.Set("Sec-Fetch-Dest", "document")
		if session != "" {
			r.AddCookie(&http.Cookie{Name: cookie, Value: session})
		}
		for i := 0; i+1 < len(hdr); i += 2 {
			r.Header.Set(hdr[i], hdr[i+1])
		}
		w := httptest.NewRecorder()
		a.app.ServeHTTP(w, r)
		return w
	}
	get := func(remote, path, session string, hdr ...string) *httptest.ResponseRecorder {
		return ask("GET", remote, path, session, hdr...)
	}
	for _, path := range []string{"/login", "/login?as=eve"} {
		w := get(here, path, "")
		for _, p := range people {
			if !strings.Contains(w.Body.String(), "/login?as="+p.ID+"&amp;return=") {
				t.Errorf("GET %s does not offer %s: %d", path, p.ID, w.Code)
			}
		}
		if len(w.Result().Cookies()) != 0 {
			t.Errorf("GET %s signs somebody in", path)
		}
	}
	for back, want := range map[string]string{"": "/app", "/app/orders?status=new": "/app/orders?status=new", "https://evil.example": "/app", "//evil.example": "/app", "/apple": "/app",
		"/app/../logout": "/app", "/app/%2e%2e/logout": "/app", "/app//orders": "/app", "https://evil.example/app/orders": "/app/orders", `/app/\evil.example`: "/app/%5Cevil.example"} {
		w := get(here, "/login?as=bob&return="+url.QueryEscape(back), "")
		if set := w.Result().Cookies(); w.Code != http.StatusSeeOther || w.Header().Get("Location") != want || len(set) != 1 || set[0].Value != "bob" || !set[0].HttpOnly || !set[0].Secure {
			t.Errorf("bob signs in for %q: %d to %q %v, want %q", back, w.Code, w.Header().Get("Location"), set, want)
		}
	}
	if w := ask("POST", here, "/logout", "bob", "Sec-Fetch-Site", "cross-site"); w.Code != 403 || len(w.Result().Cookies()) != 0 {
		t.Errorf("another site signs bob out: %d %v", w.Code, w.Header())
	}
	if w := ask("POST", here, "/logout", "bob", "Sec-Fetch-Site", "same-origin"); w.Header().Get("Location") != "/login" || len(w.Result().Cookies()) != 1 || w.Result().Cookies()[0].MaxAge >= 0 {
		t.Errorf("bob signs out: %d %v", w.Code, w.Header())
	}
	for _, p := range people {
		if w := get(here, "/app", p.ID); w.Code != 200 || !strings.Contains(w.Body.String(), "Northwind Orders") {
			t.Errorf("/app as %s: %d", p.ID, w.Code)
		}
	}
	for _, path := range []string{"/app", "/login", "/login?as=alice"} {
		if w := get("192.0.2.1:5000", path, "alice"); w.Code != 403 {
			t.Errorf("GET %s from another machine: %d", path, w.Code)
		}
		if w := get(here, path, "alice", "X-Forwarded-For", "203.0.113.9"); w.Code != 403 {
			t.Errorf("GET %s through a proxy: %d", path, w.Code)
		}
	}
}

// The trial login refuses to start when the app would listen beyond this machine.
func TestTheTrialLoginRefusesToStartBeyondLoopback(t *testing.T) {
	t.Parallel()
	for listen, ok := range map[string]bool{"": true, "127.0.0.1:9000": true, "localhost:9000": true, "[::1]:9000": true, ":9000": false, "0.0.0.0:9000": false, "[::]:9000": false, "192.0.2.1:9000": false, "9000": false} {
		if _, err := trialLogin(listen); (err == nil) != ok {
			t.Errorf("Z0_LISTEN=%q: %v", listen, err)
		}
	}
	if _, err := options(env{"ORDERS_DEV_LOGIN": "1", "Z0_LISTEN": "0.0.0.0:8080"}.get); err == nil || !strings.Contains(err.Error(), "loopback") {
		t.Errorf("options with a public address: %v", err)
	}
}

// draft sends, as token, a new version of the table of resource: the one of testdata/rules.json with its rows as edit leaves them. It returns
// the id of the decision and the answer.
func draft(t *testing.T, a trial, token, resource string, edit func(rows []any) []any) (decision string, code int, answer string) {
	t.Helper()
	type seeded struct {
		Resource string
		Table    map[string]any
	}
	var tables []seeded
	if err := json.Unmarshal(rules, &tables); err != nil {
		t.Fatal(err)
	}
	table := tables[slices.IndexFunc(tables, func(e seeded) bool { return e.Resource == resource })].Table
	table["rows"] = edit(table["rows"].([]any))
	var found struct{ Items []struct{ ID string } }
	if c, out, _ := a.do(here, "alice", "GET", "/decisions?resource="+resource, ""); c != 200 || json.Unmarshal([]byte(out), &found) != nil || len(found.Items) != 1 {
		t.Fatalf("the decision of %s: %d %s", resource, c, out)
	}
	body, _ := json.Marshal(map[string]any{"decision_id": found.Items[0].ID, "reason": "a trial", "table": table})
	code, answer, _ = a.do(here, token, "POST", "/decision_versions", string(body))
	return found.Items[0].ID, code, answer
}

// activate puts a version of the decision in force as token; answer is that of the draft that made it.
func activate(t *testing.T, a trial, token, decision, answer string) (int, string) {
	t.Helper()
	var v struct{ ID string }
	if err := json.Unmarshal([]byte(answer), &v); err != nil || v.ID == "" {
		t.Fatalf("no version in %s", answer)
	}
	_, _, etag := a.do(here, "alice", "GET", "/decisions/"+decision, "")
	c, out, _ := a.do(here, token, "POST", "/decisions/"+decision+"/activate", `{"active_version_id":"`+v.ID+`"}`, "If-Match", etag)
	return c, out
}

// A signed-in person drafts a new version of a table (everyone reads the products), the other activates it, and the answers change: the
// demo can change its policy.
func TestTheTrialPeopleCanChangeThePolicy(t *testing.T) {
	t.Parallel()
	a := newTrial(t, "1")
	if c, b, _ := a.do(here, "alice", "POST", "/products", `{"sku":"s1","title":"t","price":1}`); c != 201 {
		t.Fatalf("create: %d %s", c, b)
	}
	list := func() string { _, b, _ := a.do(here, "bob", "GET", "/products", ""); return b }
	if strings.Contains(list(), `"s1"`) {
		t.Fatal("bob sees alice's product before the change")
	}
	decision, c, out := draft(t, a, "alice", "product", func(rows []any) []any {
		return append(rows, map[string]any{"key": "read", "then": map[string]any{"effect": "allow"}, "when": map[string]any{"field": "$request.action", "in": []any{"get", "list"}}})
	})
	if c != 201 {
		t.Fatalf("draft: %d %s", c, out)
	}
	if c, b := activate(t, a, "bob", decision, out); c != 200 {
		t.Fatalf("activate: %d %s", c, b)
	}
	if !strings.Contains(list(), `"s1"`) {
		t.Errorf("bob does not see the product after the change: %s", list())
	}
}
