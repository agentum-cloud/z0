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

// A Voucher is submitted by a move whose hook writes two ledger lines through the Writer.
type Voucher struct{ Schema }

func (Voucher) Fields() []Field {
	return []Field{Enum("status").Values("draft", "submitted").Default("draft"), String("memo").MaxLen(20).Default("")}
}
func (Voucher) Moves() []Move { return []Move{MoveTo("submit", "status", "submitted").From("draft")} }
func (Voucher) Hook() Hook {
	return func(ctx context.Context, req Request, rec map[string]any) error {
		if req.Move != "submit" {
			return nil
		}
		w := WriterFrom(ctx)
		for _, side := range []string{"debit", "credit"} {
			if _, err := w.Create("voucher_line", map[string]any{"side": side, "memo": rec["memo"], "voucher_id": rec["id"]}); err != nil {
				return err
			}
		}
		return nil
	}
}

type VoucherLine struct{ Schema }

func (VoucherLine) Fields() []Field {
	return []Field{String("side").MaxLen(10), String("memo").MaxLen(20).Default("")}
}
func (VoucherLine) Edges() []Edge { return []Edge{To("voucher", Voucher{})} }
func (VoucherLine) Hook() Hook {
	return func(_ context.Context, req Request, rec map[string]any) error {
		note(func() { noted.moves = append(noted.moves, req.Move) })
		if rec["memo"] == "bad" {
			return errors.New("a bad line")
		}
		return nil
	}
}

// writerServer serves the schemas on the memory store or on PostgreSQL.
func writerServer(t *testing.T, pg bool, schemas ...Interface) string {
	t.Helper()
	var h http.Handler
	if pg {
		rs, err := resources(schemas)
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
		a, err := New(schemas, InMemory())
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

// A submit writes its two ledger lines in the transaction of the submit: both are there after it, and the answer is the invoice as a
// GET shows it. A line the hook of the ledger refuses fails the submit with that text: the invoice stays a draft and no line is kept.
func TestAHookWritesThroughTheWriterAtomically(t *testing.T) {
	for _, pg := range []bool{false, true} {
		t.Run(map[bool]string{false: "memory", true: "postgres"}[pg], func(t *testing.T) {
			url := writerServer(t, pg, Voucher{}, VoucherLine{})
			lines := func() int {
				_, _, b := saleCall(t, "GET", url+"/voucher_lines", "", "")
				return strings.Count(b, `"side"`)
			}
			_, tag, b := saleCall(t, "POST", url+"/vouchers", "", `{}`)
			id := idOf(t, b)
			c, tag2, b := saleCall(t, "POST", url+"/vouchers/"+id+"/submit", tag, "")
			if c != 200 || lines() != 2 {
				t.Fatalf("submit: %d %s, lines %d, want 200 and 2", c, b, lines())
			}
			if _, got, _ := saleCall(t, "GET", url+"/vouchers/"+id, "", ""); got != tag2 {
				t.Errorf("the ETag of the answer %s is not that of a GET %s", tag2, got)
			}
			_, tag, b = saleCall(t, "POST", url+"/vouchers", "", `{"memo":"bad"}`)
			bad := idOf(t, b)
			if c, _, b := saleCall(t, "POST", url+"/vouchers/"+bad+"/submit", tag, ""); c != 422 || !strings.Contains(b, "a bad line") {
				t.Errorf("submit with a refused line: %d %s, want 422 with its text", c, b)
			}
			if _, _, b := saleCall(t, "GET", url+"/vouchers/"+bad, "", ""); !strings.Contains(b, `"draft"`) || lines() != 2 {
				t.Errorf("after the refusal: %s, lines %d, want a draft and still 2 lines", b, lines())
			}
		})
	}
}

// An agent runs the submit by its control: the lines of the hook are written in the same call, and a line the ledger refuses is the
// 422 of the run, with no line kept.
func TestAnAgentSubmitsThroughMCPAndTheHookWritesItsLines(t *testing.T) {
	url := writerServer(t, false, Voucher{}, VoucherLine{})
	cs := mcpSession(t, url+"/mcp")
	for _, c := range []struct{ memo, want string }{{"", `"status":200`}, {"bad", `"status":422`}} {
		_, _, b := saleCall(t, "POST", url+"/vouchers", "", `{"memo":"`+c.memo+`"}`)
		href := "/vouchers/" + idOf(t, b)
		if text, _ := tool(t, cs, "run", map[string]any{"href": href, "control": "submit", "version": 1}); !strings.Contains(text, c.want) {
			t.Errorf("run submit (memo %q): %s, want %s", c.memo, text, c.want)
		}
	}
	_, _, b := saleCall(t, "GET", url+"/voucher_lines", "", "")
	if n := strings.Count(b, `"side"`); n != 2 {
		t.Errorf("%d lines after a submit and a refused one, want 2: %s", n, b)
	}
}
