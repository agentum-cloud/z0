// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"

	"github.com/agentum-cloud/z0"
)

// Invoice is a resource: a type that embeds z0.Schema and lists its fields.
type Invoice struct{ z0.Schema }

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
	app, err := z0.New([]z0.Interface{Invoice{}}, z0.InMemory())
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
