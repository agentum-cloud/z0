// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package apptest

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/decision/fixture"
	"github.com/jackc/pgx/v5"
)

// execSQL runs sql on the database of the PostgreSQL world and returns its error.
func execSQL(t *testing.T, sql string) error {
	t.Helper()
	c, err := pgx.Connect(t.Context(), os.Getenv("DATABASE_URL"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close(t.Context()) }()
	_, err = c.Exec(t.Context(), sql)
	return err
}

// postgresOnly skips the memory run of a test whose subject is a table of the database.
func postgresOnly(t *testing.T) {
	t.Helper()
	if !strings.HasSuffix(t.Name(), "/postgres") {
		t.Skip("a constraint of the database")
	}
}

// An agent that acts for a person is entitled to what the person's seats and its own hold together: here the agent's account is a person
// of A and B, and what it reads is the person's.
func TestAnAgentViaLanHasLansPartitions(t *testing.T) {
	ptEach(t, func(t *testing.T, w *ptWorld) {
		bot := w.create(worldOwner, "/people", `{"name":"bot"}`)
		w.seat(bot, w.A)
		w.seat(bot, w.B)
		viaLan, viaMai, viaBea := "agent."+bot+"."+w.lan, "agent."+bot+"."+w.mai, "agent."+bot+"."+w.bea
		for _, c := range []struct {
			who  string
			tok  string
			want []string
		}{{"via lan", viaLan, []string{w.invA}}, {"via mai", viaMai, sortedIDs(w.invA, w.invB)}, {"via bea", viaBea, []string{w.invB}}} {
			if got := w.listed(c.tok, "/invoices"); !slices.Equal(got, c.want) {
				t.Errorf("the agent %s lists %v, want %v", c.who, got, c.want)
			}
		}
		if got := w.status(viaLan, "GET", "/invoices/"+w.invB, ""); got != 404 {
			t.Errorf("the agent for lan gets B's invoice: %d, want 404", got)
		}
	})
}

// An agent with an account of its own is judged by that account's seats, whatever they are, and by nothing it is not given: a seat given to
// it opens the firm, the seat removed closes it.
func TestAnAgentAccountHasItsOwnMembership(t *testing.T) {
	ptEach(t, func(t *testing.T, w *ptWorld) {
		bot := w.create(worldOwner, "/people", `{"name":"bot"}`)
		tok := "agent." + bot + "."
		if got := w.listed(tok, "/invoices"); len(got) != 0 {
			t.Errorf("an agent with no seat lists %v", got)
		}
		w.seat(bot, w.A)
		if got := w.listed(tok, "/invoices"); !slices.Equal(got, []string{w.invA}) {
			t.Errorf("an agent with a seat in A lists %v, want only %s", got, w.invA)
		}
		if got := w.status(tok, "GET", "/invoices/"+w.invB, ""); got != 404 {
			t.Errorf("an agent with a seat in A gets B's invoice: %d, want 404", got)
		}
		if got := w.status(tok, "POST", "/invoices", fmt.Sprintf(`{"total":1,"firm_id":%q}`, w.B)); got != 403 {
			t.Errorf("an agent with a seat in A creates in B: %d, want 403", got)
		}
		// the person who runs it does not give it her seats: the agent is judged as itself when nobody stands behind it
		if got := w.status("agent."+bot+".", "GET", "/invoices/"+w.invA, ""); got != 200 {
			t.Errorf("the agent gets A's invoice: %d, want 200", got)
		}
	})
}

// One seat for a person and a firm: the API refuses a second as it refuses any clash of a unique, and the database holds the index
// that keeps it for a write that does not come through the API.
func TestTheEntitlementIsUniquePerUserAndRoot(t *testing.T) {
	ptEach(t, func(t *testing.T, w *ptWorld) {
		if code, out := w.Call(worldOwner, "POST", "/seats", fmt.Sprintf(`{"user_id":%q,"firm_id":%q}`, w.lan, w.A)); code != 409 {
			t.Errorf("a second seat of lan in A: %d %s, want 409", code, out)
		}
		if code, out := w.Call(worldOwner, "POST", "/seats", fmt.Sprintf(`{"user_id":%q,"firm_id":%q}`, w.lan, w.B)); code != 201 {
			t.Errorf("a seat of lan in B: %d %s, want 201", code, out)
		}
		if strings.HasSuffix(t.Name(), "/postgres") {
			err := execSQL(t, fmt.Sprintf(`INSERT INTO seats (id, version, created_at, updated_at, user_id, firm_id) VALUES (gen_random_uuid(), 1, now(), now(), '%s', '%s')`, w.mai, w.A))
			if err == nil || !strings.Contains(err.Error(), "seats_user_id_firm_id_key") {
				t.Errorf("the database takes a second seat of mai in A: %v", err)
			}
		}
	})
}

// A seat that names no person (a row written around the API: the column is required) admits nobody and blocks nobody: the firm it names
// opens to no one, and the aggregates over the invoices of everyone else stay numbers.
func TestAMembershipRowWithNoUserIsInert(t *testing.T) {
	aggEach(t, func(t *testing.T, w *aggWorld) {
		postgresOnly(t)
		if err := execSQL(t, `ALTER TABLE seats ALTER COLUMN user_id DROP NOT NULL`); err != nil {
			t.Fatal(err)
		}
		if err := execSQL(t, fmt.Sprintf(`INSERT INTO seats (id, version, created_at, updated_at, firm_id) VALUES (gen_random_uuid(), 1, now(), now(), '%s')`, w.B)); err != nil {
			t.Fatal(err)
		}
		for _, c := range []struct {
			who, tok string
			a, b     bool
		}{{"lan", w.lan, true, false}, {"bea", w.bea, false, true}, {"mai", w.mai, true, true}, {"zed", w.zed, false, false}} {
			for id, want := range map[string]bool{w.invA: c.a, w.invB: c.b} {
				if got := w.status(c.tok, "GET", "/invoices/"+id, "") == 200; got != want {
					t.Errorf("%s gets %s with a seat of no one in B: %v, want %v", c.who, id, got, want)
				}
			}
		}
		// the count of lan is a number (2), not undetermined by the row of no one, and the person who holds nothing counts none
		w.putAllowWhen(`{"name":"n","value":{"count":{"resource":"invoice"}}}`, `{"field":"$input.n","eq":2}`)
		if !w.gets(w.lan) || w.gets(w.bea) {
			t.Errorf("with a seat of no one: lan counts 2: %v, bea does not: %v", w.gets(w.lan), !w.gets(w.bea))
		}
		w.putAllowWhen(`{"name":"n","value":{"count":{"resource":"invoice"}}}`, `{"field":"$input.n","eq":0}`)
		if !w.gets(w.zed) {
			t.Errorf("zed holds no seat and counts 0: not allowed")
		}
	})
}

// The create of a record of another partition is judged on the record the hook leaves (the hook may complete it), so the hook runs on
// the body its own caller wrote and no record of any partition; the answer is the 403, and what the hook queued to write is never made.
func TestACreateOfAnotherPartitionRunsTheHookAndQueuesNothing(t *testing.T) {
	ptEach(t, func(t *testing.T, w *ptWorld) {
		base := fixture.MarkedHookRuns.Load()
		before := w.listed(w.bea, "/invoices")
		for _, tok := range []string{w.lan, w.zed} {
			if got := w.status(tok, "POST", "/invoices", fmt.Sprintf(`{"total":77,"firm_id":%q}`, w.B)); got != 403 {
				t.Errorf("a create of 77 in B: %d, want 403", got)
			}
		}
		if ran := fixture.MarkedHookRuns.Load() - base; ran != 2 {
			t.Errorf("the hook ran %d times for two creates (on their own bodies), want 2", ran)
		}
		if n := len(w.listed(w.bea, "/currencies")); n != 0 {
			t.Errorf("the hook of a refused create wrote %d currencies through its Writer, want none", n)
		}
		if got := w.listed(w.bea, "/invoices"); !slices.Equal(got, before) {
			t.Errorf("B holds %v after the refused creates, want %v", got, before)
		}
	})
}
