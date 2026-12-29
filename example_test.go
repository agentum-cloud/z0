// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0_test

import (
	"context"
	"crypto/subtle"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/internal/platform/platformtest"
	"github.com/agentum-cloud/z0/pgtest"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Invoice is a resource: a type that embeds z0.Schema and lists its fields.
type Invoice struct{ z0.Schema }

// invoiceSeed is the permission table of the invoices: a user reads and changes the invoices they created, and nothing else is allowed.
// An app writes its tables as data, through its API or a seed like this one (docs/policy.md).
const invoiceSeed = `[{"name":"invoice","resource":"invoice","table":{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]}],
"default":{"effect":"deny"},"rows":[{"key":"own","when":{"field":"created_by","eq":{"ref":"$actor.id"}},"then":{"effect":"allow"}}]}}]`

// Fields lists the fields of an invoice.
func (Invoice) Fields() []z0.Field {
	return []z0.Field{
		z0.String("number").MaxLen(100).Unique().Filter(),
		z0.Enum("status").Values("open", "paid").Default("open").Optional().Filter(),
		z0.Int("total").Min(0).Sort(),
		z0.Email("contact").Optional(),
	}
}

func ExampleSchema() {
	// The generated list of the schema package, passed to Run, which reads the command line and exits.
	// It is not called here: Run serves until it is stopped.
	_ = func() { z0.Run([]z0.Interface{Invoice{}}, z0.WithoutExplorer()) }
}

// New returns an http.Handler: mount it on your own server, behind your own authentication, which names the actor.
func ExampleNew() {
	store, drop := z0.PoolFor([]z0.Interface{Invoice{}}, z0.FixtureTables([]byte(invoiceSeed))) // a database for this test alone; in a program of yours: store := z0.WithPool(pool)
	defer drop()
	app, err := z0.New([]z0.Interface{Invoice{}}, store, z0.FixtureTables([]byte(invoiceSeed)))
	if err != nil {
		fmt.Println(err)
		return
	}
	defer app.Close()

	mux := http.NewServeMux()
	mux.Handle("/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Your authentication goes here; the actor fills created_by.
		app.ServeHTTP(w, r.WithContext(z0.WithActor(r.Context(), "ann")))
	}))

	w := httptest.NewRecorder()
	r := httptest.NewRequest("POST", "http://localhost/invoices", strings.NewReader(`{"number":"INV-1","total":120}`))
	r.Header.Set("Content-Type", "application/json")
	mux.ServeHTTP(w, r)
	fmt.Println(w.Code, strings.Contains(w.Body.String(), `"created_by":"ann"`))
	// Output: 201 true
}

// Ticket is a resource with a step: its status changes only by an action.
type Ticket struct{ z0.Schema }

// Fields lists the fields of a ticket. Strict leaves its status to the actions.
func (Ticket) Fields() []z0.Field {
	return []z0.Field{
		z0.String("title").MaxLen(200),
		z0.Enum("status").Values("open", "closed").Default("open").Strict(),
	}
}

// Actions lists what can be done to a ticket: close moves an open one, once.
func (Ticket) Actions() []z0.Action {
	return []z0.Action{z0.Act("close").Sets("status", "closed").From("open")}
}

// ticketSeed is the permission table of the tickets: anyone signed in sees and opens them, and only the one who opened a ticket closes it.
const ticketSeed = `[{"name":"ticket","resource":"ticket","table":{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]}],
"default":{"effect":"deny"},"rows":[
{"key":"everyone","when":{"all":[{"field":"$actor.present","eq":true},{"field":"$request.action","in":["get","list","create"]}]},"then":{"effect":"allow"}},
{"key":"own","when":{"all":[{"field":"$request.action","eq":"close"},{"field":"created_by","eq":{"ref":"$actor.id"}}]},"then":{"effect":"allow"}}]}}]`

// An action is a step of a record, with a route of its own. Who may take it is a row of the permission table, not Go: here bob sees the ticket of
// ann and may not close it.
func ExampleAct() {
	store, drop := z0.PoolFor([]z0.Interface{Ticket{}}, z0.FixtureTables([]byte(ticketSeed))) // a database for this test alone; in a program of yours: store := z0.WithPool(pool)
	defer drop()
	app, err := z0.New([]z0.Interface{Ticket{}}, store, z0.FixtureTables([]byte(ticketSeed)))
	if err != nil {
		fmt.Println(err)
		return
	}
	defer app.Close()

	send := func(actor, method, path, etag, body string) *httptest.ResponseRecorder {
		w, r := httptest.NewRecorder(), httptest.NewRequest(method, "http://localhost"+path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		if etag != "" {
			r.Header.Set("If-Match", etag) // the version the caller read
		}
		app.ServeHTTP(w, r.WithContext(z0.WithActor(r.Context(), actor)))
		return w
	}
	made := send("ann", "POST", "/tickets", "", `{"title":"The printer is on fire"}`)
	ticket, etag := made.Header().Get("Location"), made.Header().Get("ETag")

	fmt.Println("bob reads:", send("bob", "GET", ticket, "", "").Code)
	fmt.Println("bob closes:", send("bob", "POST", ticket+"/close", etag, "{}").Code)
	closed := send("ann", "POST", ticket+"/close", etag, "{}")
	fmt.Println("ann closes:", closed.Code, strings.Contains(closed.Body.String(), `"status":"closed"`))
	// Output:
	// bob reads: 200
	// bob closes: 403
	// ann closes: 200 true
}

// WithAuth makes z0 a resource server: every path but the public ones needs a bearer token that the verifier accepts. The verifier
// here knows two static tokens (a small team); an organisation checks the JWT of its IdP instead.
func ExampleWithAuth() {
	const api = "https://api.example.com"
	tokens := map[string]z0.Principal{
		"ann-s3cret": {Actor: "ann", Scopes: []string{"read", "write"}, Audience: []string{api}},
		"bob-s3cret": {Actor: "bob", Scopes: []string{"read"}, Audience: []string{api}},
	}
	verify := func(_ context.Context, token string) (z0.Principal, error) {
		for t, p := range tokens {
			if subtle.ConstantTimeCompare([]byte(t), []byte(token)) == 1 {
				return p, nil
			}
		}
		return z0.Principal{}, z0.ErrInvalidToken
	}
	store, drop := z0.PoolFor([]z0.Interface{Invoice{}}, z0.FixtureTables([]byte(invoiceSeed)))
	defer drop()
	app, err := z0.New([]z0.Interface{Invoice{}}, store, z0.FixtureTables([]byte(invoiceSeed)), z0.WithAuth(api, verify, "https://idp.example.com"))
	if err != nil {
		fmt.Println(err)
		return
	}
	defer app.Close()

	for _, authorization := range []string{"", "Bearer wrong", "Bearer ann-s3cret"} {
		w := httptest.NewRecorder()
		r := httptest.NewRequest("POST", "http://localhost/invoices", strings.NewReader(`{"number":"INV-1","total":120}`))
		r.Header.Set("Content-Type", "application/json")
		if authorization != "" {
			r.Header.Set("Authorization", authorization)
		}
		app.ServeHTTP(w, r)
		fmt.Println(w.Code, strings.Contains(w.Body.String(), `"created_by":"ann"`))
	}
	// Output:
	// 401 false
	// 401 false
	// 201 true
}

// A host can replace its business pool without losing the installation or
// giving either runtime login the migrator's connection.
// Law: Duties.no_downgrade
func TestEmbeddedHostReopensTheBusinessPool(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	schemas := []z0.Interface{z0.Bare{}}
	if !platformtest.Protected() {
		pgtest.Own(t)
	} // the host adds a table
	first := z0.FixturePool(t, schemas)
	start := func(pool *pgxpool.Pool) {
		app, err := z0.New(schemas, platformtest.Pools(pool))
		if err != nil {
			t.Fatal(err)
		}
		app.Close()
		if err := pool.Ping(ctx); err != nil {
			t.Fatal("the host lost its pool", err)
		}
	}
	start(first)
	next, err := pgxpool.NewWithConfig(ctx, first.Config())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(next.Close)
	platformtest.Reconnect(t, first, next)
	first.Close()
	start(next)
	if _, err := platformtest.Migrator(t, next).Exec(ctx, "CREATE TABLE public.host_data(id int)"); err != nil {
		t.Fatal(err)
	}
	if _, err := next.Exec(ctx, "INSERT INTO public.host_data VALUES (42)"); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := platformtest.FixtureDB(t, next).QueryRow(ctx, "SELECT id FROM public.host_data").Scan(&n); err != nil || n != 42 {
		t.Fatal(n, err)
	}
}
