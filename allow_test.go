// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"
)

// rowsOf are the rows of the table of each test resource. The resources about a feature, not about authorization, have the allow-all
// row, so these tests run as a deployed app does (an app with a table); a resource whose test rule was ported (S24 to S26) has the rows
// that say the rule. Tests of authorization that switch rows give their own tables.
var rowsOf = map[reflect.Type]string{}

// spyOf are the spies of the test resources whose Go rule recorded what it was asked (S24 ruling 1): allowAllSeed sets each with the rows,
// which alone answer.
var spyOf = map[reflect.Type]func(context.Context, Request){}

// ownRows let an actor do anything to the records whose field holds their id, and a visitor nothing (no id).
func ownRows(field string) string {
	return `[{"key":"own","when":{"field":"` + field + `","eq":{"ref":"$actor.id"}},"then":{"effect":"allow"}}]`
}

// noDeleteRows refuse a delete and allow the rest.
const noDeleteRows = `[{"key":"no-delete","when":{"field":"$request.action","eq":"delete"},"then":{"effect":"deny"}},` + allowRow + `]`

func init() {
	for _, s := range []Interface{Order{}, Voucher{}, VoucherLine{}, Tuned{}, Gauge{}, Driver{}, Counter{}, Chit{}, Berth{}, Sku{}, Shipment{},
		Quote{}, QuoteLine{}, Note{}, Strongbox{}, Sale{}, Invoice{}, Hooked{}, Ovr{}, Spy{}, Pinned{}, Pairing{}, Counted{}, Contract{}, Cart{},
		CartLine{}, Bundle{}, Wrong{}, StrictWrong{}, Customer{}, Strongroom{}, Relay{}, RelayLeg{}, Swallow{}, Claim{}, Peek{},
		Plain{}, Stamped{}, Forgetful{}, Dept{}, DeptLink{}, Transfer{}, StaleSeal{}, Journal{}, Deal{}, Filer{}} {
		rowsOf[reflect.TypeOf(s)] = "[" + allowRow + "]"
	}
	spyOf[reflect.TypeOf(Journal{})] = journalSpy // actions_test
	spyOf[reflect.TypeOf(Deal{})] = dealSpy       // kind_test
	for _, t := range []table{                    // the ported rules, each with the file of its test
		{Job{}, ownRows("owner")},         // hook_test
		{Parcel{}, ownRows("owner")},      // moves_surface_test
		{StaleParcel{}, ownRows("owner")}, // refusal_test
		{Coffer{}, ownRows("owner")},      // hook_scope_test
		{Note2{}, noDeleteRows},           // policy_test
		{Owned{}, `[{"key":"not-a-patch","when":{"field":"$request.action","ne":"patch"},"then":{"effect":"allow"}},` + // moves_test
			`{"key":"own-patch","when":{"field":"created_by","eq":{"ref":"$actor.id"}},"then":{"effect":"allow"}}]`},
		{Ward{}, `[{"key":"bot-reads-only","when":{"all":[{"field":"$actor.id","ne":null},{"field":"$actor.id","eq":"bot"},` + // handler_test
			`{"field":"$request.action","in":["create","update","patch","delete","restore"]}]},"then":{"effect":"deny"}},` + allowRow + `]`},
		{Ledger2{}, `[{"key":"new-out-of-tree","when":{"all":[{"field":"$new.status","ne":null},{"field":"$new.status","eq":"approved"}]},"then":{"effect":"deny"}},` + // part_test
			allowRow + `]`}} {
		rowsOf[reflect.TypeOf(t.of)] = t.rows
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

// allowAllSeed is the option that seeds the table of rowsOf for each of schemas, when every one of them has one; else none (the app's
// other resources keep their own rules, and a table in force would close them).
func allowAllSeed(schemas []Interface) []Option {
	var ts []table
	var spies []Option
	for _, s := range schemas {
		rows, ok := rowsOf[reflect.TypeOf(s)]
		if !ok {
			return nil
		}
		ts = append(ts, table{s, rows})
		if f, ok := spyOf[reflect.TypeOf(s)]; ok {
			r, _, _ := resourceOf(s)
			spies = append(spies, withSpy(r.Name, f))
		}
	}
	return append(seedTables(ts...), spies...)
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
