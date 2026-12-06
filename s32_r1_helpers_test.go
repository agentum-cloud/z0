// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"reflect"
)

// The rows of the test resources of the files allow_test to mask_query_test whose Go rule went with S32 (15.7): rowsOf and spyOf are
// those of allow_test.go, filled here once every file has declared its constants.

// actorRows let an actor do anything and nobody without one.
const actorRows = portalRows

// memoScopes are the scopes of a token that reads and writes a Memo.
var memoScopes = []string{"memos:read", "memos:create"}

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
	if _, ok := PrincipalFrom(ctx); ok && req.Internal && req.New["title"] == "s" { // the one write of that test whose context carries a token
		wicketSawPrincipal.Store(true)
	}
}

func init() {
	for _, c := range []struct {
		of   Interface
		rows string
	}{
		{Memo{}, memoRows},               // auth_test
		{Dryling{}, noDeleteRows},        // batch_dry_run_test
		{GrantOrder{}, grantRows},        // condition_bind_test
		{AskedTwice{}, askedRows},        // auth_challenge_test, auth_scope_test
		{Ledger{}, actorRows},            // auth_scope_test
		{Brochure{}, brochureRows},       // files_test
		{Vestibule{}, vestibuleRows},     // hook_as_rule_test
		{Bond{}, bondRows},               // internal_handlers_test
		{Keeper{}, "[" + allowRow + "]"}, // internal_handlers_test
		{Cashbook{}, internalRows},       // internal_test: only the engine's own bookkeeping
		{Conduit{}, internalRows},        // internal_test
		{Wicket{}, "[" + allowRow + "]"}, // internal_test
		{Lockbox{}, "[]"},                // internal_test: a table with no row, closed
	} {
		rowsOf[reflect.TypeOf(c.of)] = c.rows
	}
	spyOf[reflect.TypeOf(Bond{})] = askSpy("bond")
	spyOf[reflect.TypeOf(Cashbook{})] = askSpy("cashbook")
	spyOf[reflect.TypeOf(Conduit{})] = askSpy("conduit")
	spyOf[reflect.TypeOf(Wicket{})] = wicketSpy
}
