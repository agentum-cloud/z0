// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"strings"
	"testing"
)

// A Ticket has an amount; the actor names the range its rule allows.
type Ticket struct{ Schema }

func (Ticket) Fields() []Field { return []Field{Int("amount")} }

// ticketRows: each actor named by a range gets the tickets in it, "owner" the tickets it created (and may create), "all" every ticket, any
// other actor nothing.
func ticketRows() string {
	of := func(actor, scope string) string {
		return `{"key":"` + actor + `","when":{"all":[{"field":"$actor.id","eq":"` + actor + `"},` + scope + `]},"then":{"effect":"allow"}}`
	}
	rng := func(op string) string { return `{"field":"amount","` + op + `":10}` }
	return "[" + strings.Join([]string{
		of("lt", rng("lt")), of("lte", rng("lte")), of("gt", rng("gt")), of("gte", rng("gte")),
		of("owner", `{"any":[{"field":"$request.action","eq":"create"},{"field":"created_by","eq":"owner"}]}`),
		of("all", `{"field":"$request.action","ne":null}`),
	}, ",") + "]"
}

func TestRangesAndTheOwnerInAScope(t *testing.T) {
	t.Parallel()
	a, err := New([]Interface{Ticket{}}, append(allowAllSeed([]Interface{Ticket{}}), InMemory())...)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	for _, amount := range []string{"5", "10", "15"} {
		if code, body := asUser(a, "all", "POST", "/tickets", `{"amount":`+amount+`}`); code != 201 {
			t.Fatalf("create %s: %d %s", amount, code, body)
		}
	}
	if code, body := asUser(a, "owner", "POST", "/tickets", `{"amount":99}`); code != 201 {
		t.Fatalf("create by the owner: %d %s", code, body)
	}
	for actor, want := range map[string]int{"lt": 1, "lte": 2, "gt": 2, "gte": 3, "owner": 1, "all": 4} {
		code, body := asUser(a, actor, "GET", "/tickets", "")
		if got := strings.Count(body, `"amount"`); code != 200 || got != want {
			t.Errorf("%s lists %d tickets (%d), want %d", actor, got, code, want)
		}
	}
}
