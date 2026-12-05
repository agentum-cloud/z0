// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"strings"
	"testing"
)

// A Ticket has an amount; the actor names the range its rule allows.
type Ticket struct{ Schema }

func (Ticket) Fields() []Field { return []Field{Int("amount")} }

func (Ticket) Policy() Rule {
	return func(_ context.Context, _ Reader, req Request) (Decision, error) {
		switch req.Actor {
		case "lt":
			return Allow(Lt("amount", 10)), nil
		case "lte":
			return Allow(Lte("amount", 10)), nil
		case "gt":
			return Allow(Gt("amount", 10)), nil
		case "gte":
			return Allow(Gte("amount", 10)), nil
		case "owner":
			return Allow(Eq("created_by", "owner")), nil
		case "all":
			return Allow(), nil
		}
		return Deny(), nil
	}
}

func TestRangesAndTheOwnerInAScope(t *testing.T) {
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
