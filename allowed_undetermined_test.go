// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"errors"
	"testing"
)

// SET2 S01: z0.Allowed tells "no row decided" (ErrUndetermined, which also matches ErrForbidden) from "a row refused" (ErrForbidden only).
func TestAllowedUndetermined(t *testing.T) {
	t.Parallel()
	const (
		denyCreate = `{"key":"no-create","when":{"all":[{"field":"$request.action","eq":"create"}]},"then":{"effect":"deny"}}`
		allowGet   = `{"key":"gets","when":{"all":[{"field":"$request.action","eq":"get"}]},"then":{"effect":"allow"}}`
	)
	ask := Request{Resource: "lobby", Op: OpCreate, New: map[string]any{"title": "x"}}
	ann := Principal{Actor: "ann", Kind: KindPerson}
	for _, store := range []string{"memory", "postgres"} {
		for _, c := range []struct {
			name                 string
			opts                 []Option
			forbidden, undecided bool
		}{
			{"no table in force", []Option{WithDecisionTables(nil)}, true, true},
			{"no row matches the request", []Option{WithSeed(lobbySeed(allowGet))}, true, true},
			{"a table with no row", []Option{WithSeed(lobbySeed())}, true, true},
			{"a deny row matches", []Option{WithSeed(lobbySeed(denyCreate, anyoneCreates))}, true, false},
			{"an allow row matches", []Option{WithSeed(lobbySeed(anyoneCreates))}, false, false},
		} {
			t.Run(store+"/"+c.name, func(t *testing.T) {
				a, _ := seededOn(t, store, c.opts...)
				err := Allowed(a.carry(t.Context()), ask, ann)
				if got := errors.Is(err, ErrForbidden); got != c.forbidden {
					t.Errorf("ErrForbidden: %v, want %v (%v)", got, c.forbidden, err)
				}
				if got := errors.Is(err, ErrUndetermined); got != c.undecided {
					t.Errorf("ErrUndetermined: %v, want %v (%v)", got, c.undecided, err)
				}
				if c.forbidden != (err != nil) {
					t.Errorf("error %v, want an error: %v", err, c.forbidden)
				}
			})
		}
	}
}
