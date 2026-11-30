// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"slices"
	"testing"
	"time"
)

// The set of the stored record is never changed in place (a record read from a store is shared), whatever room its slice has; a
// write adds the actor once, an anonymous one adds nobody, and the column's value round trips through the driver's forms.
func TestTheWritersOfARecord(t *testing.T) {
	room := make([]string, 1, 4)
	room[0] = "a"
	old := Record{WritersField: room}
	rec := Record{}
	WithWriter(rec, old, "b")
	if room[:2][1] != "" {
		t.Fatalf("the stored slice was written into: %v", room[:2])
	}
	if got := WritersOf(rec); !slices.Equal(got, []string{"a", "b"}) {
		t.Fatalf("%v", got)
	}
	WithWriter(rec, rec, "a")
	WithWriter(rec, rec, "")
	if got := WritersOf(rec); !slices.Equal(got, []string{"a", "b"}) {
		t.Fatalf("a repeat or an anonymous write changed the set: %v", got)
	}
	none := Record{}
	WithWriter(none, nil, "")
	if _, has := none[WritersField]; has {
		t.Fatal("an anonymous first write made a set")
	}
	r := Resource{Name: "x", Plural: "xs", Writers: true}
	back := r.FromValues(r.Values(NewRecord(Record{WritersField: []any{"a", "b"}}, Stamp{At: time.Now()})))
	if got := WritersOf(back); !slices.Equal(got, []string{"a", "b"}) {
		t.Fatalf("the column round trip: %v", got)
	}
}
