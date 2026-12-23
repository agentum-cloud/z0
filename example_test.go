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

	"github.com/agentum-cloud/z0"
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
	store, drop := z0.PoolFor([]z0.Interface{Invoice{}}, z0.WithSeed([]byte(invoiceSeed))) // your own database: z0.WithPool(pool)
	defer drop()
	app, err := z0.New([]z0.Interface{Invoice{}}, store, z0.WithSeed([]byte(invoiceSeed)))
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
	store, drop := z0.PoolFor([]z0.Interface{Invoice{}}, z0.WithSeed([]byte(invoiceSeed)))
	defer drop()
	app, err := z0.New([]z0.Interface{Invoice{}}, store, z0.WithSeed([]byte(invoiceSeed)), z0.WithAuth(api, verify, "https://idp.example.com"))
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
