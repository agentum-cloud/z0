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
	schemas, opts, err := decisions([]z0.Interface{Refund{}, RefundApproval{}}, withSeed(seed))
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
// example says an activation, which puts a flow in force and is the flow's action, is always a person's, acting for themselves; a delete of
// a version is not.
//
//testhygiene:serial t.Setenv of Z0_OWNER: the environment is the process's
func TestFlowRowsActivationNeedsAPersonWhoActsForThemselves(t *testing.T) {
	a := newFlowTables(t)
	f := a.flow()
	for _, c := range []struct {
		tok  string
		want int
	}{{"bot", 403}, {"viaann", 403}, {"viabob", 403}, {"ann", 200}} {
		path := a.draft(f)
		if got := a.activate(c.tok, f, path); got != c.want {
			t.Errorf("%s activates: %d, want %d", c.tok, got, c.want)
		}
		if in := a.inForce(f, path); in != (c.want == 200) {
			t.Errorf("%s activates: in force %v", c.tok, in)
		}
	}
	for _, tok := range []string{"bot", "viaann", "ann"} { // a delete is no high-impact move: the rows leave it to a person or an agent
		if got, _ := a.call(tok, "DELETE", a.draft(a.flow()), ""); got != 204 {
			t.Errorf("%s deletes a draft: %d, want 204", tok, got)
		}
	}
}

// Ported from TestEngineFlowTheFloorRefusesUnknownSystemAndNoPrincipal: the rows allow a person or an agent only, so no row names these callers.
//
//testhygiene:serial t.Setenv of Z0_OWNER: the environment is the process's
func TestFlowRowsRefuseUnknownSystemAndNoPrincipal(t *testing.T) {
	a := newFlowTables(t)
	f := a.flow()
	draft := a.draft(f)
	for _, tok := range []string{"unk", "sys", ""} {
		if c := a.activate(tok, f, draft); c != 401 && c != 403 && c != 404 {
			t.Errorf("%q activates: %d", tok, c)
		}
		if c, _ := a.call(tok, "DELETE", draft, ""); c != 401 && c != 403 && c != 404 {
			t.Errorf("%q deletes: %d", tok, c)
		}
	}
	if a.inForce(f, draft) {
		t.Fatal("a version was put in force")
	}
}

// Ported from TestEngineFlowATaskIsResolvedByAPersonWhoActsForThemselves: an incident has no task now, a person moves the run (retry,
// terminate, ...), and the example's rows hold the move to a person acting for themselves.
//
//testhygiene:serial t.Setenv of Z0_OWNER: the environment is the process's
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

// An activation over a head moves the pointer: the example has no row for a version in force, and the flow's row judges it once.
//
//testhygiene:serial t.Setenv of Z0_OWNER: the environment is the process's
func TestFlowRowsAnActivationOverAHeadMovesThePointer(t *testing.T) {
	a := newFlowTables(t)
	f := a.flow()
	old, next := a.draft(f), a.draft(f)
	a.head(f, old)
	if got := a.activate("ann", f, next); got != 200 || a.inForce(f, old) || !a.inForce(f, next) {
		t.Errorf("an activation over a head: %d, old in force %v, next in force %v", got, a.inForce(f, old), a.inForce(f, next))
	}
}
