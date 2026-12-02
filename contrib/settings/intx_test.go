// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package settings_test

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
)

// stores runs fn over the memory store and, when a PostgreSQL answers, over PostgreSQL (sql is nil on the memory store). The probe of the
// PostgreSQL release differs, so fn waits for nothing: a decision reads the transaction, not the snapshot.
func stores(t *testing.T, fn func(t *testing.T, h hi, sql func(q string, args ...any))) {
	t.Run("memory", func(t *testing.T) { fn(t, newHI(t), nil) })
	t.Run("postgres", func(t *testing.T) {
		newPG(t)
		h, _ := release(t, 100)
		c, err := pgx.Connect(context.Background(), os.Getenv("DATABASE_URL"))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = c.Close(context.Background()) })
		fn(t, h, func(q string, args ...any) {
			if _, err := c.Exec(context.Background(), q, args...); err != nil {
				t.Fatal(err)
			}
		})
	})
}

// A reject needs a person too: an agent, an agent without Via, a service, an unknown kind and a person acting through an agent are
// refused and the proposal stays; a person rejects, even the one whose agent proposed it (a withdrawal).
func TestOnlyAPersonRejects(t *testing.T) {
	stores(t, func(t *testing.T, h hi, _ func(string, ...any)) {
		rid := str(h.must(201, "agent7", "POST", "/settings", `{"key":"shop.api.rate","value":"5"}`), "id")
		for _, tok := range []string{"agent7", "agent7id", "agentk", "viap", "svc", "unk"} {
			if c, m := h.call(tok, "PATCH", "/settings/"+rid, `{"proposal":"rejected"}`); c == 200 {
				t.Fatalf("%s rejects: %d %v", tok, c, m)
			}
			if _, m := h.call("bob", "GET", "/settings/"+rid, ""); str(m, "proposal") != "set" {
				t.Fatalf("the proposal did not stay pending after %s: %v", tok, m)
			}
		}
		h.must(200, "ann", "PATCH", "/settings/"+rid, `{"proposal":"rejected"}`)
		if _, m := h.call("bob", "GET", "/settings/"+rid, ""); str(m, "proposal") != "rejected" {
			t.Fatalf("a person's reject did not apply: %v", m)
		}
	})
}

// The text of the refusal names the move: a reject says reject_refused, a confirm confirm_refused (under an app's own Policy that allows everyone the Hook alone refuses, and shows it).
func TestARefusedDecisionNamesItsMove(t *testing.T) {
	h := newHIOf(t, Setting{})
	rid := str(h.must(201, "agent7", "POST", "/settings", `{"key":"shop.api.rate","value":"5"}`), "id")
	for body, want := range map[string]string{`{"proposal":"rejected"}`: "reject_refused: ", `{"proposal":"none","proposed_value":"5"}`: "confirm_refused: "} {
		c, m := h.call("svc", "PATCH", "/settings/"+rid, body)
		if c != 422 || !strings.Contains(fmt.Sprint(m), want) {
			t.Fatalf("%s: %d %v", body, c, m)
		}
	}
}

// The switch turned on a moment ago is enforced by the next confirm: the decision reads it in its own transaction, not the snapshot that
// is up to a second old.
func TestTheSwitchJustTurnedOnIsEnforcedAtOnce(t *testing.T) {
	stores(t, func(t *testing.T, h hi, _ func(string, ...any)) {
		rid := str(h.must(201, "agent7", "POST", "/settings", `{"key":"shop.api.rate","value":"5"}`), "id") // ann's agent proposes
		sid := str(h.must(201, "carol", "POST", "/settings", `{"key":"settings.confirm.separate_person","value":"true"}`), "id")
		h.must(200, "bob", "PATCH", "/settings/"+sid, `{"proposal":"none","proposed_value":"true"}`)
		if c, m := h.call("ann", "PATCH", "/settings/"+rid, `{"proposal":"none","proposed_value":"5"}`); c != 422 { // no wait for the snapshot
			t.Fatalf("ann confirms what her agent proposed, a moment after the switch was turned on: %d %v", c, m)
		}
		h.must(200, "bob", "PATCH", "/settings/"+rid, `{"proposal":"none","proposed_value":"5"}`)
	})
}

// With the separation on, a reject asks what a confirm asks, except that the proposer may always withdraw their own proposal: an agent or a
// person acting through an agent never rejects, another person does. An unreadable list of proposers refuses a confirm and a reject of
// another person alike while the switch is on.
func TestRejectAsksWhatConfirmAsks(t *testing.T) {
	stores(t, func(t *testing.T, h hi, sql func(string, ...any)) {
		sid := str(h.must(201, "carol", "POST", "/settings", `{"key":"settings.confirm.separate_person","value":"true"}`), "id")
		h.must(200, "bob", "PATCH", "/settings/"+sid, `{"proposal":"none","proposed_value":"true"}`)
		rid := str(h.must(201, "agent7", "POST", "/settings", `{"key":"shop.api.rate","value":"5"}`), "id") // ann's agent proposes
		for _, tok := range []string{"agent7", "viap"} {                                                    // the proposer's agent, and a person acting through an agent
			c, m := h.call(tok, "PATCH", "/settings/"+rid, `{"proposal":"rejected"}`)
			if c != 422 || !strings.Contains(fmt.Sprint(m), "reject_refused: ") {
				t.Fatalf("%s rejects, the switch on: %d %v", tok, c, m)
			}
		}
		if _, m := h.call("bob", "GET", "/settings/"+rid, ""); str(m, "proposal") != "set" {
			t.Fatalf("the proposal did not stay pending: %v", m)
		}
		if sql != nil {
			for _, v := range []any{nil, "", "[]", "{no", `[""]`, `[null]`} {
				sql(`UPDATE settings SET proposers = $1 WHERE id = $2`, v, rid)
				for _, body := range []string{`{"proposal":"rejected"}`, `{"proposal":"none","proposed_value":"5"}`} {
					if c, m := h.call("bob", "PATCH", "/settings/"+rid, body); c != 422 {
						t.Fatalf("bob decides with proposers %v unreadable: %s: %d %v", v, body, c, m)
					}
				}
			}
			sql(`UPDATE settings SET proposers = $1 WHERE id = $2`, `["agent7","ann"]`, rid)
		}
		h.must(200, "bob", "PATCH", "/settings/"+rid, `{"proposal":"rejected"}`) // another person rejects
		h.must(200, "agent7", "PATCH", "/settings/"+rid, `{"value":"6"}`)        // ann's agent proposes again
		h.must(200, "ann", "PATCH", "/settings/"+rid, `{"proposal":"rejected"}`) // the proposer withdraws, the switch on
		if _, m := h.call("bob", "GET", "/settings/"+rid, ""); str(m, "proposal") != "rejected" {
			t.Fatalf("the proposer's withdrawal did not apply: %v", m)
		}
	})
}
