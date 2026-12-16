// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Hoard is the parent of the Private fixture: a HoardKey is its Private child, a HoardNote its routed child, both by a Cascade edge.
type Hoard struct{ Schema }

func (Hoard) Fields() []Field { return []Field{String("name").MaxLen(40).Optional()} }

// HoardKey is Private: no operation, route or scope; its module writes it with its own SQL, and its parent's cascade deletes it.
type HoardKey struct{ Schema }

func (HoardKey) Private() bool   { return true }
func (HoardKey) Fields() []Field { return []Field{String("label").MaxLen(40).Optional()} }
func (HoardKey) Edges() []Edge   { return []Edge{To("hoard", Hoard{}).Cascade()} }

// HoardNote is a routed child of a Hoard, deleted per row by its cascade. Its Hook makes, on a create whose text says so, a write through its
// Writer: "create" (a key of the same hoard), "delete:<id>" (that key), "restore:<id>" (that seal).
type HoardNote struct{ Schema }

func (HoardNote) Fields() []Field { return []Field{String("text").MaxLen(80).Optional()} }
func (HoardNote) Edges() []Edge   { return []Edge{To("hoard", Hoard{}).Cascade()} }
func (HoardNote) Hook() Hook {
	return func(ctx context.Context, req Request, rec map[string]any) error {
		if req.Op != OpCreate {
			return nil
		}
		w := WriterFrom(ctx)
		verb, id, _ := strings.Cut(rec["text"].(string), ":")
		switch verb {
		case "create":
			_, err := w.Create("hoard_key", map[string]any{"hoard_id": rec["hoard_id"]})
			return err
		case "delete":
			return w.Delete("hoard_key", id)
		case "restore":
			return w.Restore("hoard_seal", id)
		}
		return nil
	}
}

// HoardSeal is a routed resource that carries the no-restore mark.
type HoardSeal struct{ Schema }

func (HoardSeal) NoRestore() bool { return true }
func (HoardSeal) Fields() []Field { return []Field{String("label").MaxLen(40).Optional()} }

var hoardSchemas = []Interface{Hoard{}, HoardKey{}, HoardNote{}, HoardSeal{}}

// hoardKeyRows: n-bob's delete of a key is refused, every other request allowed. The rows read the principal alone.
const hoardKeyRows = `[{"key":"not-bob","when":{"all":[{"field":"$request.action","eq":"delete"},{"field":"$actor.id","eq":"n-bob"}]},"then":{"effect":"deny"}},` + allowRow + `]`

// The tokens of these tests (apVerify): n-ids, whose scopes z0 does not check.
const (
	hoardAnn = "n-ann.person"
	hoardBob = "n-bob.person"
)

// hoardFix is an app of hoardSchemas whose tables allow every request but n-bob's delete of a key, with a handler for every resource, and
// the pool of its database. A trigger counts the UPDATE statements on hoard_keys.
type hoardFix struct {
	*apFix
	pool *pgxpool.Pool
}

func hoardApp(t *testing.T) *hoardFix {
	t.Helper()
	opts := append([]Option{WithAuth(authRes, apVerify, "https://idp.example.com"), withHandler(th("hoard_sink", func(context.Context, http.Handler, Event) error { return nil }))},
		seedTables(table{Hoard{}, allowAll()}, table{HoardKey{}, hoardKeyRows}, table{HoardNote{}, allowAll()}, table{HoardSeal{}, allowAll()},
			table{approvalRequest{}, allowAll()}, table{approval{}, allowAll()})...)
	u := pgDB(t, hoardSchemas, opts...)
	exec(t, u, `CREATE TABLE hoard_statements (n int)`,
		`CREATE FUNCTION hoard_count() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN INSERT INTO hoard_statements VALUES (1); RETURN NULL; END $$`,
		`CREATE TRIGGER hoard_keys_statements AFTER UPDATE ON hoard_keys FOR EACH STATEMENT EXECUTE FUNCTION hoard_count()`)
	pool, err := pgxpool.New(context.Background(), u)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	a, err := newEnv(os.Getenv, hoardSchemas, append([]Option{withTuning(tuneOf(t)), WithPool(pool)}, opts...)...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	return &hoardFix{&apFix{t, a}, pool}
}

// hoardPut is the module's raw insert of n keys of hoard h: it reads, in its own statement, that h is live (Go-must 12).
const hoardPut = `INSERT INTO hoard_keys (id, version, created_at, updated_at, hoard_id, label)
SELECT gen_random_uuid(), 1, now(), now(), $1, 'k' || g FROM generate_series(1, $2::int) g
WHERE EXISTS (SELECT 1 FROM hoards WHERE id = $1 AND deleted_at IS NULL)`

// put runs hoardPut in a SERIALIZABLE transaction of its own, retried on 40001, and answers the rows it made.
func (f *hoardFix) put(h string, n int) int64 {
	f.t.Helper()
	for range 20 {
		var made int64
		err := pgx.BeginTxFunc(f.t.Context(), f.pool, pgx.TxOptions{IsoLevel: pgx.Serializable}, func(tx pgx.Tx) error {
			tag, err := tx.Exec(f.t.Context(), hoardPut, h, n)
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
func (f *hoardFix) count(q string, args ...any) int {
	f.t.Helper()
	var n int
	if err := f.pool.QueryRow(f.t.Context(), q, args...).Scan(&n); err != nil {
		f.t.Fatal(err)
	}
	return n
}

// live is the number of live keys of hoard h.
func (f *hoardFix) live(h string) int {
	return f.count(`SELECT count(*) FROM hoard_keys WHERE hoard_id = $1 AND deleted_at IS NULL`, h)
}

// orphans is the number of live keys whose hoard is deleted.
func (f *hoardFix) orphans() int {
	return f.count(`SELECT count(*) FROM hoard_keys k JOIN hoards h ON h.id = k.hoard_id WHERE k.deleted_at IS NULL AND h.deleted_at IS NOT NULL`)
}

func (f *hoardFix) statements() int { return f.count(`SELECT count(*) FROM hoard_statements`) }

// remove deletes hoard h as tok, at version 1, and answers the status and the body.
func (f *hoardFix) remove(tok, h string) (int, string) {
	return f.do(tok, "DELETE", "/hoards/"+h, "", "If-Match", `"1"`)
}

// A Private resource is in the vocabulary (its table is accepted and judges) and has no operation, no scope, no route, no OpenAPI path and
// no link of a document (so no /mcp reach): every path of it answers 404.
// Law: Scopes.one_op_one_scope
// Law: Tables.unknown_name_denies
func TestAPrivateResourceHasNoOperationRouteOrScope(t *testing.T) {
	t.Parallel()
	ops, err := Operations(hoardSchemas)
	if err != nil {
		t.Fatal(err)
	}
	if i := slices.IndexFunc(ops, func(o Operation) bool { return o.Resource == "hoard_key" }); i >= 0 {
		t.Errorf("an operation of a Private resource: %+v", ops[i])
	}
	scopes, err := Scopes(hoardSchemas)
	if err != nil {
		t.Fatal(err)
	}
	if i := slices.IndexFunc(scopes, func(s string) bool { return strings.HasPrefix(s, "hoard_keys:") }); i >= 0 {
		t.Errorf("a scope of a Private resource: %s", scopes[i])
	}
	f := hoardApp(t)
	h := f.make(hoardAnn, "/hoards", `{"name":"h"}`)
	if f.put(h, 1) != 1 {
		t.Fatal("the module's insert made no key")
	}
	var key string
	if err := f.pool.QueryRow(t.Context(), `SELECT id::text FROM hoard_keys LIMIT 1`).Scan(&key); err != nil {
		t.Fatal(err)
	}
	for _, c := range [][2]string{{"GET", "/hoard_keys"}, {"POST", "/hoard_keys"}, {"GET", "/hoard_keys/" + key}, {"PUT", "/hoard_keys/" + key},
		{"PATCH", "/hoard_keys/" + key}, {"DELETE", "/hoard_keys/" + key}, {"POST", "/hoard_keys/" + key + "/restore"}} {
		if code, b := f.do(hoardAnn, c[0], c[1], `{}`, "If-Match", `"1"`); code != 404 {
			t.Errorf("%s %s: %d %s", c[0], c[1], code, b)
		}
	}
	for _, path := range []string{"/openapi.json", "/", "/hoards/" + h} {
		if code, b := f.do(hoardAnn, "GET", path, "", "Accept", "application/vnd.z0+json"); code != 200 || strings.Contains(b, "hoard_key") {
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
	f := hoardApp(t)
	h := f.make(hoardAnn, "/hoards", `{"name":"h"}`)
	f.put(h, 1)
	var key string
	if err := f.pool.QueryRow(t.Context(), `SELECT id::text FROM hoard_keys LIMIT 1`).Scan(&key); err != nil {
		t.Fatal(err)
	}
	ann := Principal{Actor: "n-ann", Kind: KindPerson}
	for name, fn := range map[string]func(tx Tx) error{
		"create":  func(tx Tx) error { _, err := tx.Create("hoard_key", map[string]any{"hoard_id": h}); return err },
		"update":  func(tx Tx) error { _, err := tx.Update("hoard_key", key, map[string]any{"hoard_id": h}); return err },
		"patch":   func(tx Tx) error { _, err := tx.Patch("hoard_key", key, map[string]any{"label": "x"}); return err },
		"delete":  func(tx Tx) error { _, err := tx.Delete("hoard_key", key); return err },
		"restore": func(tx Tx) error { _, err := tx.Restore("hoard_key", key); return err },
		"action":  func(tx Tx) error { _, err := tx.Action("hoard_key", key, "lock", nil); return err },
		"get":     func(tx Tx) error { _, _, err := tx.Get("hoard_key", key); return err },
		"list":    func(tx Tx) error { _, err := tx.List("hoard_key", 10); return err },
		"allowed": func(tx Tx) error { return Allowed(tx.Context(), Request{Resource: "hoard_key", Op: OpDelete}, ann) },
	} {
		if err := Do(f.a.Context(t.Context()), As(ann), fn); err == nil {
			t.Errorf("Do %s of a Private resource: no error", name)
		}
	}
	for name, text := range map[string]string{"create": "create", "delete": "delete:" + key} {
		if code, b := f.do(hoardAnn, "POST", "/hoard_notes", `{"hoard_id":"`+h+`","text":"`+text+`"}`); code != 422 {
			t.Errorf("a Hook's Writer %s of a Private resource: %d %s", name, code, b)
		}
	}
	for _, item := range []string{`{"resource":"hoard_keys","op":"create","body":{}}`, `{"resource":"hoard_keys","op":"delete","id":"` + key + `","if_match":1}`} {
		if code, b := f.do(hoardAnn, "POST", "/batch", `{"operations":[`+item+`]}`); code < 400 {
			t.Errorf("/batch %s: %d %s", item, code, b)
		}
	}
	if code, b := f.do(hoardAnn, "POST", "/approval_requests", `{"operation":"delete_hoard_key","record_id":"`+key+`","input":{},"expires_at":"`+inAnHour()+`"}`); code != 422 || !strings.Contains(b, "unknown_operation") {
		t.Errorf("an approval of a Private resource: %d %s", code, b)
	}
	if code, b := f.do(hoardAnn, "GET", "/hoards/"+h+"?expand=hoard_keys", "", "Accept", "application/vnd.z0+json"); code != 400 {
		t.Errorf("an expand of a Private resource: %d %s", code, b)
	}
	if f.live(h) != 1 || f.count(`SELECT count(*) FROM hoard_keys`) != 1 {
		t.Error("an entry wrote a key")
	}
	input := `{"hit":"PRIORITY","inputs":[{"name":"n","value":{"count":{"resource":"hoard_key"}}}],"outputs":[{"name":"effect","values":["deny","allow"]}],"default":{"effect":"deny"},"rows":[` + allowRow + `]}`
	if _, err := pgNew(t, hoardSchemas, hoardSeed("hoard", input)); err == nil || !strings.Contains(err.Error(), "Private") {
		t.Errorf("a table that reads a Private resource: %v", err)
	}
}

// hoardSeed is the seed of one table of resource, the others' allowing all.
func hoardSeed(resource, tbl string) Option {
	var tables []map[string]any
	for _, s := range hoardSchemas {
		r, _, _ := resourceOf(s)
		var t any = tableOf("[" + allowRow + "]")
		if r.Name == resource {
			t = json.RawMessage(tbl)
		}
		tables = append(tables, map[string]any{"name": "allow-" + r.Name, "resource": r.Name, "table": t})
	}
	b, _ := json.Marshal(tables)
	return WithSeed(b)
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
		"an input":           {table(`"inputs":[{"name":"n","value":{"count":{"resource":"hoard"}}}],`, row(`{"field":"$input.n","gt":0}`)), "Private"},
		"a field given":      {table("", `{"key":"r","when":{"field":"$actor.id","ne":null},"then":{"effect":"allow","fields":["label"]}}`), "Private"},
		"the principal":      {table("", row(`{"all":[{"field":"$request.action","eq":"delete"},{"field":"$actor.id","eq":"n-ann"},{"field":"$request.kind","eq":"person"}]}`)), ""},
	} {
		_, err := pgNew(t, hoardSchemas, hoardSeed("hoard_key", c.tbl))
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
	f := hoardApp(t)
	for _, n := range []int{0, 1, 5000} {
		h := f.make(hoardAnn, "/hoards", `{"name":"h"}`)
		if got := f.put(h, n); got != int64(n) {
			t.Fatalf("%d keys made, want %d", got, n)
		}
		before := f.statements()
		if code, b := f.remove(hoardAnn, h); code != 200 && code != 204 {
			t.Fatalf("delete of a hoard of %d keys: %d %s", n, code, b)
		}
		want := 1
		if n == 0 {
			want = 0
		}
		if got := f.statements() - before; got != want || f.live(h) != 0 {
			t.Errorf("%d keys: %d statements, %d live, want %d and 0", n, got, f.live(h), want)
		}
		if got := f.count(`SELECT count(*) FROM hoard_keys WHERE hoard_id = $1 AND (deleted_by IS DISTINCT FROM 'n-ann' OR version <> 2)`, h); got != 0 {
			t.Errorf("%d keys not stamped by the deleter", got)
		}
	}
	h := f.make(hoardAnn, "/hoards", `{"name":"h"}`)
	f.put(h, 3)
	if code, b := f.remove(hoardBob, h); code != 409 || !strings.Contains(b, "referenced") {
		t.Errorf("a refused cascade: %d %s", code, b)
	}
	if f.live(h) != 3 || f.count(`SELECT count(*) FROM hoards WHERE id = $1 AND deleted_at IS NULL AND version = 1`, h) != 1 {
		t.Error("a refused cascade wrote")
	}
	empty := f.make(hoardAnn, "/hoards", `{"name":"h"}`)
	if code, b := f.remove(hoardBob, empty); code != 200 && code != 204 {
		t.Errorf("a hoard with no key, under a row that refuses the delete of a key: %d %s", code, b)
	}
}

// Raw writes of a Private table and its cascade leave no outbox row and change no version of the parent: 100 module inserts and the
// cascade of the 100 children leave none for hoard_key, though a handler covers every resource; the parent's version is 1 until its own
// delete, 2 after. A routed child of the same parent is deleted per row, with its own outbox row.
// Law: OutboxRows.rows_of_commit
// Law: Reference.cascade_is_chain
func TestAPrivateCascadeLeavesNoOutboxRowAndARoutedChildKeepsItsOwn(t *testing.T) {
	t.Parallel()
	f := hoardApp(t)
	h := f.make(hoardAnn, "/hoards", `{"name":"h"}`)
	note := f.make(hoardAnn, "/hoard_notes", `{"hoard_id":"`+h+`","text":"n"}`)
	for range 100 {
		f.put(h, 1)
	}
	if v := f.count(`SELECT version FROM hoards WHERE id = $1`, h); v != 1 {
		t.Errorf("the module's inserts moved the parent to version %d", v)
	}
	if code, b := f.remove(hoardAnn, h); code != 200 && code != 204 {
		t.Fatalf("delete: %d %s", code, b)
	}
	if v := f.count(`SELECT version FROM hoards WHERE id = $1`, h); v != 2 {
		t.Errorf("the parent's version after its delete: %d, want 2", v)
	}
	if f.live(h) != 0 || f.count(`SELECT count(*) FROM hoard_notes WHERE id = $1 AND deleted_at IS NOT NULL`, note) != 1 {
		t.Error("the cascade left a child live")
	}
	if n := f.count(`SELECT count(*) FROM z0_outbox WHERE resource = 'hoard_key'`); n != 0 {
		t.Errorf("%d outbox rows of a Private resource", n)
	}
	if n := f.count(`SELECT count(*) FROM z0_outbox WHERE resource = 'hoard_note' AND record_id = $1::uuid AND op = 'delete'`, note); n != 1 {
		t.Errorf("%d outbox rows of the routed child's delete, want 1", n)
	}
	if _, err := pgNew(t, hoardSchemas, append(allowTables(hoardSchemas...), withHandler(th("keys", nil, "hoard_key")))...); err == nil || !strings.Contains(err.Error(), "Private") {
		t.Errorf("a handler for a Private resource: %v", err)
	}
}

// A raw insert of a Private row reads in its own statement that its parent is live, so under SERIALIZABLE it and the parent's cascade
// conflict: in either order, and interleaved either way, no live key names a deleted hoard, and the insert after the delete makes none.
// Law: Reference.raw_put_preserves
// Law: Reference.unread_parent_put_breaks
func TestARawPrivateInsertAndTheParentsDeleteKeepNoOrphan(t *testing.T) {
	t.Parallel()
	f := hoardApp(t)
	// the delete first, then the insert: the insert makes nothing
	h := f.make(hoardAnn, "/hoards", `{"name":"h"}`)
	if code, b := f.remove(hoardAnn, h); code != 200 && code != 204 {
		t.Fatalf("delete: %d %s", code, b)
	}
	if n := f.put(h, 1); n != 0 {
		t.Errorf("an insert after the delete made %d keys", n)
	}
	// the insert first, then the delete: the cascade takes it
	h = f.make(hoardAnn, "/hoards", `{"name":"h"}`)
	f.put(h, 1)
	if code, b := f.remove(hoardAnn, h); code != 200 && code != 204 || f.live(h) != 0 {
		t.Fatalf("delete after an insert: %d %s, %d live", code, b, f.live(h))
	}
	// interleaved: the insert's transaction reads the live parent (and writes, or not yet), the delete commits, then the insert commits
	for _, early := range []bool{true, false} {
		h = f.make(hoardAnn, "/hoards", `{"name":"h"}`)
		tx, err := f.pool.BeginTx(t.Context(), pgx.TxOptions{IsoLevel: pgx.Serializable})
		if err != nil {
			t.Fatal(err)
		}
		if early {
			_, err = tx.Exec(t.Context(), hoardPut, h, 1)
		} else {
			_, err = tx.Exec(t.Context(), `SELECT 1 FROM hoards WHERE id = $1`, h) // the snapshot, before the delete
		}
		if err != nil {
			t.Fatal(err)
		}
		if code, b := f.remove(hoardAnn, h); code != 200 && code != 204 {
			t.Fatalf("delete: %d %s", code, b)
		}
		if !early {
			_, err = tx.Exec(t.Context(), hoardPut, h, 1)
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
		t.Errorf("%d live keys name a deleted hoard", n)
	}
}

// A NoRestore resource has no restore operation, route, scope or /batch restore, no Do or Hook restores it under a table that allows every
// request, and no approval cites its restore: a deleted record stays deleted.
// Law: Reference.deleted_stays_deleted
// Law: Scopes.one_op_one_scope
func TestANoRestoreRecordStaysDeleted(t *testing.T) {
	t.Parallel()
	ops, err := Operations(hoardSchemas)
	if err != nil {
		t.Fatal(err)
	}
	if slices.ContainsFunc(ops, func(o Operation) bool { return o.Resource == "hoard_seal" && o.Op == OpRestore }) ||
		!slices.ContainsFunc(ops, func(o Operation) bool { return o.Resource == "hoard_seal" && o.Op == OpDelete }) {
		t.Errorf("the operations of a NoRestore resource: %+v", ops)
	}
	scopes, _ := Scopes(hoardSchemas)
	if slices.Contains(scopes, "hoard_seals:restore") || !slices.Contains(scopes, "hoard_seals:delete") {
		t.Errorf("the scopes of a NoRestore resource: %v", scopes)
	}
	f := hoardApp(t)
	seal := f.make(hoardAnn, "/hoard_seals", `{"label":"s"}`)
	if code, b := f.do(hoardAnn, "DELETE", "/hoard_seals/"+seal, "", "If-Match", `"1"`); code != 200 && code != 204 {
		t.Fatalf("delete: %d %s", code, b)
	}
	if code, b := f.do(hoardAnn, "POST", "/hoard_seals/"+seal+"/restore", "", "If-Match", `"2"`); code != 404 {
		t.Errorf("the restore route: %d %s", code, b)
	}
	if code, b := f.do(hoardAnn, "POST", "/batch", `{"operations":[{"resource":"hoard_seals","op":"restore","id":"`+seal+`","if_match":2}]}`); code < 400 {
		t.Errorf("/batch restore: %d %s", code, b)
	}
	if err := Do(f.a.Context(t.Context()), As(Principal{Actor: "n-ann", Kind: KindPerson}), func(tx Tx) error { _, err := tx.Restore("hoard_seal", seal); return err }); err == nil || !strings.Contains(err.Error(), "NoRestore") {
		t.Errorf("Do restore: %v", err)
	}
	h := f.make(hoardAnn, "/hoards", `{"name":"h"}`)
	if code, b := f.do(hoardAnn, "POST", "/hoard_notes", `{"hoard_id":"`+h+`","text":"restore:`+seal+`"}`); code != 422 {
		t.Errorf("a Hook's Writer restore: %d %s", code, b)
	}
	if code, b := f.do(hoardAnn, "POST", "/approval_requests", `{"operation":"restore_hoard_seal","record_id":"`+seal+`","input":{},"expires_at":"`+inAnHour()+`"}`); code != 422 || !strings.Contains(b, "unknown_operation") {
		t.Errorf("an approval of a restore: %d %s", code, b)
	}
	if n := f.count(`SELECT count(*) FROM hoard_seals WHERE id = $1 AND deleted_at IS NULL`, seal); n != 0 {
		t.Error("the deleted seal is live again")
	}
}

// A resource named like a Private one, or with its plural, is refused at start: the two would share a table.
func TestANameClashWithAPrivateResourceIsRefused(t *testing.T) {
	t.Parallel()
	if _, err := resources([]Interface{Hoard{}, HoardKey{}, HoardKeyTwin{}}); err == nil || !strings.Contains(err.Error(), `"hoard_keys" already used`) {
		t.Errorf("a resource with the plural of a Private one: %v", err)
	}
}

// HoardLatch is Private with what a Private resource cannot have: a Hook, an action, Writers.
type HoardLatch struct{ Schema }

func (HoardLatch) Private() bool     { return true }
func (HoardLatch) Writers() bool     { return true }
func (HoardLatch) Fields() []Field   { return []Field{Enum("state").Values("open", "shut").Default("open")} }
func (HoardLatch) Edges() []Edge     { return []Edge{To("hoard", Hoard{}).Cascade()} }
func (HoardLatch) Actions() []Action { return []Action{Act("shut").Sets("state", "shut").From("open")} }
func (HoardLatch) Hook() Hook {
	return func(context.Context, Request, map[string]any) error { return nil }
}

// HoardPointer names a HoardKey: no edge may target a Private resource.
type HoardPointer struct{ Schema }

func (HoardPointer) Fields() []Field { return []Field{String("label").MaxLen(40).Optional()} }
func (HoardPointer) Edges() []Edge   { return []Edge{To("key", HoardKey{}).Optional()} }

// A Private resource with a Hook, an action or Writers, and an edge that targets a Private resource, are refused at start; a Private
// resource's own Cascade edge to its parent is accepted.
// Law: SetWrite.hook_once_breaks
// Law: SetWrite.named_kid_once_breaks
func TestAPrivateResourceRefusesAHookAndANamingEdge(t *testing.T) {
	t.Parallel()
	if _, err := resources([]Interface{Hoard{}, HoardKey{}}); err != nil {
		t.Fatalf("a Private child: %v", err)
	}
	_, err := resources([]Interface{Hoard{}, HoardLatch{}})
	for _, want := range []string{"Private", "Hook", "action shut", "Writers"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("a Private resource with a Hook, an action and Writers: %v, want %q", err, want)
		}
	}
	if _, err := resources([]Interface{Hoard{}, HoardKey{}, HoardPointer{}}); err == nil || !strings.Contains(err.Error(), "Private") {
		t.Errorf("an edge that targets a Private resource: %v", err)
	}
}

// HoardKeyTwin takes the plural, and so the table, of HoardKey.
type HoardKeyTwin struct{ Schema }

func (HoardKeyTwin) Plural() string  { return "hoard_keys" }
func (HoardKeyTwin) Fields() []Field { return []Field{String("label").MaxLen(40).Optional()} }
