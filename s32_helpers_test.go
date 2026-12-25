// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"encoding/json"
	"reflect"
)

// The tables of the test resources whose Go rule went with S32 (15.7): each resource of the files below has the rows of its rule in
// rowsOf (allow_test.go), and the spy of the rule that recorded what it was asked, in spyOf. They are filled here once every file has
// declared its constants.

// actorRows let an actor do anything and nobody without one.
const actorRows = portalRows

// memoScopes are the scopes of a token that reads and writes a Memo.
var memoScopes = []string{"memos:read", "memos:list", "memos:create"}

// memoRows: read to see (memos:read), write to change (memos:create), and nobody without an actor.
const memoRows = `[{"key":"no-read","when":{"all":[{"field":"$request.action","in":["get","list"]},{"field":"$request.scopes","lacks":"memos:read"}]},"then":{"effect":"deny"}},` +
	`{"key":"no-write","when":{"all":[{"field":"$request.action","in":["create","update","patch","delete","restore"]},{"field":"$request.scopes","lacks":"memos:create"}]},"then":{"effect":"deny"}},` +
	`{"key":"an-actor","when":{"field":"$actor.id","ne":null},"then":{"effect":"allow"}}]`

// askedRows deny the plain edit of the note "deny" and allow the rest.
const askedRows = `[{"key":"deny-edit","when":{"all":[{"field":"$request.action","in":["patch","update"]},{"field":"$new.note","eq":"deny"}]},"then":{"effect":"deny"}},` + allowRow + `]`

// askSpy notes each question put to the table of resource, as its Go rule did (internal_test).
func askSpy(resource string) func(context.Context, Request) {
	return func(_ context.Context, req Request) { noteAsk(resource, req) }
}

// wicketSpy notes the questions of Wicket, and whether one met a token of a request in its context.
func wicketSpy(ctx context.Context, req Request) {
	noteAsk("wicket", req)
	if _, ok := PrincipalFrom(ctx); ok && req.Handler != "" && req.New["title"] == "s" { // the one write of that test whose context carries a token
		wicketSawPrincipal.Store(true)
	}
}

// inputsTable is the table of one resource that reads other records: its rows, and the named inputs they read, a JSON array of
// {"name", "value"} (docs/policy-reference.md "Inputs and aggregates"). The rows of rowsOf have none.
type inputsTable struct {
	of           Interface
	inputs, rows string
}

// seedInputsTables seeds the tables ts, and no other: seedTables for tables with inputs.
func seedInputsTables(ts ...inputsTable) []Option {
	var tables []map[string]any
	for _, t := range ts {
		r, _, err := resourceOf(t.of)
		if err != nil {
			return nil
		}
		tb := tableOf(t.rows)
		tb["inputs"] = json.RawMessage(t.inputs)
		tables = append(tables, map[string]any{"name": "allow-" + r.Name, "resource": r.Name, "table": tb})
	}
	b, _ := json.Marshal(tables)
	return []Option{WithSeed(b)} // no owner: the decision resources stay closed, as in seedTables
}

func init() {
	for _, c := range []table{
		{Memo{}, memoRows},               // auth_test
		{Dryling{}, noDeleteRows},        // batch_dry_run_test
		{GrantOrder{}, grantRows},        // condition_bind_test
		{AskedTwice{}, askedRows},        // auth_challenge_test, auth_scope_test
		{Ledger{}, actorRows},            // auth_scope_test
		{Brochure{}, brochureRows},       // files_test
		{Vestibule{}, vestibuleRows},     // hook_as_rule_test
		{Foyer{}, vestibuleRows},         // hook_as_rule_test
		{Bond{}, bondRows},               // internal_handlers_test
		{Keeper{}, "[" + allowRow + "]"}, // internal_handlers_test
		{Cashbook{}, internalRows},       // internal_test: only the engine's own bookkeeping
		{Conduit{}, internalRows},        // internal_test
		{Wicket{}, "[" + allowRow + "]"}, // internal_test
		{Lockbox{}, "[]"},                // internal_test: a table with no row, closed
		{Ticket{}, ticketRows()},         // policy_range
		{Folio{}, folioRows},             // part (the writers: Request.Writers)
		{Slipnote{}, slipnoteRows},       // unless
		{ProbeClosed{}, probeClosed},     // startprobe
		{ProbeGet{}, probeRowOnAction("get")},
		{ProbeFile{}, probeRowOnAction("create")},
		{ProbeNarrow{}, probeNarrow},
		{ProbeRecord{}, probeRecord},
		{ProbeSaw{}, probeRefuse},
	} {
		rowsOf[reflect.TypeOf(c.of)] = c.rows
	}
	for _, s := range []Interface{Docket{}, FolioLine{}, Variant{}, Alpha{}, HidOvr{}, ProbeOpen{}} { // operations_node, part, rules, setting_resource, startprobe
		rowsOf[reflect.TypeOf(s)] = "[" + allowRow + "]"
	}
	spyOf[reflect.TypeOf(Bond{})] = askSpy("bond")
	spyOf[reflect.TypeOf(Cashbook{})] = askSpy("cashbook")
	spyOf[reflect.TypeOf(Conduit{})] = askSpy("conduit")
	spyOf[reflect.TypeOf(Wicket{})] = wicketSpy
	spyOf[reflect.TypeOf(Folio{})] = folioSpy
	spyOf[reflect.TypeOf(ProbeSaw{})] = func(_ context.Context, req Request) { // a request with no user that is not a visitor reached the table
		if req.Actor == "" && !req.Anonymous {
			probeSaw.Store(true)
		}
	}
}
