// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

// SET2 S02: WithSeed may be given more than once (the app and a module that keeps a resource of its own): the entries are taken in the
// order given; a resource or a name seeded twice stops the start (exit 2) naming both entries.

var seedSchemas = []Interface{Lobby{}, Mailing{}}

// seededOn opens the app of seedSchemas with opts over the store ("memory" or "postgres": skipped when no PostgreSQL answers), with a
// pool of its own on the database when it is PostgreSQL, and gives the URL of that database ("" for memory).
func seededOn(t *testing.T, store string, opts ...Option) (*App, string) {
	t.Helper()
	if store == "memory" {
		a, err := New(seedSchemas, append(opts, InMemory())...)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(a.Close)
		return a, ""
	}
	u := scratch(t)
	var o, e syncBuffer
	if code := run(context.Background(), []string{"ddl"}, envOf(), nil, &o, &e, seedSchemas, opts...); code != 0 {
		t.Fatalf("ddl: %d %s", code, e.String())
	}
	exec(t, u, o.String())
	pool, err := pgxpool.New(context.Background(), u)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	a, err := New(seedSchemas, append(opts, WithPool(pool))...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	return a, u
}

// Two WithSeed, one resource each: both tables are in force after the start, the second does not drop the first.
func TestSeedTwiceConcatenated(t *testing.T) {
	t.Parallel()
	for _, store := range []string{"memory", "postgres"} {
		t.Run(store, func(t *testing.T) {
			t.Parallel()
			a, _ := seededOn(t, store, WithSeed(lobbySeed(anyoneCreates)), WithSeed(mailingSeed(anyoneCreates)))
			ann := Principal{Actor: "ann", Kind: KindPerson}
			for _, resource := range []string{"lobby", "mailing"} {
				ask := Request{Resource: resource, Op: OpCreate, New: map[string]any{"title": "x"}}
				if err := Allowed(a.carry(t.Context()), ask, ann); err != nil {
					t.Errorf("%s: its table is not in force: %v", resource, err)
				}
			}
		})
	}
}

// One resource seeded twice, or one name given twice, is a setup error (exit 2) of every command that reads the seed, and the message names
// both entries.
func TestSeedSameResourceTwice(t *testing.T) {
	t.Parallel()
	again := []byte(strings.Replace(string(lobbySeed(anyoneCreates)), `"lobbies"`, `"lobbies-again"`, 1))
	sameName := []byte(strings.Replace(string(mailingSeed(anyoneCreates)), `"mailings"`, `"lobbies"`, 1))
	for name, c := range map[string]struct {
		opts []Option
		want []string
	}{
		"a resource": {[]Option{WithSeed(lobbySeed(anyoneCreates)), WithSeed(again)}, []string{`"lobby"`, `"lobbies"`, `"lobbies-again"`, "WithSeed 1", "WithSeed 2"}},
		"a name":     {[]Option{WithSeed(lobbySeed(anyoneCreates)), WithSeed(sameName)}, []string{`"lobbies"`, `"lobby"`, `"mailing"`, "WithSeed 1", "WithSeed 2"}},
	} {
		if _, err := New(seedSchemas, append(c.opts, InMemory())...); err == nil {
			t.Errorf("%s: New started", name)
		} else {
			for _, w := range c.want {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("%s: the error does not name %s: %v", name, w, err)
				}
			}
		}
		for _, args := range [][]string{{"serve"}, {"ddl"}, {"init", "--owner", "ann"}, {"policy", "force-activate", "-reason", "r", "seed"}} {
			var o, e syncBuffer
			if code := run(context.Background(), args, envOf("Z0_STORE", "memory"), nil, &o, &e, seedSchemas, c.opts...); code != 2 || !strings.Contains(e.String(), "WithSeed") {
				t.Errorf("%s, %v: exit %d, %q", name, args, code, e.String())
			}
		}
	}
}

// `policy force-activate seed` puts back the tables of every WithSeed: a new version in force of each, the one before retired.
func TestSeedForceActivateBoth(t *testing.T) {
	t.Parallel()
	_, u := seededOn(t, "postgres", WithDecisionTables([]string{"ann"}), WithSeed(lobbySeed(anyoneCreates)), WithSeed(mailingSeed(anyoneCreates)))
	count := func(resource, status string) int {
		return countOf(t, u, `SELECT count(*) FROM decision_versions v JOIN decisions d ON d.id = v.decision_id WHERE d.resource = $1 AND v.status = $2`, resource, status)
	}
	for _, r := range []string{"lobby", "mailing"} {
		if n := count(r, "active"); n != 1 {
			t.Fatalf("%s after the start: %d active versions", r, n)
		}
	}
	opts := []Option{WithDecisionTables([]string{"ann"}), WithSeed(lobbySeed(anyoneCreates)), WithSeed(mailingSeed(anyoneCreates))}
	var o, e syncBuffer
	if code := run(context.Background(), []string{"policy", "force-activate", "-reason", "back", "seed"}, envOf("DATABASE_URL", u), nil, &o, &e, seedSchemas, opts...); code != 0 {
		t.Fatalf("force-activate: %d %q %q", code, o.String(), e.String())
	}
	for _, r := range []string{"lobby", "mailing"} {
		if a, old := count(r, "active"), count(r, "retired"); a != 1 || old != 1 {
			t.Errorf("%s after force-activate: %d active, %d retired, want 1 and 1", r, a, old)
		}
	}
}
