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

// seededOn opens the app of seedSchemas with opts over a PostgreSQL database of its own (store is not read; the test is skipped when no
// PostgreSQL answers), with a pool of its own on it, and gives the URL of that database.
func seededOn(t *testing.T, store string, opts ...Option) (*App, string) {
	t.Helper()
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
	a, _ := seededOn(t, "postgres", WithSeed(lobbySeed(anyoneCreates)), WithSeed(mailingSeed(anyoneCreates)))
	ann := Principal{Actor: "ann", Kind: KindPerson}
	for _, resource := range []string{"lobby", "mailing"} {
		ask := Request{Resource: resource, Op: OpCreate, New: map[string]any{"title": "x"}}
		if err := Allowed(a.carry(t.Context()), ask, ann); err != nil {
			t.Errorf("%s: its table is not in force: %v", resource, err)
		}
	}
}

// What `z0 generate dir/...` writes is a []Option of one WithSeed per module seed file: two module files that seed one resource stop the
// start, and the error names both entries ("WithSeed i, entry k", the i-th comment of the generated Seed).
func TestSeedOfTwoModulesSameResource(t *testing.T) {
	t.Parallel()
	again := []byte(strings.Replace(string(lobbySeed(anyoneCreates)), `"lobbies"`, `"lobbies-b"`, 1))
	seed := []Option{WithSeed(lobbySeed(anyoneCreates)), WithSeed(again)}
	_, err := pgNew(t, seedSchemas, seed...)
	if err == nil || !strings.Contains(err.Error(), "WithSeed 1, entry 1") || !strings.Contains(err.Error(), "WithSeed 2, entry 1") {
		t.Fatalf("err = %v", err)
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
		if _, err := pgNew(t, seedSchemas, c.opts...); err == nil {
			t.Errorf("%s: New started", name)
		} else {
			for _, w := range c.want {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("%s: the error does not name %s: %v", name, w, err)
				}
			}
		}
		for _, args := range [][]string{{"serve"}, {"ddl"}, {"init", "--owner", "ann"}} {
			var o, e syncBuffer
			if code := run(context.Background(), args, pgEnv(t, seedSchemas), nil, &o, &e, seedSchemas, c.opts...); code != 2 || !strings.Contains(e.String(), "WithSeed") {
				t.Errorf("%s, %v: exit %d, %q", name, args, code, e.String())
			}
		}
	}
}
