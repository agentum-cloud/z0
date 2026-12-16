// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/postgres"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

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

// M1 of the 18.8-S review: a sealed Secret opens only for the code that owns its resource. The plugin that declares the hoard (keeper) reads its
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

// Go-must 3: a Digest the Hook sets is no sealed Secret: the app runs it with no key encryption key, its column holds the digest as the Hook wrote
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
	u := pgDB(t, schemas, allowAllSeed(schemas)...)
	pool, err := pgxpool.New(t.Context(), u)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return sealApp(t, pool, more...), pool, u
}

// sealApp is the app of Kist and Tin over pool.
func sealApp(t *testing.T, pool *pgxpool.Pool, more ...Option) *App {
	t.Helper()
	schemas := []Interface{Kist{}, Tin{}}
	a, err := New(schemas, append(append(allowAllSeed(schemas), withTuning(tuneOf(t)), WithPool(pool), asAnn), more...)...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	return a
}

func serveApp(t *testing.T, a *App) string {
	t.Helper()
	ts := httptest.NewServer(a)
	t.Cleanup(ts.Close)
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

// Go-must 1, 4, 7: a Secret value is stored sealed, never as its text, in a text column whatever its type; it opens with the key and the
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
	decls := DeclaredSettings(a.Context(t.Context()))
	if len(decls) == 0 {
		t.Fatal("the app's context lists no setting: the check below would see nothing")
	}
	for _, s := range decls {
		if k := strings.ToLower(s.Key); strings.Contains(k, "kek") || strings.Contains(k, "encryption") || strings.Contains(k, "seal") {
			t.Errorf("the setting %s names the key encryption key: it is an option of the app, never a setting", s.Key)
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

// Go-must 6: a seal copied by SQL to another record, to another Secret field of the same record, or to the record of the same id of another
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

// Go-must 2: an app needs a key encryption key when a resource it runs declares a Secret field, or it serves the settings resource; it starts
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

// Go-must 2: an app let start with no key where it needs one (the test seam) refuses a write that must seal, and stores no row; a NULL Secret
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
	t.Cleanup(a.Close)
	return &apFix{t, a}
}

// rawDo runs fn on a raw transaction of the app's store.
func (f *apFix) rawDo(fn func(tx pgx.Tx) error) {
	f.t.Helper()
	if err := f.a.store.(*postgres.Store).DoRaw(f.t.Context(), postgres.RunOptions{}, func(raw pgx.Tx, _ model.Tx) error { return fn(raw) }); err != nil {
		f.t.Fatal(err)
	}
}

// D1 of the review: core's approval_request alone needs no key, and its secrets stay NULL when the request hides nothing: the four-eyes run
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

// Go-must 2: the approval of a write of a Redacted setting, in an app let start with no key (the test seam), is refused and leaves no row.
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

// Go-must 8, 9, 11: a rotation. Values sealed under the old key (live, deleted, an approval's secrets) are sealed again by Rewrap under the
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
	code := run(context.Background(), []string{"rewrap"}, envOf("DATABASE_URL", u), nil, &out, &errs, []Interface{Kist{}, Tin{}}, append(allowAllSeed([]Interface{Kist{}, Tin{}}), WithKeyEncryptionKey(kekB))...)
	if code != 0 || !strings.Contains(out.String(), "rewrap: 0 values") {
		t.Errorf("the command: %d %s %s", code, out.String(), errs.String())
	}
}

// Go-must 8: a rewrap visits every row present at its start, past one batch (a batch is 100 rows): 203 values sealed under the old key are each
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

// Go-must 8: a write between the rewrap's read of a value and its conditional write wins: the rewrap's transaction is a serialization failure,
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
