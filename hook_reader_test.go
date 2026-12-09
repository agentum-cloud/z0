// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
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
		if req.Op != OpDelete && (rec["state"] != "submitted" || req.Op == OpCreate) {
			return nil
		}
		lines, err := ReaderFrom(ctx).List("cart_line", 1, Eq("cart_id", rec["id"]))
		if err != nil {
			return err
		}
		if len(lines) == 0 && req.Op != OpDelete {
			return errors.New("a cart with no lines cannot be submitted")
		}
		return nil
	}
}

type CartLine struct{ Schema }

func (CartLine) Fields() []Field { return []Field{String("sku").MaxLen(20)} }
func (CartLine) Edges() []Edge   { return []Edge{To("cart", Cart{})} }

// cartServer serves Cart and CartLine on the memory store or on PostgreSQL.
func cartServer(t *testing.T, pg bool) (string, *pgxpool.Pool) {
	t.Helper()
	var h http.Handler
	var pool *pgxpool.Pool
	if pg {
		rs, err := resources([]Interface{Cart{}, CartLine{}})
		if err != nil {
			t.Fatal(err)
		}
		pool, err = pgxpool.New(t.Context(), scratch(t))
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
		a, err := New([]Interface{Cart{}, CartLine{}}, append(allowAllSeed([]Interface{Cart{}, CartLine{}}), InMemory())...)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { a.Close() })
		h = a
	}
	ts := httptest.NewServer(h)
	t.Cleanup(ts.Close)
	return ts.URL, pool
}

// A hook reads: a cart with no lines is refused (422 with the author's text) and one with a line is not, and a /batch item reads what
// the item before it wrote, in the same transaction.
func TestAHookReadsInTheTransactionOfTheWrite(t *testing.T) {
	t.Parallel()
	for _, pg := range []bool{false, true} {
		t.Run(map[bool]string{false: "memory", true: "postgres"}[pg], func(t *testing.T) {
			t.Parallel()
			url, _ := cartServer(t, pg)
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
	t.Parallel()
	a, err := New([]Interface{Spy{}}, append(allowAllSeed([]Interface{Spy{}}), InMemory())...)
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
	if _, err := spied.List("spy", 1); err == nil {
		t.Error("a kept Reader listed after the hook returned")
	}
	if _, err := ReaderFrom(context.Background()).List("spy", 1); err == nil {
		t.Error("the Reader of a plain context answered")
	}
}

type logSink struct {
	mu sync.Mutex
	b  strings.Builder
}

func (l *logSink) Write(p []byte) (int, error) { l.mu.Lock(); defer l.mu.Unlock(); return l.b.Write(p) }
func (l *logSink) String() string              { l.mu.Lock(); defer l.mu.Unlock(); return l.b.String() }

// On PostgreSQL, an error of the Reader of a hook (here the table of the lines is gone: 42P01, which aborts the transaction) is answered
// as the database's, a 500 whose logged cause is the error itself and not "current transaction is aborted", for a create, an update, a
// patch and a delete: the engine does not read the aborted transaction to decide what to answer.
func TestADatabaseErrorOfTheHookReaderKeepsItsCauseOnPostgreSQL(t *testing.T) {
	url, pool := cartServer(t, true)
	_, tag, b := saleCall(t, "POST", url+"/carts", "", `{}`)
	id := idOf(t, b)
	if _, err := pool.Exec(t.Context(), `DROP TABLE cart_lines`); err != nil {
		t.Fatal(err)
	}
	logs := &logSink{}
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(logs, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })
	for name, c := range map[string]struct{ method, path, body string }{
		"patch":  {"PATCH", "/carts/" + id, `{"state":"submitted"}`},
		"put":    {"PUT", "/carts/" + id, `{"state":"submitted"}`},
		"delete": {"DELETE", "/carts/" + id, ""},
	} {
		if code, _, body := saleCall(t, c.method, url+c.path, tag, c.body); code != 500 {
			t.Errorf("%s: %d %s, want 500", name, code, body)
		}
	}
	if out := logs.String(); !strings.Contains(out, "does not exist") || strings.Contains(out, "aborted") {
		t.Errorf("the log: %s, want the cause (the missing table) and no 25P02", out)
	}
}
