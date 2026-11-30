// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/migrate"
	"github.com/agentum-cloud/z0/internal/postgres"
	"github.com/jackc/pgx/v5/pgxpool"
)

// A Cart is submitted once it has a line: its hook reads the lines through ReaderFrom.
type Cart struct{ Schema }

func (Cart) Fields() []Field { return []Field{String("state").MaxLen(20).Default("open")} }
func (Cart) Hook() Hook {
	return func(ctx context.Context, req Request, rec map[string]any) error {
		if rec["state"] != "submitted" || req.Op == OpCreate {
			return nil
		}
		lines, err := ReaderFrom(ctx).List("cart_line", 1, Eq("cart_id", rec["id"]))
		if err != nil {
			return err
		}
		if len(lines) == 0 {
			return errors.New("a cart with no lines cannot be submitted")
		}
		return nil
	}
}

type CartLine struct{ Schema }

func (CartLine) Fields() []Field { return []Field{String("sku").MaxLen(20)} }
func (CartLine) Edges() []Edge   { return []Edge{To("cart", Cart{})} }

// cartServer serves Cart and CartLine on the memory store or on PostgreSQL.
func cartServer(t *testing.T, pg bool) string {
	t.Helper()
	var h http.Handler
	if pg {
		rs, err := resources([]Interface{Cart{}, CartLine{}})
		if err != nil {
			t.Fatal(err)
		}
		pool, err := pgxpool.New(t.Context(), scratch(t))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(pool.Close)
		ddl, err := migrate.DDL(rs)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(t.Context(), ddl); err != nil {
			t.Fatal(err)
		}
		store, err := postgres.New(t.Context(), pool, rs)
		if err != nil {
			t.Fatal(err)
		}
		if h, err = newHandler(rs, store, newConfig(nil)); err != nil {
			t.Fatal(err)
		}
	} else {
		a, err := New([]Interface{Cart{}, CartLine{}}, InMemory())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { a.Close() })
		h = a
	}
	ts := httptest.NewServer(h)
	t.Cleanup(ts.Close)
	return ts.URL
}

// A hook reads: a cart with no lines is refused (422 with the author's text) and one with a line is not, and a /batch item reads what
// the item before it wrote, in the same transaction.
func TestAHookReadsInTheTransactionOfTheWrite(t *testing.T) {
	for _, pg := range []bool{false, true} {
		t.Run(map[bool]string{false: "memory", true: "postgres"}[pg], func(t *testing.T) {
			url := cartServer(t, pg)
			_, tag, b := saleCall(t, "POST", url+"/carts", "", `{}`)
			id := idOf(t, b)
			if c, _, b := saleCall(t, "PATCH", url+"/carts/"+id, tag, `{"state":"submitted"}`); c != 422 || !strings.Contains(b, "hook_refused") || !strings.Contains(b, "a cart with no lines cannot be submitted") {
				t.Fatalf("submit with no line: %d %s, want 422 hook_refused with the text", c, b)
			}
			batch := `{"operations":[{"resource":"cart_lines","op":"create","body":{"sku":"A","cart_id":"` + id + `"}},` +
				`{"resource":"carts","op":"patch","id":"` + id + `","if_match":1,"body":{"state":"submitted"}}]}`
			if c, _, b := saleCall(t, "POST", url+"/batch", "", batch); c != 200 || !strings.Contains(b, `"submitted"`) {
				t.Errorf("batch of a line then the submit: %d %s, want 200: the item sees the line the one before wrote", c, b)
			}
		})
	}
}

type Spy struct{ Schema }

var spied Reader

func (Spy) Fields() []Field { return []Field{String("name").MaxLen(20)} }
func (Spy) Hook() Hook {
	return func(ctx context.Context, _ Request, _ map[string]any) error { spied = ReaderFrom(ctx); return nil }
}

// A Reader a hook keeps answers an error after the hook has returned, and the Reader of a context that is no hook's answers one.
func TestTheReaderOfAHookIsValidOnlyInsideTheCall(t *testing.T) {
	a, err := New([]Interface{Spy{}}, InMemory())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	if c, b := asUser(a, "", "POST", "/spies", `{"name":"x"}`); c != 201 {
		t.Fatalf("create: %d %s", c, b)
	}
	if _, _, err := spied.Get("spy", "x"); err == nil {
		t.Error("a kept Reader answered after the hook returned")
	}
	if _, err := ReaderFrom(context.Background()).List("spy", 1); err == nil {
		t.Error("the Reader of a plain context answered")
	}
}
