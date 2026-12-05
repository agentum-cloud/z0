// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"
)

// allowed are the test resources that are about a feature, not about authorization: a table lets every request through, so these tests
// run as a deployed app does (an app with a table). The tests of authorization give their own tables.
var allowed = map[reflect.Type]bool{}

func init() {
	for _, s := range []Interface{Order{}, Voucher{}, VoucherLine{}, Tuned{}, Gauge{}, Driver{}, Counter{}, Chit{}, Berth{}, Sku{}, Shipment{},
		Quote{}, QuoteLine{}, Note{}, Strongbox{}, Sale{}, Invoice{}, Hooked{}, Ovr{}, Spy{}, Pinned{}, Pairing{}, Counted{}, Contract{}, Cart{},
		CartLine{}, Bundle{}, Wrong{}, StrictWrong{}, Customer{}, Strongroom{}, Relay{}, RelayLeg{}, Swallow{}, Claim{}, Peek{},
		Plain{}, Stamped{}, Forgetful{}, Docket{}, Dept{}, DeptLink{}, Transfer{}} {
		allowed[reflect.TypeOf(s)] = true
	}
}

// seededDDL is the DDL of schemas with their allow-all tables (and so the operator log the tables need), for a database a seeded app
// then serves.
func seededDDL(t *testing.T, schemas []Interface) string {
	t.Helper()
	var o, e syncBuffer
	if code := run(context.Background(), []string{"ddl"}, envOf(), nil, &o, &e, schemas, allowAllSeed(schemas)...); code != 0 {
		t.Fatalf("ddl: %d %s", code, e.String())
	}
	return o.String()
}

// allowAll is the Go rule that lets every request through, for the probe tests that are not ported yet (startprobe_test, S24 to S26).
func allowAll(context.Context, Reader, Request) (Decision, error) { return Allow(), nil }

// allowAllSeed is the option that seeds an allow-all table for each of schemas, when every one of them is an allowed resource; else none
// (the app's other resources keep their own rules, and a table in force would close them).
func allowAllSeed(schemas []Interface) []Option {
	for _, s := range schemas {
		if !allowed[reflect.TypeOf(s)] {
			return nil
		}
	}
	return allowTables(schemas...)
}

// allowRow is the row that lets every request through.
const allowRow = `{"key":"all","when":{"field":"$request.action","ne":null},"then":{"effect":"allow"}}`

// allowTables seeds an allow-all table for each of schemas, and no other.
func allowTables(schemas ...Interface) []Option {
	var ts []table
	for _, s := range schemas {
		ts = append(ts, table{s, "[" + allowRow + "]"})
	}
	return seedTables(ts...)
}

// table is the rows of the table of one resource, a JSON array (PRIORITY: a deny row that fires wins; no row, deny).
type table struct {
	of   Interface
	rows string
}

// seedTables seeds the tables ts, and no other: the port of a test's Go rule (S24 to S26) says the same rule as rows.
func seedTables(ts ...table) []Option {
	var tables []map[string]any
	for _, t := range ts {
		r, _, err := resourceOf(t.of)
		if err != nil {
			return nil
		}
		tables = append(tables, map[string]any{"name": "allow-" + r.Name, "resource": r.Name, "table": map[string]any{
			"hit": "PRIORITY", "outputs": []any{map[string]any{"name": "effect", "values": []string{"deny", "allow"}}}, "default": map[string]any{"effect": "deny"},
			"rows": json.RawMessage(t.rows)}})
	}
	b, _ := json.Marshal(tables)
	return []Option{WithSeed(b)} // no owner: the decision resources stay closed, as in an app with no table
}
