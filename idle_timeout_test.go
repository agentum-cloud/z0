// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"io"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// W6-ISO: every transaction z0 begins carries idle_in_transaction_session_timeout, local to it: 5 s, or what WithIdleInTransactionTimeout says. It
// reaches the transaction of a Do (the store's) and of a module's Serializable (read from the app of the context).
func TestWithIdleInTransactionTimeoutReachesEveryTransaction(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		opt  []Option
		want float64
	}{"the default": {nil, 5}, "an app's own": {[]Option{WithIdleInTransactionTimeout(2 * time.Second)}, 2}, "zero is the default": {[]Option{WithIdleInTransactionTimeout(0)}, 5}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			schemas := []Interface{Order{}}
			opts := allowAllSeed(schemas)
			cfg, err := pgxpool.ParseConfig(pgDB(t, schemas, opts...))
			if err != nil {
				t.Fatal(err)
			}
			pool, err := pgxpool.NewWithConfig(context.Background(), cfg)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(pool.Close)
			app, err := newApp(context.Background(), resourcesOf(t, schemas...), envOf(), io.Discard, newConfig(append(append(opts, c.opt...), WithPool(pool))))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(app.Close)
			ctx := app.carry(context.Background())
			const q = `SELECT extract(epoch FROM current_setting('idle_in_transaction_session_timeout')::interval)::float8`
			var inSerializable, inDo float64
			if err := Serializable(ctx, pool, func(tx pgx.Tx) error { return tx.QueryRow(ctx, q).Scan(&inSerializable) }); err != nil {
				t.Fatal(err)
			}
			if err := Do(ctx, As(Principal{Actor: "ann", Kind: KindPerson}), func(tx Tx) error { return tx.SQL().QueryRow(ctx, q).Scan(&inDo) }); err != nil {
				t.Fatal(err)
			}
			if inSerializable != c.want || inDo != c.want {
				t.Errorf("idle bound in Serializable %vs and in Do %vs, want %vs", inSerializable, inDo, c.want)
			}
		})
	}
}
