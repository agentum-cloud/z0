// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

//go:build s157todo

package apptest

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/internal/decision"
	"github.com/agentum-cloud/z0/internal/decision/fixture"
)

const itemAud = "https://items.test"

// itemVerify: ann, bob and cat are persons, bot an agent, svc a service; every one holds the scopes of items.
func itemVerify(_ context.Context, tok string) (z0.Principal, error) {
	p := z0.Principal{Actor: tok, Kind: z0.KindPerson, Scopes: []string{"items:read", "items:create", "items:update", "items:delete", "items:submit"}, Audience: []string{itemAud}}
	switch tok {
	case "ann", "bob", "cat":
	case "bot":
		p.Kind = z0.KindAgent
	case "svc":
		p.Kind = z0.KindService
	default:
		return z0.Principal{}, z0.ErrInvalidToken
	}
	return p, nil
}

// world is an app of the fixture resource over one store, with the records the test seeded.
type world struct {
	t    *testing.T
	url  string
	cat  decision.App
	recs []map[string]any // the records as the store holds them (Record form)
}

// newWorld makes the app over the store "memory" or "postgres" (skipped when no PostgreSQL answers).
func newWorld(t *testing.T, store string) *world { return newWorldWith(t, store, itemVerify) }

// newWorldWith is newWorld with a verifier of its own (the principals a test draws).
func newWorldWith(t *testing.T, store string, verify z0.Verifier) *world {
	t.Helper()
	opts := []z0.Option{z0.WithAuth(itemAud, verify, "https://idp.test"), z0.WithAnonymous()}
	if store == "memory" {
		opts = append(opts, z0.InMemory())
	} else {
		itemDB(t)
	}
	app, err := z0.New([]z0.Interface{fixture.Item{}}, opts...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	ts := httptest.NewServer(app)
	t.Cleanup(ts.Close)
	cat, err := appOf([]z0.Interface{fixture.Item{}})
	if err != nil {
		t.Fatal(err)
	}
	return &world{t: t, url: ts.URL, cat: cat}
}

// itemDB makes a database of its own with the table of the fixture and points DATABASE_URL at it.
func itemDB(t *testing.T) { t.Helper(); itemDBWith(t, "testdata/fixture.sql") }

// itemDBWith is itemDB with the DDL of another set of tables.
func itemDBWith(t *testing.T, ddlFile string) {
	t.Helper()
	admin := "postgres://z0:z0@127.0.0.1:5464/postgres?sslmode=disable"
	if u := os.Getenv("Z0_TEST_PG"); u != "" {
		admin = u
	}
	ctx := context.Background()
	c, err := pgx.Connect(ctx, admin)
	if err != nil {
		if os.Getenv("Z0_REQUIRE_PG") != "" {
			t.Fatalf("no PostgreSQL: %v", err)
		}
		t.Skipf("no PostgreSQL: %v", err)
	}
	name := fmt.Sprintf("policy_item_%d", time.Now().UnixNano())
	if _, err := c.Exec(ctx, "CREATE DATABASE "+name); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = c.Exec(ctx, "DROP DATABASE "+name+" WITH (FORCE)"); _ = c.Close(ctx) })
	u, _ := url.Parse(admin)
	u.Path = "/" + name
	d, err := pgx.Connect(ctx, u.String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close(ctx) })
	ddl, err := os.ReadFile(ddlFile)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(ctx, string(ddl)); err != nil {
		t.Fatal(err)
	}
	t.Setenv("Z0_STORE", "")
	t.Setenv("DATABASE_URL", u.String())
}

func (w *world) call(tok, method, path, body string, hdr ...string) (int, []byte) {
	w.t.Helper()
	r, _ := http.NewRequest(method, w.url+path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	for i := 0; i+1 < len(hdr); i += 2 {
		r.Header.Set(hdr[i], hdr[i+1])
	}
	if tok != "" {
		r.Header.Set("Authorization", "Bearer "+tok)
	}
	resp, err := http.DefaultClient.Do(r)
	if err != nil {
		w.t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var b bytes.Buffer
	_, _ = b.ReadFrom(resp.Body)
	return resp.StatusCode, b.Bytes()
}

// seed stores the records (creators[i] is the token that makes bodies[i]) with every request allowed, then reads them back as the store
// holds them.
func (w *world) seed(creators []string, bodies []string) {
	w.t.Helper()
	fixture.Set(func(context.Context, z0.Reader, z0.Request) (z0.Decision, error) { return z0.Allow(), nil })
	for i, b := range bodies {
		if code, out := w.call(creators[i], "POST", "/items", b); code != 201 {
			w.t.Fatalf("seed %s: %d %s", b, code, out)
		}
	}
	w.recs = w.fetch("ann")
	if len(w.recs) != len(bodies) {
		w.t.Fatalf("seeded %d, read back %d", len(bodies), len(w.recs))
	}
}

// fetch lists every record the caller may see, as maps in the Record form (numbers are json.Number).
func (w *world) fetch(tok string) []map[string]any {
	w.t.Helper()
	code, out := w.call(tok, "GET", "/items?limit=200", "")
	if code != 200 {
		w.t.Fatalf("list as %q: %d %s", tok, code, out)
	}
	var page struct {
		Items []map[string]any `json:"items"`
	}
	dec := json.NewDecoder(bytes.NewReader(out))
	dec.UseNumber()
	if err := dec.Decode(&page); err != nil {
		w.t.Fatalf("list body: %v %s", err, out)
	}
	return page.Items
}

// install compiles the table of the fixture resource against the catalogue and makes its plan the rule of the resource.
func (w *world) install(doc string) *decision.Plan { return w.installIn(w.cat, doc) }

// installIn is install against another catalogue than the running one (a release that changed or lost a field).
func (w *world) installIn(cat decision.App, doc string) *decision.Plan {
	w.t.Helper()
	c := decision.PlanOf(cat, "item", []byte(doc))
	fixture.Set(ruleOf(c))
	return c
}

// ruleOf is the rule of a plan, as the judge asks it: a closed plan denies every request.
func ruleOf(p *decision.Plan) z0.Rule {
	return func(ctx context.Context, _ z0.Reader, req z0.Request) (z0.Decision, error) {
		if p.Closed != "" {
			return z0.Deny(), nil
		}
		d, _, err := p.Decide(req, credentialFrom(ctx))
		return d, err
	}
}

// credentialFrom is the credential of the principal of ctx, as the root's judge reads it; the zero Credential without one.
func credentialFrom(ctx context.Context) decision.Credential {
	p, ok := z0.PrincipalFrom(ctx)
	if !ok {
		return decision.Credential{}
	}
	return decision.CredentialOf(p.Scopes, p.Claims)
}

// checked is the table raw of res as the save check reads it; a fault fails the test.
func checked(t *testing.T, cat decision.App, res, raw string) decision.Table {
	t.Helper()
	d, err := decision.CheckDecisionTable(cat, res, []byte(raw))
	if err != nil {
		t.Fatalf("%v\n%s", err, raw)
	}
	return d.Table
}

// checkOnly is the fault of the save check of the table raw of res, nil for none.
func checkOnly(cat decision.App, res, raw string) error {
	_, err := decision.CheckDecisionTable(cat, res, []byte(raw))
	return err
}

// healthOf is the health line of a plan: none when it is open.
func healthOf(p *decision.Plan) []string {
	if p.Closed == "" {
		return nil
	}
	return []string{"closed: " + p.Closed}
}

// visible is the labels of the records a caller lists, sorted; a refused list is ["403"].
func (w *world) visible(tok string) []string {
	w.t.Helper()
	code, out := w.call(tok, "GET", "/items?limit=200", "")
	if code == 403 || code == 401 && tok == "" { // a visitor refused is told to log in
		return []string{"403"}
	}
	if code != 200 {
		w.t.Fatalf("list as %q: %d %s", tok, code, out)
	}
	var page struct {
		Items []struct{ Label string } `json:"items"`
	}
	if err := json.Unmarshal(out, &page); err != nil {
		w.t.Fatal(err)
	}
	ls := []string{}
	for _, it := range page.Items {
		ls = append(ls, it.Label)
	}
	slices.Sort(ls)
	return ls
}

func itemCatalogue(t *testing.T) decision.App {
	t.Helper()
	cat, err := appOf([]z0.Interface{fixture.Item{}})
	if err != nil {
		t.Fatal(err)
	}
	return cat
}
