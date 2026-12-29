// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/platform"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	fl "github.com/agentum-cloud/z0/internal/flow"
	"github.com/agentum-cloud/z0/internal/migrate"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/postgres"
	"github.com/agentum-cloud/z0/internal/testdb"
	"github.com/agentum-cloud/z0/pgtest"
)

// ---- private ----

// Larder is the parent of the Private fixture: a LarderKey is its Private child, a LarderNote its routed child, both by a Cascade edge.
type Larder struct{ Schema }

func (Larder) Fields() []Field { return []Field{String("name").MaxLen(40).Optional()} }

// LarderKey is Private: no operation, route or scope; its module writes it with its own SQL, and its parent's cascade deletes it.
type LarderKey struct{ Schema }

func (LarderKey) Private() platform.Private { return true }
func (LarderKey) Fields() []Field           { return []Field{String("label").MaxLen(40).Optional()} }
func (LarderKey) Edges() []Edge             { return []Edge{To("larder", Larder{}).Cascade()} }

// LarderNote is a routed child of a Larder, deleted per row by its cascade. Its Hook makes, on a create whose text says so, a write through its
// Writer: "create" (a key of the same larder), "quiet" (the same, its refusal dropped), "delete:<id>" (that key), "restore:<id>" (that seal).
type LarderNote struct{ Schema }

func (LarderNote) Fields() []Field { return []Field{String("text").MaxLen(80).Optional()} }
func (LarderNote) Edges() []Edge   { return []Edge{To("larder", Larder{}).Cascade()} }
func (LarderNote) Hook() Hook {
	return func(ctx context.Context, req Request, rec map[string]any) error {
		if req.Op != OpCreate {
			return nil
		}
		w := WriterFrom(ctx)
		verb, id, _ := strings.Cut(rec["text"].(string), ":")
		switch verb {
		case "create":
			_, err := w.Create("larder_key", map[string]any{"larder_id": rec["larder_id"]})
			return err
		case "quiet": // the refusal is dropped: the write must still fail
			_, _ = w.Create("larder_key", map[string]any{"larder_id": rec["larder_id"]})
			return nil
		case "delete":
			return w.Delete("larder_key", id)
		case "restore":
			return w.Restore("larder_seal", id)
		}
		return nil
	}
}

// LarderSeal is a routed resource that carries the no-restore mark.
type LarderSeal struct{ Schema }

func (LarderSeal) NoRestore() bool { return true }
func (LarderSeal) Fields() []Field { return []Field{String("label").MaxLen(40).Optional()} }

var larderSchemas = []Interface{Larder{}, LarderKey{}, LarderNote{}, LarderSeal{}}

// larderKeyRows: n-bob's delete of a key is refused, every other request allowed. The rows read the principal alone.
const larderKeyRows = `[{"key":"not-bob","when":{"all":[{"field":"$request.action","eq":"delete"},{"field":"$actor.id","eq":"n-bob"}]},"then":{"effect":"deny"}},` + allowRow + `]`

// The tokens of these tests (apVerify): n-ids, whose scopes z0 does not check.
const (
	larderAnn = "n-ann.person"
	larderBob = "n-bob.person"
)

// larderFix is an app of larderSchemas whose tables allow every request but n-bob's delete of a key, with a handler for every resource, and
// the pool of its database.
type larderFix struct {
	*apFix
	pool *pgxpool.Pool
}

// larderApp makes the fixture; counted adds a trigger that counts the UPDATE statements on larder_keys, in a database of the test's own.
func larderApp(t *testing.T, counted bool) *larderFix {
	t.Helper()
	opts := append([]Option{WithAuth(authRes, apVerify, "https://idp.example.com"), withHandler(th("larder_sink", func(context.Context, http.Handler, Event) error { return nil }))},
		seedTables(table{Larder{}, allowAll()}, table{LarderKey{}, larderKeyRows}, table{LarderNote{}, allowAll()}, table{LarderSeal{}, allowAll()},
			table{approvalRequest{}, allowAll()}, table{approval{}, allowAll()})...)
	if counted {
		pgtest.Own(t)
	}
	u := pgDB(t, larderSchemas, opts...)
	if counted {
		exec(t, u, `CREATE TABLE larder_statements (n int)`,
			`CREATE FUNCTION larder_count() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN INSERT INTO larder_statements VALUES (1); RETURN NULL; END $$`,
			`CREATE TRIGGER larder_keys_statements AFTER UPDATE ON larder_keys FOR EACH STATEMENT EXECUTE FUNCTION larder_count()`)
	}
	pool, err := pgxpool.New(context.Background(), u)
	if err != nil {
		t.Fatal(err)
	}
	after(t, pool.Close)
	a, err := newEnv(os.Getenv, larderSchemas, append([]Option{withTuning(tuneOf(t)), WithPool(pool)}, opts...)...)
	if err != nil {
		t.Fatal(err)
	}
	after(t, a.Close)
	return &larderFix{&apFix{t, a}, pool}
}

// larderPut is the module's raw insert of n keys of larder h: it reads, in its own statement, that h is live.
const larderPut = `INSERT INTO larder_keys (id, version, created_at, updated_at, larder_id, label)
SELECT gen_random_uuid(), 1, now(), now(), $1, 'k' || g FROM generate_series(1, $2::int) g
WHERE EXISTS (SELECT 1 FROM larders WHERE id = $1 AND deleted_at IS NULL)`

// put runs larderPut in a SERIALIZABLE transaction of its own, retried on 40001, and answers the rows it made.
func (f *larderFix) put(h string, n int) int64 {
	f.t.Helper()
	for range 20 {
		var made int64
		err := pgx.BeginTxFunc(f.t.Context(), f.pool, pgx.TxOptions{IsoLevel: pgx.Serializable}, func(tx pgx.Tx) error {
			tag, err := tx.Exec(f.t.Context(), larderPut, h, n)
			made = tag.RowsAffected()
			return err
		})
		if !serializationFailure(err) {
			if err != nil {
				f.t.Fatal(err)
			}
			return made
		}
	}
	f.t.Fatal("the insert lost 20 times")
	return 0
}

func serializationFailure(err error) bool {
	var pe *pgconn.PgError
	return errors.As(err, &pe) && pe.Code == "40001"
}

// count is the one number q answers.
func (f *larderFix) count(q string, args ...any) int {
	f.t.Helper()
	var n int
	if err := f.pool.QueryRow(f.t.Context(), q, args...).Scan(&n); err != nil {
		f.t.Fatal(err)
	}
	return n
}

// live is the number of live keys of larder h.
func (f *larderFix) live(h string) int {
	return f.count(`SELECT count(*) FROM larder_keys WHERE larder_id = $1 AND deleted_at IS NULL`, h)
}

// orphans is the number of live keys whose larder is deleted.
func (f *larderFix) orphans() int {
	return f.count(`SELECT count(*) FROM larder_keys k JOIN larders h ON h.id = k.larder_id WHERE k.deleted_at IS NULL AND h.deleted_at IS NOT NULL`)
}

func (f *larderFix) statements() int { return f.count(`SELECT count(*) FROM larder_statements`) }

// remove deletes larder h as tok, at version 1, and answers the status and the body.
func (f *larderFix) remove(tok, h string) (int, string) {
	return f.do(tok, "DELETE", "/larders/"+h, "", "If-Match", `"1"`)
}

// A Private resource is in the vocabulary (its table is accepted and judges) and has no operation, no scope, no route, no OpenAPI path and
// no link of a document (so no /mcp reach): every path of it answers 404.
// Law: Scopes.one_op_one_scope
// Law: Tables.unknown_name_denies
func TestAPrivateResourceHasNoOperationRouteOrScope(t *testing.T) {
	t.Parallel()
	ops, err := Operations(larderSchemas)
	if err != nil {
		t.Fatal(err)
	}
	if i := slices.IndexFunc(ops, func(o Operation) bool { return o.Resource == "larder_key" }); i >= 0 {
		t.Errorf("an operation of a Private resource: %+v", ops[i])
	}
	scopes, err := Scopes(larderSchemas)
	if err != nil {
		t.Fatal(err)
	}
	if i := slices.IndexFunc(scopes, func(s string) bool { return strings.HasPrefix(s, "larder_keys:") }); i >= 0 {
		t.Errorf("a scope of a Private resource: %s", scopes[i])
	}
	f := larderApp(t, false)
	h := f.make(larderAnn, "/larders", `{"name":"h"}`)
	if f.put(h, 1) != 1 {
		t.Fatal("the module's insert made no key")
	}
	var key string
	if err := f.pool.QueryRow(t.Context(), `SELECT id::text FROM larder_keys LIMIT 1`).Scan(&key); err != nil {
		t.Fatal(err)
	}
	for _, c := range [][2]string{{"GET", "/larder_keys"}, {"POST", "/larder_keys"}, {"GET", "/larder_keys/" + key}, {"PUT", "/larder_keys/" + key},
		{"PATCH", "/larder_keys/" + key}, {"DELETE", "/larder_keys/" + key}, {"POST", "/larder_keys/" + key + "/restore"}} {
		if code, b := f.do(larderAnn, c[0], c[1], `{}`, "If-Match", `"1"`); code != 404 {
			t.Errorf("%s %s: %d %s", c[0], c[1], code, b)
		}
	}
	for _, path := range []string{"/openapi.json", "/", "/larders/" + h} {
		if code, b := f.do(larderAnn, "GET", path, "", "Accept", "application/vnd.z0+json"); code != 200 || strings.Contains(b, "larder_key") {
			t.Errorf("GET %s names the Private resource: %d %s", path, code, b)
		}
	}
	if f.live(h) != 1 {
		t.Error("a request changed the key")
	}
}

// Every engine entry refuses the name of a Private resource under tables that allow everyone: a z0.Do write or read, Allowed, the Writer of
// a Hook, /batch, an approval request, ?expand=, and an input of a table. None of them reads or writes a row of it.
// Law: SetWrite.privateKid_of_fieldBlind
func TestEveryEntryRefusesAPrivateName(t *testing.T) {
	t.Parallel()
	f := larderApp(t, false)
	h := f.make(larderAnn, "/larders", `{"name":"h"}`)
	f.put(h, 1)
	var key string
	if err := f.pool.QueryRow(t.Context(), `SELECT id::text FROM larder_keys LIMIT 1`).Scan(&key); err != nil {
		t.Fatal(err)
	}
	ann := Principal{Actor: "n-ann", Kind: KindPerson}
	for name, fn := range map[string]func(tx Tx) error{
		"create":       func(tx Tx) error { _, err := tx.Create("larder_key", map[string]any{"larder_id": h}); return err },
		"update":       func(tx Tx) error { _, err := tx.Update("larder_key", key, map[string]any{"larder_id": h}); return err },
		"patch":        func(tx Tx) error { _, err := tx.Patch("larder_key", key, map[string]any{"label": "x"}); return err },
		"delete":       func(tx Tx) error { _, err := tx.Delete("larder_key", key); return err },
		"restore":      func(tx Tx) error { _, err := tx.Restore("larder_key", key); return err },
		"action":       func(tx Tx) error { _, err := tx.Action("larder_key", key, "lock", nil); return err },
		"delete where": func(tx Tx) error { _, err := tx.DeleteWhere("larder_key", Eq("larder_id", h)); return err },
		"patch where": func(tx Tx) error {
			_, err := tx.PatchWhere("larder_key", map[string]any{"label": "x"}, Eq("larder_id", h))
			return err
		},
		"get":  func(tx Tx) error { _, _, err := tx.Get("larder_key", key); return err },
		"list": func(tx Tx) error { _, err := tx.List("larder_key", 10); return err },
		"allowed": func(tx Tx) error {
			return Allowed(tx.Context(), Request{Resource: "larder_key", Op: OpDelete, Old: map[string]any{"id": key}}, ann)
		},
	} {
		if err := Do(f.a.Context(t.Context()), As(ann), fn); err == nil {
			t.Errorf("Do %s of a Private resource: no error", name)
		}
	}
	for name, text := range map[string]string{"create": "create", "create, its refusal dropped": "quiet", "delete": "delete:" + key} {
		if code, b := f.do(larderAnn, "POST", "/larder_notes", `{"larder_id":"`+h+`","text":"`+text+`"}`); code != 422 {
			t.Errorf("a Hook's Writer %s of a Private resource: %d %s", name, code, b)
		}
	}
	for _, item := range []string{`{"resource":"larder_keys","op":"create","body":{}}`, `{"resource":"larder_keys","op":"delete","id":"` + key + `","if_match":1}`} {
		if code, b := f.do(larderAnn, "POST", "/batch", `{"operations":[`+item+`]}`); code < 400 {
			t.Errorf("/batch %s: %d %s", item, code, b)
		}
	}
	if code, b := f.do(larderAnn, "POST", "/approval_requests", `{"operation":"delete_larder_key","record_id":"`+key+`","input":{},"expires_at":"`+inAnHour()+`"}`); code != 422 || !strings.Contains(b, "unknown_operation") {
		t.Errorf("an approval of a Private resource: %d %s", code, b)
	}
	if code, b := f.do(larderAnn, "GET", "/larders/"+h+"?expand=larder_keys", "", "Accept", "application/vnd.z0+json"); code != 400 {
		t.Errorf("an expand of a Private resource: %d %s", code, b)
	}
	if f.live(h) != 1 || f.count(`SELECT count(*) FROM larder_keys`) != 1 {
		t.Error("an entry wrote a key")
	}
	input := `{"hit":"PRIORITY","inputs":[{"name":"n","value":{"count":{"resource":"larder_key"}}}],"outputs":[{"name":"effect","values":["deny","allow"]}],"default":{"effect":"deny"},"rows":[` + allowRow + `]}`
	if _, err := pgNew(t, larderSchemas, larderSeed("larder", input)); err == nil || !strings.Contains(err.Error(), "Private") {
		t.Errorf("a table that reads a Private resource: %v", err)
	}
}

// larderSeed is the seed of one table of resource, the others' allowing all.
func larderSeed(resource, tbl string) Option {
	var tables []map[string]any
	for _, s := range larderSchemas {
		r, _, _ := resourceOf(s)
		var t any = tableOf("[" + allowRow + "]")
		if r.Name == resource {
			t = json.RawMessage(tbl)
		}
		tables = append(tables, map[string]any{"name": "allow-" + r.Name, "resource": r.Name, "table": t})
	}
	b, _ := json.Marshal(tables)
	return FixtureTables(b)
}

// The table of a Private resource reads the principal and the request alone: a get or a list row, a row that reads a field of the record
// ($record, $old, $new, a bare name), an input, a field a row gives and $request.writers are refused when the table is written; a delete row
// on the actor, the kind or the action is accepted.
// Law: SetWrite.privateKid_of_fieldBlind
// Law: SetWrite.field_rule_once_breaks
func TestAPrivateTableReadsThePrincipalAlone(t *testing.T) {
	t.Parallel()
	table := func(inputs, rows string) string {
		return `{"hit":"PRIORITY",` + inputs + `"outputs":[{"name":"effect","values":["deny","allow"]}],"default":{"effect":"deny"},"rows":[` + rows + `]}`
	}
	row := func(when string) string { return `{"key":"r","when":` + when + `,"then":{"effect":"allow"}}` }
	for name, c := range map[string]struct {
		tbl  string
		want string // "" when accepted
	}{
		"a get row":          {table("", row(`{"field":"$request.action","eq":"get"}`)), "get"},
		"a list row":         {table("", row(`{"field":"$request.action","in":["list","delete"]}`)), "list"},
		"a field":            {table("", row(`{"field":"label","eq":"x"}`)), "Private"},
		"a field of $record": {table("", row(`{"field":"$record.label","eq":"x"}`)), "Private"},
		"a field of $old":    {table("", row(`{"field":"$actor.id","eq":{"ref":"$old.created_by"}}`)), "Private"},
		"the writers":        {table("", row(`{"field":"$request.writers","has":"x"}`)), "Private"},
		"an input":           {table(`"inputs":[{"name":"n","value":{"count":{"resource":"larder"}}}],`, row(`{"field":"$input.n","gt":0}`)), "Private"},
		"a field given": {`{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]},{"name":"fields","type":"list"}],"default":{"effect":"deny"},"rows":[` +
			`{"key":"r","when":{"field":"$actor.id","ne":null},"then":{"effect":"allow","fields":["label"]}}]}`, "Private"},
		"the principal": {table("", row(`{"all":[{"field":"$request.action","eq":"delete"},{"field":"$actor.id","eq":"n-ann"},{"field":"$request.kind","eq":"person"}]}`)), ""},
	} {
		_, err := pgNew(t, larderSchemas, larderSeed("larder_key", c.tbl))
		if c.want == "" && err != nil || c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)) {
			t.Errorf("%s: %v, want %q", name, err, c.want)
		}
	}
}

// The cascade of a parent into its Private children is ONE judgement and ONE statement: 0, 1 and 5,000 children (five times the cap of a
// per-row cascade) are deleted by one UPDATE each, none when there is none; a row that refuses the child's delete makes the parent's 409
// referenced with nothing written; a parent with no live child is deleted under that refusing row, which is never asked.
// Law: SetWrite.const_set_once
// Law: SetWrite.judge_empty_breaks
func TestAPrivateCascadeIsOneJudgementAndOneStatement(t *testing.T) {
	t.Parallel()
	f := larderApp(t, true)
	for _, n := range []int{0, 1, 5000} {
		h := f.make(larderAnn, "/larders", `{"name":"h"}`)
		if got := f.put(h, n); got != int64(n) {
			t.Fatalf("%d keys made, want %d", got, n)
		}
		before := f.statements()
		if code, b := f.remove(larderAnn, h); code != 200 && code != 204 {
			t.Fatalf("delete of a larder of %d keys: %d %s", n, code, b)
		}
		want := 1
		if n == 0 {
			want = 0
		}
		if got := f.statements() - before; got != want || f.live(h) != 0 {
			t.Errorf("%d keys: %d statements, %d live, want %d and 0", n, got, f.live(h), want)
		}
		if got := f.count(`SELECT count(*) FROM larder_keys WHERE larder_id = $1 AND (deleted_by IS DISTINCT FROM 'n-ann' OR version <> 2)`, h); got != 0 {
			t.Errorf("%d keys not stamped by the deleter", got)
		}
	}
	h := f.make(larderAnn, "/larders", `{"name":"h"}`)
	f.put(h, 3)
	if code, b := f.remove(larderBob, h); code != 409 || !strings.Contains(b, "referenced") {
		t.Errorf("a refused cascade: %d %s", code, b)
	}
	if f.live(h) != 3 || f.count(`SELECT count(*) FROM larders WHERE id = $1 AND deleted_at IS NULL AND version = 1`, h) != 1 {
		t.Error("a refused cascade wrote")
	}
	empty := f.make(larderAnn, "/larders", `{"name":"h"}`)
	if code, b := f.remove(larderBob, empty); code != 200 && code != 204 {
		t.Errorf("a larder with no key, under a row that refuses the delete of a key: %d %s", code, b)
	}
}

// Raw writes of a Private table and its cascade leave no outbox row and change no version of the parent: 100 module inserts and the
// cascade of the 100 children leave none for larder_key, though a handler covers every resource; the parent's version is 1 until its own
// delete, 2 after. A routed child of the same parent is deleted per row, with its own outbox row.
// Law: OutboxRows.rows_of_commit
// Law: Reference.cascade_is_chain
func TestAPrivateCascadeLeavesNoOutboxRowAndARoutedChildKeepsItsOwn(t *testing.T) {
	t.Parallel()
	f := larderApp(t, false)
	h := f.make(larderAnn, "/larders", `{"name":"h"}`)
	note := f.make(larderAnn, "/larder_notes", `{"larder_id":"`+h+`","text":"n"}`)
	for range 100 {
		f.put(h, 1)
	}
	if v := f.count(`SELECT version FROM larders WHERE id = $1`, h); v != 1 {
		t.Errorf("the module's inserts moved the parent to version %d", v)
	}
	if code, b := f.remove(larderAnn, h); code != 200 && code != 204 {
		t.Fatalf("delete: %d %s", code, b)
	}
	if v := f.count(`SELECT version FROM larders WHERE id = $1`, h); v != 2 {
		t.Errorf("the parent's version after its delete: %d, want 2", v)
	}
	if f.live(h) != 0 || f.count(`SELECT count(*) FROM larder_notes WHERE id = $1 AND deleted_at IS NOT NULL`, note) != 1 {
		t.Error("the cascade left a child live")
	}
	if n := f.count(`SELECT count(*) FROM z0_outbox WHERE resource = 'larder_key'`); n != 0 {
		t.Errorf("%d outbox rows of a Private resource", n)
	}
	if n := f.count(`SELECT count(*) FROM z0_outbox WHERE resource = 'larder_note' AND record_id = $1::uuid AND op = 'delete'`, note); n != 1 {
		t.Errorf("%d outbox rows of the routed child's delete, want 1", n)
	}
	if _, err := pgNew(t, larderSchemas, append(allowTables(larderSchemas...), withHandler(th("keys", func(context.Context, http.Handler, Event) error { return nil }, "larder_key")))...); err == nil || !strings.Contains(err.Error(), "Private") {
		t.Errorf("a handler for a Private resource: %v", err)
	}
}

// A raw insert of a Private row reads in its own statement that its parent is live, so under SERIALIZABLE it and the parent's cascade
// conflict: in either order, and interleaved either way, no live key names a deleted larder, and the insert after the delete makes none.
// Law: Reference.raw_put_preserves
// Law: Reference.unread_parent_put_breaks
func TestARawPrivateInsertAndTheParentsDeleteKeepNoOrphan(t *testing.T) {
	t.Parallel()
	f := larderApp(t, false)
	// the delete first, then the insert: the insert makes nothing
	h := f.make(larderAnn, "/larders", `{"name":"h"}`)
	if code, b := f.remove(larderAnn, h); code != 200 && code != 204 {
		t.Fatalf("delete: %d %s", code, b)
	}
	if n := f.put(h, 1); n != 0 {
		t.Errorf("an insert after the delete made %d keys", n)
	}
	// the insert first, then the delete: the cascade takes it
	h = f.make(larderAnn, "/larders", `{"name":"h"}`)
	f.put(h, 1)
	if code, b := f.remove(larderAnn, h); code != 200 && code != 204 || f.live(h) != 0 {
		t.Fatalf("delete after an insert: %d %s, %d live", code, b, f.live(h))
	}
	// interleaved: the insert's transaction reads the live parent (and writes, or not yet), the delete commits, then the insert commits
	for _, early := range []bool{true, false} {
		h = f.make(larderAnn, "/larders", `{"name":"h"}`)
		tx, err := f.pool.BeginTx(t.Context(), pgx.TxOptions{IsoLevel: pgx.Serializable})
		if err != nil {
			t.Fatal(err)
		}
		if early {
			_, err = tx.Exec(t.Context(), larderPut, h, 1)
		} else {
			_, err = tx.Exec(t.Context(), `SELECT 1 FROM larders WHERE id = $1`, h) // the snapshot, before the delete
		}
		if err != nil {
			t.Fatal(err)
		}
		if code, b := f.remove(larderAnn, h); code != 200 && code != 204 {
			t.Fatalf("delete: %d %s", code, b)
		}
		if !early {
			_, err = tx.Exec(t.Context(), larderPut, h, 1)
		}
		if err == nil {
			err = tx.Commit(t.Context())
		}
		_ = tx.Rollback(t.Context())
		if !serializationFailure(err) {
			t.Errorf("early %v: the insert that raced the delete ended with %v, want 40001", early, err)
		}
		if n := f.put(h, 1); n != 0 { // its retry reads the deleted parent
			t.Errorf("early %v: the retried insert made %d keys", early, n)
		}
	}
	if n := f.orphans(); n != 0 {
		t.Errorf("%d live keys name a deleted larder", n)
	}
}

// A NoRestore resource has no restore operation, route, scope or /batch restore, no Do or Hook restores it under a table that allows every
// request, and no approval cites its restore: a deleted record stays deleted.
// Law: Reference.deleted_stays_deleted
// Law: Scopes.one_op_one_scope
func TestANoRestoreRecordStaysDeleted(t *testing.T) {
	t.Parallel()
	ops, err := Operations(larderSchemas)
	if err != nil {
		t.Fatal(err)
	}
	if slices.ContainsFunc(ops, func(o Operation) bool { return o.Resource == "larder_seal" && o.Op == OpRestore }) ||
		!slices.ContainsFunc(ops, func(o Operation) bool { return o.Resource == "larder_seal" && o.Op == OpDelete }) {
		t.Errorf("the operations of a NoRestore resource: %+v", ops)
	}
	scopes, _ := Scopes(larderSchemas)
	if slices.Contains(scopes, "larder_seals:restore") || !slices.Contains(scopes, "larder_seals:delete") {
		t.Errorf("the scopes of a NoRestore resource: %v", scopes)
	}
	f := larderApp(t, false)
	seal := f.make(larderAnn, "/larder_seals", `{"label":"s"}`)
	if code, b := f.do(larderAnn, "DELETE", "/larder_seals/"+seal, "", "If-Match", `"1"`); code != 200 && code != 204 {
		t.Fatalf("delete: %d %s", code, b)
	}
	if code, b := f.do(larderAnn, "POST", "/larder_seals/"+seal+"/restore", "", "If-Match", `"2"`); code != 404 {
		t.Errorf("the restore route: %d %s", code, b)
	}
	if code, b := f.do(larderAnn, "POST", "/batch", `{"operations":[{"resource":"larder_seals","op":"restore","id":"`+seal+`","if_match":2}]}`); code < 400 {
		t.Errorf("/batch restore: %d %s", code, b)
	}
	if err := Do(f.a.Context(t.Context()), As(Principal{Actor: "n-ann", Kind: KindPerson}), func(tx Tx) error { _, err := tx.Restore("larder_seal", seal); return err }); err == nil || !strings.Contains(err.Error(), "NoRestore") {
		t.Errorf("Do restore: %v", err)
	}
	ann := Principal{Actor: "n-ann", Kind: KindPerson}
	other := f.make(larderAnn, "/larder_seals", `{"label":"t"}`)
	ask := func(op Op, id string) error {
		return Do(f.a.Context(t.Context()), As(ann), func(tx Tx) error {
			return Allowed(tx.Context(), Request{Resource: "larder_seal", Op: op, Old: map[string]any{"id": id}}, ann)
		})
	}
	if err := ask(OpRestore, seal); err == nil {
		t.Error("Allowed answers yes to a restore of a NoRestore resource")
	}
	if err := ask(OpDelete, other); err != nil { // the control: the same rows allow the delete
		t.Errorf("Allowed of a delete: %v", err)
	}
	h := f.make(larderAnn, "/larders", `{"name":"h"}`)
	if code, b := f.do(larderAnn, "POST", "/larder_notes", `{"larder_id":"`+h+`","text":"restore:`+seal+`"}`); code != 422 {
		t.Errorf("a Hook's Writer restore: %d %s", code, b)
	}
	if code, b := f.do(larderAnn, "POST", "/approval_requests", `{"operation":"restore_larder_seal","record_id":"`+seal+`","input":{},"expires_at":"`+inAnHour()+`"}`); code != 422 || !strings.Contains(b, "unknown_operation") {
		t.Errorf("an approval of a restore: %d %s", code, b)
	}
	if n := f.count(`SELECT count(*) FROM larder_seals WHERE id = $1 AND deleted_at IS NULL`, seal); n != 0 {
		t.Error("the deleted seal is live again")
	}
}

// Only a parent's cascade deletes a Private record, so retention keeps no window to delete one: keep_for@ of a Private resource is refused,
// its erase_after@ is written (the parent's own keep_for@ is refused as for any resource a record names).
// Law: SetWrite.const_set_once
func TestAPrivateResourceHasNoKeepFor(t *testing.T) {
	t.Parallel()
	_, ts := postgresApp(t, []Interface{Larder{}, LarderKey{}, Knob{}}, append(seedTables(table{Larder{}, allowAll()}, table{LarderKey{}, larderKeyRows}, table{Knob{}, allowAll()}),
		plugSettings(sMax), plugSettingsResource("knobs"))...)
	for key, want := range map[string]int{
		"z0.data.keep_for@larder_key":    422,
		"z0.data.erase_after@larder_key": 201,
		"z0.data.keep_for@larder":        422,
	} {
		if c, _, b := hdo(t, "POST", ts.URL+"/knobs", `{"key":"`+key+`","value":"`+day1+`"}`); c != want {
			t.Errorf("%s: %d %s, want %d", key, c, b, want)
		}
	}
}

// A resource named like a Private one, or with its plural, is refused at start: the two would share a table.
func TestANameClashWithAPrivateResourceIsRefused(t *testing.T) {
	t.Parallel()
	if _, err := resources([]Interface{Larder{}, LarderKey{}, LarderKeyTwin{}}); err == nil || !strings.Contains(err.Error(), `"larder_keys" already used`) {
		t.Errorf("a resource with the plural of a Private one: %v", err)
	}
}

// LarderLatch is Private with what a Private resource cannot have: a Hook, an action, Writers.
type LarderLatch struct{ Schema }

func (LarderLatch) Private() platform.Private { return true }
func (LarderLatch) Writers() bool             { return true }
func (LarderLatch) Fields() []Field {
	return []Field{Enum("state").Values("open", "shut").Default("open")}
}
func (LarderLatch) Edges() []Edge { return []Edge{To("larder", Larder{}).Cascade()} }
func (LarderLatch) Actions() []Action {
	return []Action{Act("shut").Sets("state", "shut").From("open")}
}
func (LarderLatch) Hook() Hook {
	return func(context.Context, Request, map[string]any) error { return nil }
}

// LarderPointer names a LarderKey: no edge may target a Private resource.
type LarderPointer struct{ Schema }

func (LarderPointer) Fields() []Field { return []Field{String("label").MaxLen(40).Optional()} }
func (LarderPointer) Edges() []Edge   { return []Edge{To("key", LarderKey{}).Optional()} }

// A Private resource with a Hook, an action or Writers, and an edge that targets a Private resource, are refused at start; a Private
// resource's own Cascade edge to its parent is accepted.
// Law: SetWrite.hook_once_breaks
// Law: SetWrite.named_kid_once_breaks
func TestAPrivateResourceRefusesAHookAndANamingEdge(t *testing.T) {
	t.Parallel()
	if _, err := resources([]Interface{Larder{}, LarderKey{}}); err != nil {
		t.Fatalf("a Private child: %v", err)
	}
	_, err := resources([]Interface{Larder{}, LarderLatch{}})
	for _, want := range []string{"Private", "Hook", "action shut", "Writers"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("a Private resource with a Hook, an action and Writers: %v, want %q", err, want)
		}
	}
	if _, err := resources([]Interface{Larder{}, LarderKey{}, LarderPointer{}}); err == nil || !strings.Contains(err.Error(), "Private") {
		t.Errorf("an edge that targets a Private resource: %v", err)
	}
}

// A handler's Only entry that names a Private resource is refused at start (its delete is judged by the rows alone). (A Private resource's
// sealed Secret is its plugin's, through Tx.Seal and Tx.Open: "seal_private" below.)
// Law: SetWrite.privateKid_of_fieldBlind
func TestAPrivateResourceRefusesAnOnlyClaim(t *testing.T) {
	t.Parallel()
	_, o := plugHandler(Handler{Name: "keymod", Only: []Need{{"larder_key", OpDelete}}})
	if _, err := pgNew(t, larderSchemas, append(allowTables(larderSchemas...), o)...); err == nil || !strings.Contains(err.Error(), `the Only delete of "larder_key": the resource is Private`) {
		t.Errorf("an Only claim on a Private resource: %v", err)
	}
	_, o = plugHandler(Handler{Name: "notemod", Only: []Need{{"larder_note", OpDelete}}}) // the control: the same claim on a routed resource starts
	if _, err := pgNew(t, larderSchemas, append(allowTables(larderSchemas...), o)...); err != nil {
		t.Errorf("an Only claim on a routed resource: %v", err)
	}
}

// LarderKeyTwin takes the plural, and so the table, of LarderKey.
type LarderKeyTwin struct{ Schema }

func (LarderKeyTwin) Plural() string  { return "larder_keys" }
func (LarderKeyTwin) Fields() []Field { return []Field{String("label").MaxLen(40).Optional()} }

// ---- seal ----

// Kist holds two Secret fields, a String and a JSON document; Tin holds a Secret of the same name, so a value can be moved across resources.
type Kist struct{ Schema }

func (Kist) Fields() []Field {
	return []Field{String("name"), String("pin").Secret().Optional(), JSON("doc").Secret().Optional()}
}

type Tin struct{ Schema }

func (Tin) Fields() []Field { return []Field{String("pin").Secret().Optional()} }

// Invite holds a Digest its Hook sets: the hex SHA-256 of its name, or a value that is no digest for the name "bad".
type Invite struct{ Schema }

func (Invite) Fields() []Field {
	return []Field{String("name"), String("token_hash").Digest("").HookSet()}
}

func (Invite) Indexes() []Index { return []Index{Fields("token_hash")} }

func (Invite) Hook() Hook {
	return func(_ context.Context, req Request, rec map[string]any) error {
		if req.Op == OpCreate {
			n, _ := rec["name"].(string)
			rec["token_hash"] = model.DigestHex(n)
			if n == "bad" {
				rec["token_hash"] = "NOT-A-DIGEST"
			}
		}
		return nil
	}
}

func init() {
	rowsOf[reflect.TypeOf(Kist{})] = "[" + allowRow + "]"
	rowsOf[reflect.TypeOf(Tin{})] = "[" + allowRow + "]"
	rowsOf[reflect.TypeOf(Invite{})] = "[" + allowRow + "]"
	for _, s := range []Interface{Hoard{}, Tithe{}, Peeker{}} {
		rowsOf[reflect.TypeOf(s)] = "[" + allowRow + "]"
	}
}

// Hoard holds a Secret of the plugin keeper. Tithe is keeper's too and Peeker the plugin spy's: the Hook of each copies into copied what it
// reads of the Secret of the hoard its target names, or what the write it is made for holds of it (Request.Outer). A hoard named relay asks,
// in its Hook, for a peeker and a tithe of its own.
type Hoard struct{ Schema }

func (Hoard) Fields() []Field { return []Field{String("name"), String("n").Secret().Optional()} }

func (Hoard) Hook() Hook {
	return func(ctx context.Context, req Request, rec map[string]any) error {
		if req.Op != OpCreate || rec["name"] != "relay" {
			return nil
		}
		for _, r := range []string{"peeker", "tithe"} {
			if _, err := WriterFrom(ctx).Create(r, map[string]any{"name": "outer"}); err != nil {
				return err
			}
		}
		return nil
	}
}

type Tithe struct{ Schema }

func (Tithe) Fields() []Field { return copierFields() }
func (Tithe) Hook() Hook      { return copyHook }

type Peeker struct{ Schema }

func (Peeker) Fields() []Field { return copierFields() }
func (Peeker) Hook() Hook      { return copyHook }

func copierFields() []Field {
	return []Field{String("name"), String("target").Optional(), String("copied").Optional().HookSet()}
}

func copyHook(ctx context.Context, req Request, rec map[string]any) error {
	if req.Op != OpCreate {
		return nil
	}
	if req.Outer != nil {
		rec["copied"] = "outer:" + str(req.Outer.New["n"])
		return nil
	}
	if str(rec["target"]) == "" {
		return nil
	}
	v, _, err := ReaderFrom(ctx).Get("hoard", str(rec["target"]))
	if s := str(v["n"]); s != "" {
		rec["copied"] = s
	}
	return err
}

// seenByMatch is what the Match of each plugin's handler read of the Secret of the hoard a write names, by handler and hoard id.
var seenByMatch sync.Map

func matchHoard(handler string) func(context.Context, Request) []string {
	return func(ctx context.Context, req Request) []string {
		if target := str(req.New["target"]); target != "" {
			v, _, _ := ReaderFrom(ctx).Get("hoard", target)
			seenByMatch.Store(handler+":"+target, str(v["n"]))
		}
		return nil
	}
}

// A sealed Secret opens only for the code that owns its resource. The plugin that declares the hoard (keeper) reads its
// Secret in the raw read of its Hooks (of another of its resources too), of its handler's Match and of a Do as its handler, and in the
// Request.Outer of a write made for a hoard; another plugin (spy) gets the record without it in each of them, so its Hook cannot copy it into
// a plain field. The app's own code (a Do as no handler) reads the Secrets of the app's own resources and not the plugin's. No row is asked: an
// allow-all table opens nothing more.
// Law: Secret.outputs_independent_of_secrets
func TestASecretOpensForTheCodeThatOwnsItsResource(t *testing.T) {
	t.Parallel()
	noop := func(context.Context, http.Handler, Event) error { return nil }
	keeper, keeperOpt := WithPlugin(Plugin{Name: "keeper", Schemas: []Interface{Hoard{}, Tithe{}}, Handler: Handler{Func: noop, Resources: []string{"tithe"}, Match: matchHoard("keeper")}})
	spy, spyOpt := WithPlugin(Plugin{Name: "spy", Schemas: []Interface{Peeker{}}, Handler: Handler{Func: noop, Resources: []string{"peeker"}, Match: matchHoard("spy")}})
	a, ts := postgresApp(t, []Interface{Kist{}, Hoard{}, Tithe{}, Peeker{}}, keeperOpt, spyOpt, asAnn)
	const nV, pinV = "HOARD-N-0451", "KIST-PIN-0452"
	vault := mkRec(t, ts.URL, "hoards", `{"name":"v","n":"`+nV+`"}`)
	kist := mkRec(t, ts.URL, "kists", `{"name":"k","pin":"`+pinV+`"}`)

	copied := func(plural, id string) string {
		t.Helper()
		c, _, b := hdo(t, "GET", ts.URL+"/"+plural+"/"+id, "")
		if c != 200 {
			t.Fatalf("GET %s %s: %d %s", plural, id, c, b)
		}
		var rec map[string]any
		_ = json.Unmarshal([]byte(b), &rec)
		return str(rec["copied"])
	}
	if got := copied("peekers", mkRec(t, ts.URL, "peekers", `{"name":"s","target":"`+vault+`"}`)); got != "" {
		t.Errorf("the Hook of another plugin copied the Secret: %q", got)
	}
	if got := copied("tithes", mkRec(t, ts.URL, "tithes", `{"name":"l","target":"`+vault+`"}`)); got != nV {
		t.Errorf("the Hook of the owner's other resource read %q, want the plain text", got)
	}
	for handler, want := range map[string]string{"spy": "", "keeper": nV} {
		if got, ok := seenByMatch.Load(handler + ":" + vault); !ok || got != want {
			t.Errorf("the Match of %s read %q (%v), want %q", handler, got, ok, want)
		}
	}
	mkRec(t, ts.URL, "hoards", `{"name":"relay","n":"`+nV+`"}`)
	for plural, want := range map[string]string{"peekers": "outer:", "tithes": "outer:" + nV} {
		_, _, b := hdo(t, "GET", ts.URL+"/"+plural, "")
		if !strings.Contains(b, `"copied":"`+want+`"`) {
			t.Errorf("Request.Outer of the %s made for a hoard: want copied %q, got %s", plural, want, b)
		}
	}

	read := func(auth Authority, resource, id string) map[string]any {
		t.Helper()
		var rec map[string]any
		var listed []map[string]any
		if err := Do(a.Context(t.Context()), auth, func(tx Tx) (err error) {
			if rec, _, err = tx.Get(resource, id); err != nil {
				return err
			}
			listed, err = tx.List(resource, 200)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		for _, l := range listed { // a list gives each record as a get does
			if l["id"] == id && !reflect.DeepEqual(l, rec) {
				t.Errorf("%s %s: the list gives %v, the get %v", resource, id, l, rec)
			}
		}
		return rec
	}
	ann := As(Principal{Actor: "ann", Kind: KindPerson})
	for _, c := range []struct {
		who                 string
		auth                Authority
		resource, id, field string
		want                any
	}{
		{"the owner's Do", AsHandler(keeper), "hoard", vault, "n", nV},
		{"another plugin's Do", AsHandler(spy), "hoard", vault, "n", nil},
		{"the app's Do", ann, "hoard", vault, "n", nil},
		{"the app's Do", ann, "kist", kist, "pin", pinV},
		{"a plugin's Do", AsHandler(keeper), "kist", kist, "pin", nil},
	} {
		rec := read(c.auth, c.resource, c.id)
		if rec["name"] == nil || rec[c.field] != c.want {
			t.Errorf("%s reads %s.%s as %v, want %v", c.who, c.resource, c.field, rec[c.field], c.want)
		}
	}
}

// A Digest the Hook sets is no sealed Secret: the app runs it with no key encryption key, its column holds the digest as the Hook wrote
// it, indexed, and SQL finds the record by it (= $1); it is cut at every exit as a Secret is (the create's answer, a get, a list), a body that names
// it is refused, and a Hook value that is no lowercase hex SHA-256 refuses the write. The schema's refusals are TestSealedFieldsAndTheirIndexes.
// Law: Sealed.dump_opens_nothing
func TestADigestTheHookSetsIsStoredAsWrittenAndHidden(t *testing.T) {
	t.Parallel()
	a, ts := postgresApp(t, []Interface{Invite{}}, withoutKEK(), asAnn)
	digest := model.DigestHex("door")
	c, _, b := hdo(t, "POST", ts.URL+"/invites", `{"name":"door"}`)
	if c != 201 || strings.Contains(b, "token_hash") || strings.Contains(b, digest) {
		t.Fatalf("the create: %d %s", c, b)
	}
	id := idOf(t, b)
	var stored, found string
	var indexed bool
	if err := a.store.(*postgres.Store).DoRaw(t.Context(), postgres.RunOptions{}, func(raw pgx.Tx, _ model.Tx) error {
		if err := raw.QueryRow(t.Context(), `SELECT token_hash FROM invites WHERE id = $1`, id).Scan(&stored); err != nil {
			return err
		}
		if err := raw.QueryRow(t.Context(), `SELECT id::text FROM invites WHERE token_hash = $1`, digest).Scan(&found); err != nil {
			return err
		}
		return raw.QueryRow(t.Context(), `SELECT EXISTS (SELECT 1 FROM pg_indexes WHERE tablename = 'invites' AND indexdef LIKE '%(token_hash)%')`).Scan(&indexed)
	}); err != nil {
		t.Fatal(err)
	}
	if stored != digest || found != id || !indexed {
		t.Fatalf("the column holds %q (want %q), the lookup finds %q, indexed %v", stored, digest, found, indexed)
	}
	for _, path := range []string{"/invites/" + id, "/invites"} {
		if c, _, b := hdo(t, "GET", ts.URL+path, ""); c != 200 || strings.Contains(b, "token_hash") || strings.Contains(b, digest) {
			t.Errorf("GET %s: %d %s", path, c, b)
		}
	}
	if c, _, b := hdo(t, "POST", ts.URL+"/invites", `{"name":"x","token_hash":"`+digest+`"}`); c != 400 {
		t.Errorf("a body that names the digest: %d %s", c, b)
	}
	if c, _, b := hdo(t, "POST", ts.URL+"/invites", `{"name":"bad"}`); c/100 == 2 || strings.Contains(b, "NOT-A-DIGEST") {
		t.Errorf("a Hook value that is no digest: %d %s", c, b)
	}
}

// kekB is a second key encryption key: a rotation from testKEK to it.
var kekB = bytes.Repeat([]byte{7}, model.KEKLen)

// sealWorld is an app of Kist and Tin over a scratch database, the URL of the database and a pool on it to read and change rows raw.
func sealWorld(t *testing.T, more ...Option) (*App, *pgxpool.Pool, string) {
	t.Helper()
	schemas := []Interface{Kist{}, Tin{}}
	if testdb.Protected() {
		pool := newConfig([]Option{pgStore(t, schemas, allowAllSeed(schemas)...)}).pool
		return sealApp(t, pool, more...), pool, ""
	}
	u := pgDB(t, schemas, allowAllSeed(schemas)...)
	pool, err := pgxpool.New(t.Context(), u)
	if err != nil {
		t.Fatal(err)
	}
	after(t, pool.Close)
	return sealApp(t, pool, more...), pool, u
}

func sealPool(pool *pgxpool.Pool) Option {
	if control := testdb.Control(pool); control != nil {
		return WithPools(pool, control)
	}
	return WithPool(pool)
}

// sealApp is the app of Kist and Tin over pool.
func sealApp(t *testing.T, pool *pgxpool.Pool, more ...Option) *App {
	t.Helper()
	schemas := []Interface{Kist{}, Tin{}}
	a, err := New(schemas, append(append(allowAllSeed(schemas), withTuning(tuneOf(t)), sealPool(pool), asAnn), more...)...)
	if err != nil {
		t.Fatal(err)
	}
	after(t, a.Close)
	return a
}

func serveApp(t *testing.T, a *App) string {
	t.Helper()
	ts := httptest.NewServer(a)
	after(t, ts.Close)
	return ts.URL
}

// rawText is the text of column of the row id of table, "" for NULL.
func rawText(t *testing.T, pool *pgxpool.Pool, table, column, id string) string {
	t.Helper()
	var s *string
	if err := pool.QueryRow(t.Context(), `SELECT "`+column+`"::text FROM `+table+` WHERE id = $1`, id).Scan(&s); err != nil {
		t.Fatal(err)
	}
	if s == nil {
		return ""
	}
	return *s
}

// opened is the record id of resource read as a write reads it (its Secret values opened), or the error of that read.
func opened(t *testing.T, a *App, resource, id string) (model.Record, error) {
	t.Helper()
	var rec model.Record
	err := a.store.Do(t.Context(), func(tx model.Tx) (err error) {
		rec, _, err = tx.Get(resource, id)
		return err
	})
	return rec, err
}

func mkRec(t *testing.T, url, plural, body string) string {
	t.Helper()
	c, _, b := hdo(t, "POST", url+"/"+plural, body)
	if c != 201 {
		t.Fatalf("create in %s %s: %d %s", plural, body, c, b)
	}
	return idOf(t, b)
}

// A Secret value is stored sealed, never as its text, in a text column whatever its type; it opens with the key and the
// address of its own row; a NULL stays NULL. A write seals afresh: a patch of another field stores another seal of the same value, never
// the bytes it read. No setting of the registry is the key, and no row of any table holds it, in any encoding.
// Law: Sealed.dump_opens_nothing
// Law: Sealed.kek_in_db_opens
func TestSecretIsSealedAtRest(t *testing.T) {
	t.Parallel()
	a, pool, _ := sealWorld(t)
	url := serveApp(t, a)
	const pinV, docV = "PIN-0451-clear", "DOC-member-clear"
	id := mkRec(t, url, "kists", `{"name":"a","pin":"`+pinV+`","doc":{"k":"`+docV+`","n":12345678901234567890}}`)
	bare := mkRec(t, url, "kists", `{"name":"b"}`)
	pin, doc := rawText(t, pool, "kists", "pin", id), rawText(t, pool, "kists", "doc", id)
	if strings.Contains(pin, pinV) || strings.Contains(doc, docV) || pin == "" || doc == "" {
		t.Fatalf("the stored values are not sealed: pin %q doc %q", pin, doc)
	}
	if p, cur, err := testKeys.Open("kist", "pin", id, pin); err != nil || string(p) != `"`+pinV+`"` || !cur {
		t.Fatalf("the stored pin opens to %q %v %v", p, cur, err)
	}
	var typ string
	if err := pool.QueryRow(t.Context(), `SELECT format_type(atttypid, atttypmod) FROM pg_attribute WHERE attrelid = 'kists'::regclass AND attname = 'doc'`).Scan(&typ); err != nil || typ != "text" {
		t.Fatalf("the column of a sealed JSON field is %q (%v), want text", typ, err)
	}
	if rawText(t, pool, "kists", "pin", bare) != "" {
		t.Error("a NULL Secret is stored as something")
	}
	rec, err := opened(t, a, "kist", id)
	if err != nil || rec["pin"] != pinV {
		t.Fatalf("a write's read: %v %v", rec["pin"], err)
	}
	if d, _ := json.Marshal(rec["doc"]); !strings.Contains(string(d), `"n":12345678901234567890`) {
		t.Errorf("the JSON Secret comes back as %s: a number lost its digits", d)
	}
	_, h, _ := hdo(t, "GET", url+"/kists/"+id, "")
	if c, _, b := hdo(t, "PATCH", url+"/kists/"+id, `{"name":"a2"}`, "Content-Type", "application/merge-patch+json", "If-Match", h.Get("ETag")); c != 200 {
		t.Fatalf("patch: %d %s", c, b)
	}
	again := rawText(t, pool, "kists", "pin", id)
	if again == pin {
		t.Error("a write put back the seal bytes it read")
	}
	if p, _, err := testKeys.Open("kist", "pin", id, again); err != nil || string(p) != `"`+pinV+`"` {
		t.Errorf("after a patch of another field the pin opens to %q %v", p, err)
	}
	decls := settingsFrom(a.Context(t.Context())).decls
	if len(decls) == 0 {
		t.Fatal("the app's context lists no setting: the check below would see nothing")
	}
	for key := range decls {
		if k := strings.ToLower(key); strings.Contains(k, "kek") || strings.Contains(k, "encryption") || strings.Contains(k, "seal") {
			t.Errorf("the setting %s names the key encryption key: it is an option of the app, never a setting", key)
		}
	}
	var tables []string
	rows, err := pool.Query(t.Context(), `SELECT quote_ident(table_name) FROM information_schema.tables WHERE table_schema = current_schema() AND table_type = 'BASE TABLE'`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var n string
		_ = rows.Scan(&n)
		tables = append(tables, n)
	}
	rows.Close()
	for _, tb := range tables {
		for _, form := range []string{string(testKEK), hex.EncodeToString(testKEK), base64.StdEncoding.EncodeToString(testKEK), base64.RawURLEncoding.EncodeToString(testKEK)} {
			var n int
			if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM `+tb+` x WHERE strpos(x::text, $1) > 0`, form).Scan(&n); err != nil {
				t.Fatal(err)
			}
			if n > 0 {
				t.Errorf("the table %s holds the key encryption key (%d rows)", tb, n)
			}
		}
	}
}

// A seal copied by SQL to another record, to another Secret field of the same record, or to the record of the same id of another
// resource does not open there: a write's read of it fails, naming the address and never the value; the original still opens. A read that
// opens no Secret (a GET) still answers.
// Law: Sealed.sealed_moved_refused
// Law: Sealed.moved_row_refused
func TestSealedValueMovedDoesNotOpen(t *testing.T) {
	t.Parallel()
	a, pool, _ := sealWorld(t)
	url := serveApp(t, a)
	const pinV = "MOVED-PIN-77"
	src := mkRec(t, url, "kists", `{"name":"src","pin":"`+pinV+`"}`)
	other := mkRec(t, url, "kists", `{"name":"other","pin":"x"}`)
	self := mkRec(t, url, "kists", `{"name":"self"}`)
	tin := mkRec(t, url, "tins", `{"pin":"y"}`)
	execSQL(t, pool, `UPDATE kists SET pin = (SELECT pin FROM kists WHERE id = $1) WHERE id = $2`, src, other)
	execSQL(t, pool, `UPDATE kists SET doc = (SELECT pin FROM kists WHERE id = $1), pin = (SELECT pin FROM kists WHERE id = $1) WHERE id = $2`, src, self)
	execSQL(t, pool, `UPDATE tins SET id = $1, pin = (SELECT pin FROM kists WHERE id = $1) WHERE id = $2`, src, tin)
	for _, c := range []struct{ resource, field, id string }{{"kist", "pin", other}, {"kist", "pin", self}, {"tin", "pin", src}} {
		_, err := opened(t, a, c.resource, c.id)
		var se *model.SealError
		if !errors.As(err, &se) || se.Resource != c.resource || se.ID != c.id {
			t.Errorf("the seal moved to %s %s opens, or its refusal names another address: %v", c.resource, c.id, err)
			continue
		}
		if c.id == self && se.Field != "pin" && se.Field != "doc" {
			t.Errorf("the refusal names the field %q", se.Field)
		}
		if strings.Contains(err.Error(), pinV) {
			t.Errorf("the refusal holds the value: %v", err)
		}
	}
	if rec, err := opened(t, a, "kist", src); err != nil || rec["pin"] != pinV {
		t.Errorf("the original no longer opens: %v %v", rec["pin"], err)
	}
	c, h, b := hdo(t, "GET", url+"/kists/"+other, "")
	if c != 200 || strings.Contains(b, `"pin"`) {
		t.Fatalf("a GET of the record that holds a moved seal: %d %s", c, b)
	}
	if c, _, b := hdo(t, "PATCH", url+"/kists/"+other, `{"name":"o2"}`, "Content-Type", "application/merge-patch+json", "If-Match", h.Get("ETag")); c/100 == 2 || strings.Contains(b, pinV) {
		t.Errorf("a write of the record that holds a moved seal: %d %s", c, b)
	}
}

// An app needs a key encryption key when a resource it runs declares a Secret field, or it serves the settings resource; it starts
// with none otherwise. A key that is not 32 bytes, or a second WithKeyEncryptionKey, is refused.
// Law: Sealed.no_kek_fails_closed
func TestKEKNeededAtStart(t *testing.T) {
	t.Parallel()
	refused := func(name string, schemas []Interface, want []string, opts ...Option) {
		t.Helper()
		_, err := newEnv(envOf(), schemas, opts...)
		if err == nil {
			t.Errorf("%s: the app starts", name)
			return
		}
		if strings.Contains(err.Error(), "WithKeyEncryptionKey") && exitCode(err) != 2 {
			t.Errorf("%s: %v is no refusal of the setup (exit %d)", name, err, exitCode(err))
		}
		for _, w := range want {
			if !strings.Contains(err.Error(), w) {
				t.Errorf("%s: %v does not name %q", name, err, w)
			}
		}
		if strings.Contains(err.Error(), string(testKEK)) {
			t.Errorf("%s: the error holds the key: %v", name, err)
		}
	}
	refused("a Secret field", []Interface{Kist{}}, []string{"kist", "pin", "WithKeyEncryptionKey"}, withoutKEK())
	refused("the settings resource", []Interface{HidOvr{}}, []string{"hid_ovr", "WithKeyEncryptionKey"}, withoutKEK(), plugSettingsResource("hid_ovrs"))
	refused("a short key", []Interface{Dept{}}, []string{"32 bytes"}, WithKeyEncryptionKey(testKEK[:16]))
	refused("a short previous key", []Interface{Dept{}}, []string{"32 bytes"}, WithKeyEncryptionKey(testKEK, testKEK[:31]))
	refused("two options", []Interface{Dept{}}, []string{"more than once"}, WithKeyEncryptionKey(testKEK), WithKeyEncryptionKey(kekB))
	_, ts := postgresApp(t, []Interface{Dept{}}, withoutKEK(), asAnn) // neither: the app starts and writes
	if c, _, b := hdo(t, "POST", ts.URL+"/depts", `{"name":"d"}`); c != 201 {
		t.Errorf("an app with no Secret field and no settings resource, with no key: %d %s", c, b)
	}
}

// An app let start with no key where it needs one (the test seam) refuses a write that must seal, and stores no row; a NULL Secret
// needs no key.
// Law: Sealed.no_kek_fails_closed
// Law: Sealed.no_kek_stores_plain
func TestNoKEKWriteStoresNothing(t *testing.T) {
	t.Parallel()
	tuneOf(t).noKEKCheck.Store(true)
	a, pool, _ := sealWorld(t, withoutKEK())
	url := serveApp(t, a)
	if c, _, b := hdo(t, "POST", url+"/kists", `{"name":"x","pin":"NOKEY-PIN"}`); c/100 == 2 || strings.Contains(b, "NOKEY-PIN") {
		t.Errorf("a write of a Secret with no key: %d %s", c, b)
	}
	var n int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM kists`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("a refused write left %d rows (%v)", n, err)
	}
	mkRec(t, url, "kists", `{"name":"y"}`)
}

// approvalApp is feAppWith with the options more on top (a key taken away, settings), its tables seeded the same way.
func approvalApp(t *testing.T, schemas []Interface, more ...Option) *apFix {
	t.Helper()
	opts := append([]Option{WithAuth(authRes, apVerify, "https://idp.example.com"), withTuning(tuneOf(t))}, feSeed(nil, nil, schemas...)...)
	opts = append(opts, more...)
	all := append([]Interface{Bare{}}, schemas...)
	a, err := newEnv(os.Getenv, all, append([]Option{pgStore(t, all, opts...)}, opts...)...)
	if err != nil {
		t.Fatal(err)
	}
	after(t, a.Close)
	return &apFix{t, a}
}

// rawDo runs fn on a raw transaction of the app's store.
func (f *apFix) rawDo(fn func(tx pgx.Tx) error) {
	f.t.Helper()
	if err := f.a.store.(*postgres.Store).DoRaw(f.t.Context(), postgres.RunOptions{}, func(raw pgx.Tx, _ model.Tx) error { return fn(raw) }); err != nil {
		f.t.Fatal(err)
	}
}

// Core's approval_request alone needs no key, and its secrets stay NULL when the request hides nothing: the four-eyes run
// of an app with no Secret field and no settings resource works with no key.
// Law: Sealed.no_kek_fails_closed
func TestApprovalWorksWithNoKEK(t *testing.T) {
	t.Parallel()
	f := approvalApp(t, nil, withoutKEK())
	d, v := f.setup()
	r := f.voted(d, v)
	code, b := f.run(apBob, d, v, r)
	mustHave(t, "the approved activation with no key", code, b, 200, v)
	var secrets *string
	f.rawDo(func(tx pgx.Tx) error {
		return tx.QueryRow(f.t.Context(), `SELECT secrets FROM approval_requests WHERE id = $1`, r).Scan(&secrets)
	})
	if secrets != nil {
		t.Errorf("a request that hides nothing stored secrets %q", *secrets)
	}
}

// The approval of a write of a Redacted setting, in an app let start with no key (the test seam), is refused and leaves no row.
// Law: Sealed.no_kek_fails_closed
func TestApprovalOfAHiddenSettingWithNoKEKStoresNothing(t *testing.T) {
	t.Parallel()
	tuneOf(t).noKEKCheck.Store(true)
	hidden := &Setting[string]{Key: "t.net.hosts", Default: "a", OneOf: []string{"a", "b"}, Live: true, Redacted: true}
	f := approvalApp(t, []Interface{HidOvr{}}, withoutKEK(), plugSettingsResource("hid_ovrs"), plugSettings(hidden))
	code, b := f.request("create_hid_ovr", "", `{"key":"t.net.hosts","value":"\"b\""}`)
	if code/100 == 2 || strings.Contains(b, `\"b\"`) {
		t.Errorf("an approval of a hidden value with no key: %d %s", code, b)
	}
	var n int
	f.rawDo(func(tx pgx.Tx) error {
		return tx.QueryRow(f.t.Context(), `SELECT count(*) FROM approval_requests WHERE resource = 'hid_ovr'`).Scan(&n)
	})
	if n != 0 {
		t.Errorf("a refused approval left %d rows", n)
	}
}

// A rotation. Values sealed under the old key (live, deleted, an approval's secrets) are sealed again by Rewrap under the
// new one, each at its own address, the same value; a value moved from another address opens under no key and is reported by its address,
// never sealed again, and never named by its value. After a rewrap that reports nothing, the new key alone opens every value. A rewrap moves
// no version and no updated_at, and writes no outbox row. The command does the same, and a second run seals nothing.
// Law: Sealed.rewrap_complete
// Law: Sealed.rewrap_same_plain
// Law: Sealed.rewrap_no_aad_launders
// Law: Sealed.old_kek_opens_nothing
func TestRewrapAfterARotation(t *testing.T) {
	t.Parallel()
	old, pool, u := sealWorld(t)
	url := serveApp(t, old)
	live := mkRec(t, url, "kists", `{"name":"live","pin":"P-LIVE","doc":{"a":[1,"b"]}}`)
	gone := mkRec(t, url, "kists", `{"name":"gone","pin":"P-GONE"}`)
	_, h, _ := hdo(t, "GET", url+"/kists/"+gone, "")
	if c, _, b := hdo(t, "DELETE", url+"/kists/"+gone, "", "If-Match", h.Get("ETag")); c != 204 {
		t.Fatalf("delete: %d %s", c, b)
	}
	tin := mkRec(t, url, "tins", `{"pin":"P-TIN"}`)
	moved := mkRec(t, url, "kists", `{"name":"moved"}`)
	execSQL(t, pool, `UPDATE kists SET pin = (SELECT pin FROM kists WHERE id = $1) WHERE id = $2`, live, moved)
	const req = "00000000-0000-4000-8000-0000000000a9"
	secrets, err := testKeys.SealValue(model.ResApprovalRequest, "secrets", req, map[string]any{"pin": "digest-0"})
	if err != nil {
		t.Fatal(err)
	}
	execSQL(t, pool, `INSERT INTO approval_requests (id, version, created_at, updated_at, operation, resource, record_id, input, secrets, authors, expires_at, status)
		VALUES ($1, 1, now(), now(), 'create', 'kist', NULL, '{"pin":true}'::jsonb, $2, '[]', now() + interval '1 day', 'open')`, req, secrets)
	if control := testdb.Control(pool); control != nil {
		execSQL(t, control, `UPDATE "public"."approval_requests" SET resource='decision' WHERE id=$1`, req)
	}
	type cell struct{ table, resource, field, id, plain string }
	cells := []cell{
		{"kists", "kist", "pin", live, `"P-LIVE"`}, {"kists", "kist", "doc", live, `{"a":[1,"b"]}`}, {"kists", "kist", "pin", gone, `"P-GONE"`},
		{"tins", "tin", "pin", tin, `"P-TIN"`}, {"approval_requests", model.ResApprovalRequest, "secrets", req, `{"pin":"digest-0"}`},
	}
	stamp := func() string {
		var s string
		if err := pool.QueryRow(t.Context(), `SELECT string_agg(id::text || version::text || updated_at::text, ',' ORDER BY id) || (SELECT count(*) FROM z0_outbox)::text FROM kists`).Scan(&s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	before := stamp()
	rotated := sealApp(t, pool, WithKeyEncryptionKey(kekB, testKEK))
	n, err := rotated.Rewrap(t.Context())
	if n != len(cells) || err == nil || !strings.Contains(err.Error(), "kist.pin "+moved) || strings.Contains(err.Error(), "P-LIVE") {
		t.Fatalf("the rewrap with a moved value: %d %v, want %d values and the moved one named by its address", n, err, len(cells))
	}
	execSQL(t, pool, `UPDATE kists SET pin = NULL WHERE id = $1`, moved)
	if n, err := rotated.Rewrap(t.Context()); n != 0 || err != nil {
		t.Fatalf("the second rewrap: %d %v, want 0 and nothing left", n, err)
	}
	onlyB, err := model.NewKeys(kekB)
	if err != nil {
		t.Fatal(err)
	}
	onlyOld, _ := model.NewKeys(testKEK)
	for _, c := range cells {
		s := rawText(t, pool, c.table, c.field, c.id)
		p, cur, err := onlyB.Open(c.resource, c.field, c.id, s)
		if err != nil || !cur || !jsonEq(json.RawMessage(p), c.plain) {
			t.Errorf("%s.%s %s under the new key alone: %q %v, want %s", c.resource, c.field, c.id, p, err, c.plain)
		}
		if _, _, err := onlyOld.Open(c.resource, c.field, c.id, s); err == nil {
			t.Errorf("%s.%s %s still opens under the old key", c.resource, c.field, c.id)
		}
	}
	if after := stamp(); after != before {
		t.Errorf("a rewrap moved a version, an updated_at or the outbox: %s, was %s", after, before)
	}
	var out, errs syncBuffer
	opts := append(allowAllSeed([]Interface{Kist{}, Tin{}}), WithKeyEncryptionKey(kekB))
	if testdb.Protected() {
		opts = append(opts, sealPool(pool))
	}
	code := run(context.Background(), []string{"rewrap"}, envOf("DATABASE_URL", u), nil, &out, &errs, []Interface{Kist{}, Tin{}}, opts...)
	if code != 0 || !strings.Contains(out.String(), "rewrap: 0 values") {
		t.Errorf("the command: %d %s %s", code, out.String(), errs.String())
	}
}

// The command seals again and does nothing else: a message that is due, one of the flows' among them, is not delivered, no plugin is bound, started or
// asked to prune, no owner is declared, and nothing of the database but the sealed column is another than before.
func TestTheRewrapCommandSealsAndDoesNothingElse(t *testing.T) {
	t.Parallel()
	schemas, ran := []Interface{Kist{}, Tin{}}, atomic.Int32{}
	acts := func() error { ran.Add(1); return nil }
	_, plugin := WithPlugin(Plugin{Name: "teller", Bind: func(Host) error { return acts() }, Start: func(context.Context) error { return acts() }, Prune: func(context.Context) error { return acts() },
		Handler: Handler{Resources: []string{"kist"}, Func: func(context.Context, http.Handler, Event) error { return acts() }}})
	opts := append(allowAllSeed(schemas), plugin)
	var u string
	var pool *pgxpool.Pool
	if testdb.Protected() {
		option := pgStore(t, schemas, opts...)
		pool = newConfig([]Option{option}).pool
		opts = append(opts, option)
	} else {
		var err error
		u = pgDB(t, schemas, opts...)
		pool, err = pgxpool.New(t.Context(), u)
		if err != nil {
			t.Fatal(err)
		}
		after(t, pool.Close)
	}
	id := model.NewID()
	sealed, err := testKeys.SealValue("kist", "pin", id, "P-1")
	if err != nil {
		t.Fatal(err)
	}
	execSQL(t, pool, `INSERT INTO kists (id, version, created_at, updated_at, name, pin) VALUES ($1, 1, now(), now(), 'a', $2)`, id, sealed)
	for _, handler := range []string{"teller", "z0_flow"} {
		execSQL(t, pool, `INSERT INTO z0_outbox (id, handler, resource, record_id, op, version, created_at, status, attempts, due_at)
			VALUES (gen_random_uuid(), $1, 'kist', $2, 'create', 1, now() - interval '30 days', 'pending', 0, now() - interval '1 hour'),
			       (gen_random_uuid(), $1, 'kist', $2, 'create', 1, now() - interval '30 days', 'delivered', 1, now() - interval '30 days')`, handler, id) // (the second is old enough to be purged)
	}
	state := func() (s string) {
		t.Helper()
		var tables []string
		if err := pool.QueryRow(t.Context(), `SELECT array_agg(relname::text ORDER BY relname) FROM pg_class WHERE relkind = 'r' AND relnamespace = 'public'::regnamespace`).Scan(&tables); err != nil {
			t.Fatal(err)
		}
		for _, table := range tables {
			var rows string
			if err := pool.QueryRow(t.Context(), `SELECT coalesce(string_agg((to_jsonb(t) - 'pin')::text, E'\n' ORDER BY to_jsonb(t)->>'id'), '') FROM "`+table+`" t`).Scan(&rows); err != nil {
				t.Fatal(err)
			}
			s += table + ": " + rows + "\n"
		}
		return s
	}
	before := state()
	var out, errs syncBuffer
	if code := run(t.Context(), []string{"rewrap"}, envOf("DATABASE_URL", u, "Z0_OWNER", "ann"), nil, &out, &errs, schemas, append(opts, WithKeyEncryptionKey(kekB, testKEK))...); code != 0 || !strings.Contains(out.String(), "rewrap: 1 values") {
		t.Fatalf("exit %d: %s%s", code, out.String(), errs.String())
	}
	if n := ran.Load(); n != 0 {
		t.Errorf("code of the plugin ran %d times", n)
	}
	if after := state(); after != before {
		t.Errorf("the database was\n%s\nand is\n%s", before, after)
	}
}

// A rewrap visits every row present at its start, past one batch (a batch is 100 rows): 203 values sealed under the old key are each
// sealed again, and a second rewrap finds none left.
// Law: Sealed.rewrap_complete
// Law: Sealed.rewrap_skips_cell_leaks
func TestRewrapGoesThroughEveryBatch(t *testing.T) {
	t.Parallel()
	_, pool, _ := sealWorld(t)
	const n = 203
	for i := range n {
		id := model.NewID()
		s, err := testKeys.SealValue("tin", "pin", id, "P-"+strconv.Itoa(i))
		if err != nil {
			t.Fatal(err)
		}
		execSQL(t, pool, `INSERT INTO tins (id, version, created_at, updated_at, pin) VALUES ($1, 1, now(), now(), $2)`, id, s)
	}
	rotated := sealApp(t, pool, WithKeyEncryptionKey(kekB, testKEK))
	if got, err := rotated.Rewrap(t.Context()); got != n || err != nil {
		t.Fatalf("the rewrap sealed %d values again (%v), want %d", got, err, n)
	}
	if got, err := rotated.Rewrap(t.Context()); got != 0 || err != nil {
		t.Errorf("a second rewrap: %d %v, want 0", got, err)
	}
}

// A write between the rewrap's read of a value and its conditional write wins: the rewrap's transaction is a serialization failure,
// run again, and finds the writer's value already under the current key; the writer's value stands.
// Law: Sealed.rewrap_vs_rotate
// Law: Sealed.rewrap_unconditional_mixes
func TestRewrapLosesToAWriter(t *testing.T) {
	t.Parallel()
	old, pool, _ := sealWorld(t)
	id := mkRec(t, serveApp(t, old), "kists", `{"name":"a","pin":"OLD-PIN"}`)
	rotated := sealApp(t, pool, WithKeyEncryptionKey(kekB, testKEK))
	url := serveApp(t, rotated)
	_, h, _ := hdo(t, "GET", url+"/kists/"+id, "")
	var once sync.Once
	rotated.store.(*postgres.Store).RewrapStep = func(_, _, at string) {
		once.Do(func() {
			if c, _, b := hdo(t, "PATCH", url+"/kists/"+at, `{"pin":"WRITER-PIN"}`, "Content-Type", "application/merge-patch+json", "If-Match", h.Get("ETag")); c != 200 {
				t.Errorf("the writer: %d %s", c, b)
			}
		})
	}
	if _, err := rotated.Rewrap(t.Context()); err != nil {
		t.Fatal(err)
	}
	onlyB, _ := model.NewKeys(kekB)
	if p, _, err := onlyB.Open("kist", "pin", id, rawText(t, pool, "kists", "pin", id)); err != nil || string(p) != `"WRITER-PIN"` {
		t.Errorf("after the race the pin is %q %v, want the writer's under the new key", p, err)
	}
}

// ---- seal_owner ----

// One owner per resource, and the code decides who opens a sealed Secret (Sealed: one_owner, hook_opens_own, as_code_decides,
// foreign_code_blind, plugin_as_app_principal_refused). The code of a Do is the code mark of the context it starts from under As, and the
// handler's under AsHandler; every point where z0 hands a context to code sets it again.

// Vial is the app's own resource: a write of it is delivered to the handler of keeper.
type Vial struct{ Schema }

func (Vial) Fields() []Field { return []Field{String("name").MaxLen(40)} }

// Wick is keeper's, Lamp the app's: the Hook of each reads the hoard and the kist its body names, as raw reads, and records what it got.
type Wick struct{ Schema }

func (Wick) Fields() []Field { return seeFields() }
func (Wick) Hook() Hook      { return seeHook("wick") }

type Lamp struct{ Schema }

func (Lamp) Fields() []Field { return seeFields() }
func (Lamp) Hook() Hook      { return seeHook("lamp") }

func seeFields() []Field {
	return []Field{String("name").MaxLen(80), String("hoard").MaxLen(36).Optional(), String("kist").MaxLen(36).Optional()}
}

func init() {
	for _, s := range []Interface{Vial{}, Wick{}, Lamp{}, Claim{}, RefundRequest{}} {
		if _, has := rowsOf[reflect.TypeOf(s)]; !has {
			rowsOf[reflect.TypeOf(s)] = "[" + allowRow + "]"
		}
	}
}

// codeRead is what the code behind a context read of the Secrets of a hoard (keeper's) and a kist (the app's), and under which code mark.
type codeRead struct {
	code        string
	hoard, kist any
}

// hookSeen is what each Hook read, by "<resource>:<name of the record>".
var hookSeen sync.Map

func seeHook(res string) Hook {
	return func(ctx context.Context, req Request, rec map[string]any) error {
		if req.Op != OpCreate {
			return nil
		}
		r := ReaderFrom(ctx)
		h, _, err := r.Get("hoard", str(rec["hoard"]))
		if err != nil {
			return err
		}
		k, _, err := r.Get("kist", str(rec["kist"]))
		if err != nil {
			return err
		}
		hookSeen.Store(res+":"+str(rec["name"]), codeRead{model.CodeFrom(ctx), h["n"], k["pin"]})
		return nil
	}
}

// codeProbe is the code of a hand-over point: it runs a Do of As(the app's owner) from the context it was handed, makes a hoard, a kist, a
// wick, a lamp and an approval request, and records what a raw read of each gave.
type codeProbe struct {
	mu   sync.Mutex
	got  map[string]codeRead
	secs map[string]any // the `secrets` of the approval request, by point (nil: left out)
	errs map[string]error
}

func newProbe() *codeProbe {
	return &codeProbe{got: map[string]codeRead{}, secs: map[string]any{}, errs: map[string]error{}}
}

func (p *codeProbe) fresh(name string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	_, seen := p.errs[name]
	p.errs[name] = nil
	return !seen
}

func (p *codeProbe) failed(name string, err error) {
	p.mu.Lock()
	p.errs[name] = err
	p.mu.Unlock()
}

func (p *codeProbe) has(name string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	_, ok := p.got[name]
	return ok
}

// read makes the records in the Do of tx and records what its Get of each answers.
func (p *codeProbe) read(name string, tx Tx) error {
	hr, err := tx.Create("hoard", map[string]any{"name": name, "n": "H-" + name})
	if err != nil {
		return err
	}
	kr, err := tx.Create("kist", map[string]any{"name": name, "pin": "K-" + name})
	if err != nil {
		return err
	}
	hid, kid := str(hr["id"]), str(kr["id"])
	h, _, err := tx.Get("hoard", hid)
	if err != nil {
		return err
	}
	k, _, err := tx.Get("kist", kid)
	if err != nil {
		return err
	}
	for _, r := range []string{"wick", "lamp"} { // a Hook of each owner, nested in this Do
		if _, err := tx.Create(r, map[string]any{"name": name, "hoard": hid, "kist": kid}); err != nil {
			return err
		}
	}
	req := model.NewID()
	sealed, err := testKeys.SealValue(model.ResApprovalRequest, "secrets", req, map[string]any{"pin": "digest-0"})
	if err != nil {
		return err
	}
	if _, err := tx.raw.Exec(tx.Context(), `INSERT INTO approval_requests (id, version, created_at, updated_at, operation, resource, record_id, input, secrets, authors, expires_at, status)
		VALUES ($1, 1, now(), now(), 'create', 'kist', NULL, '{"pin":true}'::jsonb, $2, '[]', now() + interval '1 day', 'open')`, req, sealed); err != nil {
		return err
	}
	ar, found, err := tx.Get("approval_request", req)
	if err != nil {
		return err
	}
	if !found {
		return errors.New("the approval request is not there")
	}
	p.mu.Lock()
	p.got[name], p.secs[name] = codeRead{model.CodeFrom(tx.Context()), h["n"], k["pin"]}, ar["secrets"]
	p.mu.Unlock()
	return nil
}

// do is read in a Do of As(a person) from ctx, once for each name.
func (p *codeProbe) do(name string, ctx context.Context) error {
	if !p.fresh(name) {
		return nil
	}
	err := Do(ctx, As(Principal{Actor: "ann", Kind: KindPerson}), func(tx Tx) error { return p.read(name, tx) })
	if err != nil {
		p.failed(name, err)
	}
	return err
}

func (p *codeProbe) route(name string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := p.do(name, r.Context()); err != nil {
			http.Error(w, "probe failed", http.StatusInternalServerError)
			return
		}
		_, _ = io.WriteString(w, "ok")
	})
}

// probeStorage is a Storage that keeps its bytes in memory and is a hand-over point: Put and Open probe.
type probeStorage struct {
	p     *codeProbe
	mu    sync.Mutex
	files map[string][]byte
}

type readSeekCloser struct{ *bytes.Reader }

func (readSeekCloser) Close() error { return nil }

func (s *probeStorage) Put(ctx context.Context, id string, r io.Reader) (int64, string, error) {
	b, err := io.ReadAll(r)
	if err != nil {
		return 0, "", err
	}
	s.mu.Lock()
	if s.files == nil {
		s.files = map[string][]byte{}
	}
	s.files[id] = b
	s.mu.Unlock()
	sum := sha256.Sum256(b)
	_ = s.p.do("keeper:put", ctx)
	return int64(len(b)), hex.EncodeToString(sum[:]), nil
}

func (s *probeStorage) Open(ctx context.Context, id string) (io.ReadSeekCloser, error) {
	s.mu.Lock()
	b := s.files[id]
	s.mu.Unlock()
	_ = s.p.do("keeper:open", ctx)
	return readSeekCloser{bytes.NewReader(b)}, nil
}

func (s *probeStorage) Delete(ctx context.Context, _ string) error {
	return s.p.do("keeper:delete", ctx)
}

// A Do of As(p) is the code that started it, whoever p is. Each point where z0 hands a context to code marks it with the code's owner: a plugin's
// Start, Prune, route, page (Pages and Session.Verify), Storage, handler (Func) and a Hook of its resource, the app's own code (its middleware too,
// whatever mark the context handed to ServeHTTP carried), the verifier given to WithAuth
// (core's mark, which owns no resource). A plugin's code through As(the app's owner) opens the Secrets of its own resources, never the app's; the
// app's own code opens the app's, never a plugin's; a plugin that owns neither reads neither; the verifier reads none, and no code reads the
// `secrets` of core's approval request. A Hook is its own resource's code, whatever Do wrote the record it is called for, and the write of a
// plugin's As(p) has no $request.handler.
// Law: Sealed.as_code_decides
// Law: Sealed.hook_opens_own
// Law: Sealed.foreign_code_blind
// Law: Sealed.plugin_as_app_principal_refused
func TestADoOfAsIsTheCodeThatStartedIt(t *testing.T) {
	t.Parallel()
	tuneOf(t).purgeEvery.Set(20 * time.Millisecond)
	t.Cleanup(func() { tuneOf(t).purgeEvery.Set(0) })
	p := newProbe()
	var seedHoard, seedKist string // the records the Match of keeper reads
	var matched sync.Map           // what the Match of keeper read, by name of the point
	st := &probeStorage{p: p}
	keeperH, keeperOpt := WithPlugin(Plugin{
		Name: "keeper", Schemas: []Interface{Hoard{}, Wick{}},
		Handler: Handler{
			Resources: []string{"vial"},
			Func:      func(ctx context.Context, _ http.Handler, _ Event) error { return p.do("keeper:func", ctx) },
			Match: func(ctx context.Context, req Request) []string {
				if seedHoard == "" || req.Op != OpCreate {
					return nil
				}
				r := ReaderFrom(ctx)
				h, _, _ := r.Get("hoard", seedHoard)
				k, _, _ := r.Get("kist", seedKist)
				doErr := Do(ctx, As(Principal{Actor: "ann"}), func(Tx) error { return nil }) // a Match runs no Do
				matched.Store("keeper:match", codeRead{model.CodeFrom(ctx), h["n"], k["pin"]})
				matched.Store("keeper:match:do", doErr != nil)
				return []string{"probe"} // no tag, no row for the handler
			},
		},
		Routes: []Route{
			{Method: http.MethodGet, Path: "/keeper/probe", ID: "keeper_probe", Public: true, Handler: p.route("keeper:route")},
			{Method: http.MethodGet, Path: "/login", ID: "keeper_login", Public: true, Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "login") })},
		},
		Pages:       func(http.Handler) http.Handler { return p.route("keeper:page") },
		PagesPrefix: "/app",
		Session: Session{Cookie: sidCookie, Login: "/login", Verify: func(ctx context.Context, tok string) (Principal, error) {
			if tok == "probe" {
				_ = p.do("keeper:verify", ctx)
			}
			return Principal{Actor: "ann", Kind: KindPerson, Audience: restAud}, nil
		}},
		Storage: st,
		Start:   func(ctx context.Context) error { return p.do("keeper:start", ctx) },
		Prune:   func(ctx context.Context) error { _ = p.do("keeper:prune", ctx); return nil },
	})
	_, spyOpt := WithPlugin(Plugin{
		Name:   "spy",
		Routes: []Route{{Method: http.MethodGet, Path: "/spy/probe", ID: "spy_probe", Public: true, Handler: p.route("spy:route")}},
		Start:  func(ctx context.Context) error { return p.do("spy:start", ctx) },
	})
	handlers := map[string][]string{} // the $request.handler of every question the rule of the wick was asked, by the name of the record
	asker := withSpy("wick", func(_ context.Context, req Request) {
		name := str(req.New["name"])
		if name == "" {
			name = str(req.Old["name"])
		}
		p.mu.Lock()
		handlers[name] = append(handlers[name], req.Handler)
		p.mu.Unlock()
	})
	verify := func(ctx context.Context, tok string) (Principal, error) {
		if tok == "probe" {
			_ = p.do("auth", ctx)
		}
		return Principal{Actor: "ann", Kind: KindPerson, Audience: restAud}, nil
	}
	mw := WithMiddleware(func(next http.Handler) http.Handler { // the app's own code, whatever mark the context it was handed carried
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("X-Probe") == "middleware" {
				_ = p.do("app:middleware", r.Context())
			}
			next.ServeHTTP(w, r)
		})
	})
	f := newAuth(t, verify, []Interface{Kist{}, Hoard{}, Vial{}, Wick{}, Lamp{}, Claim{}}, withTuning(tuneOf(t)), keeperOpt, spyOpt, asker, mw)
	appCtx := f.app.Context(t.Context())

	// the app's own code, and a Do as the handler of keeper
	if err := p.do("app", appCtx); err != nil {
		t.Fatalf("the app's own Do: %v", err)
	}
	err := Do(appCtx, AsHandler(keeperH), func(tx Tx) error { return p.read("keeper:handler", tx) })
	if err != nil {
		t.Fatalf("a Do as the handler of keeper: %v", err)
	}
	err = Do(appCtx, As(Principal{Actor: "ann", Kind: KindPerson}), func(tx Tx) error {
		h, err := tx.Create("hoard", map[string]any{"name": "seed", "n": "H-seed"})
		if err != nil {
			return err
		}
		k, err := tx.Create("kist", map[string]any{"name": "seed", "pin": "K-seed"})
		seedHoard, seedKist = str(h["id"]), str(k["id"])
		return err
	})
	if err != nil {
		t.Fatal(err)
	}

	// the other points, each driven by a request or by the app's own loop
	for path, want := range map[string]int{"/keeper/probe": 200, "/spy/probe": 200} {
		if w := f.do("GET", path); w.Code != want {
			t.Errorf("GET %s: %d %s", path, w.Code, w.Body)
		}
	}
	if w := f.do("GET", "/app/x", hdrs(fetchSame, cookieOf("probe"))...); w.Code != 200 {
		t.Errorf("a page with the session of the probe: %d %s", w.Code, w.Body)
	}
	if w := f.do("GET", "/vials", bearerOf("probe")...); w.Code != 200 {
		t.Errorf("a request with the token of the probe: %d %s", w.Code, w.Body)
	}
	// a program that embeds the App hands ServeHTTP a context kept from a plugin's code: the mark is set again to the app's
	marked := httptest.NewRequestWithContext(model.WithCode(t.Context(), "keeper"), "GET", "/vials", nil)
	marked.Host = "localhost"
	marked.Header.Set("X-Probe", "middleware")
	marked.Header.Set("Authorization", bearerOf("rest")[1])
	f.app.ServeHTTP(httptest.NewRecorder(), marked)
	if w := f.send(t, "/vials", `{"name":"v"}`, bearerOf("rest")...); w.Code != 201 {
		t.Fatalf("a vial: %d %s", w.Code, w.Body)
	}
	png := "\x89PNG\r\n\x1a\n"
	up := httptest.NewRequest("POST", "/claims/receipt/upload", strings.NewReader(png))
	up.Host = "localhost"
	up.Header.Set("Content-Type", "image/png")
	up.Header.Set("Authorization", bearerOf("rest")[1])
	w := httptest.NewRecorder()
	f.app.ServeHTTP(w, up)
	var file struct{ ID string }
	if err := json.Unmarshal(w.Body.Bytes(), &file); w.Code != 201 || err != nil {
		t.Fatalf("upload: %d %s", w.Code, w.Body)
	}
	var claim struct{ ID string }
	c := f.send(t, "/claims", `{"title":"t","receipt":"`+file.ID+`"}`, bearerOf("rest")...)
	if err := json.Unmarshal(c.Body.Bytes(), &claim); c.Code != 201 || err != nil {
		t.Fatalf("claim: %d %s", c.Code, c.Body)
	}
	if w := f.do("GET", "/claims/"+claim.ID+"/receipt/download", bearerOf("rest")...); w.Code != 200 || w.Body.String() != png {
		t.Errorf("download: %d %q", w.Code, w.Body)
	}
	// the Delete of the plugin's Storage, called as the sweep calls it
	if err := newConfig([]Option{keeperOpt}).storage.Delete(appCtx, "x"); err != nil {
		t.Errorf("the Delete of keeper's Storage: %v", err)
	}
	for _, name := range []string{"keeper:func", "keeper:prune"} {
		eventually(t, name+" ran", func() bool { return p.has(name) })
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	for name, err := range p.errs {
		if err != nil {
			t.Errorf("%s: its Do failed: %v", name, err)
		}
	}
	hoardOf, kistOf := func(n string) any { return "H-" + n }, func(n string) any { return "K-" + n }
	for name, want := range map[string]codeRead{
		"app":            {"", nil, kistOf("app")},                   // the app's own code opens the app's Secrets, not a plugin's
		"app:middleware": {"", nil, kistOf("app:middleware")},        // a middleware is the app's, whatever mark the context of ServeHTTP had
		"keeper:page":    {"keeper", hoardOf("keeper:page"), nil},    // the handler Pages returns is the plugin's
		"keeper:handler": {"keeper", hoardOf("keeper:handler"), nil}, // a Do as keeper's handler
		"keeper:start":   {"keeper", hoardOf("keeper:start"), nil},   // a plugin's code through As(p): its own Secrets, never the app's
		"keeper:prune":   {"keeper", hoardOf("keeper:prune"), nil},
		"keeper:route":   {"keeper", hoardOf("keeper:route"), nil},
		"keeper:func":    {"keeper", hoardOf("keeper:func"), nil},
		"keeper:verify":  {"keeper", hoardOf("keeper:verify"), nil},
		"keeper:put":     {"keeper", hoardOf("keeper:put"), nil},
		"keeper:open":    {"keeper", hoardOf("keeper:open"), nil},
		"keeper:delete":  {"keeper", hoardOf("keeper:delete"), nil},
		"spy:start":      {"spy", nil, nil}, // a plugin that owns neither resource reads neither
		"spy:route":      {"spy", nil, nil},
		"auth":           {model.NoOwner, nil, nil}, // the verifier given to WithAuth: core's mark, which owns no resource
	} {
		got, ok := p.got[name]
		if !ok {
			t.Errorf("%s: the point read nothing", name)
			continue
		}
		if got != want {
			t.Errorf("%s: code %q read hoard %v and kist %v, want code %q hoard %v kist %v", name, got.code, got.hoard, got.kist, want.code, want.hoard, want.kist)
		}
		if s := p.secs[name]; s != nil {
			t.Errorf("%s: a Do read the secrets of an approval request: %v", name, s)
		}
		// the Hook of each owner, nested in that Do, is its own resource's code whatever code wrote the record
		if w, ok := hookSeen.Load("wick:" + name); !ok || w != (codeRead{"keeper", hoardOf(name), nil}) {
			t.Errorf("%s: the Hook of keeper's wick read %v (%v), want keeper's code with its hoard and no kist", name, w, ok)
		}
		if l, ok := hookSeen.Load("lamp:" + name); !ok || l != (codeRead{"", nil, kistOf(name)}) {
			t.Errorf("%s: the Hook of the app's lamp read %v (%v), want the app's code with its kist and no hoard", name, l, ok)
		}
		// $request.handler of the write of a plugin's (or the app's) As(p) is empty, of a handler's own Do its name
		wantHandler := ""
		if name == "keeper:handler" {
			wantHandler = "keeper"
		}
		if len(handlers[name]) == 0 {
			t.Errorf("%s: the rule of the wick was asked of no request", name)
			continue
		}
		for _, h := range handlers[name] {
			if h != wantHandler {
				t.Errorf("%s: $request.handler is %q, want %q", name, h, wantHandler)
			}
		}
	}
	// the Match of keeper reads as keeper's code, and runs no Do
	if m, ok := matched.Load("keeper:match"); !ok || m != (codeRead{"keeper", "H-seed", nil}) {
		t.Errorf("the Match of keeper read %v (%v), want keeper's code with its hoard and no kist", m, ok)
	}
	if refused, _ := matched.Load("keeper:match:do"); refused != true {
		t.Errorf("a Do inside a Match: refused %v, want true", refused)
	}
}

// Two different plugins that list one resource in their Schemas are refused at the start, exit 2, whether or not the resource has a Secret
// field, naming the resource and both plugins; a plugin that lists a type twice is one owner.
// Law: Sealed.one_owner
// Law: Sealed.sealed_only_check_hook_mixes
func TestTwoPluginsThatListOneResourceAreRefused(t *testing.T) {
	t.Parallel()
	for name, s := range map[string]Interface{"a Secret field": Hoard{}, "no Secret field": Vial{}} {
		_, one := WithPlugin(Plugin{Name: "one", Schemas: []Interface{s}})
		_, two := WithPlugin(Plugin{Name: "two", Schemas: []Interface{s}})
		res, _, _ := resourceOf(s)
		check := func(how string, code int, msg string) {
			t.Helper()
			if code != 2 {
				t.Errorf("%s, %s: exit %d, want 2: %s", name, how, code, msg)
			}
			for _, want := range []string{`"` + res.Name + `"`, `"one"`, `"two"`} {
				if !strings.Contains(msg, want) {
					t.Errorf("%s, %s: %q does not name %s", name, how, msg, want)
				}
			}
		}
		_, err := New([]Interface{Dept{}}, one, two)
		if err == nil {
			t.Fatalf("%s: New starts", name)
		}
		check("New", exitCode(err), err.Error())
		var out, errs syncBuffer
		code := run(t.Context(), []string{"ddl"}, envOf(), nil, &out, &errs, []Interface{Dept{}}, one, two)
		check("ddl", code, errs.String())
		if _, err := New([]Interface{Dept{}}, two, one); err == nil || !strings.Contains(err.Error(), `"two" and "one"`) {
			t.Errorf("%s: the other order: %v, want both named in the order given", name, err)
		}
		_, twice := WithPlugin(Plugin{Name: "twice", Schemas: []Interface{s, s}})
		if err := newConfig([]Option{twice}).ownerFault(); err != nil {
			t.Errorf("%s: one plugin that lists the type twice is refused as two owners: %v", name, err)
		}
	}
}

// The app lists the type of a plugin: the plugin stays its owner (one plugin, so no refusal), and a second plugin that lists it too is refused.
func TestAnAppsTypeKeepsOnePluginsOwnership(t *testing.T) {
	t.Parallel()
	_, one := WithPlugin(Plugin{Name: "one", Schemas: []Interface{Hoard{}}})
	_, two := WithPlugin(Plugin{Name: "two", Schemas: []Interface{Hoard{}}})
	if err := newConfig([]Option{one}).ownerFault(); err != nil {
		t.Errorf("one plugin: %v", err)
	}
	if _, err := New([]Interface{Hoard{}}, one, two); err == nil || exitCode(err) != 2 {
		t.Errorf("the app and two plugins list a hoard: %v", err)
	}
}

// MyHoard replaces keeper's Hoard under another name; keeperHoard lets a type of a test embed Hoard under its own name.
type (
	MyHoard     struct{ Hoard }
	keeperHoard = Hoard
)

// An app type that replaces a plugin's type keeps its name: one of another name (my_hoard for keeper's hoard) is refused at the start, exit 2,
// naming the app's type and the plugin's, their resources and the plugin, once though the plugin lists the type twice.
// Law: Sealed.one_owner
func TestARenamedReplacementOfAPluginsTypeIsRefused(t *testing.T) {
	t.Parallel()
	_, keeper := WithPlugin(Plugin{Name: "keeper", Schemas: []Interface{Hoard{}, Hoard{}}})
	want := `the app's type z0.MyHoard (resource "my_hoard") embeds the type z0.Hoard (resource "hoard") of the plugin "keeper" under another name`
	_, err := New([]Interface{MyHoard{}}, keeper)
	if err == nil || exitCode(err) != 2 || strings.Count(err.Error(), want) != 1 {
		t.Errorf("New: %v (exit %d), want one refusal, exit 2: %s", err, exitCode(err), want)
	}
	var out, errs syncBuffer
	if code := run(t.Context(), []string{"ddl"}, envOf(), nil, &out, &errs, []Interface{MyHoard{}}, keeper); code != 2 || !strings.Contains(errs.String(), want) {
		t.Errorf("ddl: exit %d %q, want 2: %s", code, errs.String(), want)
	}
	// a plugin that lists a pointer: the same words, the hint included
	_, byPointer := WithPlugin(Plugin{Name: "keeper", Schemas: []Interface{&Hoard{}}})
	for _, app := range []Interface{MyHoard{}, &MyHoard{}, PtrHoard{&Hoard{}}} {
		wants := []string{want, "; name it Hoard"}
		if _, ptr := app.(PtrHoard); ptr {
			wants[0] = `the app's type z0.PtrHoard (resource "ptr_hoard") embeds the type z0.Hoard (resource "hoard") of the plugin "keeper"`
		}
		if _, err := New([]Interface{app}, byPointer); err == nil || exitCode(err) != 2 || !strings.Contains(err.Error(), wants[0]) || !strings.HasSuffix(err.Error(), wants[1]) {
			t.Errorf("New with %T: %v, want %q", app, err, wants)
		}
	}
}

// PtrHoard embeds a pointer to the plugin's type; DeepHoard has one at depth two; PlainHoard embeds one to a type with no method.
type (
	PtrHoard   struct{ *Hoard }
	DeepHoard  struct{ PtrHoard }
	PlainHoard struct {
		Hoard
		*Methodless
	}
	Methodless struct{}
)

// A schema whose embedded pointer is nil is refused at the start, naming the type and the pointer: its promoted methods would panic. It is one of
// the app or of a plugin, at any depth, and whether or not a plugin lists the embedded type; with a value in the pointer it is a resource.
func TestANilEmbeddedPointerIsRefusedAtTheStart(t *testing.T) {
	t.Parallel()
	_, keeper := WithPlugin(Plugin{Name: "keeper", Schemas: []Interface{Hoard{}}})
	_, holder := WithPlugin(Plugin{Name: "holder", Schemas: []Interface{PtrHoard{}}})
	for name, c := range map[string]struct {
		app  Interface
		opts []Option
		want string
	}{
		"the app's":              {PtrHoard{}, nil, "z0: schema z0.PtrHoard: the embedded *z0.Hoard is nil"},
		"a nil pointer to it":    {(*PtrHoard)(nil), nil, "z0: schema z0.PtrHoard: the embedded *z0.Hoard is nil"},
		"at depth two":           {DeepHoard{}, nil, "z0: schema z0.DeepHoard: the embedded *z0.Hoard is nil"},
		"of a plugin's type":     {PtrHoard{}, []Option{keeper}, "z0: schema z0.PtrHoard: the embedded *z0.Hoard is nil"},
		"in a plugin's own list": {Kist{}, []Option{holder}, "z0: schema z0.PtrHoard: the embedded *z0.Hoard is nil"},
	} {
		if _, err := New([]Interface{c.app}, c.opts...); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", name, err, c.want)
		}
	}
	for _, s := range []Interface{PtrHoard{&Hoard{}}, DeepHoard{PtrHoard{&Hoard{}}}, PlainHoard{}} { // a nil pointer that gives no method harms nothing
		if r, _, err := resourceOf(s); err != nil || len(r.Fields) == 0 {
			t.Errorf("%T with a value: %v, %d fields", s, err, len(r.Fields))
		}
	}
}

// An app type of the plugin type's name that embeds it replaces it and stays the plugin's: a Do as keeper's handler opens its Secret, the app's
// own code does not.
// Law: Sealed.one_owner
// Law: Sealed.foreign_code_blind
func TestASameNameReplacementStaysThePluginsOwn(t *testing.T) {
	t.Parallel()
	type Hoard struct{ keeperHoard }
	keeperH, keeper := WithPlugin(Plugin{Name: "keeper", Schemas: []Interface{keeperHoard{}}})
	schemas := []Interface{Hoard{}, Kist{}}
	a, _ := postgresAppEnv(t, envOf(), schemas, append(allowTables(schemas...), keeper)...)
	ctx := a.Context(t.Context())
	var id string
	err := Do(ctx, AsHandler(keeperH), func(tx Tx) error {
		r, err := tx.Create("hoard", map[string]any{"name": "h", "n": "H-1"})
		id = str(r["id"])
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	for as, want := range map[string]any{"keeper": "H-1", "app": nil} {
		auth := As(Principal{Actor: "ann", Kind: KindPerson})
		if as == "keeper" {
			auth = AsHandler(keeperH)
		}
		var n any
		if err := Do(ctx, auth, func(tx Tx) error { got, _, err := tx.Get("hoard", id); n = got["n"]; return err }); err != nil || n != want {
			t.Errorf("the %s's code read the hoard's Secret %v (%v), want %v", as, n, err, want)
		}
	}
}

// OwnerResolve runs as the handler of its plugin (its Tx is the handler's): its Get opens the plugin's own Secrets and the app's none.
func TestOwnerResolveIsItsPluginsCode(t *testing.T) {
	t.Parallel()
	p := newProbe()
	_, keeperOpt := WithPlugin(Plugin{
		Name: "keeper", Schemas: []Interface{Hoard{}, Wick{}},
		OwnerKey: func(owner string) (string, error) { return strings.ToLower(owner), nil },
		OwnerResolve: func(tx Tx, key string) (string, error) {
			if err := p.read("owner", tx); err != nil {
				p.failed("owner", err)
				return "", err
			}
			return "id-" + key, nil
		},
	})
	schemas := []Interface{Kist{}, Hoard{}, Wick{}, Lamp{}}
	if testdb.Protected() {
		opts := append(allowAllSeed(schemas), keeperOpt)
		a, err := newEnv(envOf("Z0_OWNER", "Bob"), schemas, append(opts, pgStore(t, schemas, opts...))...)
		if err == nil {
			a.Close()
			t.Fatal("accepted a custom resolver")
		}
		if !strings.Contains(err.Error(), "custom OwnerResolve") || len(p.got) != 0 {
			t.Fatal(err)
		}
		return
	}
	postgresAppEnv(t, envOf("Z0_OWNER", "Bob"), schemas, keeperOpt)
	if err := p.errs["owner"]; err != nil {
		t.Fatalf("OwnerResolve: %v", err)
	}
	hoard, kist := "H-owner", "K-owner"
	if got, ok := p.got["owner"]; !ok || got != (codeRead{"keeper", hoard, nil}) || p.secs["owner"] != nil {
		t.Errorf("OwnerResolve read %v (%v) and the secrets %v of an approval request: want keeper's code, its hoard %v, no kist %v and no secrets", got, ok, p.secs["owner"], hoard, kist)
	}
}

// A flow step reads a record as a client's get does: it never carries a Secret, and a definition that names one is refused at the save (the
// refusals of TestSaveRefusals). The run reads a refund request whose pin is a Secret, and an approval request whose `secrets` is core's sealed
// field (Sealed Go-must 13: the flow engine's mark owns no resource); no row of the run, the steps or the outbox holds either value, and a
// definition that keeps the `secrets` of the approval request as an output is refused at the save.
// Law: Secret.outputs_independent_of_secrets
// Law: Sealed.foreign_code_blind
func TestAFlowStepNeverReadsASecret(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		const pin, digest = "PIN-FLOW-0461", "DIGEST-FLOW-0461"
		w := worldOf(t, mk, []Interface{Refund{}, RefundRequest{}}, owned, withOpenFlowRules(), withOpenFlowRules(model.ResApprovalRequest), asAnnUnlessOwner)
		activate(t, w.app, "", RefundRequest{}, refundRows(""))
		rid := w.make("/refund_requests", `{"amount":7,"pin":"`+pin+`"}`)
		ask := model.NewID()
		sealed, err := testKeys.SealValue(model.ResApprovalRequest, "secrets", ask, map[string]any{"pin": digest})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.pool.Exec(t.Context(), `INSERT INTO approval_requests (id, version, created_at, updated_at, operation, resource, record_id, input, secrets, authors, expires_at, status)
			VALUES ($1, 1, now(), now(), 'create', 'refund_request', NULL, '{"pin":true}'::jsonb, $2, '[]', now() + interval '1 day', 'open')`, ask, sealed); err != nil {
			t.Fatal(err)
		}
		look := `{"stepId":"look","operationId":"get_refund_request","parameters":{"id":"` + rid + `"},"outputs":{"amt":"$response.body#/amount"}}`
		asked := `{"stepId":"asked","operationId":"get_approval_request","parameters":{"id":"` + ask + `"},"outputs":{"st":"$response.body#/status"}}`
		if code, m := w.call("POST", "/flow_versions", `{"flow_id":"`+w.make("/flows", `{"name":"keeps"}`)+`","definition":`+defOf(strings.Replace(asked, "/status", "/secrets", 1))+`}`); code != 422 || !strings.Contains(fmt.Sprint(m), "secret_field") {
			t.Errorf("a definition that keeps the secrets of an approval request: %d %v, want 422 secret_field", code, m)
		}
		fid, vid := w.flow("look", defOf(look, asked))
		w.rows(fid)
		activate(t, w.app, "", RefundRequest{}, refundRows(fid))
		run := w.startIn(nil, fid, vid, "bob", "", "k1")
		if got := w.ends(run); got != fl.RunCompleted {
			t.Fatalf("the run is %s: %v", got, w.steps(run))
		}
		w.quiet()
		if st := w.steps(run)["asked"]; !strings.Contains(fmt.Sprint(st), "open") {
			t.Errorf("the step read no approval request: %v", st)
		}
		for _, path := range []string{"/flow_runs/" + run, "/flow_steps?flow_run_id=" + run, "/refund_requests/" + rid} {
			if code, _, b := hdo(t, "GET", w.base+path, ""); code != 200 || strings.Contains(b, pin) || strings.Contains(b, `"pin"`) || strings.Contains(b, digest) {
				t.Errorf("GET %s: %d %s", path, code, b)
			}
		}
		for _, v := range []string{pin, digest} {
			var n int
			if err := w.pool.QueryRow(t.Context(), `SELECT count(*) FROM z0_outbox x WHERE strpos(x::text, $1) > 0`, v).Scan(&n); err != nil || n != 0 {
				t.Errorf("the outbox holds %s in %d rows (%v)", v, n, err)
			}
		}
	})
}

// A Hook of a core resource carries core's mark: no app or plugin can attach one, because a type named as a core resource is refused as a second
// resource of that name (the only way a schema type gives a resource its Hook is its own Hook method, and core's types are not exported).
type Decision struct{ Schema }

func (Decision) Fields() []Field { return []Field{String("name").MaxLen(20)} }
func (Decision) Hook() Hook {
	return func(context.Context, Request, map[string]any) error { return nil }
}

type ApprovalRequest struct{ Schema }

func (ApprovalRequest) Fields() []Field { return []Field{String("name").MaxLen(20)} }
func (ApprovalRequest) Hook() Hook {
	return func(context.Context, Request, map[string]any) error { return nil }
}

func TestNoAppOrPluginAttachesAHookToACoreResource(t *testing.T) {
	t.Parallel()
	_, plug := WithPlugin(Plugin{Name: "plug", Schemas: []Interface{ApprovalRequest{}}})
	decision, request := `resource "decision": name or plural "decisions" already used`, `resource "approval_request": name or plural "approval_requests" already used`
	for name, c := range map[string]struct {
		schemas []Interface
		opts    []Option
		want    string
	}{
		"an app's decision":            {[]Interface{Decision{}}, nil, decision},
		"an app's approval request":    {[]Interface{ApprovalRequest{}}, nil, request},
		"a plugin's approval request":  {[]Interface{Dept{}}, []Option{plug}, request},
		"both an app's and a plugin's": {[]Interface{ApprovalRequest{}}, []Option{plug}, request},
	} {
		_, err := New(c.schemas, c.opts...)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want the refusal of a name already used: %s", name, err, c.want)
		}
	}
}

// ---- seal_values ----

// Locket is one resource through the releases that make a field with values a Secret (docs/schema.md, "A field that has values becomes a Secret").
type Locket struct {
	Schema
	release string
}

func (s Locket) Fields() []Field {
	name, status := String("name").MaxLen(20), Enum("status").Values("open", "approved").Default("open")
	switch s.release {
	case "the mistake":
		return []Field{name, status, String("note").MaxLen(200).Optional().Secret()}
	case "both":
		return []Field{
			name, status,
			String("note").MaxLen(200).Optional(),
			String("secret_note").MaxLen(200).Optional().Secret(),
		}
	case "the end":
		return []Field{name, status, String("secret_note").MaxLen(200).Optional().Secret()}
	case "taken off":
		return []Field{name, status, String("secret_note").MaxLen(200).Optional()}
	}
	return []Field{name, status, String("note").MaxLen(200).Optional()}
}

func (Locket) Actions() []Action {
	return []Action{Act("approve").Sets("status", "approved").From("open")}
}

// sealNotes moves the note of every locket into its sealed field, a hundred to a transaction.
func sealNotes(ctx context.Context, app *App, as Principal) error {
	for left := true; left; {
		err := Do(app.Context(ctx), As(as), func(tx Tx) error {
			notes, err := tx.List("locket", 100, NotNull("note"))
			if err != nil {
				return err
			}
			for _, n := range notes {
				if _, err := tx.Patch("locket", n["id"].(string), map[string]any{"secret_note": n["note"], "note": nil}); err != nil {
					return err
				}
			}
			left = len(notes) > 0
			return nil
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// sealAside runs offline. Only the operator touches the separate recovery table.
func sealAside(ctx context.Context, app *App, as Principal, recovery *pgxpool.Pool) error {
	for {
		rows, err := recovery.Query(ctx, `SELECT a.id::text, a.note, i.note IS NULL
   FROM aside.lockets_note a JOIN lockets i USING (id)
   WHERE i.deleted_at IS NULL LIMIT 100`)
		if err != nil {
			return err
		}
		notes, err := pgx.CollectRows(rows, pgx.RowToStructByPos[struct {
			ID, Text string
			Free     bool
		}])
		if err != nil || len(notes) == 0 {
			return err
		}
		err = Do(app.Context(ctx), As(as), func(tx Tx) error {
			for _, n := range notes {
				if !n.Free {
					continue
				}
				if _, err := tx.Patch("locket", n.ID, map[string]any{"note": n.Text}); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			return err
		}
		// A restart after the commit sees a sealed note and skips it.
		for _, n := range notes {
			if _, err := recovery.Exec(ctx, `DELETE FROM aside.lockets_note WHERE id=$1`, n.ID); err != nil {
				return err
			}
		}
	}
}

// A database of the release before the checks, where a field with values became a Secret: old text, and beside it what was sealed since. By the way that
// docs/schema.md gives, word for word, each opens as it was written, what was sealed is not sealed twice, and at no moment does an answer have the old text.
func TestASecretThatHoldsPlainTextIsMadeWhole(t *testing.T) {
	t.Parallel()
	pgtest.Own(t)
	const plain, page, at = "PLAIN-NOTE-0461", "docs/schema.md", "\n#### A Secret that holds plain text\n"
	dir, dev, u := filepath.Join(t.TempDir(), "migrations"), envOf("Z0_DEV_DATABASE_URL", scratch(t)), scratch(t)
	schemas := []Interface{Locket{release: "the mistake"}}
	opts := append(allowTables(schemas[0]), withTuning(tuneOf(t)), asAnn)
	migrate := func(args ...string) string {
		t.Helper()
		code, out, errs := do(t, dev, schemas, append([]string{"migrate", args[0], "-dir", dir}, args[1:]...)...)
		if code != 0 {
			t.Fatalf("migrate %v: %d %s", args, code, errs)
		}
		return strings.TrimSpace(out)
	}
	read := func(file string) string {
		t.Helper()
		b, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	write := func(file, text string) {
		t.Helper()
		if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		migrate("hash")
	}

	// the tables as the release before made them, with no check of a seal, and its program
	first := migrate("diff", "a_first")
	older := regexp.MustCompile(`,\n  CONSTRAINT "\w+_sealed" CHECK [^\n]*?::text\)`).ReplaceAllString(read(first), "")
	if strings.Contains(older, "_sealed") || older == read(first) {
		t.Fatalf("the tables of the release before:\n%s", older)
	}
	write(first, older)
	exec(t, u, older)
	c := newConfig(opts)
	rs, err := c.resources(schemas)
	if err != nil {
		t.Fatal(err)
	}
	var said syncBuffer
	before, err := newApp(t.Context(), rs, envOf("DATABASE_URL", u, "Z0_OWNER", "ann", "Z0_SCHEMA_CHECK", "warn"), &said, c)
	if err != nil {
		t.Fatal(err)
	}
	after(t, before.Close)
	url := serveApp(t, before)
	send := func(url, method, id, body string) (int, string) {
		t.Helper()
		_, h, _ := hdo(t, "GET", url+"/lockets/"+id, "")
		c, _, b := hdo(t, method, url+"/lockets/"+id, body, "If-Match", h.Get("ETag"), "Content-Type", "application/merge-patch+json")
		return c, b
	}
	ids := map[string]string{}
	for _, name := range []string{"sealed", "plain", "late", "deleted", "bare"} {
		ids[name] = mkRec(t, url, "lockets", `{"name":"`+name+`"}`)
	}
	if c, b := send(url, "PATCH", ids["sealed"], `{"note":"SEALED-SINCE"}`); c != 200 {
		t.Fatalf("a note that is sealed: %d %s", c, b)
	}
	if c, b := send(url, "DELETE", ids["deleted"], ""); c/100 != 2 {
		t.Fatalf("the delete: %d %s", c, b)
	}
	exec(t, u, `UPDATE lockets SET note = '`+plain+`' WHERE name IN ('plain', 'late', 'deleted')`)
	silent := func(when, url string) {
		t.Helper()
		for _, path := range []string{"", "?include_deleted=true", "/" + ids["plain"], "/" + ids["late"]} {
			for _, accept := range []string{"application/json", "application/vnd.z0+json"} {
				if c, _, b := hdo(t, "GET", url+"/lockets"+path, "", "Accept", accept); c != 200 || strings.Contains(b, plain) || strings.Contains(b, `"note":"`) {
					t.Errorf("%s, GET %q: %d %s", when, path, c, b)
				}
			}
		}
	}
	silent("before", url)
	if c, _ := send(url, "PATCH", ids["plain"], `{"name":"x"}`); c != 500 {
		t.Errorf("a change of a record with old text is %d, want the 500 that the page speaks of", c)
	}

	// the migration that is refused, and the same with the SQL of the page at its head
	file := migrate("diff", "b_sealed")
	conn, err := pgx.Connect(t.Context(), u)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close(context.Background()) }()
	if _, err := conn.Exec(t.Context(), read(file)); err == nil || !strings.Contains(err.Error(), "violated by some row") {
		t.Fatalf("the migration over old text: %v", err)
	}
	seal := `SELECT note FROM lockets WHERE id = '` + ids["sealed"] + `'`
	was := oneText(t, u, seal)
	write(file, docBlock(t, page, at, "sql", "invoices", "lockets")+read(file))
	exec(t, u, read(file))
	migrate("check")
	if now := oneText(t, u, seal); now != was {
		t.Errorf("what was sealed is touched: %s, was %s", now, was)
	}
	if n := countOf(t, u, `SELECT count(*) FROM aside.lockets_note WHERE note = '`+plain+`'`); n != 3 || countOf(t, u, `SELECT count(*) FROM lockets WHERE note = '`+plain+`'`) != 0 {
		t.Errorf("%d notes are put aside, want 3 and none left", n)
	}
	silent("after the migration, the version before", url)
	if c, b := send(url, "PATCH", ids["late"], `{"note":"WRITTEN-LATER"}`); c != 200 {
		t.Errorf("the version before changes such a record: %d %s", c, b)
	}
	next, err := port(t, u, "ann", schemas, opts...)
	if err != nil {
		t.Fatalf("the new version: %v", err)
	}
	url = serveApp(t, next)
	silent("the new version", url)

	recovery, err := pgxpool.New(t.Context(), u)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(recovery.Close)
	// the program of the page
	program := docBlock(t, page, "\n**2. Seal it,** right after the new version has started", "", "z0.", "", "invoice", "locket")
	if n := strings.Count(strings.ReplaceAll(read("secret_test.go"), "\t", ""), strings.ReplaceAll(program, "\t", "")); n != 1 {
		t.Errorf("the program of the page is not what this test runs (%d times):\n%s", n, program)
	}
	ann := Principal{Actor: "ann", Kind: KindPerson}
	holds := func(want map[string]any) {
		t.Helper()
		for name, note := range want {
			if rec, err := opened(t, next, "locket", ids[name]); err != nil || rec["note"] != note {
				t.Errorf("the note of %q is %v, want %v (%v)", name, rec["note"], note, err)
			}
		}
	}
	for range 2 { // it can be run again
		if err := sealAside(t.Context(), next, ann, recovery); err != nil {
			t.Fatal(err)
		}
		holds(map[string]any{"sealed": "SEALED-SINCE", "plain": plain, "late": "WRITTEN-LATER", "deleted": nil, "bare": nil})
	}
	silent("sealed", url)
	left := `SELECT count(*) FROM aside.lockets_note`
	if n := countOf(t, u, left); n != 1 {
		t.Errorf("%d notes are left, want that of the deleted one", n)
	}
	if err := Do(next.Context(t.Context()), As(ann), func(tx Tx) error { _, err := tx.Restore("locket", ids["deleted"]); return err }); err != nil {
		t.Fatal(err)
	}
	if err := sealAside(t.Context(), next, ann, recovery); err != nil || countOf(t, u, left) != 0 {
		t.Errorf("after the restore: %d are left (%v)", countOf(t, u, left), err)
	}
	holds(map[string]any{"deleted": plain})
	if s := oneText(t, u, `SELECT string_agg(s::text, ' ') FROM lockets s`); strings.Contains(s, plain) {
		t.Errorf("the table still has the old text: %s", s)
	}
	const drop = "DROP SCHEMA aside CASCADE;"
	if !strings.Contains(read(page), "`"+drop+"`") {
		t.Error("the page does not give the last statement")
	}
	write(filepath.Join(dir, "99990101000000_drop.sql"), drop+"\n")
	exec(t, u, drop)
	migrate("check")
	if out := migrate("diff", "again"); out != "no changes" {
		t.Errorf("a diff after it writes %s", out)
	}
	if c, b := send(url, "PATCH", ids["plain"], `{"name":"new"}`); c != 200 || strings.Contains(b, plain) {
		t.Errorf("a change of the record: %d %s", c, b)
	}
}

// Whoever writes Secret() on a field that has values is stopped by the migration, which leaves the database as it was, and the check and the start of the
// program name what is missing; nothing says the value. By the way that docs/schema.md gives, word for word, the records keep their notes, sealed, and are
// patched, approved and deleted.
func TestAFieldWithValuesBecomesASecret(t *testing.T) {
	t.Parallel()
	pgtest.Own(t)
	const plain = "PLAIN-NOTE-0461"
	dir, dev := filepath.Join(t.TempDir(), "migrations"), envOf("Z0_DEV_DATABASE_URL", scratch(t))
	u := scratch(t)
	program := func(release string) ([]Interface, []Option) {
		s := []Interface{Locket{release: release}}
		return s, append(allowTables(s[0]), withTuning(tuneOf(t)), asAnn)
	}
	// diff is the text of the file that migrate diff writes for release, "" for none
	diff := func(release, name string) string {
		t.Helper()
		s, _ := program(release)
		code, out, errs := do(t, dev, s, "migrate", "diff", "-dir", dir, name)
		if out = strings.TrimSpace(out); code == 0 && out == "no changes" {
			return ""
		}
		b, err := os.ReadFile(out)
		if code != 0 || err != nil {
			t.Fatalf("migrate diff of %s: %d %s %v", release, code, errs, err)
		}
		return string(b)
	}
	start := func(release string) (*App, string, error) {
		t.Helper()
		s, opts := program(release)
		a, err := port(t, u, "ann", s, opts...)
		if err != nil {
			return nil, "", err
		}
		return a, serveApp(t, a), nil
	}
	check := func(release string) string {
		t.Helper()
		s, opts := program(release)
		code, out, errs := lookOnly(t, u, "ann", s, opts...)
		if code != 0 {
			t.Fatalf("check: exit %d %q %q", code, out, errs)
		}
		return out
	}
	exec(t, u, diff("", "a_first"))
	a, url, err := start("")
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for i := range 4 {
		ids = append(ids, mkRec(t, url, "lockets", fmt.Sprintf(`{"name":"n%d","note":"%s"}`, i, plain)))
	}
	bare := mkRec(t, url, "lockets", `{"name":"bare"}`)
	a.Close()

	// the mistake
	wrong := diff("the mistake", "b_wrong")
	if !strings.Contains(wrong, `ADD CONSTRAINT "lockets_note_sealed"`) {
		a, url, err := start("the mistake")
		if err != nil {
			t.Fatal(err)
		}
		defer a.Close()
		c, _, b := hdo(t, "PATCH", url+"/lockets/"+ids[0], `{"name":"x"}`, "Content-Type", "application/merge-patch+json", "If-Match", `"1.z0"`)
		t.Fatalf("migrate diff writes no check: %q; check says %q; the program starts, and a patch of an old record is %d %s; the column holds %q", wrong, check("the mistake"), c, b,
			oneText(t, u, `SELECT note FROM lockets WHERE id = '`+ids[0]+`'`))
	}
	conn, err := pgx.Connect(t.Context(), u)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close(context.Background()) }()
	tables := func() string {
		return oneText(t, u, `SELECT string_agg(concat_ws(' ', attrelid::regclass, attname, atttypid::regtype, attnotnull), ',' ORDER BY attrelid, attnum) || (SELECT string_agg(conname, ',' ORDER BY conname) FROM pg_constraint
			WHERE connamespace = 'public'::regnamespace) FROM pg_attribute WHERE attnum > 0 AND attrelid IN (SELECT oid FROM pg_class WHERE relnamespace = 'public'::regnamespace AND relkind = 'r')`)
	}
	rows, was := ledger(t, u), tables()
	_, err = conn.Exec(t.Context(), wrong)
	pe, ok := errors.AsType[*pgconn.PgError](err)
	if !ok || pe.Code != "23514" || pe.ConstraintName != "lockets_note_sealed" || strings.Contains(fmt.Sprintf("%+v", *pe), plain) {
		t.Errorf("the migration over plain text: %+v", err)
	}
	if ledger(t, u) != rows || tables() != was {
		t.Errorf("the migration that failed left something:\n%s\nwas\n%s", tables(), was)
	}
	const missing = `the check "lockets_note_sealed" of table "lockets" is missing`
	if out := check("the mistake"); !strings.Contains(out, "the start is refused until they are: "+missing) || strings.Count(out, "`<app> migrate diff NAME` writes the check") != 1 || strings.Contains(out, plain) {
		t.Errorf("check says %q", out)
	}
	if _, _, err := start("the mistake"); err == nil || !strings.Contains(err.Error(), missing) || !strings.HasSuffix(strings.TrimSpace(err.Error()), sealAdvice) || strings.Contains(err.Error(), plain) {
		t.Errorf("the start of the mistake: %v", err)
	}
	// the documented way: the file that failed is taken away
	files, _ := filepath.Glob(filepath.Join(dir, "*b_wrong.sql"))
	if len(files) != 1 {
		t.Fatalf("the files of the mistake: %v", files)
	}
	if err := os.Remove(files[0]); err != nil {
		t.Fatal(err)
	}
	if code, _, errs := do(t, dev, nil, "migrate", "hash", "-dir", dir); code != 0 {
		t.Fatalf("migrate hash: %d %s", code, errs)
	}
	src, err := os.ReadFile("secret_test.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, at := range []string{"\n**1. A second field, in one release.**", "\n**2. Seal what is there.**"} { // what is run here is what the page says
		block := docBlock(t, "docs/schema.md", at, "", "z0.", "", "invoice", "locket")
		if n := strings.Count(strings.ReplaceAll(string(src), "\t", ""), strings.ReplaceAll(block, "\t", "")); n != 1 {
			t.Errorf("docs/schema.md after %q is not what this test runs (%d times):\n%s", at, n, block)
		}
	}
	exec(t, u, diff("both", "c_both"))
	if a, url, err = start("both"); err != nil {
		t.Fatal(err)
	}
	ann := Principal{Actor: "ann", Kind: KindPerson}
	if err := sealNotes(t.Context(), a, ann); err != nil {
		t.Fatal(err)
	}
	unsealed := func() int {
		return countOf(t, u, `SELECT count(*) FROM lockets WHERE note IS NOT NULL AND deleted_at IS NULL`)
	}
	if n, sealed := unsealed(), countOf(t, u, `SELECT count(*) FROM lockets WHERE secret_note IS NOT NULL`); n != 0 || sealed != len(ids) {
		t.Errorf("%d lockets have a note that is not sealed, and %d one that is", n, sealed)
	}
	// a note that is written after its record was sealed: the second run, once the last program has started, seals it too
	const late = "LATE-NOTE-0461"
	_, h, _ := hdo(t, "GET", url+"/lockets/"+ids[0], "")
	if c, _, b := hdo(t, "PATCH", url+"/lockets/"+ids[0], `{"note":"`+late+`"}`, "Content-Type", "application/merge-patch+json", "If-Match", h.Get("ETag")); c != 200 || unsealed() != 1 {
		t.Fatalf("a late note: %d %s", c, b)
	}
	last, _, err := start("the end")
	if err != nil {
		t.Fatalf("the last program, before the column is dropped: %v", err)
	}
	if err := sealNotes(t.Context(), a, ann); err != nil || unsealed() != 0 {
		t.Errorf("the second run leaves %d notes (%v)", unsealed(), err)
	}
	last.Close()
	a.Close()
	exec(t, u, diff("the end", "d_end"))
	if again := diff("the end", "e_again") + diff("the end", "f_again"); again != "" {
		t.Errorf("migrate diff writes it again:\n%s", again)
	}
	if out := check("the end"); !strings.Contains(out, "this program fits the tables") {
		t.Errorf("check at the end: %q", out)
	}
	if a, url, err = start("the end"); err != nil {
		t.Fatal(err)
	}
	for i, id := range append(ids[:3:3], bare) {
		rec, err := opened(t, a, "locket", id)
		want := any(plain)
		if i == 0 {
			want = late
		}
		if err != nil || id != bare && rec["secret_note"] != want || id == bare && rec["secret_note"] != nil {
			t.Errorf("locket %d holds %v (%v)", i, rec["secret_note"], err)
		}
		for _, req := range [][3]string{{"PATCH", "", `{"name":"new"}`}, {"POST", "/approve", `{}`}, {"DELETE", "", ""}} {
			_, h, _ := hdo(t, "GET", url+"/lockets/"+id, "")
			head := []string{"If-Match", h.Get("ETag")}
			if req[0] == "PATCH" {
				head = append(head, "Content-Type", "application/merge-patch+json")
			}
			if c, _, b := hdo(t, req[0], url+"/lockets/"+id+req[1], req[2], head...); c/100 != 2 || strings.Contains(b, plain) {
				t.Errorf("%s%s of locket %d: %d %s", req[0], req[1], i, c, b)
			}
		}
	}
	if s := oneText(t, u, `SELECT string_agg(s::text, ' ') FROM lockets s`); strings.Contains(s, plain) {
		t.Errorf("the table still shows the notes: %s", s)
	}
	a.Close()
	// and the other way: where Secret() is taken off the check refuses a value until the migration has dropped it, and what was sealed is shown as its seal
	if _, url, err = start("taken off"); err != nil {
		t.Fatal(err)
	}
	if c, _, b := hdo(t, "POST", url+"/lockets", `{"name":"late","secret_note":"`+plain+`"}`); c != 422 || !strings.Contains(b, "lockets_secret_note_sealed") || strings.Contains(b, plain) {
		t.Errorf("a value that is not sealed, over the check: %d %s", c, b)
	}
	off := diff("taken off", "g_off")
	if !strings.Contains(off, `DROP CONSTRAINT "lockets_secret_note_sealed"`) {
		t.Errorf("the migration that takes Secret() off:\n%s", off)
	}
	exec(t, u, off)
	if _, _, b := hdo(t, "GET", url+"/lockets/"+ids[3], ""); !strings.Contains(b, `"secret_note":"A`) || strings.Contains(b, plain) {
		t.Errorf("a field that is no Secret any more: %s", b)
	}
	if _, _, b := hdo(t, "POST", url+"/lockets", `{"name":"late","secret_note":"open"}`); !strings.Contains(b, `"secret_note":"open"`) {
		t.Errorf("a value after the migration: %s", b)
	}
}

// Where nobody needs the old values one migration does it. The version before starts on its tables and its check says that they fit, but each value it writes is
// refused by the name of the check, until that is dropped by the statement of docs/operating.md.
func TestTheVersionBeforeASecretWritesAgainWithoutItsCheck(t *testing.T) {
	t.Parallel()
	pgtest.Own(t)
	const plain = "PLAIN-NOTE-0461"
	older, newer := Locket{}, Locket{release: "the mistake"}
	opts := append(allowTables(older), withTuning(tuneOf(t)), asAnn)
	u := pgDB(t, []Interface{older}, opts...)
	a, err := port(t, u, "ann", []Interface{older}, opts...)
	if err != nil {
		t.Fatal(err)
	}
	url := serveApp(t, a)
	mkRec(t, url, "lockets", `{"name":"a","note":"`+plain+`"}`)
	r, _, err := resourceOf(newer)
	if err != nil {
		t.Fatal(err)
	}
	check := r.SealedCheck("note")
	exec(t, u, `UPDATE lockets SET note = NULL; ALTER TABLE lockets ADD CONSTRAINT `+check.Name+` CHECK `+check.Expr)
	if code, out, _ := lookOnly(t, u, "ann", []Interface{older}, opts...); code != 0 || !strings.Contains(out, "this program fits the tables") {
		t.Errorf("check of the version before: exit %d %q", code, out)
	}
	if c, _, b := hdo(t, "POST", url+"/lockets", `{"name":"b","note":"`+plain+`"}`); c != 422 || !strings.Contains(b, check.Name) || strings.Contains(b, plain) {
		t.Errorf("a note over the check: %d %s", c, b)
	}
	const drop = "ALTER TABLE invoices DROP CONSTRAINT invoices_note_sealed;"
	if page, err := os.ReadFile("docs/operating.md"); err != nil || !strings.Contains(string(page), "`"+drop+"`") {
		t.Errorf("docs/operating.md does not give the statement (%v)", err)
	}
	exec(t, u, strings.ReplaceAll(drop, "invoices", "lockets"))
	mkRec(t, url, "lockets", `{"name":"b","note":"`+plain+`"}`)
}

// ---- seal_private ----

// SealBin is a Private resource with a sealed Secret: the plugin that declares it writes and reads its rows with its own SQL, the value going
// through Tx.Seal and Tx.Open (identity's TOTP secret on its table mfa).
type SealBin struct{ Schema }

func (SealBin) Private() platform.Private { return true }
func (SealBin) Fields() []Field {
	return []Field{String("secret").MaxLen(200).Optional().Secret(), String("label").MaxLen(40).Optional()}
}

// coffer is an app with the plugin boxer, which declares SealBin, and the plugin other, over pool (a scratch database when nil), with
// the key encryption keys of more (testKEK when none); it answers the app, the two handlers and the pool.
func coffer(t *testing.T, pool *pgxpool.Pool, more ...Option) (*App, Handler, Handler, *pgxpool.Pool) {
	t.Helper()
	boxer, boxerOpt := WithPlugin(Plugin{Name: "boxer", Schemas: []Interface{SealBin{}}})
	other, otherOpt := WithPlugin(Plugin{Name: "other"})
	schemas := []Interface{Dept{}}
	opts := append(append(allowTables(Dept{}), boxerOpt, otherOpt, withTuning(tuneOf(t))), more...)
	if pool == nil {
		var err error
		if pool, err = pgxpool.New(t.Context(), pgDB(t, schemas, opts...)); err != nil {
			t.Fatal(err)
		}
		after(t, pool.Close)
	}
	a, err := New(schemas, append(opts, WithPool(pool))...)
	if err != nil {
		t.Fatal(err)
	}
	after(t, a.Close)
	return a, boxer, other, pool
}

// put seals value for the row id as h and inserts the row with the module's own SQL, in one Do.
func putBox(t *testing.T, a *App, h Handler, id, value string) error {
	t.Helper()
	return Do(a.Context(t.Context()), AsHandler(h), func(tx Tx) error {
		s, err := tx.seal("seal_bin", "secret", id, value)
		if err != nil {
			return err
		}
		_, err = tx.raw.Exec(tx.Context(), `INSERT INTO seal_bins (id, secret) VALUES ($1, $2)`, id, s)
		return err
	})
}

// openBox reads the stored seal of row id and opens it as auth.
func openBox(t *testing.T, a *App, auth Authority, id string) (string, error) {
	t.Helper()
	var plain string
	err := Do(a.Context(t.Context()), auth, func(tx Tx) error {
		var stored string
		if err := tx.raw.QueryRow(tx.Context(), `SELECT secret FROM seal_bins WHERE id = $1`, id).Scan(&stored); err != nil {
			return err
		}
		var err error
		plain, err = tx.open("seal_bin", "secret", id, stored)
		return err
	})
	return plain, err
}

// The plugin that declares a Private resource seals and opens its Secret through core, in a Do as its handler, with the app's
// key and the store's format (its address the AAD): the value round-trips; another plugin's handler, a Do as a principal, a field that is no
// Secret and a resource that is not Private are refused; a seal moved to another row does not open (Sealed.moved_row_refused); the column holds no
// clear value (Sealed.dump_opens_nothing); App.Rewrap seals it again under a new key, and the new key alone opens it.
// Law: Sealed.moved_row_refused
// Law: Sealed.dump_opens_nothing
// Law: Sealed.rewrap_complete
func TestSealAndOpenAreThePrivateOwnersAlone(t *testing.T) {
	t.Parallel()
	const plain = "TOTP-SEED-0461"
	a, boxer, other, pool := coffer(t, nil)
	id := model.NewID()
	if err := putBox(t, a, boxer, id, plain); err != nil {
		t.Fatalf("the owner's seal and insert: %v", err)
	}
	if got, err := openBox(t, a, AsHandler(boxer), id); err != nil || got != plain {
		t.Fatalf("the owner's open: %q %v", got, err)
	}
	stored := rawText(t, pool, "seal_bins", "secret", id)
	if strings.Contains(stored, plain) || len(stored) < 40 {
		t.Errorf("the column holds %q", stored)
	}
	for name, auth := range map[string]Authority{"another plugin": AsHandler(other), "a principal": As(Principal{Actor: "n-ann", Kind: KindPerson})} {
		if got, err := openBox(t, a, auth, id); err == nil || got != "" {
			t.Errorf("%s opened the seal: %q %v", name, got, err)
		}
	}
	if err := putBox(t, a, other, model.NewID(), "x"); err == nil {
		t.Error("another plugin sealed a value")
	}
	for name, fn := range map[string]func(tx Tx) error{
		"a field that is no Secret": func(tx Tx) error { _, err := tx.seal("seal_bin", "label", id, "x"); return err },
		"a resource not Private":    func(tx Tx) error { _, err := tx.seal("dept", "name", id, "x"); return err },
		"no resource":               func(tx Tx) error { _, err := tx.open("vault", "secret", id, stored); return err },
	} {
		if err := Do(a.Context(t.Context()), AsHandler(boxer), fn); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
	moved := model.NewID()
	execSQL(t, pool, `INSERT INTO seal_bins (id, secret) VALUES ($1, $2)`, moved, stored)
	if got, err := openBox(t, a, AsHandler(boxer), moved); err == nil || strings.Contains(err.Error(), plain) {
		t.Errorf("a seal moved to another row opened: %q %v", got, err)
	}
	execSQL(t, pool, `DELETE FROM seal_bins WHERE id = $1`, moved)
	rotated, boxer2, _, _ := coffer(t, pool, WithKeyEncryptionKey(kekB, testKEK))
	if n, err := rotated.Rewrap(t.Context()); n != 1 || err != nil {
		t.Fatalf("the rewrap: %d %v, want the one value", n, err)
	}
	onlyB, err := model.NewKeys(kekB)
	if err != nil {
		t.Fatal(err)
	}
	if p, cur, err := onlyB.Open("seal_bin", "secret", id, rawText(t, pool, "seal_bins", "secret", id)); err != nil || !cur || !jsonEq(json.RawMessage(p), `"`+plain+`"`) {
		t.Errorf("after the rewrap the new key alone: %q %v %v", p, cur, err)
	}
	if got, err := openBox(t, rotated, AsHandler(boxer2), id); err != nil || got != plain {
		t.Errorf("the owner's open after the rewrap: %q %v", got, err)
	}
}

// An app's own Private resource with a sealed Secret has no code that may seal it (Tx.Seal is a plugin's handler's): New refuses it, naming the
// resource and the field; the same resource declared by a plugin starts.
func TestAnAppsPrivateSecretIsRefusedAndAPluginsStarts(t *testing.T) {
	t.Parallel()
	_, err := pgNew(t, []Interface{Dept{}, SealBin{}}, allowTables(Dept{})...)
	for _, want := range []string{`resource "seal_bin" is Private with the Secret field secret`, "Tx.Seal"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("an app's Private resource with a Secret: %v, want %q", err, want)
		}
	}
	coffer(t, nil)
}

// ---- secret ----

// Locker holds a Secret; Visit names a Locker, so an expand embeds one.
type Locker struct{ Schema }

func (Locker) Fields() []Field {
	return []Field{String("name"), String("pin").Secret(), String("totp").Secret().Optional()}
}

type Visit struct{ Schema }

func (Visit) Fields() []Field { return []Field{String("note").Optional()} }
func (Visit) Edges() []Edge   { return []Edge{To("locker", Locker{})} }

const (
	pin  = "s3cr3t-PIN-42"
	totp = "T0TP-key-77"
)

// secretApp serves the schemas over a PostgreSQL database of its own (the test is skipped when none answers), and returns the store,
// which the test can read raw.
func secretApp(t *testing.T, schemas ...Interface) (url string, store model.Store) {
	t.Helper()
	return appOver(t, nil, schemas...)
}

// appOver is secretApp with a handler around the API, which a test uses to say who acts.
func appOver(t *testing.T, wrap func(http.Handler) http.Handler, schemas ...Interface) (url string, store model.Store) {
	t.Helper()
	if seed := allowAllSeed(schemas); seed != nil { // rules as rows: the app New makes, its tables in force
		return seededOver(t, wrap, schemas, seed)
	}
	rs, err := resources(schemas)
	if err != nil {
		t.Fatal(err)
	}
	ddl, err := migrate.DDL(rs)
	if err != nil {
		t.Fatal(err)
	}
	pool, err := pgxpool.New(t.Context(), fromDDL(t, ddl))
	if err != nil {
		t.Fatal(err)
	}
	after(t, pool.Close)
	pg, err := postgres.New(t.Context(), pool, rs)
	if err != nil {
		t.Fatal(err)
	}
	pg.Keys, store = testKeys, pg
	h, err := newHandler(rs, store, newConfig(nil))
	if err != nil {
		t.Fatal(err)
	}
	if wrap != nil {
		h = wrap(h)
	}
	ts := httptest.NewServer(h)
	after(t, ts.Close)
	return ts.URL, store
}

// seededOver is appOver for schemas whose tables are seeded: New serves them, so the judge answers with the rows of seed.
func seededOver(t *testing.T, wrap func(http.Handler) http.Handler, schemas []Interface, seed []Option) (string, model.Store) {
	t.Helper()
	pool, err := pgxpool.New(t.Context(), fromDDL(t, seededDDL(t, schemas)))
	if err != nil {
		t.Fatal(err)
	}
	after(t, pool.Close)
	a, err := New(schemas, append(seed, WithPool(pool))...)
	if err != nil {
		t.Fatal(err)
	}
	after(t, a.Close)
	var h http.Handler = a
	if wrap != nil {
		h = wrap(h)
	}
	ts := httptest.NewServer(h)
	after(t, ts.Close)
	return ts.URL, a.store
}

// onEachStore runs f on PostgreSQL: what the store keeps, gives back to a rule and cuts by size is the store's.
func onEachStore(t *testing.T, f func(t *testing.T, app func(...Interface) (string, model.Store))) {
	t.Run("postgres", func(t *testing.T) {
		f(t, func(schemas ...Interface) (string, model.Store) { return secretApp(t, schemas...) })
	})
}

// storedRows are the raw rows of a resource, newest first, read as a write reads them: its Secret values opened (a read-only transaction
// neither selects nor opens them).
func storedRows(t *testing.T, store model.Store, resource string) (recs []model.Record) {
	t.Helper()
	err := store.Do(t.Context(), func(tx model.Tx) (err error) {
		recs, err = tx.List(resource, model.Query{SortField: "created_at", SortType: model.Time, Desc: true, Limit: 100})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return recs
}

// Every output path of the API, MCP included, is read after a write of the Secret; none may hold it, and the stored row must.
func TestSecretNeverLeaves(t *testing.T) {
	t.Parallel()
	onEachStore(t, func(t *testing.T, app func(...Interface) (string, model.Store)) {
		u, store := app(Locker{}, Visit{}, Spare{})
		hyper := "application/vnd.z0+json"
		patchType := []string{"Content-Type", "application/merge-patch+json"}
		clean := func(what string, code int, body string, want int) {
			t.Helper()
			if code != want {
				t.Fatalf("%s: %d, want %d: %s", what, code, want, body)
			}
			if strings.Contains(body, pin) || strings.Contains(body, totp) {
				t.Errorf("%s holds the secret: %s", what, body)
			}
		}
		stored := func() model.Record { return storedRows(t, store, "locker")[0] }

		code, body := send(t, "POST", u+"/lockers", `{"name":"a","pin":"`+pin+`","totp":"`+totp+`"}`, "", "Idempotency-Key", "k1")
		clean("POST", code, body, 201)
		var made struct{ ID string }
		_ = json.Unmarshal([]byte(body), &made)
		code, body = send(t, "POST", u+"/lockers", `{"name":"a","pin":"`+pin+`","totp":"`+totp+`"}`, "", "Idempotency-Key", "k1")
		clean("POST replayed", code, body, 201)
		_ = store.View(t.Context(), func(tx model.Tx) error {
			k, ok, err := tx.LoadKey(model.ViaSep, "k1", time.Time{})
			if !ok || strings.Contains(string(k.Value), pin) || strings.Contains(string(k.Value), totp) {
				t.Errorf("the kept answer (found %v) holds the secret: %s", ok, k.Value)
			}
			return err
		})
		if stored()["pin"] != pin || stored()["totp"] != totp {
			t.Fatalf("the store lost the secret: %v", stored())
		}
		code, body = send(t, "GET", u+"/lockers/"+made.ID, "", "")
		clean("GET", code, body, 200)
		code, body = send(t, "GET", u+"/lockers/"+made.ID, "", "", "Accept", hyper)
		clean("GET hyper", code, body, 200)
		if !strings.Contains(body, `"writeOnly":true`) {
			t.Errorf("_fields does not mark the secret writeOnly: %s", body)
		}
		code, body = send(t, "GET", u+"/lockers", "", "")
		clean("list", code, body, 200)
		code, body = send(t, "GET", u+"/lockers", "", "", "Accept", hyper)
		clean("list hyper", code, body, 200)

		code, body = send(t, "PUT", u+"/lockers/"+made.ID, `{"name":"b"}`, "", "If-Match", `"1"`)
		clean("PUT without the secret", code, body, 200)
		code, body = send(t, "PUT", u+"/lockers/"+made.ID, `{"name":"b","pin":"`+pin+`","totp":"`+totp+`"}`, "", "If-Match", `"2"`)
		clean("PUT with the secret", code, body, 200)
		code, body = send(t, "PATCH", u+"/lockers/"+made.ID, `{"name":"c"}`, "", append(patchType, "If-Match", `"3"`)...)
		clean("PATCH", code, body, 200)
		code, body = send(t, "PATCH", u+"/lockers/"+made.ID, `{"pin":"`+pin+`","totp":"`+totp+`"}`, "", append(patchType, "If-Match", `"4"`)...)
		clean("PATCH of the secret", code, body, 200)
		if stored()["pin"] != pin || stored()["totp"] != totp {
			t.Errorf("a write lost the secret: %v", stored())
		}

		code, body = send(t, "POST", u+"/visits", `{"locker_id":"`+made.ID+`"}`, "")
		clean("POST visit", code, body, 201)
		var visit struct{ ID string }
		_ = json.Unmarshal([]byte(body), &visit)
		code, body = send(t, "GET", u+"/visits?expand=locker", "", "", "Accept", hyper)
		clean("list visits expand", code, body, 200)
		if !strings.Contains(body, `"_embedded"`) {
			t.Errorf("the expand embedded nothing: %s", body)
		}
		code, body = send(t, "GET", u+"/visits/"+visit.ID+"?expand=locker", "", "", "Accept", hyper)
		clean("get visit expand", code, body, 200)
		if !strings.Contains(body, `"_embedded"`) {
			t.Errorf("the expand embedded nothing: %s", body)
		}

		_, body = send(t, "POST", u+"/lockers", `{"name":"g","pin":"`+pin+`","totp":"`+totp+`"}`, "")
		var gone struct{ ID string }
		_ = json.Unmarshal([]byte(body), &gone)
		code, body = send(t, "POST", u+"/batch", `{"operations":[{"resource":"lockers","op":"create","body":{"name":"d","pin":"`+pin+`","totp":"`+totp+`"}},`+
			`{"resource":"lockers","op":"patch","id":"`+made.ID+`","if_match":5,"body":{"pin":"`+pin+`","totp":"`+totp+`"}},`+
			`{"resource":"lockers","op":"update","id":"`+made.ID+`","if_match":6,"body":{"name":"e"}},`+
			`{"resource":"lockers","op":"delete","id":"`+gone.ID+`","if_match":1},`+
			`{"resource":"lockers","op":"restore","id":"`+gone.ID+`","if_match":2},`+
			`{"resource":"lockers","op":"restore","id":"`+gone.ID+`","if_match":3}]}`, "")
		clean("batch", code, body, 200)
		for _, r := range storedRows(t, store, "locker") {
			if r["pin"] != pin || r["totp"] != totp {
				t.Errorf("the batch lost a secret: %v", r)
			}
		}
		code, body = send(t, "DELETE", u+"/lockers/"+gone.ID, "", "", "If-Match", `"3"`)
		clean("DELETE", code, body, 204)
		code, body = send(t, "POST", u+"/lockers/"+gone.ID+"/restore", "", "", "If-Match", `"4"`)
		clean("restore", code, body, 200)
		code, body = send(t, "POST", u+"/lockers/"+gone.ID+"/restore", "", "", "If-Match", `"5"`)
		clean("restore of a live record", code, body, 200)

		cs := mcpSession(t, u+"/mcp")
		text, isErr := tool(t, cs, "open", map[string]any{"href": "/lockers/" + made.ID})
		clean("MCP open", map[bool]int{false: 200, true: 500}[isErr], text, 200)
		text, isErr = tool(t, cs, "run", map[string]any{"href": "/lockers", "control": "create", "input": map[string]any{"name": "e", "pin": pin, "totp": totp}})
		clean("MCP run create", map[bool]int{false: 200, true: 500}[isErr], text, 200)

		code, body = send(t, "GET", u+"/openapi.json", "", "")
		if code != 200 || !strings.Contains(strings.ReplaceAll(body, " ", ""), `"writeOnly":true`) {
			t.Errorf("OpenAPI does not mark the secret writeOnly: %d", code)
		}
		var spec struct {
			Components struct {
				Schemas map[string]struct{ Required []string } `json:"schemas"`
			} `json:"components"`
		}
		_ = json.Unmarshal([]byte(body), &spec)
		for name, s := range spec.Components.Schemas {
			required := strings.Join(s.Required, ",")
			if strings.HasPrefix(name, "locker") && strings.Contains(required, "pin") != (name == "locker_create") {
				t.Errorf("schema %s requires pin: %v (only the create should)", name, s.Required)
			}
			for _, optional := range []string{"totp", "key"} { // an optional Secret is required nowhere, the create included
				if strings.Contains(required, optional) {
					t.Errorf("schema %s requires the optional Secret %s: %v", name, optional, s.Required)
				}
			}
		}
	})
}

// A PUT that leaves the Secret out keeps it, in a single update and in a batch; a null removes it, or is a 400 when it is required.
func TestSecretPutKeepsAnAbsentSecret(t *testing.T) {
	t.Parallel()
	onEachStore(t, func(t *testing.T, app func(...Interface) (string, model.Store)) {
		u, store := app(Locker{}, Spare{})
		_, body := send(t, "POST", u+"/lockers", `{"name":"a","pin":"`+pin+`"}`, "")
		var made struct{ ID string }
		_ = json.Unmarshal([]byte(body), &made)
		if c, b := send(t, "PUT", u+"/lockers/"+made.ID, `{"name":"b"}`, "", "If-Match", `"1"`); c != 200 {
			t.Fatalf("PUT without the secret: %d %s", c, b)
		}
		if got := storedRows(t, store, "locker")[0]; got["pin"] != pin || got["name"] != "b" {
			t.Errorf("a replace that left the secret out lost it: %v", got)
		}
		if c, b := send(t, "POST", u+"/batch", `{"operations":[{"resource":"lockers","op":"update","id":"`+made.ID+`","if_match":2,"body":{"name":"c"}}]}`, ""); c != 200 || strings.Contains(b, "error") {
			t.Fatalf("batch update: %d %s", c, b)
		}
		if got := storedRows(t, store, "locker")[0]; got["pin"] != pin || got["name"] != "c" {
			t.Errorf("a batch update that left the secret out lost it: %v", got)
		}
		if c, b := send(t, "PUT", u+"/lockers/"+made.ID, `{"name":"d","pin":null}`, "", "If-Match", `"3"`); c != 400 || !strings.Contains(b, "/pin") {
			t.Errorf("a null for a required Secret: %d %s, want 400 at /pin", c, b)
		}

		_, body = send(t, "POST", u+"/spares", `{"name":"a","key":"k1"}`, "")
		_ = json.Unmarshal([]byte(body), &made)
		if c, b := send(t, "PUT", u+"/spares/"+made.ID, `{"name":"b"}`, "", "If-Match", `"1"`); c != 200 {
			t.Fatalf("PUT without the optional secret: %d %s", c, b)
		}
		if got := storedRows(t, store, "spare")[0]; got["key"] != "k1" {
			t.Errorf("a replace lost an optional secret: %v", got)
		}
		if c, b := send(t, "PUT", u+"/spares/"+made.ID, `{"name":"b","key":null}`, "", "If-Match", `"2"`); c != 200 {
			t.Fatalf("PUT with a null: %d %s", c, b)
		}
		if got := storedRows(t, store, "spare")[0]; got["key"] != nil {
			t.Errorf("a null did not remove the secret: %v", got)
		}
	})
}

// Spare holds an optional Secret.
type Spare struct{ Schema }

func (Spare) Fields() []Field { return []Field{String("name"), String("key").Secret().Optional()} }

// Strict holds a Secret with a minimum length.
type Strict struct{ Schema }

func (Strict) Fields() []Field { return []Field{String("name"), String("pin").Secret().MinLen(8)} }

// Hooked's hook sees the Secret, and a stored Secret that the hook leaves as it is is not checked again.
type Cellar struct{ Schema }

var seenByHook, seenByRule []string

func (Cellar) Fields() []Field { return []Field{String("name"), String("pin").Secret().MinLen(8)} }
func (Cellar) Hook() Hook {
	return func(_ context.Context, req Request, rec map[string]any) error {
		seenByHook = append(seenByHook, string(req.Op)+":"+str(rec["pin"])+":"+str(req.Old["pin"]))
		return nil
	}
}

// cellarSpy records what Cellar's allow-all table is asked.
func cellarSpy(_ context.Context, req Request) {
	seenByRule = append(seenByRule, string(req.Op)+":"+str(req.New["pin"])+":"+str(req.Old["pin"]))
}

func str(v any) string { s, _ := v.(string); return s }

// A Hook and a Rule see the Secret (rec, Old, New) though no answer holds it.
//
//testhygiene:serial writes seenByHook, package state other tests share; writes seenByRule, package state other tests share
func TestSecretIsSeenByHooksAndRules(t *testing.T) {
	onEachStore(t, func(t *testing.T, app func(...Interface) (string, model.Store)) {
		seenByHook, seenByRule = nil, nil
		u, _ := app(Cellar{})
		_, body := send(t, "POST", u+"/cellars", `{"name":"a","pin":"`+pin+`"}`, "")
		var made struct{ ID string }
		_ = json.Unmarshal([]byte(body), &made)
		if c, b := send(t, "PATCH", u+"/cellars/"+made.ID, `{"pin":"new-`+pin+`"}`, "", "If-Match", `"1"`, "Content-Type", "application/merge-patch+json"); c != 200 {
			t.Fatalf("PATCH: %d %s", c, b)
		}
		if got := strings.Join(seenByHook, " "); got != "create:"+pin+": patch:new-"+pin+":"+pin {
			t.Errorf("the hook saw %q", got)
		}
		if got := strings.Join(seenByRule, " "); !strings.Contains(got, "create:"+pin+":") || !strings.Contains(got, "patch:new-"+pin+":"+pin) {
			t.Errorf("the rule saw %q", got)
		}
	})
}

// A stored Secret that breaks a limit raised later (the stores differ only in the Secret) must not change the answer of a PATCH
// that leaves it out: a 400 on /pin would say how long the stored value is.
func TestSecretPatchChecksOnlyWhatItSends(t *testing.T) {
	t.Parallel()
	onEachStore(t, func(t *testing.T, app func(...Interface) (string, model.Store)) {
		answer := func(schema Interface, resource, stored string) (int, string) {
			u, store := app(schema)
			id := model.NewID()
			err := store.Do(t.Context(), func(tx model.Tx) error {
				return tx.Insert(resource, model.StampCreate(model.Record{"id": id, "name": "a", "pin": stored}, model.Stamp{At: time.Now()}))
			})
			if err != nil {
				t.Fatal(err)
			}
			return send(t, "PATCH", u+"/"+resource+"s/"+id, `{"name":"b"}`, "", "If-Match", `"1"`, "Content-Type", "application/merge-patch+json")
		}
		for resource, s := range map[string]Interface{"strict": Strict{}, "cellar": Cellar{}} { // Cellar has a hook, whose re-check must not undo it
			c1, b1 := answer(s, resource, "long-enough-secret")
			c2, b2 := answer(s, resource, "x")
			if c1 != 200 || c2 != c1 || strings.Contains(b1+b2, "pin") {
				t.Errorf("%T: stored long: %d %s; stored short: %d %s; want the same 200", s, c1, b1, c2, b2)
			}
		}
		// a patch that sends the Secret is held to the limits
		u, _ := app(Strict{})
		_, body := send(t, "POST", u+"/stricts", `{"name":"a","pin":"long-enough-secret"}`, "")
		var made struct{ ID string }
		_ = json.Unmarshal([]byte(body), &made)
		if c, b := send(t, "PATCH", u+"/stricts/"+made.ID, `{"pin":"x"}`, "", "If-Match", `"1"`, "Content-Type", "application/merge-patch+json"); c != 400 {
			t.Errorf("a patch of a too short Secret: %d %s, want 400", c, b)
		}
	})
}

type bad1 struct{ Schema }

func (bad1) Fields() []Field { return []Field{String("a").Secret().Filter()} }

type bad2 struct{ Schema }

func (bad2) Fields() []Field { return []Field{String("a").Secret().Unique()} }

type bad3 struct{ Schema }

func (bad3) Fields() []Field  { return []Field{String("a").Secret(), String("b")} }
func (bad3) Indexes() []Index { return []Index{Unique("a", "b")} }

type bad4 struct{ Schema }

func (bad4) Fields() []Field { return []Field{String("a").Secret().Sort()} }

type bad5 struct{ Schema }

func (bad5) Fields() []Field { return []Field{String("a").Secret().Default("x")} }

type bad6 struct{ Schema }

func (bad6) Fields() []Field { return []Field{Enum("a").Secret().Values("x", "y")} }

type bad7 struct{ Schema }

func (bad7) Fields() []Field { return []Field{String("a").Secret().Immutable()} }

// A Secret that an index, a filter, a sort, an enum, a default, a conflict or an edge would show is refused when the schema is read.
func TestSecretRefusals(t *testing.T) {
	t.Parallel()
	for _, s := range []Interface{bad1{}, bad2{}, bad3{}, bad4{}, bad5{}, bad6{}, bad7{}} {
		_, err := resources([]Interface{s, Locker{}})
		if err == nil || !strings.Contains(err.Error(), "Secret") {
			t.Errorf("%T: %v, want a refusal that names Secret", s, err)
		}
	}
	code, _, errs := do(t, pgEnv(t, []Interface{bad1{}}), []Interface{bad1{}})
	if code != 1 || !strings.Contains(errs, "Secret") { // a declaration error is exit 1 (docs/schema.md)
		t.Errorf("a Secret that is Filter: exit %d %q, want 1", code, errs)
	}
}

// Crate holds a large public memo and a large Secret; a Dock names a Crate.
type Crate struct{ Schema }

func (Crate) Fields() []Field { return []Field{Text("memo"), Text("pin").Secret()} }

type Dock struct{ Schema }

func (Dock) Fields() []Field { return []Field{Text("note").Optional()} }
func (Dock) Edges() []Edge   { return []Edge{To("crate", Crate{})} }

// The page of a list with expand, and its next, do not depend on the size of a Secret: neither the read of the targets (a target
// that is deleted makes the engine weigh what it read) nor the weight of the embedded targets may count it. The stores differ only
// in the size of the Secrets.
func TestSecretSizeDoesNotChangeAnExpandedPage(t *testing.T) {
	t.Parallel()
	onEachStore(t, func(t *testing.T, app func(...Interface) (string, model.Store)) {
		page := func(secret string) string {
			u, store := app(Crate{}, Dock{})
			memo := strings.Repeat("m", 25<<10)
			err := store.Do(t.Context(), func(tx model.Tx) error {
				for i := range 201 {
					id := fmt.Sprintf("00000000-0000-4000-8000-%012d", i)
					c := model.StampCreate(model.Record{"id": id, "memo": memo, "pin": secret}, model.Stamp{At: time.Unix(int64(i), 0)})
					if i == 100 { // a deleted target: the read finds fewer than it asked for
						c = model.StampDelete(c, model.Stamp{At: time.Unix(1, 0)})
					}
					if err := tx.Insert("crate", c); err != nil {
						return err
					}
					d := model.StampCreate(model.Record{"id": fmt.Sprintf("00000000-0000-4000-9000-%012d", i), "crate_id": id, "note": memo[:20000]}, model.Stamp{At: time.Unix(int64(i), 0)})
					if err := tx.Insert("dock", d); err != nil {
						return err
					}
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			code, body := send(t, "GET", u+"/docks?expand=crate&limit=200", "", "", "Accept", "application/vnd.z0+json")
			if code != 200 || strings.Contains(body, "ssss") {
				t.Fatalf("%d (holds the secret: %v)", code, strings.Contains(body, "ssss"))
			}
			i := strings.Index(body, `"next"`)
			return body[max(i, 0):][:min(len(body)-max(i, 0), 150)] + " " + strconv.Itoa(strings.Count(body, `"crate_id"`))
		}
		small, big := page("x"), page(strings.Repeat("s", 25<<10))
		if small != big {
			t.Errorf("the page with small Secrets %q, with large ones %q", small, big)
		}
	})
}

// Shrink's hook sets its Secret to a value its own limit refuses on the record named "shrink".
type Shrink struct{ Schema }

func (Shrink) Fields() []Field { return []Field{String("name"), String("pin").Secret().MinLen(3)} }
func (Shrink) Hook() Hook {
	return func(_ context.Context, _ Request, rec map[string]any) error {
		if rec["name"] == "shrink" {
			rec["pin"] = "s"
		}
		return nil
	}
}

// What a Hook makes of a Secret is checked, though the Secret a write left alone is not: a Hook that sets a value its field refuses
// is a 400, on a create and on a patch.
func TestSecretAHookThatSetsAnInvalidSecretIsRefused(t *testing.T) {
	t.Parallel()
	onEachStore(t, func(t *testing.T, app func(...Interface) (string, model.Store)) {
		u, _ := app(Shrink{})
		if c, b := send(t, "POST", u+"/shrinks", `{"name":"shrink","pin":"long-enough"}`, ""); c != 400 || !strings.Contains(b, "/pin") {
			t.Errorf("a create whose hook shrinks the Secret: %d %s, want 400 at /pin", c, b)
		}
		_, body := send(t, "POST", u+"/shrinks", `{"name":"ok","pin":"long-enough"}`, "")
		var made struct{ ID string }
		_ = json.Unmarshal([]byte(body), &made)
		if c, b := send(t, "PATCH", u+"/shrinks/"+made.ID, `{"name":"shrink"}`, "", "If-Match", `"1"`, "Content-Type", "application/merge-patch+json"); c != 400 || !strings.Contains(b, "/pin") {
			t.Errorf("a patch whose hook shrinks the Secret: %d %s, want 400 at /pin", c, b)
		}
	})
}
