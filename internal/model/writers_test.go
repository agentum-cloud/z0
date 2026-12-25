// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"slices"
	"testing"
	"time"
)

// The set of the stored record is never changed in place (a record read from a store is shared), whatever room its slice has; a
// write adds its writer once, a person and an agent acting for them are two writers, an anonymous write adds nobody, and the
// column's value round trips through the driver's forms.
func TestTheWritersOfARecord(t *testing.T) {
	t.Parallel()
	a, b, bot := Author{Actor: "a"}, Author{Actor: "b"}, Author{Actor: "a", Via: "bot"}
	room := make([]Author, 1, 4)
	room[0] = a
	old := Record{WritersField: room}
	rec := Record{}
	WithWriter(rec, old, b)
	if room[:2][1] != (Author{}) {
		t.Fatalf("the stored slice was written into: %v", room[:2])
	}
	if got := WritersOf(rec); !slices.Equal(got, []Author{a, b}) {
		t.Fatalf("%v", got)
	}
	WithWriter(rec, rec, a)
	WithWriter(rec, rec, Author{})
	WithWriter(rec, rec, Author{Via: "bot"}) // no actor: nobody to record
	if got := WritersOf(rec); !slices.Equal(got, []Author{a, b}) {
		t.Fatalf("a repeat or an anonymous write changed the set: %v", got)
	}
	WithWriter(rec, rec, bot)
	WithWriter(rec, rec, bot)
	if got := WritersOf(rec); !slices.Equal(got, []Author{a, b, bot}) {
		t.Fatalf("a on her own and a through the bot are two writers, once each: %v", got)
	}
	none := Record{}
	WithWriter(none, nil, Author{})
	if _, has := none[WritersField]; has {
		t.Fatal("an anonymous first write made a set")
	}
	r := Resource{Name: "x", Plural: "xs", Writers: true}
	back := r.FromValues(r.Values(NewRecord(Record{WritersField: writersValue([]Author{a, bot})}, Stamp{At: time.Now()})))
	if got := WritersOf(back); !slices.Equal(got, []Author{a, bot}) {
		t.Fatalf("the column round trip: %v", got)
	}
}
