// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package audit_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/audit"
	"github.com/agentum-cloud/z0/internal/platform/platformtest"
	"github.com/agentum-cloud/z0/pgtest"
)

type Note struct{ z0.Schema }

func (Note) Fields() []z0.Field {
	return []z0.Field{
		z0.String("title").MaxLen(50).Filter(),
		z0.String("body").MaxLen(50).Optional(),
		z0.String("memo").MaxLen(50).Optional(),
		z0.String("pin").MaxLen(50).Optional().Secret(),
		z0.Enum("status").Values("new", "approved").Default("new"),
	}
}

func (Note) Actions() []z0.Action {
	return []z0.Action{z0.Act("approve").Sets("status", "approved").From("new")}
}

// Hook: a note titled "hook" writes an order through the Writer (an inner write of the same transaction).
func (Note) Hook() z0.Hook {
	return func(ctx context.Context, r z0.Request, rec map[string]any) error {
		if r.Op == z0.OpCreate && rec["title"] == "hook" {
			_, err := z0.WriterFrom(ctx).Create("order", map[string]any{"title": "from-hook"})
			return err
		}
		return nil
	}
}

type Order struct{ z0.Schema }

func (Order) Fields() []z0.Field { return []z0.Field{z0.String("title").MaxLen(50)} }

type Line struct{ z0.Schema }

func (Line) Fields() []z0.Field { return []z0.Field{z0.String("title").MaxLen(50)} }
func (Line) Edges() []z0.Edge   { return []z0.Edge{z0.To("order", Order{}).Part()} }

// own are the app's resources; the plugin brings Audit, which audit.SQL and z0.Scopes see only in schemas (they take the list they are given).
var own = []z0.Interface{Note{}, Order{}, Line{}}
var schemas = append(slices.Clone(own), audit.Audit{})

// writes is the actions a table below judges: every write.
const writes = `["create","update","patch","delete","restore","approve"]`

// table is the permission table of one resource. outputs fields: the mask of an allow row.
func table(resource string, rows ...string) string {
	return `{"name":"` + resource + `","resource":"` + resource + `","table":{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]},` +
		`{"name":"fields","type":"list"}],"default":{"effect":"deny"},"rows":[` + strings.Join(rows, ",") + `]}}`
}

// allowAll admits every request (a row of no condition but the action's existence).
const allowAll = `{"key":"all","when":{"field":"$request.action","ne":null},"then":{"effect":"allow"}}`

// The rows of note: every write is allowed, a get shows every field to whoever the first row admits (the writer here), and another get row
// (which no request of the tests meets) leaves memo out. The names the trail keeps no value of are the table's: memo is hidden in
// every row of the trail, though the writer sees it.
const (
	getAll    = `{"key":"get-all","when":{"field":"$request.action","in":["get","list"]},"then":{"effect":"allow"}}`
	getClerk  = `{"key":"get-clerk","when":{"all":[{"field":"$request.action","in":["get","list"]},{"field":"title","eq":"never"}]},"then":{"effect":"allow","fields":["title","body","status"]}}`
	writeNote = `{"key":"write","when":{"all":[{"field":"$request.action","in":` + writes + `}]},"then":{"effect":"allow"}}`
)

func seedOf(tables ...string) []byte { return []byte("[" + strings.Join(tables, ",") + "]") }

const aud = "https://api.test"

func verify(scopes []string) func(context.Context, string) (z0.Principal, error) {
	return func(_ context.Context, tok string) (z0.Principal, error) {
		return z0.Principal{Actor: tok, Scopes: scopes, Audience: []string{aud, aud + "/mcp"}}, nil
	}
}

// kekA seals the Secret of every rig; kekB is the key a rotation moves to.
var kekA, kekB = []byte("0123456789abcdef0123456789abcdef"), []byte("fedcba9876543210fedcba9876543210")

// A rewrap after a rotation seals the Secret pin again under the new key and leaves no row in the trail: it moves no version, and the trigger
// has no change to write (law Sealed).
// Law: Sealed.rewrap_same_plain
func TestRewrapLeavesNoAuditRow(t *testing.T) {
	t.Parallel()
	seed := seedOf(table("note", writeNote, getAll), table("order", allowAll), table("line", allowAll), table("audit", allowAll))
	g := newRig(t, seed)
	if c, b := g.ask("POST", "/notes", `{"title":"a","pin":"PIN-AUDIT-1"}`); c != 201 {
		t.Fatalf("create: %d %s", c, b)
	}
	count := func() (n int) {
		if err := g.pool.QueryRow(context.Background(), `SELECT count(*) FROM audits`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	before := count()
	all, err := z0.Scopes(schemas)
	if err != nil {
		t.Fatal(err)
	}
	rotated, err := z0.New(own, audit.Plugin(), platformtest.Pools(g.pool), platformtest.Fixture(seed), z0.WithKeyEncryptionKey(kekB, kekA), z0.WithAuth(aud, verify(all), "https://idp.test"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(rotated.Close)
	if n, err := rotated.Rewrap(context.Background()); n != 1 || err != nil {
		t.Fatalf("rewrap: %d %v, want the one pin", n, err)
	}
	if after := count(); after != before {
		t.Errorf("a rewrap wrote %d rows of the trail", after-before)
	}
	var trail string
	if err := g.pool.QueryRow(context.Background(), `SELECT coalesce(string_agg(t::text, ' '), '') FROM audits t`).Scan(&trail); err != nil || strings.Contains(trail, "PIN-AUDIT-1") {
		t.Errorf("the trail holds the pin (%v): %s", err, trail)
	}
}

// A write that changes only a Secret leaves a row that says so, {"pin":{"changed":true}} (core compares the values
// opened and names the field in its announcement); a write that leaves the Secret as it was does not name it, though its column holds a fresh
// seal. No row holds a value of it.
// Law: Audit.audit_row_of_commit
func TestAChangedSecretIsMarkedChanged(t *testing.T) {
	t.Parallel()
	g := newRig(t, seedOf(table("note", allowAll), table("audit", allowAll)))
	id := g.create("/notes", `{"title":"a","pin":"PIN-ONE"}`)
	for _, body := range []string{`{"pin":"PIN-TWO"}`, `{"title":"b"}`} {
		if c, b := g.ask("PATCH", "/notes/"+id, body); c != 200 {
			t.Fatalf("patch %s: %d %s", body, c, b)
		}
	}
	rs := g.trail("note")
	if len(rs) != 3 {
		t.Fatalf("the trail has %d rows, want the create and two patches: %+v", len(rs), rs)
	}
	_, inTitle := rs[2].Changes["pin"]
	if !changed(rs[0].Changes["pin"]) || len(rs[1].Changes) != 1 || !changed(rs[1].Changes["pin"]) || inTitle {
		t.Errorf("the rows: create %v, pin %v, title %v", rs[0].Changes, rs[1].Changes, rs[2].Changes)
	}
	if s := fmt.Sprint(rs); strings.Contains(s, "PIN-ONE") || strings.Contains(s, "PIN-TWO") {
		t.Errorf("the trail holds a value of the Secret: %s", s)
	}
}

// rig is an app on its own database, the trail on, and a way to ask as alice and to read the trail.
type rig struct {
	t    *testing.T
	ts   *httptest.Server
	pool *pgxpool.Pool
	app  *z0.App
}

// newRig makes a database with the tables and the triggers audit.SQL prints (off names the resources it leaves out), and an app whose
// policy is seed. With no PostgreSQL it fails.
func newRig(t *testing.T, seed []byte, off ...string) *rig {
	t.Helper()
	return newRigWith(t, seed, off)
}

// newRigWith is newRig with more options for the app (a handler, say).
func newRigWith(t *testing.T, seed []byte, off []string, more ...z0.Option) *rig {
	t.Helper()
	return newRigOf(t, own, "", seed, off, more...)
}

// newRigOf is newRigWith of the resources of, whose tables are those of testdata/schema.sql and what tables adds.
func newRigOf(t *testing.T, of []z0.Interface, tables string, seed []byte, off []string, more ...z0.Option) *rig {
	t.Helper()
	ctx := context.Background()
	schemas := append(slices.Clone(of), audit.Audit{})
	ddl, err := os.ReadFile("testdata/schema.sql")
	if err != nil {
		t.Fatal(err)
	}
	sql := audit.SQL
	if platformtest.Protected() {
		sql = audit.BusinessSQL
	}
	trail, err := sql(schemas, off...)
	if err != nil {
		t.Fatal(err)
	}
	// A copy of a template built once per DDL list, under a name of its own: the copy's statistics start at zero (they are kept per
	// database), so the index builds of the DDL count no scan of audits here, and parallel rigs never pick one name.
	var pool *pgxpool.Pool
	if platformtest.Protected() {
		core, err := audit.SQL(nil)
		if err != nil {
			t.Fatal(err)
		}
		pool, _ = platformtest.Split(t, string(ddl)+"\n-- z0:platform\n"+core+"\n-- z0:business\n"+tables+trail, nil)
	} else {
		pool, err = pgxpool.New(ctx, pgtest.FromDDL(t, string(ddl)+tables+trail))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(pool.Close)
	}
	if _, err := platformtest.FixtureDB(t, pool).Exec(ctx, `SELECT pg_stat_reset_single_table_counters('audits'::regclass)`); err != nil {
		t.Fatal(err)
	}
	all, err := z0.Scopes(schemas)
	if err != nil {
		t.Fatal(err)
	}
	app, err := z0.New(of, append(append([]z0.Option{audit.Plugin()}, platformtest.Pools(pool), platformtest.Fixture(seed), z0.WithKeyEncryptionKey(kekA),
		z0.WithAuth(aud, verify(append(all, "routes:copy_note")), "https://idp.test")), more...)...) // the scope of the route of sight_test.go
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	ts := httptest.NewServer(app)
	t.Cleanup(ts.Close)
	return &rig{t, ts, pool, app}
}

// ask is a request as alice; a PATCH, PUT or DELETE reads the ETag of the record first. It returns the status and the body.
func (g *rig) ask(method, path, body string) (int, string) {
	g.t.Helper()
	send := func(m, p, b string, hdr ...string) (int, string, http.Header) {
		r, _ := http.NewRequest(m, g.ts.URL+p, strings.NewReader(b))
		r.Header.Set("Authorization", "Bearer alice")
		r.Header.Set("Content-Type", "application/json")
		for i := 0; i+1 < len(hdr); i += 2 {
			r.Header.Set(hdr[i], hdr[i+1])
		}
		resp, err := http.DefaultClient.Do(r)
		if err != nil {
			g.t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		out, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(out), resp.Header
	}
	if method == "POST" && !strings.Contains(path, "/restore") || method == "GET" {
		c, b, _ := send(method, path, body)
		return c, b
	}
	rec := path
	if i := strings.Index(path, "/restore"); i > 0 {
		rec = path[:i]
	}
	_, _, h := send("GET", rec, "", "Accept", "application/vnd.z0+json")
	c, b, _ := send(method, path, body, "If-Match", h.Get("ETag"))
	return c, b
}

func (g *rig) create(path, body string) string {
	g.t.Helper()
	c, b := g.ask("POST", path, body)
	var rec struct{ ID string }
	if err := json.Unmarshal([]byte(b), &rec); c != 201 || err != nil {
		g.t.Fatalf("POST %s: %d %s", path, c, b)
	}
	return rec.ID
}

// row is one row of the trail.
type row struct {
	Resource, Op, Action, Handler, RequestID, By string
	Changes                                      map[string]any
}

// trail is the rows of the trail of one resource, oldest first: by record_version, then created_at, as docs/audit.md orders a record's rows
// (two rows of a record may share an instant; the versions have no tie).
func (g *rig) trail(resource string) []row {
	g.t.Helper()
	rs, err := g.pool.Query(context.Background(), `SELECT resource, op, coalesce(action, ''), coalesce(handler, ''), coalesce(request_id, ''), coalesce(created_by, ''), changes
		FROM audits WHERE resource = $1 ORDER BY record_version, created_at, id`, resource)
	if err != nil {
		g.t.Fatal(err)
	}
	defer rs.Close()
	var out []row
	for rs.Next() {
		var r row
		var ch []byte
		if err := rs.Scan(&r.Resource, &r.Op, &r.Action, &r.Handler, &r.RequestID, &r.By, &ch); err != nil {
			g.t.Fatal(err)
		}
		_ = json.Unmarshal(ch, &r.Changes)
		out = append(out, r)
	}
	return out
}

func changed(v any) bool {
	m, ok := v.(map[string]any)
	return ok && m["changed"] == true && len(m) == 1
}

func ops(rs []row) string {
	var s []string
	for _, r := range rs {
		s = append(s, r.Op+"/"+r.Action)
	}
	return strings.Join(s, " ")
}

// A create, a patch, an action, a delete and a restore each leave one row with every member, the actor and the
// request; a Secret field is {"changed":true} and never its value.
func TestEveryOperationLeavesOneRow(t *testing.T) {
	t.Parallel()
	g := newRig(t, seedOf(table("note", allowAll), table("audit", allowAll)))
	id := g.create("/notes", `{"title":"a","pin":"1234"}`)
	for _, step := range [][3]string{
		{"PATCH", "/notes/" + id, `{"title":"b"}`},
		{"PATCH", "/notes/" + id, `{"status":"approved"}`},
		{"DELETE", "/notes/" + id, ``},
		{"POST", "/notes/" + id + "/restore", ``},
	} {
		if c, b := g.ask(step[0], step[1], step[2]); c/100 != 2 {
			t.Fatalf("%s %s: %d %s", step[0], step[1], c, b)
		}
	}
	rs := g.trail("note")
	if got := ops(rs); got != "create/ patch/ patch/approve delete/ restore/" {
		t.Fatalf("the trail is %q", got)
	}
	r := rs[0]
	if r.By != "alice" || r.RequestID == "" || r.Changes["title"] != "a" || !changed(r.Changes["pin"]) {
		t.Errorf("the create row: %+v", r)
	}
	if rs[1].Changes["title"].([]any)[1] != "b" || rs[2].Changes["status"].([]any)[1] != "approved" || len(rs[3].Changes) != 0 || len(rs[4].Changes) != 0 {
		t.Errorf("the changes of the patch, the action, the delete and the restore: %v %v %v %v", rs[1].Changes, rs[2].Changes, rs[3].Changes, rs[4].Changes)
	}
	if rs[1].RequestID == r.RequestID {
		t.Errorf("two requests share the request id %q", r.RequestID)
	}
	if strings.Contains(fmt.Sprint(rs), "1234") {
		t.Errorf("a Secret is in the trail: %v", rs)
	}
}

// A field some allow get row leaves out has no value in any row, whatever the writer sees (alice sees every field,
// and reads memo back), whatever the row's condition; a shown field has its values; a write core did not announce is names only, and one that
// changes no user field leaves no row.
func TestAFieldSomeGetRowLeavesOutHoldsNoValueWhateverTheWriterSees(t *testing.T) {
	t.Parallel()
	g := newRig(t, seedOf(table("note", getAll, getClerk, writeNote), table("audit", allowAll)))
	id := g.create("/notes", `{"title":"a","memo":"m-secret"}`)
	if c, b := g.ask("GET", "/notes/"+id, ``); c != 200 || !strings.Contains(b, "m-secret") {
		t.Fatalf("the writer does not see memo: %d %s", c, b)
	}
	if c, b := g.ask("PATCH", "/notes/"+id, `{"title":"b","memo":"m-two"}`); c != 200 {
		t.Fatalf("patch: %d %s", c, b)
	}
	rs := g.trail("note")
	if len(rs) != 2 || !changed(rs[0].Changes["memo"]) || rs[0].Changes["title"] != "a" || !changed(rs[1].Changes["memo"]) || strings.Contains(fmt.Sprint(rs), "m-") {
		t.Fatalf("a field a get row leaves out: %+v", rs)
	}
	if title, _ := rs[1].Changes["title"].([]any); len(title) != 2 || title[0] != "a" || title[1] != "b" {
		t.Errorf("a shown field keeps its values: %v", rs[1].Changes)
	}
	// raw SQL: no announcement (and none left over from the write before)
	if _, err := g.pool.Exec(t.Context(), `UPDATE notes SET body = 'raw' WHERE id = $1`, id); err != nil {
		t.Fatal(err)
	}
	if _, err := g.pool.Exec(t.Context(), `UPDATE notes SET updated_at = now() WHERE id = $1`, id); err != nil {
		t.Fatal(err)
	}
	rs = g.trail("note")
	if len(rs) != 3 || rs[2].Op != "update" || len(rs[2].Changes) != 1 || !changed(rs[2].Changes["body"]) {
		t.Errorf("an unannounced write: %d rows, last %+v", len(rs), rs[len(rs)-1])
	}
}

// The trigger of an app that made pin a Secret after it printed the trail still lists pin among its fields ("pin" in its
// arguments); core's announcement hides every Secret of the live schema, so no value of pin is in any row.
func TestAStaleSecretFlagKeepsNoValue(t *testing.T) {
	t.Parallel()
	pgtest.Own(t) // the test replaces a trigger
	g := newRig(t, seedOf(table("note", allowAll), table("audit", allowAll)))
	makeTrail := audit.SQL
	if platformtest.Protected() {
		makeTrail = audit.BusinessSQL
	}
	trail, err := makeTrail(schemas)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(trail, `"pin"`) || !strings.Contains(trail, `"memo"`) {
		t.Fatal(`the trail lists pin, or has no "memo" to make it stale beside`)
	}
	if _, err := platformtest.Migrator(t, g.pool).Exec(t.Context(), strings.ReplaceAll(trail, `"memo"`, `"memo","pin"`)); err != nil {
		t.Fatal(err)
	}
	id := g.create("/notes", `{"title":"a","pin":"1234"}`)
	if c, b := g.ask("PATCH", "/notes/"+id, `{"pin":"5678"}`); c != 200 {
		t.Fatalf("patch: %d %s", c, b)
	}
	rs := g.trail("note")
	if len(rs) != 2 || !changed(rs[0].Changes["pin"]) || !changed(rs[1].Changes["pin"]) || strings.Contains(fmt.Sprint(rs), "1234") || strings.Contains(fmt.Sprint(rs), "5678") {
		t.Errorf("a Secret whose flag is stale has a value in the trail: %+v", rs)
	}
}

// A write core did not announce is stamped above the record's own stamp, so its row never sorts before the record's, but
// only within a clock skew: updated_at is a column a raw writer can set, and the time of its own audit row is not its to
// choose. A stamp of 2099, of infinity or of the largest timestamp leaves the row within a second of now(), and no later write fails.
func TestAnUnannouncedWriteIsNeverBeforeTheRecordsStamp(t *testing.T) {
	t.Parallel()
	g := newRig(t, coreOpen())
	// last is whether the newest row of the record is after upd (when upd is within the bound) and within a second of now() (always).
	last := func(table, id string) (after, bounded bool) {
		t.Helper()
		err := g.pool.QueryRow(t.Context(), `SELECT a.created_at > r.updated_at, a.created_at <= clock_timestamp() + interval '2 seconds'
			FROM audits a, `+table+` r WHERE r.id = $1 AND a.record_id = $1::text ORDER BY a.record_version DESC, a.created_at DESC LIMIT 1`, id).Scan(&after, &bounded)
		if err != nil {
			t.Fatal(err)
		}
		return after, bounded
	}
	raw := func(q string, args ...any) {
		t.Helper()
		if _, err := g.pool.Exec(t.Context(), q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	id := g.create("/notes", `{"title":"a"}`)
	raw(`UPDATE notes SET updated_at = now() + interval '500 milliseconds' WHERE id = $1`, id) // a record stamped ahead of this clock, inside the skew
	raw(`UPDATE notes SET body = 'raw' WHERE id = $1`, id)
	if after, bounded := last("notes", id); !after || !bounded {
		t.Errorf("a record a little ahead: the last row is after its updated_at %v, within the bound %v", after, bounded)
	}
	for _, stamp := range []string{"2099-01-01", "infinity", "294276-12-31 23:59:59.999999+00"} {
		order := g.made("/orders", `{"title":"o"}`)
		raw(`UPDATE orders SET updated_at = $2::timestamptz WHERE id = $1`, order.ID, stamp)
		raw(`UPDATE orders SET title = 'raw' WHERE id = $1`, order.ID)
		if _, bounded := last("orders", order.ID); !bounded {
			t.Errorf("updated_at %s: the row of the next raw write is stamped far ahead of now()", stamp)
		}
		raw(`UPDATE orders SET title = 'raw again' WHERE id = $1`, order.ID) // a later raw write still succeeds
		g.made("/lines", `{"title":"a","order_id":"`+order.ID+`"}`)          // and so does the bump a Part child makes in its parent
		if _, bounded := last("orders", order.ID); !bounded {
			t.Errorf("updated_at %s: the row of the Part bump is stamped far ahead of now()", stamp)
		}
	}
}

// A get row with a list of fields counts whatever its condition names. This one is for the actor "nobody"; a write
// by alice, whom it does not match, still leaves memo without a value, and the shown fields keep theirs.
func TestAGetRowForAnotherActorStillHidesItsFields(t *testing.T) {
	t.Parallel()
	const getNobody = `{"key":"get-nobody","when":{"all":[{"field":"$request.action","in":["get","list"]},{"field":"$actor.id","eq":"nobody"}]},"then":{"effect":"allow","fields":["title","body","status"]}}`
	g := newRig(t, seedOf(table("note", getAll, getNobody, writeNote), table("audit", allowAll)))
	id := g.create("/notes", `{"title":"a","body":"b-one","memo":"m-secret"}`)
	if c, b := g.ask("PATCH", "/notes/"+id, `{"memo":"m-two","body":"b-two"}`); c != 200 {
		t.Fatalf("patch: %d %s", c, b)
	}
	rs := g.trail("note")
	if len(rs) != 2 || !changed(rs[0].Changes["memo"]) || !changed(rs[1].Changes["memo"]) || strings.Contains(fmt.Sprint(rs), "m-") {
		t.Fatalf("memo has a value in the trail: %+v", rs)
	}
	if body, _ := rs[1].Changes["body"].([]any); len(body) != 2 || body[0] != "b-one" || body[1] != "b-two" {
		t.Errorf("a shown field keeps its values: %v", rs[1].Changes)
	}
}

// These leave no row: a refused write and a resource switched off. A Part parent's bump leaves a row of its own (the rows of a
// record are its versions; history_test.go), with no change in it.
func TestNoExtraRows(t *testing.T) {
	t.Parallel()
	g := newRig(t, seedOf(table("note", allowAll), table("order", allowAll), table("line", allowAll), table("audit", allowAll)), "note")
	if c, _ := g.ask("POST", "/notes", `{"body":"no title"}`); c != 400 {
		t.Fatalf("a note with no title: %d", c)
	}
	g.create("/notes", `{"title":"a"}`)
	order := g.create("/orders", `{"title":"o"}`)
	g.create("/lines", `{"title":"l","order_id":"`+order+`"}`)
	if n := len(g.trail("note")); n != 0 {
		t.Errorf("a resource switched off has %d rows", n)
	}
	if got := ops(g.trail("order")); got != "create/ update/" {
		t.Errorf("the order's trail after its line was added: %q", got)
	}
	lines := g.trail("line")
	if len(lines) != 1 || lines[0].Changes["title"] != "l" || strings.Contains(fmt.Sprint(lines[0].Changes), order) && lines[0].Changes["order_id"] != order {
		t.Errorf("the line's trail: %+v", lines)
	}
}

// The resource audit is closed until a row opens it, and no row lets a request create a row or delete one.
func TestTheAuditResourceIsClosedAndNeverWrittenByARequest(t *testing.T) {
	t.Parallel()
	g := newRig(t, seedOf(table("note", allowAll)))
	g.create("/notes", `{"title":"a"}`)
	if c, _ := g.ask("GET", "/audits", ``); c != 403 {
		t.Errorf("a read of audits with no row: %d", c)
	}
	g = newRig(t, seedOf(table("note", allowAll), table("audit", allowAll)))
	g.create("/notes", `{"title":"a"}`)
	c, b := g.ask("GET", "/audits", ``)
	if c != 200 || !strings.Contains(b, `"resource":"note"`) {
		t.Fatalf("a read of audits with a row that opens it: %d %s", c, b)
	}
	var page struct{ Items []struct{ ID string } }
	_ = json.Unmarshal([]byte(b), &page)
	if c, _ := g.ask("POST", "/audits", `{"resource":"note","record_id":"x","record_version":1,"op":"create","changes":{}}`); c != 403 {
		t.Errorf("a POST of an audit row, with a row that allows everything: %d", c)
	}
	if c, _ := g.ask("DELETE", "/audits/"+page.Items[0].ID, ``); c != 403 {
		t.Errorf("a DELETE of an audit row, with a row that allows everything: %d", c)
	}
	var n int
	if err := g.pool.QueryRow(t.Context(), `SELECT count(*) FROM audits WHERE resource = 'note'`).Scan(&n); err != nil || n != 1 { // the policy tables the seed puts in force leave rows of decision
		t.Errorf("rows after the refusals: %d %v", n, err)
	}
}

// Core's SERIALIZABLE paths never read audits: the table is written by the trigger and read by nothing of core, so its scans stay 0.
func TestNoCorePathReadsTheTrail(t *testing.T) {
	t.Parallel()
	g := newRig(t, seedOf(table("note", allowAll)))
	id := g.create("/notes", `{"title":"a"}`)
	g.ask("PATCH", "/notes/"+id, `{"title":"b"}`)
	g.ask("GET", "/notes", ``)
	time.Sleep(1500 * time.Millisecond) //testhygiene:ok the statistics of an idle connection reach the view within a second, and no condition says they have
	var seq, idx int64
	if err := g.pool.QueryRow(t.Context(), `SELECT coalesce(seq_scan, 0), coalesce(idx_scan, 0) FROM pg_stat_user_tables WHERE relname = 'audits'`).Scan(&seq, &idx); err != nil || seq+idx != 0 {
		t.Errorf("audits was scanned: seq %d idx %d (%v)", seq, idx, err)
	}
}

// A set write sends the writes of its members at once, each with its own announcement: the trail has one row for each member,
// with that member's id and its own change.
// Law: Audit.audit_row_of_commit
func TestASetWriteLeavesOneRowForEachMember(t *testing.T) {
	t.Parallel()
	g := newRig(t, seedOf(table("note", allowAll), table("audit", allowAll)))
	ids := map[string]string{}
	for _, title := range []string{"t0", "t1", "t2"} {
		ids[g.create("/notes", `{"title":"`+title+`"}`)] = title
	}
	if err := z0.Do(g.app.Context(t.Context()), z0.As(ann), func(tx z0.Tx) error {
		n, err := tx.PatchWhere("note", map[string]any{"title": "z"})
		if err == nil && n != len(ids) {
			err = fmt.Errorf("the set patched %d notes", n)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	rs, err := g.pool.Query(t.Context(), `SELECT record_id, changes FROM audits WHERE resource = 'note' AND op = 'patch'`)
	if err != nil {
		t.Fatal(err)
	}
	defer rs.Close()
	seen := map[string]bool{}
	for rs.Next() {
		var id string
		var ch map[string]any
		if err := rs.Scan(&id, &ch); err != nil {
			t.Fatal(err)
		}
		title, _ := ch["title"].([]any)
		if seen[id] || len(ch) != 1 || len(title) != 2 || title[0] != ids[id] || title[1] != "z" {
			t.Errorf("the row of %s (%s): %v", id, ids[id], ch)
		}
		seen[id] = true
	}
	if rs.Err() != nil || len(seen) != len(ids) {
		t.Errorf("rows for %d of the %d members (%v)", len(seen), len(ids), rs.Err())
	}
}

// SQL leaves out the resource audit, a switched-off resource, a resource that has no table, and a Secret field.
func TestSQLSkipsWhatItShould(t *testing.T) {
	t.Parallel()
	s, err := audit.SQL(schemas, "line")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`TRIGGER "notes_audit"`, `"title"`, `TRIGGER "orders_audit"`} {
		if !strings.Contains(s, want) {
			t.Errorf("SQL lacks %s", want)
		}
	}
	for _, not := range []string{`"audits_audit"`, `"lines_audit"`, `"created_at"`, `"deleted_at"`, `"pin"`} {
		if strings.Contains(s, not+" ") || strings.Contains(s[strings.Index(s, "TRIGGER"):], not) {
			t.Errorf("SQL has %s", not)
		}
	}
}

// askAs sends one request as who, with the version of a record when one is given.
func (g *rig) askAs(who, method, path, body string, etag ...string) (int, string) {
	g.t.Helper()
	r, err := http.NewRequest(method, g.ts.URL+path, strings.NewReader(body))
	if err != nil {
		g.t.Fatal(err)
	}
	r.Header.Set("Authorization", "Bearer "+who)
	r.Header.Set("Content-Type", "application/json")
	for _, v := range etag {
		r.Header.Set("If-Match", v)
	}
	resp, err := http.DefaultClient.Do(r)
	if err != nil {
		g.t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	out, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(out)
}

// The table of the module lets the owners read the trail and nobody else; a table with one more row opens it to more, and nobody may write it.
//
//testhygiene:serial t.Setenv: the environment is the process's
func TestTheOwnersReadTheTrailAndNobodyElseDoes(t *testing.T) {
	t.Setenv("Z0_OWNER", "olga") //testhygiene:ok the owners come from Z0_OWNER alone, by design (the deploy declares them, no option)
	withAlice := strings.TrimSuffix(audit.FirstTable, "]}}]") + `,{"key":"owners-read-audit","when":{"all":[{"field":"$request.action","in":["get","list"]},{"field":"$actor.id","eq":"alice"}]},"then":{"effect":"allow"}}]}}]`
	for seed, want := range map[string]map[string]int{`[]`: {"olga": 200, "alice": 403, "bob": 403}, withAlice: {"olga": 200, "alice": 200, "bob": 403}} {
		g := newRig(t, []byte(seed))
		for who, code := range want {
			if c, b := g.askAs(who, "GET", "/audits", ""); c != code {
				t.Errorf("%s lists the trail under %s: %d %s, want %d", who, seed, c, b, code)
			}
			if c, b := g.askAs(who, "POST", "/audits", `{"resource":"note","record_id":"1","record_version":1,"op":"create","changes":{}}`); c != 403 {
				t.Errorf("%s writes the trail: %d %s, want 403", who, c, b)
			}
		}
	}
}

// An application that had the module when its table had no row keeps the trail closed, to the owners too, and finds the new table as a version that is not in force:
// an owner puts it in force. The key of the row is not the one that docs/audit.md gave as an example then, which such an application may have in its seed.
//
//testhygiene:serial t.Setenv: the environment is the process's
func TestTheRowOfTheOwnersIsADraftWhereTheModuleWasBefore(t *testing.T) {
	t.Setenv("Z0_OWNER", "olga") //testhygiene:ok the owners come from Z0_OWNER alone, by design (the deploy declares them, no option)
	was := table("audit")
	g := newRig(t, []byte("["+was+"]"))
	if c, b := g.askAs("olga", "GET", "/audits", ""); c != 403 {
		t.Fatalf("the trail of before, as an owner: %d %s, want 403", c, b)
	}
	all, err := z0.Scopes(schemas)
	if err != nil {
		t.Fatal(err)
	}
	person := func(ctx context.Context, tok string) (z0.Principal, error) {
		p, err := verify(all)(ctx, tok)
		p.Kind, p.Claims = z0.KindPerson, map[string]any{"token_kind": "access"}
		return p, err
	}
	now, err := z0.New(own, audit.Plugin(), platformtest.Pools(g.pool), z0.WithKeyEncryptionKey(kekA), z0.WithAuth(aud, person, "https://idp.test"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(now.Close)
	ts := httptest.NewServer(now)
	t.Cleanup(ts.Close)
	g = &rig{t, ts, g.pool, now}
	if c, b := g.askAs("olga", "GET", "/audits", ""); c != 403 {
		t.Fatalf("after the upgrade the trail is open: %d %s", c, b)
	}
	var id, draft string
	var version int
	if err := g.pool.QueryRow(t.Context(), `SELECT d.id, d.version, v.id FROM decisions d JOIN decision_versions v ON v.decision_id = d.id AND v.id <> d.active_version_id
		WHERE d.resource = 'audit' AND v."table"::text LIKE '%audit-owners-read%'`).Scan(&id, &version, &draft); err != nil {
		t.Fatalf("no version with the row of the owners waits: %v", err)
	}
	if c, b := g.askAs("olga", "POST", "/decisions/"+id+"/activate", `{"active_version_id":"`+draft+`"}`, fmt.Sprintf(`"%d"`, version)); c != 200 {
		t.Fatalf("an owner puts it in force: %d %s", c, b)
	}
	for who, want := range map[string]int{"olga": 200, "bob": 403} {
		if c, b := g.askAs(who, "GET", "/audits", ""); c != want {
			t.Errorf("%s lists the trail then: %d %s, want %d", who, c, b, want)
		}
	}
}

// Law: Duties.closed_trail
func TestProtectedTrailIsInvoker(t *testing.T) {
	if !platformtest.Protected() {
		t.Skip("requires separate database logins")
	}
	t.Parallel()
	g := newRig(t, coreOpen())
	d := g.made("/decisions", `{"name":"gone"}`)
	if code, body := g.send("DELETE", "/decisions/"+d.ID, `"1"`); code != 204 {
		t.Fatalf("delete rule: %d %s", code, body)
	}
	if code, body := g.send("POST", "/decisions/"+d.ID+"/erase", `"2"`); code != 204 {
		t.Fatalf("erase rule: %d %s", code, body)
	}
	rows := resourceRows(t, g, "decision", d.ID)
	if len(rows) != 3 || rows[2].Op != "erase" || strings.Contains(strings.Join(allChanges(rows), " "), "gone") {
		t.Fatalf("rule after erase: %+v", rows)
	}
	// Law: Duties.migrator_closed_entry
	if _, err := platformtest.Migrator(t, g.pool).Exec(t.Context(), `UPDATE public.audits SET changes='{"forged":true}'`); err != nil {
		t.Fatal(err)
	}
	if got := resourceRows(t, g, "decision", d.ID); len(got) != len(rows) || !slices.Equal(allChanges(got), allChanges(rows)) {
		t.Fatal("migration changed a closed entry", got)
	}
	// A migrator may attach the function to its own table and forge the arguments.
	// Law: Duties.invoker
	ctx := t.Context()
	if _, err := platformtest.Migrator(t, g.pool).Exec(ctx, `CREATE TABLE public.impostor(id uuid, version bigint);
 CREATE TRIGGER forged AFTER INSERT ON public.impostor FOR EACH ROW EXECUTE FUNCTION public.z0_audit('decision','[]')`); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO public.impostor VALUES(gen_random_uuid(),1)`,
		`INSERT INTO public.audits(id,version,created_at,updated_at,resource,record_id,record_version,op,changes) VALUES(gen_random_uuid(),1,now(),now(),'decision','x',1,'create','{}')`,
		`UPDATE public.audits SET resource='note'`, `DELETE FROM public.audits`,
	} {
		_, err := g.pool.Exec(ctx, q)
		if e, ok := errors.AsType[*pgconn.PgError](err); !ok || e.Code != "42501" {
			t.Errorf("expected permission denial for %s: %v", q, err)
		}
	}
	if tag, err := g.pool.Exec(ctx, `UPDATE public.audits SET changes='{}' WHERE resource='decision'`); err != nil || tag.RowsAffected() != 0 {
		t.Fatal(tag, err)
	}
	if _, err := platformtest.FixtureDB(t, g.pool).Exec(t.Context(), `ALTER FUNCTION public.z0_audit() SECURITY DEFINER`); err != nil {
		t.Fatal(err)
	}
	a, err := z0.New(own, audit.Plugin(), platformtest.Pools(g.pool), z0.WithKeyEncryptionKey(kekA), z0.WithAuth(aud, verify(nil), "https://idp.test"))
	if err == nil {
		a.Close()
		t.Error("accepted a definer trigger")
	} else if !strings.Contains(err.Error(), "z0_audit") {
		t.Fatal(err)
	}
}

// A migration keeps the same masked entry as unannounced business SQL.
// Law: Duties.migration_trail
func TestMigrationKeepsTheBusinessTrail(t *testing.T) {
	t.Parallel()
	if !platformtest.Protected() {
		t.Skip("requires separate database logins")
	}
	g := newRig(t, seedOf(table("note", allowAll), table("audit", allowAll)))
	id := g.create("/notes", `{"title":"before"}`)
	ctx := t.Context()
	m := platformtest.Migrator(t, g.pool)
	if _, err := m.Exec(ctx, "UPDATE public.notes SET body='migration' WHERE id=$1", id); err != nil {
		t.Fatal(err)
	}
	rs := g.trail("note")
	if len(rs) != 2 || rs[1].Op != "update" || !changed(rs[1].Changes["body"]) {
		t.Fatalf("missing migration entry: %+v", rs)
	}
	// No SELECT is needed to mask all the business entries.
	if tag, err := m.Exec(ctx, `UPDATE public.audits SET changes='{}'`); err != nil || tag.RowsAffected() != 2 {
		t.Fatal(tag, err)
	}
	// Law: Duties.migrator_closed_entry
	for _, sql := range []string{
		"SELECT * FROM public.audits",
		"DELETE FROM public.audits",
		"UPDATE public.audits SET resource='note'",
		`INSERT INTO public.audits(id,version,created_at,updated_at,resource,record_id,record_version,op,changes) VALUES(gen_random_uuid(),1,now(),now(),'decision','x',1,'create','{}')`,
		`CREATE TABLE public.forge(id uuid,version bigint);
 CREATE TRIGGER forged AFTER INSERT ON public.forge FOR EACH ROW EXECUTE FUNCTION public.z0_audit('decision','[]');
 INSERT INTO public.forge VALUES(gen_random_uuid(),1)`,
	} {
		_, err := m.Exec(ctx, sql)
		if e, ok := errors.AsType[*pgconn.PgError](err); !ok || e.Code != "42501" {
			t.Errorf("%s: %v, want permission denied", sql, err)
		}
	}
}
