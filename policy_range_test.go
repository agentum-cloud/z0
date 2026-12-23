// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"encoding/json"
	"strconv"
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
	a, err := pgNew(t, []Interface{Ticket{}}, allowAllSeed([]Interface{Ticket{}})...)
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

// ticketFilters are the filters a TicketCount may name.
var ticketFilters = map[string]Filter{
	"gt":          Gt("amount", 10),
	"gte":         Gte("amount", 10),
	"any":         Any(Eq("amount", 5), Gt("amount", 10)),
	"all":         All(Gte("amount", 10), Eq("amount", 10)),
	"any of alls": Any(All(Gt("amount", 5), Eq("amount", 5)), All(Gte("amount", 15), Gt("amount", 10))),
	"any of none": Any(),
	"all of none": All(),
}

// A TicketCount counts the tickets its filter keeps: its Hook lists them.
type TicketCount struct{ Schema }

func (TicketCount) Fields() []Field { return []Field{String("filter").MaxLen(20), Int("n").HookSet()} }

func (TicketCount) Hook() Hook {
	return func(ctx context.Context, _ Request, rec map[string]any) error {
		got, err := ReaderFrom(ctx).List("ticket", 200, ticketFilters[rec["filter"].(string)])
		rec["n"] = json.Number(strconv.Itoa(len(got)))
		return err
	}
}

// The filters a Hook gives a Reader's List: a range has its edge, an Any is an OR (of none: no record), an All an AND (of none: every one).
func TestTheFiltersOfAReader(t *testing.T) {
	t.Parallel()
	types := []Interface{Ticket{}, TicketCount{}}
	a, err := pgNew(t, types, allowTables(types...)...)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	for _, amount := range []string{"5", "10", "15"} {
		if code, body := asUser(a, "all", "POST", "/tickets", `{"amount":`+amount+`}`); code != 201 {
			t.Fatalf("create %s: %d %s", amount, code, body)
		}
	}
	for name, want := range map[string]string{"gt": "1", "gte": "2", "any": "2", "all": "1", "any of alls": "1", "any of none": "0", "all of none": "3"} {
		if code, body := asUser(a, "all", "POST", "/ticket_counts", `{"filter":"`+name+`"}`); code != 201 || !strings.Contains(body, `"n":`+want) {
			t.Errorf("%s: %d %s, want %s tickets", name, code, body, want)
		}
	}
}
