// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"encoding/json"
	"errors"
	"math"
	"testing"
)

// Till has no table and one Int field: z0.Allowed is asked of records a Go caller builds.
type Till struct{ Schema }

func (Till) Fields() []Field { return []Field{Int("total")} }
func (Till) Unstored() bool  { return true }

// D154: z0.Allowed takes a record a Go caller builds as the JSON body a client would send: a number of any Go kind in an Int field is
// judged as that number (it panicked on a Go int), in New and in an Old no store holds; a Go string there answers as the same string
// in a JSON body, a value JSON cannot hold is a refusal, and nothing panics.
func TestAllowedTakesGoNumbersAsTheJSONBody(t *testing.T) {
	t.Parallel()
	seed := []byte(`[{"name":"tills","resource":"till","table":{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]}],` +
		`"default":{"effect":"deny"},"rows":[` +
		`{"key":"small","when":{"all":[{"field":"$request.action","eq":"create"},{"field":"$new.total","lt":100}]},"then":{"effect":"allow"}},` +
		`{"key":"was-small","when":{"all":[{"field":"$request.action","eq":"update"},{"field":"$old.total","lt":100}]},"then":{"effect":"allow"}}]}}]`)
	a, err := pgNew(t, []Interface{Till{}}, WithSeed(seed))
	if err != nil {
		t.Fatal(err)
	}
	ctx := a.carry(t.Context())
	ann := Principal{Actor: "ann", Kind: KindPerson}
	ask := func(op Op, old, nu map[string]any) error {
		return Allowed(ctx, Request{Resource: "till", Op: op, Old: old, New: nu}, ann)
	}
	for _, c := range []struct {
		name       string
		small, big any
	}{
		{"json.Number", json.Number("5"), json.Number("500")},
		{"int", 5, 500},
		{"int64", int64(5), int64(500)},
		{"uint16", uint16(5), uint16(500)},
		{"float64", 5.0, 500.0},
	} {
		for v, want := range map[any]bool{c.small: true, c.big: false} {
			if err := ask(OpCreate, nil, map[string]any{"total": v}); (err == nil) != want || err != nil && !errors.Is(err, ErrForbidden) {
				t.Errorf("%s: a create of total %v: %v, want allowed %v", c.name, v, err, want)
			}
			if err := ask(OpUpdate, map[string]any{"id": "t1", "total": v}, map[string]any{"total": json.Number("1")}); (err == nil) != want || err != nil && !errors.Is(err, ErrForbidden) {
				t.Errorf("%s: an update of a till of total %v: %v, want allowed %v", c.name, v, err, want)
			}
		}
	}
	var body map[string]any
	if err := json.Unmarshal([]byte(`{"total":"5"}`), &body); err != nil {
		t.Fatal(err)
	}
	asJSON, asGo := ask(OpCreate, nil, body), ask(OpCreate, nil, map[string]any{"total": "5"})
	if !errors.Is(asJSON, ErrForbidden) || !errors.Is(asGo, ErrForbidden) {
		t.Errorf("a string in an Int field: %v from a JSON body, %v from Go; want both refused", asJSON, asGo)
	}
	for name, v := range map[string]any{"an infinity": math.Inf(1), "a channel": make(chan int)} {
		if err := ask(OpCreate, nil, map[string]any{"total": v}); !errors.Is(err, ErrForbidden) {
			t.Errorf("%s in New: %v, want a refusal", name, err)
		}
		if err := ask(OpUpdate, map[string]any{"id": "t1", "total": v}, map[string]any{"total": 1}); !errors.Is(err, ErrForbidden) {
			t.Errorf("%s in Old: %v, want a refusal", name, err)
		}
	}
}
