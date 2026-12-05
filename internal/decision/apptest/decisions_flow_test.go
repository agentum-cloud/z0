// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

//go:build s157todo

package apptest

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/agentum-cloud/z0"
)

// newFlowTables starts an app with the fixtures of the flow module (FlowVersion, FlowTask) and, as its first tables, the rows of the flow-approval
// example for them, but the rows named in without (the old tests that let the writer activate: the row apart-from-writers is theirs to drop).
// The fixtures and their helpers are those of engine_flow_test.go.
func newFlowTables(t *testing.T, without ...string) *fwApp {
	t.Helper()
	db := emptyPG(t, "testdata/schema_decisions.sql")
	ddl, err := os.ReadFile("testdata/schema_flow.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(context.Background(), string(ddl)); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile("testdata/tables/flow-approval.json")
	if err != nil {
		t.Fatal(err)
	}
	var all, mine []map[string]any
	if err := json.Unmarshal(raw, &all); err != nil {
		t.Fatal(err)
	}
	for _, e := range all {
		if r := e["resource"]; r == "flow_version" || r == "flow_task" {
			rows := e["table"].(map[string]any)["rows"].([]any)
			e["table"].(map[string]any)["rows"] = slices.DeleteFunc(rows, func(r any) bool { return slices.Contains(without, r.(map[string]any)["key"].(string)) })
			mine = append(mine, e)
		}
	}
	seed, _ := json.Marshal(mine)
	file := filepath.Join(t.TempDir(), "seed.json")
	if err := os.WriteFile(file, seed, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("Z0_SCHEMA_CHECK", "warn")
	resetCatalogue()
	t.Cleanup(resetCatalogue)
	schemas, opts, err := Decisions([]z0.Interface{FlowVersion{}, FlowTask{}}, WithOwners("ann"), WithSeedFile(file))
	if err != nil {
		t.Fatal(err)
	}
	app, err := z0.New(schemas, append(opts, z0.WithAuth(aud, verifyFlow, "https://idp.test"))...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	ts := httptest.NewServer(app)
	t.Cleanup(ts.Close)
	return &fwApp{t: t, url: ts.URL, db: db}
}

// Ported from TestEngineFlowHighImpactActivationNeedsAPersonWhoActsForThemselves, the assertions as they were.
func TestFlowRowsHighImpactActivationNeedsAPersonWhoActsForThemselves(t *testing.T) {
	a := newFlowTables(t, "apart-from-writers")
	for _, c := range []struct {
		high, tok string
		want      int
	}{
		{"true", "bot", 403}, {"true", "viaann", 403}, {"true", "viabob", 403}, {"true", "ann", 200},
		{"false", "bot", 200}, {"false", "viaann", 200}, {"false", "ann", 200},
		{"", "bot", 403}, {"", "viaann", 403}, {"", "ann", 200},
	} {
		path := a.at(c.high, "published")
		if got := a.move(c.tok, path, "activate", `{}`); got != c.want {
			t.Errorf("high_impact %q: %s activates: %d, want %d", c.high, c.tok, got, c.want)
		}
		if want := map[int]string{200: "active", 403: "published"}[c.want]; a.status(path) != want {
			t.Errorf("high_impact %q: %s activates: the version is %s, want %s", c.high, c.tok, a.status(path), want)
		}
	}
	for _, c := range []struct{ move, body string }{{"adopt", `{"adoption":"a"}`}, {"renew", `{"renewal":"a"}`}} {
		high := a.at("true", "active")
		for _, tok := range []string{"bot", "viaann", "ann"} {
			want := map[string]int{"bot": 403, "viaann": 403, "ann": 200}[tok]
			if got := a.move(tok, high, c.move, c.body); got != want {
				t.Errorf("a high-impact version: %s makes %s: %d, want %d", tok, c.move, got, want)
			}
		}
	}
}

// Ported from TestEngineFlowTheFloorRefusesUnknownSystemAndNoPrincipal: the rows allow a person or an agent only, so no row names these callers.
func TestFlowRowsRefuseUnknownSystemAndNoPrincipal(t *testing.T) {
	a := newFlowTables(t, "apart-from-writers")
	draft, published := a.at("false", "draft"), a.at("false", "published")
	for _, tok := range []string{"unk", "sys", ""} {
		if c := a.move(tok, draft, "publish", `{}`); c != 401 && c != 403 && c != 404 {
			t.Errorf("%q publishes: %d", tok, c)
		}
		if c := a.move(tok, published, "activate", `{}`); c != 401 && c != 403 && c != 404 {
			t.Errorf("%q activates: %d", tok, c)
		}
	}
	if a.status(draft) != "draft" || a.status(published) != "published" {
		t.Fatalf("a version moved: %s %s", a.status(draft), a.status(published))
	}
}

// Ported from TestEngineFlowTheWriterOfAVersionCannotActivateItWhenTheRowsSayApart: the row apart-from-writers.
func TestFlowRowsTheWriterOfAVersionCannotActivateIt(t *testing.T) {
	a := newFlowTables(t)
	path := a.draft("false")
	if c := a.move("ann", path, "publish", `{}`); c != 200 {
		t.Fatalf("the writer publishes: %d", c)
	}
	for _, c := range []struct {
		tok  string
		want int
	}{{"ann", 403}, {"viaann", 403}, {"bob", 200}} {
		if got := a.move(c.tok, path, "activate", `{}`); got != c.want {
			t.Errorf("%s activates a version ann wrote: %d, want %d", c.tok, got, c.want)
		}
	}
}

// Ported from TestEngineFlowATaskIsResolvedByAPersonWhoActsForThemselves.
func TestFlowRowsATaskIsResolvedByAPersonWhoActsForThemselves(t *testing.T) {
	a := newFlowTables(t)
	for tok, want := range map[string]int{"bot": 403, "viaann": 403, "ann": 200} {
		if got := a.move(tok, a.task(), "resolve", `{}`); got != want {
			t.Errorf("%s resolves a task: %d, want %d", tok, got, want)
		}
	}
}

// Ported from TestEngineFlowAnActivationRetiresThePreviousVersionUnderTheMoveRetire: the write of the Hook is judged as the move retire, and a row allows it.
func TestFlowRowsAnActivationRetiresThePreviousVersion(t *testing.T) {
	a := newFlowTables(t, "apart-from-writers")
	old, next := a.at("false", "active"), a.at("false", "published")
	if got := a.move("ann", next, "activate", `{}`); got != 200 || a.status(old) != "retired" || a.status(next) != "active" {
		t.Errorf("an activation over a head: %d, old %s, next %s", got, a.status(old), a.status(next))
	}
}
