// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/jackc/pgx/v5/pgxpool"
)

// An actor id that holds the mark between the ids of a chain is refused as the other invalid ids are, on every store, and nothing is made: once it
// started a run, the chain of the run would split it into two ids and the second would read as an account the run acts through.
func TestAnActorHoldingTheChainMarkIsRefusedOnEveryStore(t *testing.T) {
	t.Parallel()
	pool, err := pgxpool.New(context.Background(), applied(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	for name, opt := range map[string]Option{"memory": InMemory(), "postgres": WithPool(pool)} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			a, err := New([]Interface{Order{}}, append(allowAllSeed([]Interface{Order{}}), opt)...)
			if err != nil {
				t.Fatal(err)
			}
			defer a.Close()
			bad := "m" + model.ViaSep + "boss"
			if c, b := asUser(a, bad, "POST", "/orders", `{"number":"M1"}`); c != 400 || !strings.Contains(b, "invalid_header") {
				t.Errorf("create: %d %s", c, b)
			}
			if c, b := asUser(a, "ann", "GET", "/orders", ""); c != 200 || strings.Contains(b, "M1") {
				t.Errorf("the refused create made a record: %d %s", c, b)
			}
		})
	}
}

// An actor id with a NUL byte or invalid UTF-8 is refused before any rule or statement, with the same answer on every store; one
// that is valid text, a quote, a backslash or a letter outside ASCII included, is kept as it is.
func TestAnActorThatIsNotTextIsRefusedOnEveryStore(t *testing.T) {
	t.Parallel()
	pool, err := pgxpool.New(context.Background(), applied(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	for name, opt := range map[string]Option{"memory": InMemory(), "postgres": WithPool(pool)} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			a, err := New([]Interface{Order{}}, append(allowAllSeed([]Interface{Order{}}), opt)...)
			if err != nil {
				t.Fatal(err)
			}
			defer a.Close()
			for _, bad := range []string{"a\x00b", "\xff", "ok\xc3"} {
				for _, rq := range [][3]string{{"POST", "/orders", `{"number":"A1"}`}, {"GET", "/orders", ""}, {"GET", "/", ""}} {
					if c, b := asUser(a, bad, rq[0], rq[1], rq[2]); c != 400 || !strings.Contains(b, "invalid_header") {
						t.Errorf("%q %s %s: %d %s", bad, rq[0], rq[1], c, b)
					}
				}
			}
			for i, id := range []string{"o'brien", `back\slash`, "Nguyễn Văn", ""} {
				c, b := asUser(a, id, "POST", "/orders", fmt.Sprintf(`{"number":"B%d"}`, i))
				if want, _ := json.Marshal(id); c != 201 || (id != "" && !strings.Contains(b, `"created_by":`+string(want))) {
					t.Errorf("%q: %d %s", id, c, b)
				}
			}
		})
	}
}

// WithActor on a context that carried a token names a new actor with no token: the Principal of the old one is gone with its scopes.
func TestWithActorReplacesThePrincipal(t *testing.T) {
	t.Parallel()
	ctx := authConfig{}.into(t.Context(), Principal{Actor: "ann", Scopes: []string{"orders:read"}, CheckScopes: true})
	if p, ok := PrincipalFrom(ctx); !ok || p.Actor != "ann" {
		t.Fatalf("the principal of the token: %+v %v", p, ok)
	}
	if p, ok := PrincipalFrom(WithActor(ctx, "bob")); ok {
		t.Errorf("WithActor left the principal of the old token: %+v", p)
	}
}

// WithPrincipal on a kept context of a token that checks its scopes runs as the new principal: its CheckScopes decide, not the old token's
// (on the base the old check survived and refused with 403).
func TestWithPrincipalOnAScopedContextJudgesAsP(t *testing.T) {
	a, _ := modApp(t)
	ctx := authConfig{}.into(a.Context(t.Context()), Principal{Actor: "dee", Scopes: []string{"nothing:read"}, CheckScopes: true})
	req := httptest.NewRequestWithContext(WithPrincipal(ctx, Principal{Actor: "pat"}), http.MethodPost, "/mod_internals", strings.NewReader(`{"body":"h"}`))
	req.Host = "localhost"
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	handlerAPI(a.h, "other").ServeHTTP(w, req)
	if w.Code != http.StatusCreated {
		t.Errorf("the handler's write as pat: %d %s, want 201", w.Code, w.Body)
	}
}

// WithActor on a kept context of a token (Q1) leaves the api of a handler with no token of that request: a token that lacks
// mod_internals:create does not refuse it (the rows judge it, as the doc of handlerAPI says). The same assignment of handlerAPI for a
// context that was not given WithActor is held by the test at internal_handlers_test.go:390.
func TestHandlerAPIActorHasNoToken(t *testing.T) {
	a, _ := modApp(t)
	ctx := authConfig{}.into(a.Context(t.Context()), Principal{Actor: "ann", Scopes: []string{"mod_internals:read"}, CheckScopes: true})
	req := httptest.NewRequestWithContext(WithActor(ctx, "bob"), http.MethodPost, "/mod_internals", strings.NewReader(`{"body":"h"}`))
	req.Host = "localhost"
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	handlerAPI(a.h, "other").ServeHTTP(w, req)
	if w.Code != http.StatusCreated {
		t.Errorf("the handler's write as bob: %d %s, want 201", w.Code, w.Body)
	}
}
