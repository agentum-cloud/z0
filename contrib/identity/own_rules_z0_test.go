// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0"
)

// The rows of these tests. ownRows are what an app seeds so that a user reads their own record, reads and lists their own keys, renames or
// deletes one of them with the scope identity:keys, and a person's access token makes a key directly.
const (
	allowAllRow  = `{"key":"all","when":{"field":"$request.action","ne":null},"then":{"effect":"allow"}}`
	ownUserRow   = `{"key":"own-user","when":{"all":[{"field":"$request.action","eq":"get"},{"field":"id","eq":{"ref":"$actor.id"}}]},"then":{"effect":"allow"}}`
	ownKeyReads  = `{"key":"own-reads","when":{"all":[{"field":"$request.action","in":["get","list"]},{"field":"actor","eq":{"ref":"$actor.id"}}]},"then":{"effect":"allow"}}`
	ownKeyWrites = `{"key":"own-writes","when":{"all":[{"field":"$request.action","in":["update","patch","delete"]},{"field":"$request.scopes","has":"identity:keys"},` +
		`{"field":"actor","eq":{"ref":"$actor.id"}}]},"then":{"effect":"allow"}}`
	personMints = `{"key":"person-mints","when":{"all":[{"field":"$request.action","eq":"create"},{"field":"$request.kind","eq":"person"},` +
		`{"field":"$actor.direct","eq":true},{"field":"$request.token","eq":"access"}]},"then":{"effect":"allow"}}`
)

// noteRows are the rows of Note: notes:read reads, notes:write writes; a note named approve-* only a person makes (the app's own "only a
// person approves"), and one named open-* anyone makes (the scopes are then z0's own check, Principal.CheckScopes, alone).
var noteRows = []string{
	`{"key":"approve-person-only","when":{"all":[{"field":"name","in":["approve-login","approve-login2","approve-agent","approve-svc","approve-old","approve-again"]},` +
		`{"field":"$request.kind","ne":"person"}]},"then":{"effect":"deny"}}`,
	`{"key":"open","when":{"field":"name","in":["open-login","open-a","open-b","open-c","open-d"]},"then":{"effect":"allow"}}`,
	`{"key":"notes-read","when":{"all":[{"field":"$request.action","in":["get","list"]},{"field":"$request.scopes","has":"notes:read"}]},"then":{"effect":"allow"}}`,
	`{"key":"notes-write","when":{"all":[{"field":"$request.action","not_in":["get","list"]},{"field":"$request.scopes","has":"notes:write"}]},"then":{"effect":"allow"}}`,
}

// rowsTable is a permission table: the first allow or deny by priority (deny first), deny by default.
func rowsTable(inputs string, rows ...string) string {
	return `{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]}],"default":{"effect":"deny"},"inputs":[` + inputs +
		`],"rows":[` + strings.Join(rows, ",") + `]}`
}

// tableOf is the seed entry of the table of res.
func tableOf(res, inputs string, rows ...string) string {
	return `{"name":"` + res + `","resource":"` + res + `","table":` + rowsTable(inputs, rows...) + `}`
}

// seedOf seeds tables; the scopes the rows test are declared.
func seedOf(tables ...string) []z0.Option {
	return []z0.Option{z0.WithDecisionTables(nil, "notes:read", "notes:write", "identity:keys"), z0.WithSeed([]byte("[" + strings.Join(tables, ",") + "]"))}
}

// userTable, keyTable and noteTable are the tables of ownRows.
var (
	userTable = tableOf("user", "", ownUserRow)
	keyTable  = tableOf("api_key", "", ownKeyReads, ownKeyWrites, personMints)
	noteTable = tableOf("note", "", noteRows...)
)

// ownSeed seeds the tables of the module's user and api_key, and extra.
func ownSeed(extra ...string) []z0.Option {
	return seedOf(append([]string{userTable, keyTable}, extra...)...)
}

// setTable puts a new version of the table of res in force, as an activation does: the rows a test changes while it runs.
func setTable(t *testing.T, pool *pgxpool.Pool, res, table string) {
	t.Helper()
	if _, err := pool.Exec(context.Background(), `
		WITH d AS (SELECT id FROM decisions WHERE resource = $1 AND deleted_at IS NULL),
		old AS (UPDATE decision_versions SET status = 'retired' WHERE decision_id = (SELECT id FROM d) AND status = 'active'),
		v AS (INSERT INTO decision_versions (id, version, created_at, updated_at, "table", status, decision_id)
			SELECT gen_random_uuid(), 1, now(), now(), $2::jsonb, 'active', id FROM d RETURNING id, decision_id)
		UPDATE decisions SET active_version_id = v.id::text, version = decisions.version + 1, updated_at = now() FROM v WHERE decisions.id = v.decision_id`,
		res, table); err != nil {
		t.Fatal(err)
	}
}

// flag and value are switches of a test's rows: a Store puts the rows they choose in force (sync, once the app runs; before, the seed reads them).
type (
	flag struct {
		atomic.Bool
		sync func()
	}
	value struct {
		atomic.Value
		sync func()
	}
)

func (f *flag) Store(v bool) {
	f.Bool.Store(v)
	if f.sync != nil {
		f.sync()
	}
}

func (f *value) Store(v any) {
	f.Value.Store(v)
	if f.sync != nil {
		f.sync()
	}
}

// breakTable points the table of res at a version that is not there: its rows cannot be read.
func breakTable(t *testing.T, pool *pgxpool.Pool, res string) {
	t.Helper()
	if _, err := pool.Exec(context.Background(), `UPDATE decisions SET active_version_id = gen_random_uuid()::text WHERE resource = $1`, res); err != nil {
		t.Fatal(err)
	}
}
