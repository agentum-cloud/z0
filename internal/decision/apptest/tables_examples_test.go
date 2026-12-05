// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

//go:build s157todo

package apptest

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/internal/decision"
)

// tableRecord declares the record fields the example rows test, for z0.Match.
type tableRecord struct{ z0.Schema }

func (tableRecord) Fields() []z0.Field {
	return []z0.Field{z0.Bool("redacted"), z0.Bool("high_impact")}
}

// A tableCase is one question to an example table. "kind" is "" for a visitor; "move" is the operation or the move; a record is needed only
// when a row tests it.
type tableCase struct {
	resource, move, kind string
	allow                bool
	via, handler         string
	internal             bool
	scopes, amr          string
	age                  time.Duration // since the login
	record               map[string]any
	writers              []z0.Author // who wrote the record; a row on them needs it known
}

func (c tableCase) answer(t *testing.T, p *decision.Plan) bool {
	t.Helper()
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	req := z0.Request{Resource: c.resource, At: at, Kind: z0.Kind(c.kind), Actor: "ann", Via: c.via, Handler: c.handler, Internal: c.internal, Writers: c.writers}
	if c.kind == "" {
		req.Actor, req.Anonymous = "", true
	}
	switch c.move {
	case "get", "list", "create", "update", "patch", "delete", "restore":
		req.Op = z0.Op(c.move)
	default:
		req.Move = c.move
	}
	cr := decision.Credential{Held: c.kind != "", Scopes: strings.Fields(c.scopes), AMR: strings.Fields(c.amr), AuthTime: at.Add(-c.age)}
	f, all, ok, _, err := p.Scope(req, cr)
	if err != nil {
		t.Fatal(err)
	}
	if !ok || all {
		return ok
	}
	if c.record == nil {
		t.Fatalf("%+v: the answer depends on a record and the case has none", c)
	}
	ok, err = z0.Match(tableRecord{}, f, c.record)
	if err != nil {
		t.Fatal(err)
	}
	return ok
}

// TestExampleTables judges the documented example tables of testdata/tables (the tables of the old example documents, rows unchanged): each
// passes the save check of its resource and answers its cases.
func TestExampleTables(t *testing.T) {
	cat := exampleCatalogue("order", "invoice")
	invoice := cat.Resources["invoice"]
	invoice.Actions = append(invoice.Actions, "pay")
	cat.Resources["invoice"] = invoice

	mine, theirs := map[string]any{"created_by": "ann"}, map[string]any{"created_by": "bob"}
	high, low := map[string]any{"high_impact": true}, map[string]any{"high_impact": false}
	bob := []z0.Author{{Actor: "bob"}}
	hidden, shown := map[string]any{"redacted": true}, map[string]any{"redacted": false}
	const rw, rwr = "settings:read settings:update", "settings:read settings:update settings:reveal"
	for name, cases := range map[string][]tableCase{
		"closed": {
			{resource: "order", move: "get", kind: "person"},
			{resource: "order", move: "create", kind: "person"},
		},
		"owner-only": {
			{resource: "order", move: "get", kind: "person", record: mine, allow: true},
			{resource: "order", move: "get", kind: "person", record: theirs},
			{resource: "order", move: "delete", kind: "agent", record: theirs},
		},
		"public-read": {
			{resource: "order", move: "get", allow: true},
			{resource: "order", move: "list", allow: true},
			{resource: "order", move: "create", kind: "person"},
			{resource: "order", move: "delete"},
		},
		"confirm-mfa": {
			{resource: "invoice", move: "get", kind: "person", allow: true},
			{resource: "invoice", move: "get", kind: "agent"},
			{resource: "invoice", move: "pay", kind: "person", amr: "pwd mfa", age: 600 * time.Second, allow: true},
			{resource: "invoice", move: "pay", kind: "person", amr: "pwd", age: time.Second},
			{resource: "invoice", move: "pay", kind: "person", amr: "mfa", age: 601 * time.Second},
			{resource: "invoice", move: "pay", kind: "agent", amr: "mfa"},
			{resource: "invoice", move: "pay", kind: "person", via: "bot", amr: "mfa"},
		},
		"flow-approval": {
			{resource: "flow_version", move: "publish", kind: "agent", allow: true},
			{resource: "flow_version", move: "update", kind: "person"},
			{resource: "flow_version", move: "get", kind: "service"},
			{resource: "flow_version", move: "activate", kind: "agent", record: low, writers: bob, allow: true},
			{resource: "flow_version", move: "activate", kind: "agent", record: high, writers: bob},
			{resource: "flow_version", move: "activate", kind: "person", record: low, writers: []z0.Author{{Actor: "ann"}}},                         // the actor wrote it
			{resource: "flow_version", move: "activate", kind: "person", via: "bot", record: low, writers: []z0.Author{{Actor: "bob", Via: "bot"}}}, // the agent they act through wrote it
			{resource: "flow_version", move: "activate", kind: "person", record: low},                                                               // no writer is known: not decided, so refused
			{resource: "flow_version", move: "adopt", kind: "person", record: high, allow: true},
			{resource: "flow_version", move: "renew", kind: "person", via: "bot", record: high},
			{resource: "flow", move: "create", kind: "agent", allow: true},
			{resource: "flow", move: "get", kind: "service"},
			{resource: "flow_connection", move: "delete", kind: "person", allow: true},
			{resource: "flow_connection", move: "create", kind: "service"},
			{resource: "flow_run", move: "get", kind: "person", allow: true},
			{resource: "flow_run", move: "create", kind: "person"},
			{resource: "flow_run", move: "create", kind: "service", handler: "flow", internal: true, allow: true},
			{resource: "flow_run", move: "create", kind: "service", handler: "flow"},
			{resource: "flow_run", move: "create", kind: "service", handler: "other", internal: true},
			{resource: "flow_run", move: "delete", kind: "service", handler: "flow", internal: true},
			{resource: "flow_step", move: "patch", kind: "service", handler: "flow", internal: true, allow: true},
			{resource: "flow_step", move: "patch", kind: "person"},
			{resource: "flow_trigger", move: "list", kind: "person", allow: true},
			{resource: "flow_trigger", move: "create", kind: "person"},
			{resource: "flow_task", move: "get", kind: "agent", allow: true},
			{resource: "flow_task", move: "update", kind: "service", handler: "flow", internal: true, allow: true},
			{resource: "flow_task", move: "resolve", kind: "agent"},
			{resource: "flow_task", move: "resolve", kind: "person", via: "bot"},
			{resource: "flow_task", move: "resolve", kind: "person", allow: true}, // the row person-resolves, which the meta rows of the old engine were
		},
		"settings-approval": {
			{resource: "setting", move: "confirm", kind: "person", scopes: rw, record: shown, allow: true},
			{resource: "setting", move: "reject", kind: "person", scopes: rw, record: shown, allow: true},
			{resource: "setting", move: "confirm", kind: "agent", scopes: rw, record: shown},
			{resource: "setting", move: "confirm", kind: "person", via: "bot", scopes: rw, record: shown},
			{resource: "setting", move: "confirm", kind: "person", scopes: rw, record: hidden},
			{resource: "setting", move: "confirm", kind: "person", scopes: rwr, record: hidden, allow: true},
			{resource: "setting", move: "get", kind: "agent", scopes: "settings:read", record: shown, allow: true},
			{resource: "setting", move: "get", kind: "agent", scopes: "settings:update", record: shown},
			{resource: "setting", move: "get", kind: "person", scopes: rw, record: hidden},
			{resource: "setting", move: "get", kind: "person", scopes: rwr, record: hidden, allow: true},
			{resource: "setting", move: "patch", kind: "person", scopes: rw, record: shown, allow: true},
			{resource: "setting", move: "patch", kind: "person", scopes: "settings:read", record: shown},
		},
	} {
		raw, err := os.ReadFile("testdata/tables/" + name + ".json")
		if err != nil {
			t.Fatal(err)
		}
		var entries []struct {
			Name, Resource string
			Table          json.RawMessage
		}
		if err := json.Unmarshal(raw, &entries); err != nil {
			t.Fatal(err)
		}
		plans := map[string]*decision.Plan{}
		for _, e := range entries {
			tb, err := decision.CheckDecisionTable(cat, e.Resource, e.Table)
			if err != nil {
				t.Fatalf("%s %s: %v", name, e.Name, err)
			}
			p := decision.Compile(cat, cat.Resources[e.Resource], tb.Table)
			if p.Closed != "" && len(tb.Rows) > 0 {
				t.Fatalf("%s %s: closed: %s", name, e.Name, p.Closed)
			}
			plans[e.Resource] = p
		}
		asked := map[string]bool{}
		for i, c := range cases {
			p := plans[c.resource]
			if p == nil {
				t.Fatalf("%s: no table of %s", name, c.resource)
			}
			asked[c.resource] = true
			if got := p.Closed == "" && c.answer(t, p); got != c.allow {
				t.Errorf("%s case %d %+v: allowed %v", name, i, c, got)
			}
		}
		if len(asked) != len(plans) {
			t.Errorf("%s: %d tables, cases ask %d", name, len(plans), len(asked))
		}
	}
}
