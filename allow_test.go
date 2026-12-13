// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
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
		Plain{}, Stamped{}, Sealer{}, Forgetful{}, Dept{}, DeptLink{}, Transfer{}, Journal{}, Deal{}, Filer{}, Purchase{}, Steered{}, Cellar{}, Deed{}, Jotting{},
		Memoir{}, Leaflet{}, Mint{}, Seal{}, Flyer{}, Turnstile{}, TurnLog{}, Sheet{}} {
		rowsOf[reflect.TypeOf(s)] = "[" + allowRow + "]"
	}
	spyOf[reflect.TypeOf(Journal{})] = journalSpy   // actions_test
	spyOf[reflect.TypeOf(Deal{})] = dealSpy         // kind_test
	spyOf[reflect.TypeOf(Purchase{})] = purchaseSpy // moves_test, moves_surface_test (rows switched by activate)
	spyOf[reflect.TypeOf(Steered{})] = steeredSpy   // moves_test
	spyOf[reflect.TypeOf(Cellar{})] = cellarSpy     // secret_test
	spyOf[reflect.TypeOf(Verdict{})] = verdictSpy   // allowed_test
	for _, t := range []table{                      // the ported rules, each with the file of its test
		{Job{}, ownRows("owner")},    // hook_test
		{Parcel{}, ownRows("owner")}, // moves_surface_test
		{Coffer{}, ownRows("owner")}, // hook_scope_test
		{Note2{}, noDeleteRows},      // policy_test
		{Owned{}, `[{"key":"not-a-patch","when":{"field":"$request.action","ne":"patch"},"then":{"effect":"allow"}},` + // moves_test
			`{"key":"own-patch","when":{"field":"created_by","eq":{"ref":"$actor.id"}},"then":{"effect":"allow"}}]`},
		{Ward{}, `[{"key":"bot-reads-only","when":{"all":[{"field":"$actor.id","ne":null},{"field":"$actor.id","eq":"bot"},` + // handler_test
			`{"field":"$request.action","in":["create","update","patch","delete","restore"]}]},"then":{"effect":"deny"}},` + allowRow + `]`},
		{Verdict{}, verdictRows}, // allowed_test
		{Portal{}, portalRows},   // allowed_test
		{Article{}, articleRows}, // anonymous_test, the visitor's read a row marked anonymous (S25, 18.49)
		{Sealed{}, sealedRows},
		{Poster{}, posterRows}, // anonymous_test (S25 ruling 2)
		{Leaflet{}, leafletRows},
		{Chest{}, chestRows},
		{Rack{}, visitorReadsOnly("list")},
		{Plate{}, visitorReadsOnly("get")},
		{Page{}, pageRows}, // policy_test
		{Remark{}, ownRows("author")},
		{Ledger2{}, `[{"key":"new-out-of-tree","when":{"all":[{"field":"$new.status","ne":null},{"field":"$new.status","eq":"approved"}]},"then":{"effect":"deny"}},` + // part_test
			allowRow + `]`}} {
		rowsOf[reflect.TypeOf(t.of)] = t.rows
	}
}

// seededDDL is the DDL of schemas with their allow-all tables (and so the owner table they need), for a database a seeded app
// then serves.
func seededDDL(t *testing.T, schemas []Interface) string {
	t.Helper()
	var o, e syncBuffer
	if code := run(context.Background(), []string{"ddl"}, envOf(), nil, &o, &e, schemas, allowAllSeed(schemas)...); code != 0 {
		t.Fatalf("ddl: %d %s", code, e.String())
	}
	return o.String()
}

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
		tables = append(tables, map[string]any{"name": "allow-" + r.Name, "resource": r.Name, "table": tableOf(t.rows)})
	}
	b, _ := json.Marshal(tables)
	return []Option{WithSeed(b)} // no owner: the decision resources stay closed, as in an app with no table
}

// tableOf is the permission table of rows: the first allow or deny by priority (deny first), deny by default.
func tableOf(rows string) map[string]any {
	return map[string]any{"hit": "PRIORITY", "outputs": []any{map[string]any{"name": "effect", "values": []string{"deny", "allow"}}},
		"default": map[string]any{"effect": "deny"}, "rows": json.RawMessage(rows)}
}

// tableOwner owns the tables of a test that changes its rows while it runs (owned is the option that says so); ownerBearer is its token
// for the verifier of scopes_test (an "n-" actor, whose scopes are not checked).
const tableOwner = "n-owner"

var ownerBearer = base64.RawURLEncoding.EncodeToString([]byte(tableOwner + "|"))

// owned is the option that says an app of a test has tableOwner as its owner. It sets nothing: owners come from Z0_OWNER alone, and a
// parallel test cannot t.Setenv, so ownedEnv reads the option and gives the app an environment that names the owner.
var owned Option = func(*config) {}

// processEnv is the environment of the process, with Z0_OWNER=tableOwner when opts holds owned.
func processEnv(opts []Option) func(string) string { return ownedEnv(os.Getenv, opts) }

// ownedEnv is getenv, with Z0_OWNER=tableOwner when opts holds owned.
func ownedEnv(getenv func(string) string, opts []Option) func(string) string {
	for _, o := range opts {
		if reflect.ValueOf(o).Pointer() == reflect.ValueOf(owned).Pointer() {
			return func(k string) string {
				if k == "Z0_OWNER" {
					return tableOwner
				}
				return getenv(k)
			}
		}
	}
	return getenv
}

// activate puts rows in force as a new version of the table of of, through the API of h, as the tables' owner does: how an app changes
// its rules while it runs (S24, lead 2026-12-06). bearer is the owner's token on an app with WithAuth; with none, the owner is the actor
// of the request's context.
func activate(t *testing.T, h http.Handler, bearer string, of Interface, rows string) {
	t.Helper()
	activateTable(t, h, bearer, of, tableOf(rows))
}

// activateTable is activate for a whole table (with its inputs): doc is the table as tableOf makes it, with the members a test adds.
func activateTable(t *testing.T, h http.Handler, bearer string, of Interface, doc map[string]any) {
	t.Helper()
	call := func(method, path, body, match string) map[string]any {
		t.Helper()
		ctx := model.WithActor(t.Context(), model.Actor{ID: tableOwner, Kind: KindPerson})
		req := httptest.NewRequestWithContext(ctx, method, path, strings.NewReader(body))
		req.Host = "localhost"
		req.Header.Set("Content-Type", "application/json")
		if bearer != "" {
			req.Header.Set("Authorization", "Bearer "+bearer)
		}
		if match != "" {
			req.Header.Set("If-Match", match)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code/100 != 2 {
			t.Fatalf("activate: %s %s: %d %s", method, path, w.Code, w.Body)
		}
		var out map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return out
	}
	r, _, err := resourceOf(of)
	if err != nil {
		t.Fatal(err)
	}
	ds, _ := call("GET", "/decisions?resource="+r.Name, "", "")["items"].([]any)
	if len(ds) != 1 {
		t.Fatalf("the decision of %s: %v", r.Name, ds)
	}
	d, _ := ds[0].(map[string]any)["id"].(string)
	table, _ := json.Marshal(doc)
	v, _ := call("POST", "/decision_versions", `{"decision_id":"`+d+`","table":`+string(table)+`}`, "")["id"].(string)
	rev, _ := call("GET", "/decisions/"+d, "", "")["version"].(float64) // RT98: the pointer of the decision moves by its activate, with the revision it was read at
	call("POST", "/decisions/"+d+"/activate", `{"active_version_id":"`+v+`"}`, `"`+strconv.Itoa(int(rev))+`"`)
}

// denyAction refuses the action (an operation or a move) and allows the rest.
func denyAction(action string) string {
	return `[` + denyRow(action) + `,` + allowRow + `]`
}

// denyRow is the row that refuses the action.
func denyRow(action string) string {
	return `{"key":"deny-` + action + `","when":{"field":"$request.action","eq":"` + action + `"},"then":{"effect":"deny"}}`
}
