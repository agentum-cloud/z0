// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package apptest

import (
	"net/http/httptest"
	"os"
	"testing"

	"github.com/agentum-cloud/z0"
)

// newFlowTables starts an app of core's flow resources and, as its first tables, the rows of the flow-approval example.
func newFlowTables(t *testing.T) *fwApp {
	t.Helper()
	db, pool := emptyPG(t, "testdata/schema_decisions.sql")
	seed, err := os.ReadFile("testdata/tables/flow-approval.json")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("Z0_SCHEMA_CHECK", "warn") //testhygiene:ok Z0_SCHEMA_CHECK is a start-up setting read from the environment by design, with no option; the one place of this package
	schemas, opts, err := decisions([]z0.Interface{Refund{}, RefundApproval{}}, withOwners("ann"), withSeed(seed))
	if err != nil {
		t.Fatal(err)
	}
	app, err := z0.New(schemas, append(opts, z0.WithPool(pool), z0.WithAuth(aud, verifyFlow, "https://idp.test"))...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	ts := httptest.NewServer(app)
	t.Cleanup(ts.Close)
	return &fwApp{t: t, url: ts.URL, db: db}
}

// Ported from TestEngineFlowHighImpactActivationNeedsAPersonWhoActsForThemselves. A flow version has no high_impact field now: the row of the
// example says an activation, which puts a flow in force, is always a person's, acting for themselves; the other moves of a version are not.
func TestFlowRowsActivationNeedsAPersonWhoActsForThemselves(t *testing.T) {
	a := newFlowTables(t)
	f := a.flow()
	for _, c := range []struct {
		tok  string
		want int
	}{{"bot", 403}, {"viaann", 403}, {"viabob", 403}, {"ann", 200}} {
		path := a.draft(f)
		if got := a.move(c.tok, path, "activate", `{}`); got != c.want {
			t.Errorf("%s activates: %d, want %d", c.tok, got, c.want)
		}
		if want := map[int]string{200: "active", 403: "draft"}[c.want]; a.status(path) != want {
			t.Errorf("%s activates: the version is %s, want %s", c.tok, a.status(path), want)
		}
	}
	for _, tok := range []string{"bot", "viaann", "ann"} { // a discard is no high-impact move: the rows leave it to a person or an agent
		if got := a.move(tok, a.draft(a.flow()), "discard", `{}`); got != 200 {
			t.Errorf("%s discards: %d, want 200", tok, got)
		}
	}
}

// Ported from TestEngineFlowTheFloorRefusesUnknownSystemAndNoPrincipal: the rows allow a person or an agent only, so no row names these callers.
func TestFlowRowsRefuseUnknownSystemAndNoPrincipal(t *testing.T) {
	a := newFlowTables(t)
	f := a.flow()
	draft := a.draft(f)
	for _, tok := range []string{"unk", "sys", ""} {
		for _, m := range []string{"discard", "activate"} {
			if c := a.move(tok, draft, m, `{}`); c != 401 && c != 403 && c != 404 {
				t.Errorf("%q makes %s: %d", tok, m, c)
			}
		}
	}
	if a.status(draft) != "draft" {
		t.Fatalf("a version moved: %s", a.status(draft))
	}
}

// Ported from TestEngineFlowATaskIsResolvedByAPersonWhoActsForThemselves: an incident has no task now, a person moves the run (retry,
// terminate, ...), and the example's rows hold the move to a person acting for themselves.
func TestFlowRowsARunIsMovedByAPersonWhoActsForThemselves(t *testing.T) {
	a := newFlowTables(t)
	f := a.flow()
	v := a.draft(f)
	for _, tok := range []string{"bot", "viaann", "ann"} {
		run := a.run(f, v)
		want := map[string]int{"bot": 403, "viaann": 403, "ann": 200}[tok]
		if got := a.move(tok, run, "terminate", `{}`); got != want {
			t.Errorf("%s terminates a run: %d, want %d", tok, got, want)
		}
		if want := map[int]string{200: "terminated", 403: "running"}[want]; a.status(run) != want {
			t.Errorf("%s terminates a run: the run is %s, want %s", tok, a.status(run), want)
		}
	}
}

// Ported from TestEngineFlowAnActivationRetiresThePreviousVersionUnderTheMoveRetire: the table of the example has no row for retire, and the
// activation retires the version in force all the same: the steps of an activation are not judged again, the move was.
func TestFlowRowsAnActivationRetiresThePreviousVersion(t *testing.T) {
	a := newFlowTables(t)
	f := a.flow()
	old, next := a.draft(f), a.draft(f)
	a.head(f, old)
	if got := a.move("ann", next, "activate", `{}`); got != 200 || a.status(old) != "retired" || a.status(next) != "active" {
		t.Errorf("an activation over a head: %d, old %s, next %s", got, a.status(old), a.status(next))
	}
}
