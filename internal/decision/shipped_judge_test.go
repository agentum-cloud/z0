// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package decision

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
)

// 18.2e (the Go list of Z0laws Kinds D10): under the shipped key the rules judge a seeded resource by its seed table and close one the app
// seeds no table for, with no look at a table in force (the reader is nil: a read of one would panic); with no key, nothing changes.
func TestShippedModeJudgesBySeedAndClosesTheRest(t *testing.T) {
	t.Parallel()
	item := func(name string) model.Resource {
		return model.Resource{Name: name, Plural: name + "s", Fields: []model.Field{{Name: "title", Type: model.String, Optional: true}}}
	}
	j := New([]model.Resource{item("item"), item("other"), item("denied")}, nil, Options{})
	table := func(effect string) []byte {
		return []byte(`{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]}],"default":{"effect":"deny"},"rows":[{"key":"r","then":{"effect":"` + effect + `"}}]}`)
	}
	ctx := context.WithValue(context.Background(), activatingKey{}, shipped{
		"item":   {Name: "seed-item", Resource: "item", Table: table("allow")},
		"denied": {Name: "seed-denied", Resource: "denied", Table: table("deny")},
	})
	ask := func(res string) (allowed bool) {
		t.Helper()
		req := model.Request{Resource: res, Op: model.OpList, Actor: "ana", Kind: "person", At: time.Now()}
		d, err := j.Rules(res)(ctx, nil, req)
		if err != nil {
			t.Fatalf("%s: %v", res, err)
		}
		return d.Allowed && !d.Undecided
	}
	if !ask("item") {
		t.Error("a seeded resource whose seed table allows: refused")
	}
	if ask("denied") {
		t.Error("a seeded resource whose seed table denies: allowed")
	}
	if ask("other") {
		t.Error("a resource the app seeds no table for: allowed (it must be closed, with no fallback to the live table)")
	}
}

// oneFlow is a store that holds one flow, when its id is not "", and nothing else: what a list of the flows by a name finds.
type oneFlow string

func (oneFlow) Get(string, string) (map[string]any, bool, error) { return nil, false, nil }

func (f oneFlow) List(resource string, _ int, _ ...model.Cond) ([]map[string]any, error) {
	if resource != model.ResFlow || f == "" {
		return nil, nil
	}
	return []map[string]any{{"id": string(f), "name": "f"}}, nil
}

// S2 (19.1): under the shipped key a seed table that names a flow judges with the flow's id, read in the store as the save reads it: its rows
// that do not name the flow answer, and the flow's row admits the flow. A name no flow has keeps the whole table closed, whether it stands in
// an allow row or a deny row: no row is dropped and no name is read as "".
func TestShippedTableNamingAFlow(t *testing.T) {
	t.Parallel()
	item := model.Resource{Name: "item", Plural: "items", Fields: []model.Field{{Name: "title", Type: model.String, Optional: true}}}
	j := New([]model.Resource{item}, nil, Options{})
	table := func(flowRow string) []byte {
		return []byte(`{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]}],"default":{"effect":"deny"},"rows":[` + flowRow +
			`,{"key":"people-list","when":{"all":[{"field":"$request.kind","eq":"person"},{"field":"$request.action","eq":"list"}]},"then":{"effect":"allow"}}]}`)
	}
	allowFlow := `{"key":"flow-gets","when":{"all":[{"field":"$actor.id","in":[{"flow":"f"}]},{"field":"$request.action","eq":"get"}]},"then":{"effect":"allow"}}`
	denyFlow := `{"key":"not-the-flow","when":{"all":[{"field":"$actor.id","eq":{"flow":"f"}},{"field":"$request.kind","eq":"person"}]},"then":{"effect":"deny"}}`
	ask := func(flowRow string, store oneFlow, actor string, kind model.Kind, op model.Op) bool {
		t.Helper()
		ctx := context.WithValue(context.Background(), activatingKey{}, shipped{"item": {Name: "seed-item", Resource: "item", Table: table(flowRow)}})
		d, err := j.Rules("item")(ctx, store, model.Request{Resource: "item", Op: op, Actor: actor, Kind: kind, At: time.Now()})
		if err != nil {
			t.Fatal(err)
		}
		return d.Allowed && !d.Undecided
	}
	for name, flowRow := range map[string]string{"allow": allowFlow, "deny": denyFlow} {
		if !ask(flowRow, "id-f", "ana", "person", model.OpList) {
			t.Errorf("%s: a table naming a flow that is there refuses the row that names none", name)
		}
		if ask(flowRow, "", "ana", "person", model.OpList) {
			t.Errorf("%s: a table naming a flow that is not there answers: it must stay closed", name)
		}
	}
	if !ask(allowFlow, "id-f", "id-f", "service", model.OpGet) {
		t.Error("the flow's own row does not admit the flow")
	}
	// the reason the start says: the name it could not resolve, and for a table it cannot decode, the check's own word
	for raw, want := range map[string]string{
		string(table(denyFlow)): "unknown_flow",
		`{"rows":[],"rows":[]}`: "duplicate_key",
	} {
		if p := j.seedPlan(context.Background(), oneFlow(""), "item", []byte(raw)); !strings.Contains(p.Closed, want) {
			t.Errorf("the closed plan of %s says %q, want %s", raw, p.Closed, want)
		}
	}
}

// A seed table the check refuses closes its resource under the shipped key, and the start says why on the log, as a table in force
// that does not compile does.
//
//testhygiene:serial slog.SetDefault: it reads the process log
func TestAShippedTableThatDoesNotCompileIsSaid(t *testing.T) {
	var logs bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })
	item := model.Resource{Name: "item", Plural: "items", Fields: []model.Field{{Name: "title", Type: model.String, Optional: true}}}
	j := New([]model.Resource{item}, nil, Options{})
	ctx := context.WithValue(context.Background(), activatingKey{}, shipped{"item": {Name: "seed-item", Resource: "item", Table: []byte(`{"rows":5}`)}})
	d, err := j.Rules("item")(ctx, nil, model.Request{Resource: "item", Op: model.OpList, Actor: "ana", Kind: "person", At: time.Now()})
	if err != nil || d.Allowed && !d.Undecided {
		t.Fatalf("a seed table that does not compile: %+v %v, want closed", d, err)
	}
	if !strings.Contains(logs.String(), "closed, no table: item") {
		t.Errorf("the log says nothing of the closed resource: %q", logs.String())
	}
}
