// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres_test

import (
	"context"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/postgres"
	"github.com/agentum-cloud/z0/internal/storetest"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// ids that break a careless quote: a quote, a backslash, both, a statement, text of other scripts.
var oddActors = []string{"o'brien", `a\b`, `\`, `'`, `\'`, `a''b`, "x'; SELECT 1; --", `\x41`, "Nguyễn 文字 😀", "tab\tnewline\n"}

func TestQuoteLiteral(t *testing.T) {
	for in, want := range map[string]string{
		"alice": "convert_from(decode('616c696365', 'hex'), 'UTF8')", "o'brien": "convert_from(decode('6f27627269656e', 'hex'), 'UTF8')",
		`a\b`: "convert_from(decode('615c62', 'hex'), 'UTF8')", "": "convert_from(decode('', 'hex'), 'UTF8')",
	} {
		if got := postgres.QuoteLiteralForTest(in); got != want {
			t.Errorf("%q: %s, want %s", in, got, want)
		}
	}
}

// The transaction sees the id as it was written, in a write and in a read, whatever standard_conforming_strings says, direct and behind PgBouncer.
func testTheActorIsKeptWhateverItsText(t *testing.T, pool *pgxpool.Pool, rs []model.Resource) {
	s, err := postgres.New(t.Context(), pool, rs)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range oddActors {
		ctx := model.WithActor(t.Context(), model.Actor{ID: id})
		for name, run := range map[string]func(context.Context, func(pgx.Tx) error) error{"write": s.RunForTest, "read": s.ViewForTest} {
			var got *string
			if err := run(ctx, func(tx pgx.Tx) error { got = actorOf(t, ctx, tx); return nil }); err != nil {
				t.Errorf("%s %q: %v", name, id, err)
			} else if got == nil || *got != id {
				t.Errorf("%s %q: the transaction sees %v", name, id, got)
			}
		}
	}
}

func TestTheActorIsKeptWhateverItsText(t *testing.T) {
	rs := storetest.Resources()
	direct := newDB(t, rs)
	for _, scs := range []string{"on", "off"} {
		t.Run("standard_conforming_strings_"+scs, func(t *testing.T) {
			testTheActorIsKeptWhateverItsText(t, poolOf(t, direct, "", func(c *pgxpool.Config) { c.ConnConfig.RuntimeParams["standard_conforming_strings"] = scs }), rs)
		})
	}
}

func TestTheActorIsKeptWhateverItsTextBehindPgBouncer(t *testing.T) {
	rs := storetest.Resources()
	testTheActorIsKeptWhateverItsText(t, pooled(t, newDB(t, rs)), rs)
}
