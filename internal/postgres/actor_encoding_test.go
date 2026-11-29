// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres_test

import (
	"context"
	"encoding/hex"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/postgres"
	"github.com/agentum-cloud/z0/internal/storetest"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// The id that broke a quoting of the text: valid UTF-8 that ends in a byte which is the lead byte of a two-byte character in SJIS, GBK
// and BIG5, so that a server reading those encodings swallows the backslash after it and the quote that follows closes the string.
const leadByteActor = `Á\', true); CREATE TABLE pwned(x int); --`

// Whatever client_encoding the connection has, and whether backslash_quote allows \' or not, the id is the text that was sent: no
// part of it runs as SQL, and the transaction sees it equal to the id (compared inside the database, which keeps its own encoding).
func TestTheActorIsNeverSQLWhateverTheClientEncoding(t *testing.T) {
	rs := storetest.Resources()
	direct := newDB(t, rs)
	for _, enc := range []string{"SJIS", "GBK", "BIG5"} {
		for _, bq := range []string{"on", "safe_encoding"} {
			t.Run(enc+"_"+bq, func(t *testing.T) {
				pool := poolOf(t, direct, "", func(c *pgxpool.Config) {
					c.ConnConfig.RuntimeParams["client_encoding"] = enc
					c.ConnConfig.RuntimeParams["backslash_quote"] = bq
				})
				s, err := postgres.New(t.Context(), pool, rs)
				if err != nil {
					t.Fatal(err)
				}
				for _, id := range append([]string{leadByteActor}, oddActors...) {
					ctx := model.WithActor(t.Context(), model.Actor{ID: id})
					for name, run := range map[string]func(context.Context, func(pgx.Tx) error) error{"write": s.RunForTest, "read": s.ViewForTest} {
						var same bool
						err := run(ctx, func(tx pgx.Tx) error {
							return tx.QueryRow(ctx, "SELECT current_setting('z0.actor') = convert_from(decode('"+hex.EncodeToString([]byte(id))+"', 'hex'), 'UTF8')").Scan(&same)
						})
						if err != nil || !same {
							t.Errorf("%s %q: %v, equal to the id: %v", name, id, err, same)
						}
					}
				}
				var none bool
				if err := direct.QueryRow(t.Context(), "SELECT to_regclass('pwned') IS NULL").Scan(&none); err != nil || !none {
					t.Fatalf("the id ran as SQL: %v, no table pwned: %v", err, none)
				}
			})
		}
	}
}
