// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"strings"
	"testing"
)

func grantRes(us ...Unique) Resource {
	return Resource{Name: "grant", Plural: "grants", Uniques: us, Fields: []Field{
		{Name: "actor", Type: String, MaxLength: 40},
		{Name: "client_id", Type: String, MaxLength: 40},
		{Name: "status", Type: String, Enum: []string{"next", "active", "retired"}},
		{Name: "revoked_at", Type: Time, Optional: true},
		{Name: "note", Type: String, MaxLength: 40, Optional: true},
	}}
}

// The predicate of a tuple is written as pg_get_expr prints it, so a drift check finds a hand index by what it enforces; the live
// predicate follows it. Pinned from a PostgreSQL 18 (CREATE UNIQUE INDEX ... WHERE ...; SELECT pg_get_expr(indpred, indrelid)).
func TestUniquePredicateIsWrittenAsPostgreSQLPrintsIt(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		u    Unique
		want string
	}{
		{Unique{Names: []string{"actor", "client_id"}, Field: "revoked_at"}, "((revoked_at IS NULL) AND (deleted_at IS NULL))"},
		{Unique{Names: []string{"actor", "client_id"}, Field: "status", In: []string{"active"}}, "((status = 'active'::text) AND (deleted_at IS NULL))"},
		{Unique{Names: []string{"actor", "client_id"}, Field: "status", In: []string{"active", "next"}}, "((status = ANY (ARRAY['active'::text, 'next'::text])) AND (deleted_at IS NULL))"},
	} {
		ix := grantRes(c.u).Table().Indexes[0]
		if ix.Where != c.want || ix.Live || !ix.Unique || ix.Exclude {
			t.Errorf("%+v: got %+v, want the predicate %s", c.u, ix, c.want)
		}
	}
	plain := grantRes(Unique{Names: []string{"actor", "client_id"}}).Table().Indexes[0]
	if !plain.Live || plain.Where != "" {
		t.Errorf("a tuple with no limit: %+v, want the live index", plain)
	}
	if d := grantRes(Unique{Names: []string{"actor"}, Deferred: true}).Table().Indexes[0]; !d.Exclude || !d.Live {
		t.Errorf("a deferred tuple: %+v, want an exclusion over the live rows", d)
	}
}

// A Private resource's tuple with a limit holds the rows the predicate says, every one, a deleted row too: the index carries the predicate
// as it is, with no live clause and not the Live flag (a routed resource's has both).
func TestAPrivateUniqueWithALimitHoldsEveryRowThePredicateSays(t *testing.T) {
	t.Parallel()
	r := grantRes(Unique{Names: []string{"actor", "client_id"}, Field: "revoked_at"})
	r.Private = true
	ix := r.Table().Indexes[0]
	if ix.Where != "(revoked_at IS NULL)" || ix.Live || !ix.Unique {
		t.Errorf("a private tuple with a limit: %+v, want the predicate (revoked_at IS NULL) alone", ix)
	}
}

// The text of a too-deep chain names the field and the steps.
func TestTooDeepSaysTheFieldAndTheSteps(t *testing.T) {
	t.Parallel()
	if got, want := (&TooDeep{Field: "parent", K: 5}).Error(), "z0: the chain of parent would be deeper than 5 steps"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestUniquePredicateFaults(t *testing.T) {
	t.Parallel()
	names := []string{"actor", "client_id"}
	for _, c := range []struct {
		u    Unique
		want string
	}{
		{Unique{Names: names, Field: "nobody"}, `"nobody" is neither a field nor an edge`},
		{Unique{Names: names, Field: "actor"}, `WhereNull("actor"): the field is required`},
		{Unique{Names: names, Field: "note", In: []string{"x"}}, `WhereIn("note"): the field has no Enum`},
		{Unique{Names: names, Field: "status", In: []string{"active", "gone"}}, `"gone" is not one of its Enum`},
	} {
		err := grantRes(c.u).Validate()
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%+v: %v, want %q", c.u, err, c.want)
		}
	}
	for _, ok := range []Unique{
		{Names: names, Field: "revoked_at"},
		{Names: names, Field: "status", In: []string{"active", "next"}, Deferred: true},
	} {
		if err := grantRes(ok).Validate(); err != nil {
			t.Errorf("%+v: %v", ok, err)
		}
	}
	// two constraints over the same columns that differ only in the limit are two indexes of one name: refused, not one dropped
	err := grantRes(Unique{Names: names}, Unique{Names: names, Field: "revoked_at"}).Validate()
	if err == nil || !strings.Contains(err.Error(), "would both be the index") {
		t.Errorf("one tuple declared with and without a limit: %v", err)
	}
}
