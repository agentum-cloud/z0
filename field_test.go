// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/platform"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/agentum-cloud/z0/internal/condition"
	dec "github.com/agentum-cloud/z0/internal/decision"
	"github.com/agentum-cloud/z0/internal/engine"
	fl "github.com/agentum-cloud/z0/internal/flow"
	"github.com/agentum-cloud/z0/internal/migrate"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/postgres"
	"github.com/agentum-cloud/z0/pgtest"
)

// ---- comment ----

type commentFault struct{ Schema }

var commentText string // resources makes its own value of the type, so the text comes from here

func (commentFault) Fields() []Field { return []Field{String("title").Comment(commentText)} }

//testhygiene:serial writes commentText, package state other tests share
func TestACommentIsOneTo500Characters(t *testing.T) {
	for _, tc := range []struct{ text, want string }{
		{"", "the Comment is empty"}, {" \t\n", "the Comment is empty"},
		{strings.Repeat("é", 501), "the Comment has 501 characters, at most 500"},
		{"fine", ""}, {strings.Repeat("é", 500), ""}, // 500 characters are 1,000 bytes
	} {
		commentText = tc.text
		rs, err := resources([]Interface{commentFault{}})
		switch {
		case tc.want == "" && (err != nil || rs[0].Fields[0].Comment != tc.text):
			t.Errorf("%.20q: %v", tc.text, err)
		case tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), `field "title"`) || !strings.Contains(err.Error(), "comment_fault")):
			t.Errorf("%.20q: %v", tc.text, err)
		}
	}
}

// ---- count_row ----

// A count row over the last 24 hours, the budget an AI employee's module relies on, holds against two concurrent writes. The
// deny row two-a-day refuses a create when the actor made two refunds in the last day; two creates at one, at once, leave two: the count and the
// insert are one SERIALIZABLE transaction, so the loser is run again (40001) and counts the winner's row. A refund older than a day counts nothing.
// Law: CountRow.count_row_bounds
func TestACountRowOverADayHoldsAgainstTwoConcurrentWrites(t *testing.T) {
	t.Parallel()
	recent := `[{"name":"recent","value":{"count":{"resource":"refund","where":{"all":[{"field":"created_by","eq":{"ref":"$actor.id"}},{"field":"created_at","gte":{"now":"-24h"}}]}}}}]`
	limit := `{"key":"two-a-day","when":{"all":[{"field":"$request.action","eq":"create"},{"field":"$input.recent","gte":2}]},"then":{"effect":"deny"}}`
	tb := tableOf("[" + allowRow + "," + limit + "]")
	tb["inputs"] = json.RawMessage(recent)
	seed, _ := json.Marshal([]map[string]any{{"name": "refunds", "resource": "refund", "table": tb}})
	schemas := []Interface{Refund{}}
	opts := []Option{WithAuth(authRes, apVerify, "https://idp.example.com"), FixtureTables(seed)}
	var pool *pgxpool.Pool
	a, err := newEnv(os.Getenv, schemas, append([]Option{pgStore(t, schemas, opts...), func(c *config) { pool = c.pool }}, opts...)...)
	if err != nil {
		t.Fatal(err)
	}
	after(t, a.Close)
	f := &apFix{t, a}
	for i := range 5 {
		tok := "n-r" + strconv.Itoa(i) + ".person"
		old := f.make(tok, "/refunds", `{"amount":1}`)
		if _, err := pool.Exec(t.Context(), `UPDATE refunds SET created_at = now() - interval '25 hours' WHERE id = $1`, old); err != nil {
			t.Fatal(err)
		}
		f.make(tok, "/refunds", `{"amount":1}`) // the one of the day
		var wg sync.WaitGroup
		got, bodies := make([]int, 2), make([]string, 2)
		start := make(chan struct{})
		for j := range 2 {
			wg.Go(func() {
				<-start
				// a 503 is the bounded refusal of a write PostgreSQL could not serialize within the retry budget (a loaded machine): sent again
				for end := time.Now().Add(pgtest.Patience); ; {
					if got[j], bodies[j] = f.do(tok, "POST", "/refunds", `{"amount":1}`); got[j] != http.StatusServiceUnavailable || time.Now().After(end) {
						return
					}
				}
			})
		}
		close(start)
		wg.Wait()
		if slices.Sort(got); !slices.Equal(got, []int{201, 403}) || !strings.Contains(bodies[0]+bodies[1], "two-a-day") {
			t.Errorf("round %d: two creates at one of the day answered %v %v, want one 201 and one 403 two-a-day", i, got, bodies)
		}
		var n int
		if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM refunds WHERE created_by = $1 AND created_at > now() - interval '24 hours'`, "n-r"+strconv.Itoa(i)).Scan(&n); err != nil || n != 2 {
			t.Errorf("round %d: %d refunds of the day (%v), want 2", i, n, err)
		}
	}
}

// ---- decimal_bound ----

// A Rated has bounded Decimals: rate from 0 to 1, price at least 0 beside a Check of its own, big from -100 to 1000 (bounds of several digits),
// and a Secret one, whose sealed column holds no CHECK.
type Rated struct{ Schema }

func (Rated) Fields() []Field {
	return []Field{Decimal("rate", 5, 4).Min(0).Max(1), Decimal("price", 10, 2).Min(0).Check(`{"field":"price","ne":"7.00"}`),
		Decimal("big", 6, 0).Min(-100).Max(1000).Optional(), Decimal("hidden", 6, 2).Min(0).Secret().Optional()}
}

func init() { rowsOf[reflect.TypeOf(Rated{})] = "[" + allowRow + "]" }

// The Min and Max of a Decimal bound a write as an Int's do, compared exactly (one ten-thousandth past a bound is refused, the
// bound itself passes): 400 too_small or too_large, naming the field; OpenAPI and _fields show the bound; and the table holds them as a
// CHECK beside the field's own Check, so a write of the module's own SQL past them is refused by the database.
func TestADecimalMinAndMaxBoundAWriteAndTheTable(t *testing.T) {
	t.Parallel()
	schemas := []Interface{Rated{}}
	opts := allowAllSeed(schemas)
	pool, err := pgxpool.New(context.Background(), pgDB(t, schemas, opts...))
	if err != nil {
		t.Fatal(err)
	}
	after(t, pool.Close)
	a, err := New(schemas, append(opts, withTuning(tuneOf(t)), WithPool(pool))...)
	if err != nil {
		t.Fatal(err)
	}
	after(t, a.Close)
	for _, c := range []struct {
		body   string
		status int
		want   []string
	}{
		{`{"rate":"0","price":"0"}`, 201, nil},
		{`{"rate":"1.0000","price":"0.00"}`, 201, nil},
		{`{"rate":"-0.0001","price":"1.00"}`, 400, []string{`"code":"too_small"`, `"field":"/rate"`}},
		{`{"rate":"1.0001","price":"1.00"}`, 400, []string{`"code":"too_large"`, `"field":"/rate"`}},
		{`{"rate":"0.5","price":"-0.01"}`, 400, []string{`"code":"too_small"`, `"field":"/price"`}},
		{`{"rate":"0.5","price":"7.00"}`, 422, []string{"rateds_price_check"}},
		{`{"rate":"0.5","price":"1","big":"-100","hidden":"0"}`, 201, nil},
		{`{"rate":"0.5","price":"1","big":"-101"}`, 400, []string{`"code":"too_small"`, `"field":"/big"`}},
		{`{"rate":"0.5","price":"1","hidden":"-1"}`, 400, []string{`"code":"too_small"`, `"field":"/hidden"`}},
	} {
		code, b := asUser(a, "ann", "POST", "/rateds", c.body)
		if code != c.status {
			t.Errorf("%s: %d %s, want %d", c.body, code, b, c.status)
		}
		for _, w := range c.want {
			if !strings.Contains(b, w) {
				t.Errorf("%s: %s, want %s in it", c.body, b, w)
			}
		}
	}

	_, b := asUser(a, "ann", "GET", "/openapi.json", "")
	var doc struct {
		Components struct {
			Schemas map[string]struct {
				Properties map[string]map[string]any `json:"properties"`
			} `json:"schemas"`
		} `json:"components"`
	}
	if err := json.Unmarshal([]byte(b), &doc); err != nil {
		t.Fatal(err)
	}
	shown := false
	for _, s := range doc.Components.Schemas {
		if p, ok := s.Properties["rate"]; ok && p["minimum"] == 0.0 && p["maximum"] == 1.0 {
			shown = true
		}
	}
	if !shown {
		t.Errorf("OpenAPI shows no schema whose rate has minimum 0 and maximum 1")
	}
	_, b = asUser(a, "ann", "GET", "/rateds", "", "Accept", "application/vnd.z0+json")
	var list struct {
		Fields []map[string]any `json:"_fields"`
	}
	if err := json.Unmarshal([]byte(b), &list); err != nil {
		t.Fatal(err)
	}
	shown = false
	for _, f := range list.Fields {
		if f["name"] == "rate" && f["minimum"] == 0.0 && f["maximum"] == 1.0 {
			shown = true
		}
	}
	if !shown {
		t.Errorf("_fields: %v, want rate with minimum 0 and maximum 1", list.Fields)
	}

	for stmt, constraint := range map[string]string{
		`UPDATE rateds SET rate = 1.0001`: "rateds_rate_check",
		`UPDATE rateds SET rate = -1`:     "rateds_rate_check",
		`UPDATE rateds SET price = -0.01`: "rateds_price_check",
		`UPDATE rateds SET price = 7`:     "rateds_price_check",
		`UPDATE rateds SET big = -101`:    "rateds_big_check",
		`UPDATE rateds SET big = 1001`:    "rateds_big_check",
	} {
		_, err := pool.Exec(context.Background(), stmt)
		if pe, ok := errors.AsType[*pgconn.PgError](err); !ok || pe.Code != "23514" || pe.ConstraintName != constraint {
			t.Errorf("%s: %v, want 23514 of %s", stmt, err, constraint)
		}
	}
	if _, err := pool.Exec(context.Background(), `UPDATE rateds SET rate = 1, price = 0, big = -100`); err != nil {
		t.Errorf("a write on the bounds: %v", err)
	}
	if _, err := pool.Exec(context.Background(), `UPDATE rateds SET big = 1000`); err != nil {
		t.Errorf("a write on the upper bound: %v", err)
	}
	var checks int
	if err := pool.QueryRow(context.Background(), `SELECT count(*) FROM pg_constraint WHERE conname = 'rateds_hidden_check'`).Scan(&checks); err != nil || checks != 0 {
		t.Errorf("the sealed column has %d CHECKs (%v), want none", checks, err)
	}
}

// ---- field_info ----

// A module that copies the columns of a record asks each Field its name, its kind and whether it is Secret.
func TestAFieldSaysItsNameItsKindAndWhetherItIsSecret(t *testing.T) {
	t.Parallel()
	var want = map[string]FieldInfo{}
	var fields []Field
	for _, f := range []struct {
		b    *FieldBuilder
		kind string
	}{
		{String("a"), "string"}, {Int("b"), "int"}, {Bool("c"), "bool"}, {Time("d"), "time"}, {Text("e"), "text"}, {Date("f"), "date"},
		{Decimal("g", 10, 2), "decimal"}, {IP("h"), "ip"}, {CIDR("i"), "cidr"}, {Email("j"), "email"}, {Phone("k"), "phone"},
		{URL("l"), "url"}, {Domain("m"), "domain"}, {Enum("n").Values("x"), "string"}, {String("pin").Secret(), "string"},
	} {
		fields = append(fields, f.b)
		name := f.b.Info().Name
		want[name] = FieldInfo{Name: name, Kind: f.kind, Secret: name == "pin", Enum: name == "n", Scale: map[bool]int{true: 2}[name == "g"]}
	}
	for _, f := range fields {
		if got := f.Info(); got != want[got.Name] {
			t.Errorf("Info of %q: %+v, want %+v", got.Name, got, want[got.Name])
		}
	}
	if len(want) != 15 || (*FieldBuilder)(nil).Info() != (FieldInfo{}) {
		t.Errorf("%d fields, nil builder %+v", len(want), (*FieldBuilder)(nil).Info())
	}
}

// ---- field_meaning ----

// Meaningful declares each thing a document says about a field: Strict, the digits of a Decimal (a scale of 0 too), the Accept and MaxSize
// of a File, a Label and the one Title; and fields that declare none of them.
type Meaningful struct{ Schema }

func (Meaningful) Fields() []Field {
	return []Field{
		Enum("status").Values("new", "paid", "void").Default("new").Strict().Label("Trạng thái"),
		String("name").MaxLen(40).Title().Label("Tên phiếu"),
		Decimal("amount", 12, 2),
		Decimal("rate", 5, 0),
		File("scan").MaxSize(1<<20).Accept("application/pdf", "image/png"),
		String("note").Optional(),
		String("void_reason").Optional(),
	}
}

func (Meaningful) Actions() []Action {
	return []Action{
		Act("pay").Sets("status", "paid").From("new"),
		Act("void").Sets("status", "void").From("new", "paid").Input("void_reason", "amount"),
		Act("reopen").Sets("status"),
	}
}

func init() { rowsOf[reflect.TypeOf(Meaningful{})] = "[" + allowRow + "]" }

// meaningKeys are the members of a field's document that carry its meaning, beyond what it says of its type and limits.
var meaningKeys = []string{"strict", "precision", "scale", "accept", "maxSize", "label", "title"}

// wantMeaning is what each field of Meaningful declares, as JSON decodes it; a field with none has the empty map.
var wantMeaning = map[string]map[string]any{
	"status":      {"strict": true, "label": "Trạng thái"},
	"name":        {"title": true, "label": "Tên phiếu"},
	"amount":      {"precision": 12.0, "scale": 2.0},
	"rate":        {"precision": 5.0, "scale": 0.0},
	"scan":        {"accept": []any{"application/pdf", "image/png"}, "maxSize": 1048576.0},
	"note":        {},
	"void_reason": {},
}

// meaningOf is the meaning members of each entry of fields, by field name (an entry with none gives the empty map).
func meaningOf(t *testing.T, fields any) map[string]map[string]any {
	t.Helper()
	b, err := json.Marshal(fields)
	if err != nil {
		t.Fatal(err)
	}
	var entries []map[string]any
	if err := json.Unmarshal(b, &entries); err != nil {
		t.Fatal(err)
	}
	out := map[string]map[string]any{}
	for _, e := range entries {
		m := map[string]any{}
		for _, k := range meaningKeys {
			if v, ok := e[k]; ok {
				m[k] = v
			}
		}
		out[e["name"].(string)] = m
	}
	return out
}

func only(want map[string]map[string]any, names ...string) map[string]map[string]any {
	out := map[string]map[string]any{}
	for _, n := range names {
		out[n] = want[n]
	}
	return out
}

// TestFieldsCarryTheirMeaning: the _fields of a record, of a collection and of a move's control, and the form of an Operation, hold each of
// strict, precision, scale, accept, maxSize, label and title exactly when the field declares it; a move's control and its Operation name the
// field the move changes; OpenAPI says the same of the schema.
func TestFieldsCarryTheirMeaning(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		_, ts := mk(t, []Interface{Meaningful{}})
		c, _, b := hdo(t, "POST", ts.URL+"/meaningfuls", `{"name":"PT-1","amount":"1.50","rate":"3"}`)
		var rec struct{ ID string }
		_ = json.Unmarshal([]byte(b), &rec)
		if c != 201 {
			t.Fatalf("create: %d %s", c, b)
		}
		hyper := "application/vnd.z0+json"
		var one struct {
			Fields   []map[string]any          `json:"_fields"`
			Controls map[string]map[string]any `json:"_controls"`
		}
		_, _, doc := hdo(t, "GET", ts.URL+"/meaningfuls/"+rec.ID, "", "Accept", hyper)
		if err := json.Unmarshal([]byte(doc), &one); err != nil {
			t.Fatal(err)
		}
		if got := meaningOf(t, one.Fields); !reflect.DeepEqual(got, wantMeaning) {
			t.Errorf("record _fields: %v, want %v", got, wantMeaning)
		}
		var list struct {
			Fields []map[string]any `json:"_fields"`
		}
		_, _, doc = hdo(t, "GET", ts.URL+"/meaningfuls", "", "Accept", hyper)
		if err := json.Unmarshal([]byte(doc), &list); err != nil {
			t.Fatal(err)
		}
		if got := meaningOf(t, list.Fields); !reflect.DeepEqual(got, wantMeaning) {
			t.Errorf("collection _fields: %v, want %v", got, wantMeaning)
		}
		// a move's form holds the entries of its Input fields, with their meaning; a MoveAny's holds the field it ends in
		forms := map[string][]string{"void": {"amount", "void_reason"}, "reopen": {"status"}}
		for name, names := range forms {
			var form []map[string]any
			b, _ := json.Marshal(one.Controls[name]["fields"])
			_ = json.Unmarshal(b, &form)
			if got, want := meaningOf(t, form), only(wantMeaning, names...); !reflect.DeepEqual(got, want) {
				t.Errorf("the form of %s: %v, want %v", name, got, want)
			}
		}
		// the control of a move names its field; no other control does
		for name, c := range one.Controls {
			want, isMove := "status", name == "pay" || name == "void" || name == "reopen"
			got, has := c["sets"]
			if has != isMove || isMove && got != want {
				t.Errorf("control %s: sets %v (present %v), a move's is %q", name, got, has, want)
			}
		}
		if _, ok := one.Controls["pay"]; !ok {
			t.Error("the record offers no pay control")
		}

		// the catalogue: the same entries as the form of an operation, and the field of a move
		ops := nodeOps(t, Meaningful{})
		for _, id := range []string{"create_meaningful", "update_meaningful", "patch_meaningful"} {
			if got := meaningOf(t, ops[id].Fields); !reflect.DeepEqual(got, wantMeaning) {
				t.Errorf("%s form: %v, want %v", id, got, wantMeaning)
			}
		}
		for id, names := range map[string][]string{"void_meaningful": forms["void"], "reopen_meaningful": forms["reopen"]} {
			if got, want := meaningOf(t, ops[id].Fields), only(wantMeaning, names...); !reflect.DeepEqual(got, want) {
				t.Errorf("%s form: %v, want %v", id, got, want)
			}
		}
		for id, o := range ops {
			if o.Resource != "meaningful" { // core's own resources have moves of their own
				continue
			}
			isMove := id == "pay_meaningful" || id == "void_meaningful" || id == "reopen_meaningful"
			if want := map[bool]string{true: "status"}[isMove]; o.Sets != want {
				t.Errorf("%s: MoveField %q, want %q", id, o.Sets, want)
			}
		}
		if f := ops["create_meaningful"].Fields[3]; f.Name != "rate" || f.Scale == nil || *f.Scale != 0 || f.Precision != 5 {
			t.Errorf("a scale of 0 is kept in a FormField: %+v", f)
		}

		// OpenAPI: the schema of the field says it too
		_, _, api := hdo(t, "GET", ts.URL+"/openapi.json", "")
		var spec struct {
			Components struct {
				Schemas map[string]struct {
					Properties map[string]map[string]any `json:"properties"`
				} `json:"schemas"`
			} `json:"components"`
		}
		if err := json.Unmarshal([]byte(api), &spec); err != nil {
			t.Fatal(err)
		}
		p := spec.Components.Schemas["meaningful"].Properties
		for name, want := range map[string]map[string]any{
			"status": {"title": "Trạng thái", "x-z0-strict": true},
			"name":   {"title": "Tên phiếu", "x-z0-title": true},
			"amount": {"x-z0-precision": 12.0, "x-z0-scale": 2.0},
			"rate":   {"x-z0-precision": 5.0, "x-z0-scale": 0.0},
			"scan":   {"x-z0-max-size": 1048576.0, "x-z0-accept": []any{"application/pdf", "image/png"}},
			"note":   {},
		} {
			got := map[string]any{}
			for _, k := range []string{"title", "x-z0-strict", "x-z0-title", "x-z0-precision", "x-z0-scale", "x-z0-max-size", "x-z0-accept"} {
				if v, ok := p[name][k]; ok {
					got[k] = v
				}
			}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("OpenAPI %s: %v, want %v", name, got, want)
			}
		}
	})
}

// A resource that declares what a Title or a Label may not.
type (
	TwoTitles   struct{ Schema }
	SecretTitle struct{ Schema }
	JSONTitle   struct{ Schema }
	FileTitle   struct{ Schema }
	EmptyLabel  struct{ Schema }
	LongLabel   struct{ Schema }
	BidiLabel   struct{ Schema }
	LineLabel   struct{ Schema }
)

func (TwoTitles) Fields() []Field   { return []Field{String("a").Title(), String("b").Title()} }
func (SecretTitle) Fields() []Field { return []Field{String("a").Secret().Title()} }
func (JSONTitle) Fields() []Field   { return []Field{JSON("a").Title()} }
func (FileTitle) Fields() []Field {
	return []Field{File("a").MaxSize(10).Accept("image/png").Title()}
}
func (EmptyLabel) Fields() []Field { return []Field{String("a").Label("  ")} }
func (LongLabel) Fields() []Field  { return []Field{String("a").Label(strings.Repeat("x", 501))} }
func (BidiLabel) Fields() []Field {
	return []Field{String("a").Label("ab" + string(rune(0x202e)) + "cd")}
}
func (LineLabel) Fields() []Field { return []Field{String("a").Label("ab\ncd")} }

// TestATitleAndALabelAreChecked: two Title fields, a Title on a Secret, JSON or File field, and an empty, a too long (over the Comment's 500
// characters) or a Label with a control character or a bidirectional override are refused when the schemas are read, and the error names the field.
func TestATitleAndALabelAreChecked(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		s    Interface
		want string
	}{
		{TwoTitles{}, `field "b" is a second Title`},
		{SecretTitle{}, "Title field cannot be Secret, JSON or File"},
		{JSONTitle{}, "Title field cannot be Secret, JSON or File"},
		{FileTitle{}, "Title field cannot be Secret, JSON or File"},
		{EmptyLabel{}, "the Label is empty"},
		{LongLabel{}, "the Label has 501 characters, at most 500"},
		{BidiLabel{}, "the Label has U+202E (bidirectional control)"},
		{LineLabel{}, "the Label has U+000A (control character)"},
	} {
		if _, err := Operations([]Interface{c.s}); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%T: %v, want %q", c.s, err, c.want)
		}
	}
	if _, err := Operations([]Interface{Meaningful{}}); err != nil {
		t.Errorf("a resource with one Title and a Label: %v", err)
	}
}

// ---- fields_index ----

// Indexed has plain indexes over fields and an edge, a unique pair, and a field (note) that no index leads.
type Indexed struct{ Schema }

func (Indexed) Fields() []Field {
	return []Field{String("owner").MaxLen(20), Int("amount"), String("note").MaxLen(20).Optional()}
}
func (Indexed) Edges() []Edge { return []Edge{To("post", Post{}).Optional()} }
func (Indexed) Indexes() []Index {
	return []Index{Fields("owner", "amount"), Fields("post"), Unique("owner", "post")}
}

var indexeds = []Interface{Post{}, Indexed{}}

func TestFieldsDeclaresAPlainPartialIndexAndOpensNoFilter(t *testing.T) {
	t.Parallel()
	rs, err := resources(indexeds)
	if err != nil {
		t.Fatal(err)
	}
	ddl, err := migrate.DDL(rs)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`CREATE INDEX "indexeds_owner_amount_idx" ON "indexeds" ("owner", "amount") WHERE (deleted_at IS NULL)`,
		`CREATE INDEX "indexeds_post_id_idx" ON "indexeds" ("post_id") WHERE (deleted_at IS NULL)`, // an edge by its name
		`CREATE UNIQUE INDEX "indexeds_owner_post_id_key" ON "indexeds" ("owner", "post_id") WHERE (deleted_at IS NULL)`,
	} {
		if !strings.Contains(ddl, want) {
			t.Errorf("no %s in\n%s", want, ddl)
		}
	}
	if strings.Contains(ddl, `UNIQUE INDEX "indexeds_owner_amount`) {
		t.Errorf("Fields made a unique index:\n%s", ddl)
	}
	var indexed = rs[1]
	if indexed.Name != "indexed" || !indexed.Indexed("owner") || indexed.Indexed("amount") || indexed.Indexed("note") {
		t.Errorf("the check sees owner as indexed, amount and note not: %v %v %v", indexed.Indexed("owner"), indexed.Indexed("amount"), indexed.Indexed("note"))
	}
	// the index serves a policy, not the API: a filter on the field stays refused
	h := handlerFor(t, indexeds)
	if w := call(h, "GET", "/indexeds?owner=a", ""); w.Code != http.StatusBadRequest {
		t.Errorf("?owner=a: %d %s, want 400: Fields opens no filter", w.Code, w.Body)
	}
}

type fieldsEmpty struct{ Schema }

func (fieldsEmpty) Fields() []Field  { return []Field{String("a").MaxLen(10)} }
func (fieldsEmpty) Indexes() []Index { return []Index{Fields()} }

type fieldsUnknown struct{ Schema }

func (fieldsUnknown) Fields() []Field  { return []Field{String("a").MaxLen(10)} }
func (fieldsUnknown) Indexes() []Index { return []Index{Fields("a", "b")} }

type fieldsTwice struct{ Schema }

func (fieldsTwice) Fields() []Field  { return []Field{String("a").MaxLen(10)} }
func (fieldsTwice) Indexes() []Index { return []Index{Fields("a", "a")} }

type fieldsText struct{ Schema }

func (fieldsText) Fields() []Field  { return []Field{Text("a")} }
func (fieldsText) Indexes() []Index { return []Index{Fields("a")} }

type fieldsMany struct{ Schema }

func (fieldsMany) Fields() []Field { return []Field{String("a").MaxLen(10)} }
func (fieldsMany) Indexes() []Index {
	return []Index{Fields(strings.Split(strings.Repeat("a,", 33), ",")[:33]...)}
}

type fieldsSame struct{ Schema }

func (fieldsSame) Fields() []Field  { return []Field{String("a").MaxLen(10)} }
func (fieldsSame) Indexes() []Index { return []Index{Fields("a"), Fields("a")} }

type fieldsBuiltIn struct{ Schema }

func (fieldsBuiltIn) Fields() []Field  { return []Field{String("a").MaxLen(10)} }
func (fieldsBuiltIn) Indexes() []Index { return []Index{Fields("created_at", "id")} }

func TestFieldsFaultsAreRefusedAtDeclaration(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		s    Interface
		want string
	}{
		{fieldsEmpty{}, "Fields(): an index needs at least one field or edge"},
		{fieldsUnknown{}, `Fields(a, b): "b" is neither a field nor an edge`},
		{fieldsTwice{}, `Fields(a, a): "a" is named twice`},
		{fieldsText{}, "cannot be indexed"},
		{fieldsMany{}, "at most 32 members"},
		{fieldsSame{}, "two indexes would both be"},
		{fieldsBuiltIn{}, "two indexes would both be"},
	} {
		if _, err := resources([]Interface{tc.s}); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%T: %v, want %q", tc.s, err, tc.want)
		}
	}
}

// ---- generated ----

// A Sale has a number and a total that the database gives (a BEFORE trigger numbers it and computes the total from the same row) and a region
// that the default of its column gives.
type Sale struct{ Schema }

func (Sale) Fields() []Field {
	return []Field{String("customer").MaxLen(50), Int("qty"), String("number").Generated(), Int("total").Generated(), String("region").Generated()}
}

const saleTrigger = `ALTER TABLE sales ALTER COLUMN region SET DEFAULT 'eu';
CREATE SEQUENCE sales_number;
CREATE FUNCTION sales_number() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN
  IF TG_OP = 'INSERT' THEN NEW.number := 'SO-' || lpad(nextval('sales_number')::text, 5, '0'); END IF;
  NEW.total := NEW.qty * 10; RETURN NEW; END $$;
CREATE TRIGGER sales_number BEFORE INSERT OR UPDATE ON sales FOR EACH ROW EXECUTE FUNCTION sales_number();`

// saleServer serves the Sale API over a database: with the trigger and the default of saleTrigger, or (withTrigger false) with neither.
func saleServer(t *testing.T, withTrigger bool) string {
	t.Helper()
	rs, err := resources([]Interface{Sale{}})
	if err != nil {
		t.Fatal(err)
	}
	var h http.Handler
	if withTrigger {
		ddl, err := migrate.DDL(rs)
		if err != nil {
			t.Fatal(err)
		}
		pool, err := pgxpool.New(t.Context(), fromDDL(t, ddl, saleTrigger))
		if err != nil {
			t.Fatal(err)
		}
		after(t, pool.Close)
		store, err := postgres.New(t.Context(), pool, rs)
		if err != nil {
			t.Fatal(err)
		}
		h, err = newHandler(rs, store, newConfig(nil))
		if err != nil {
			t.Fatal(err)
		}
	} else {
		a, err := pgNew(t, []Interface{Sale{}}, allowAllSeed([]Interface{Sale{}})...)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { a.Close() })
		h = a
	}
	ts := httptest.NewServer(h)
	after(t, ts.Close)
	return ts.URL
}

// saleCall sends one request (a merge patch for PATCH, with ifMatch when it is not "") and returns the status, the ETag and the body.
func saleCall(t *testing.T, method, url, ifMatch, body string) (int, string, string) {
	t.Helper()
	req, _ := http.NewRequest(method, url, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if method == "PATCH" {
		req.Header.Set("Content-Type", "application/merge-patch+json")
	}
	if ifMatch != "" {
		req.Header.Set("If-Match", ifMatch)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	b, _ := io.ReadAll(res.Body)
	return res.StatusCode, res.Header.Get("ETag"), string(b)
}

// What a write answers is what the database stored: the number a trigger gave and the total it computed are in the 201, the 200 and
// the ETag names the body a GET shows (the same ETag, the same bytes).
func TestAWriteAnswersWhatTheDatabaseStored(t *testing.T) {
	t.Parallel()
	url := saleServer(t, true)
	c, etag, b := saleCall(t, "POST", url+"/sales", "", `{"customer":"Ann","qty":3}`)
	if c != 201 || !strings.Contains(b, `"number":"SO-00001"`) || !strings.Contains(b, `"total":30`) || !strings.Contains(b, `"region":"eu"`) {
		t.Fatalf("create: %d %s, want the number and the total the trigger gave and the default of the column", c, b)
	}
	id := idOf(t, b)
	gc, getTag, gb := saleCall(t, "GET", url+"/sales/"+id, "", "")
	if gc != 200 || getTag != etag || gb != b {
		t.Errorf("get: %d %s %s, want the answer of the create: %s %s", gc, getTag, gb, etag, b)
	}
	// a PUT that leaves the number out keeps it; the total follows the row
	c, etag, b = saleCall(t, "PUT", url+"/sales/"+id, etag, `{"customer":"Ann","qty":5}`)
	if c != 200 || !strings.Contains(b, `"number":"SO-00001"`) || !strings.Contains(b, `"total":50`) {
		t.Fatalf("put: %d %s, want the number kept and the total 50", c, b)
	}
	if _, getTag, gb = saleCall(t, "GET", url+"/sales/"+id, "", ""); getTag != etag || gb != b {
		t.Errorf("get after put: %s %s, want %s %s", getTag, gb, etag, b)
	}
	c, etag, b = saleCall(t, "PATCH", url+"/sales/"+id, etag, `{"qty":7}`)
	if c != 200 || !strings.Contains(b, `"number":"SO-00001"`) || !strings.Contains(b, `"total":70`) {
		t.Fatalf("patch: %d %s, want the number kept and the total 70", c, b)
	}
	if _, getTag, gb = saleCall(t, "GET", url+"/sales/"+id, "", ""); getTag != etag || gb != b {
		t.Errorf("get after patch: %s %s, want %s %s", getTag, gb, etag, b)
	}
}

// A client cannot write a Generated field: a create that names it, a replace or a patch that gives another value
// is 400 invalid_record with the code generated; a replace or a patch that repeats the stored value is fine, so a client may send
// back what it read.
func TestAClientCannotWriteAGeneratedField(t *testing.T) {
	t.Parallel()
	url := saleServer(t, true)
	if c, _, b := saleCall(t, "POST", url+"/sales", "", `{"customer":"Ann","qty":3,"number":"mine"}`); c != 400 || !strings.Contains(b, `"generated"`) || !strings.Contains(b, "/number") {
		t.Errorf("create naming number: %d %s, want 400 generated on /number", c, b)
	}
	if c, _, b := saleCall(t, "POST", url+"/sales", "", `{"customer":"Ann","qty":3,"total":null}`); c != 400 || !strings.Contains(b, "/total") {
		t.Errorf("create naming total as null: %d %s, want 400 on /total", c, b)
	}
	_, etag, b := saleCall(t, "POST", url+"/sales", "", `{"customer":"Ann","qty":3}`)
	id := idOf(t, b)
	if !strings.Contains(b, `"number":"SO-`) {
		t.Fatalf("create: %s", b)
	}
	if c, _, b := saleCall(t, "PUT", url+"/sales/"+id, etag, `{"customer":"Ann","qty":3,"number":"other"}`); c != 400 || !strings.Contains(b, `"generated"`) {
		t.Errorf("put naming another number: %d %s, want 400 generated", c, b)
	}
	if c, _, b := saleCall(t, "PATCH", url+"/sales/"+id, etag, `{"number":"other"}`); c != 400 || !strings.Contains(b, `"generated"`) {
		t.Errorf("patch naming another number: %d %s, want 400 generated", c, b)
	}
	// what a get showed may be sent back
	_, _, got := saleCall(t, "GET", url+"/sales/"+id, "", "")
	if c, _, b := saleCall(t, "PUT", url+"/sales/"+id, etag, got); c != 200 {
		t.Errorf("put of what a get showed: %d %s, want 200", c, b)
	}
}

// An app over a database with no trigger of its own (saleServer false) leaves a Generated field empty, and a replace or a patch never
// clears what is stored.
func TestAGeneratedFieldIsEmptyWhereNoTriggerFillsIt(t *testing.T) {
	t.Parallel()
	url := saleServer(t, false)
	c, etag, b := saleCall(t, "POST", url+"/sales", "", `{"customer":"Ann","qty":3}`)
	if c != 201 || strings.Contains(b, `"number"`) {
		t.Fatalf("create: %d %s, want 201 with no number", c, b)
	}
	if c, _, b := saleCall(t, "PATCH", url+"/sales/"+idOf(t, b), etag, `{"qty":4}`); c != 200 || strings.Contains(b, `"number"`) {
		t.Errorf("patch: %d %s, want 200 with no number", c, b)
	}
}

type GenSecret struct{ Schema }

func (GenSecret) Fields() []Field { return []Field{String("a").Generated().Secret()} }

type GenDefault struct{ Schema }

func (GenDefault) Fields() []Field { return []Field{String("a").Generated().Default("x")} }

// A Generated field that is Secret or has a Default is refused at start: no answer may hold the one, z0 would write the other.
func TestAGeneratedFieldCannotBeSecretOrHaveADefault(t *testing.T) {
	t.Parallel()
	for _, s := range []Interface{GenSecret{}, GenDefault{}} {
		if _, err := pgNew(t, []Interface{s}, allowAllSeed([]Interface{s})...); err == nil || !strings.Contains(err.Error(), "Generated") {
			t.Errorf("%T: %v, want a refusal that names Generated", s, err)
		}
	}
}

type Counted struct{ Schema }

func (Counted) Fields() []Field { return []Field{String("name"), Int("n").Generated()} }
func (Counted) Hook() Hook {
	return func(_ context.Context, _ Request, rec map[string]any) error { rec["n"] = json.Number("99"); return nil }
}

// A Hook cannot give a Generated field a value: z0 puts it back as it had it, as it does a system field.
func TestAHookCannotSetAGeneratedField(t *testing.T) {
	t.Parallel()
	a, err := pgNew(t, []Interface{Counted{}}, allowAllSeed([]Interface{Counted{}})...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	if c, b := asUser(a, "", "POST", "/counteds", `{"name":"x"}`); c != 201 || strings.Contains(b, `"n"`) {
		t.Errorf("create: %d %s, want 201 with no n", c, b)
	}
}

// ---- generated_as ----

// A Levy is a Sale with no trigger: its total, amount and plus are GeneratedAs (PostgreSQL computes them), key is the fold z0 writes of
// the customer, and price has a Check.
type Levy struct{ Schema }

func (Levy) Fields() []Field {
	return []Field{String("customer").MaxLen(50), Int("qty"), Decimal("price", 10, 2).Optional().Check(`{"field":"price","gt":0}`),
		Int("total").GeneratedAs(`{"*":[{"ref":"$record.qty"},10]}`),
		Decimal("amount", 6, 2).GeneratedAs(`{"round":[{"*":[{"ref":"$record.qty"},{"ref":"$record.price"}]},2]}`),
		Decimal("plus", 10, 2).GeneratedAs(`{"+":[{"ref":"$record.price"},0.5]}`),
		String("key").GeneratedAs(`{"fold":[{"ref":"$record.customer"}]}`)}
}

// A BigLevy lists and gets only the records whose stored total is over 100.
type BigLevy struct{ Levy }

// A Signin is a user whose domain PostgreSQL computes from the email, as identity's email_domain: the field a deny row must not judge on $new.
type Signin struct{ Schema }

func (Signin) Fields() []Field {
	return []Field{String("email").MaxLen(100), String("name").Optional(),
		String("domain").GeneratedAs(`{"split_part":[{"ref":"$record.email"},"@",2]}`)}
}

// A Mailbox keeps an Email whose domain PostgreSQL computes: a function of a text takes an Email as its text.
type Mailbox struct{ Schema }

func (Mailbox) Fields() []Field {
	return []Field{Email("address").MaxLen(100), String("domain").GeneratedAs(`{"split_part":[{"ref":"$record.address"},"@",2]}`)}
}

// An AnnBox lists and gets only the records whose address is in a list of one mixed-case literal.
type AnnBox struct{ Mailbox }

// A Twicer has a Hook that sets its Generated field and a field of its own: the spy keeps what each write was judged on.
type Twicer struct{ Schema }

func (Twicer) Fields() []Field {
	return []Field{String("name"), String("tag").Optional(), Int("qty"), Int("twice").GeneratedAs(`{"*":[{"ref":"$record.qty"},2]}`)}
}
func (Twicer) Hook() Hook {
	return func(_ context.Context, _ Request, rec map[string]any) error {
		rec["twice"], rec["tag"] = json.Number("99"), "hooked"
		return nil
	}
}

// genJudged is the record each write of a Twicer was judged on, in order.
var genJudged struct {
	sync.Mutex
	recs []map[string]any
}

func init() {
	rowsOf[reflect.TypeOf(Levy{})] = "[" + allowRow + "]"
	rowsOf[reflect.TypeOf(Twicer{})] = "[" + allowRow + "]"
	rowsOf[reflect.TypeOf(Mailbox{})] = "[" + allowRow + "]"
	rowsOf[reflect.TypeOf(BigLevy{})] = `[{"key":"big","when":{"all":[{"field":"$request.action","in":["get","list"]},{"field":"total","gt":100}]},"then":{"effect":"allow"}},` +
		`{"key":"make","when":{"field":"$request.action","eq":"create"},"then":{"effect":"allow"}}]`
	rowsOf[reflect.TypeOf(AnnBox{})] = `[{"key":"ann","when":{"all":[{"field":"$request.action","in":["get","list"]},{"field":"address","in":["Ann@Example.COM"]}]},"then":{"effect":"allow"}},` +
		`{"key":"make","when":{"field":"$request.action","eq":"create"},"then":{"effect":"allow"}}]`
	rowsOf[reflect.TypeOf(Signin{})] = `[{"key":"evil","when":{"all":[{"field":"$request.action","in":["update","patch"]},{"field":"$old.domain","eq":"evil.example"}]},"then":{"effect":"deny"}},` +
		allowRow + `]`
	spyOf[reflect.TypeOf(Twicer{})] = func(_ context.Context, req Request) {
		if req.Op == OpCreate || req.Op == OpPatch {
			genJudged.Lock()
			genJudged.recs = append(genJudged.recs, maps.Clone(req.New))
			genJudged.Unlock()
		}
	}
}

// genApp serves schemas over PostgreSQL with the rows of each (rowsOf).
func genApp(t *testing.T, schemas ...Interface) *App {
	t.Helper()
	a, err := pgNew(t, schemas, allowAllSeed(schemas)...)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

// genPatch sends ann's merge patch of the record at path, with the ETag of its get.
func genPatch(a *App, path, body string) (int, string) {
	get := httptest.NewRequest("GET", path, nil)
	get.Host = "localhost"
	w := httptest.NewRecorder()
	a.ServeHTTP(w, get.WithContext(WithActor(get.Context(), "ann")))
	return asUser(a, "ann", "PATCH", path, body, "Content-Type", "application/merge-patch+json", "If-Match", w.Header().Get("ETag"))
}

// genJSON is v as JSON.
func genJSON(v any) string { b, _ := json.Marshal(v); return string(b) }

// T5: a GeneratedAs field is computed by PostgreSQL with no trigger: the 201, the GET and a patch carry what it stored, a NULL operand stores
// NULL, a body that names it is 400 generated, the fold is z0's; T9: a write that breaks the Check is the 422 of the database's rule (never a
// 500), a NULL passes it; an amount past its column is the same 422.
func TestAGeneratedExprIsStoredAndAnswered(t *testing.T) {
	t.Parallel()
	a := genApp(t, Levy{})
	c, b := asUser(a, "ann", "POST", "/levies", `{"customer":"Nguyễn","qty":3,"price":"1.25"}`)
	if c != 201 || !strings.Contains(b, `"total":30`) || !strings.Contains(b, `"amount":"3.75"`) || !strings.Contains(b, `"plus":"1.75"`) || !strings.Contains(b, `"key":"nguyen"`) {
		t.Fatalf("create: %d %s, want the total, the amount and the plus PostgreSQL computed, and the fold", c, b)
	}
	id := idOf(t, b)
	if gc, gb := asUser(a, "ann", "GET", "/levies/"+id, ""); gc != 200 || gb != b {
		t.Errorf("get: %d %s, want the answer of the create %s", gc, gb, b)
	}
	if pc, pb := genPatch(a, "/levies/"+id, `{"qty":5,"customer":"Ann"}`); pc != 200 || !strings.Contains(pb, `"total":50`) || !strings.Contains(pb, `"amount":"6.25"`) || !strings.Contains(pb, `"key":"ann"`) {
		t.Errorf("patch: %d %s, want the total, the amount and the fold of the new values", pc, pb)
	}
	if c, b := asUser(a, "ann", "POST", "/levies", `{"customer":"Bo","qty":2}`); c != 201 || strings.Contains(b, `"amount"`) || !strings.Contains(b, `"total":20`) {
		t.Errorf("create with no price: %d %s, want no amount (NULL) and the Check passed", c, b)
	}
	if c, b := asUser(a, "ann", "POST", "/levies", `{"customer":"Bo","qty":2,"total":20}`); c != 400 || !strings.Contains(b, `"generated"`) {
		t.Errorf("a body naming total: %d %s, want 400 generated", c, b)
	}
	if c, b := asUser(a, "ann", "POST", "/levies", `{"customer":"Bo","qty":2,"price":"-1.00"}`); c != 422 || !strings.Contains(b, "levies_price_check") {
		t.Errorf("a price the Check refuses: %d %s, want the 422 of the database's rule", c, b)
	}
	if c, b := asUser(a, "ann", "POST", "/levies", `{"customer":"Bo","qty":10000,"price":"1.00"}`); c != 422 || !strings.Contains(b, "a number is out of range of its column") {
		t.Errorf("an amount past numeric(6,2): %d %s, want the 422 of a number past its column", c, b)
	}
}

// A Lodging has the price of each night, which PostgreSQL computes, and an end that is not before its start.
type Lodging struct{ Schema }

func (Lodging) Fields() []Field {
	return []Field{Int("nights"), Decimal("price", 10, 2), Decimal("each", 10, 2).GeneratedAs(`{"round":[{"/":[{"ref":"$record.price"},{"ref":"$record.nights"}]},2]}`),
		Time("start").Optional(), Time("end").Optional().Check(`{"field":"end","gte":{"ref":"$record.start"}}`)}
}

func init() { rowsOf[reflect.TypeOf(Lodging{})] = "[" + allowRow + "]" }

// A value that cannot be computed is no value and no refusal, at a create and at a patch; a Check compares two fields of the record at every write, is
// refused by its name, and an empty field breaks none.
func TestAComputedValueMayBeNoneAndACheckReadsTwoFields(t *testing.T) {
	t.Parallel()
	a := genApp(t, Lodging{})
	c, b := asUser(a, "ann", "POST", "/lodgings", `{"nights":2,"price":"5.00","start":"2026-01-02T00:00:00Z"}`)
	if c != 201 || !strings.Contains(b, `"each":"2.50"`) {
		t.Fatalf("two nights, and no end: %d %s", c, b)
	}
	lodging := "/lodgings/" + idOf(t, b)
	if c, b := genPatch(a, lodging, `{"nights":0}`); c != 200 || strings.Contains(b, `"each"`) {
		t.Errorf("a patch to no night: %d %s, want no price of one", c, b)
	}
	if c, b := asUser(a, "ann", "POST", "/lodgings", `{"nights":0,"price":"5.00"}`); c != 201 || strings.Contains(b, `"each"`) {
		t.Errorf("no night: %d %s, want no price of one", c, b)
	}
	if c, b := genPatch(a, lodging, `{"end":"2026-01-01T00:00:00Z"}`); c != 422 || !strings.Contains(b, `"code":"database_refused"`) || !strings.Contains(b, `"detail":"lodgings_end_check"`) {
		t.Errorf("an end before the start: %d %s, want the 422 with the name of the constraint", c, b)
	}
	if c, b := genPatch(a, lodging, `{"end":"2026-01-02T00:00:00Z"}`); c != 200 {
		t.Errorf("an end at the start: %d %s", c, b)
	}
}

// A GeneratedAs split_part over an Email field: PostgreSQL computes the domain of the stored (lower-case) address and Go, model.Call, gives the
// same text; an Email read as itself into a String field is still refused (a kind is not a text), and so is an Email in a number function.
func TestAGeneratedFunctionOfATextTakesAnEmail(t *testing.T) {
	t.Parallel()
	a := genApp(t, Mailbox{})
	c, b := asUser(a, "ann", "POST", "/mailboxes", `{"address":"Ann@Example.COM"}`)
	if c != 201 || !strings.Contains(b, `"address":"ann@example.com"`) {
		t.Fatalf("create: %d %s", c, b)
	}
	want, ok := model.Call(model.FnSplitPart, []any{"ann@example.com", "@", json.Number("2")})
	if !ok || !strings.Contains(b, `"domain":"`+want.(string)+`"`) || want != "example.com" {
		t.Errorf("create: %s, want the domain %v Go computes", b, want)
	}
	for name, c := range map[string]struct {
		f    Field
		want string
	}{
		"an Email into a String": {String("g").GeneratedAs(`{"ref":"$record.e"}`), "computes a email"},
		"an Email into a number": {Int("g").GeneratedAs(`{"abs":[{"ref":"$record.e"}]}`), "abs takes a decimal, not a email"},
	} {
		if _, err := resources([]Interface{genBad{fs: []Field{Email("e"), c.f}}}); err == nil || !strings.Contains(err.Error(), `field "g"`) || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want a refusal of g that says %q", name, err, c.want)
		}
	}
}

// T2: a list row reads the stored value of a Generated field: total gt 100 keeps the records whose total PostgreSQL computed over 100.
func TestAGeneratedFieldIsReadOnGetAndList(t *testing.T) {
	t.Parallel()
	a := genApp(t, BigLevy{})
	for _, qty := range []string{"5", "20"} {
		if c, b := asUser(a, "ann", "POST", "/big_levies", `{"customer":"x","qty":`+qty+`}`); c != 201 {
			t.Fatalf("create: %d %s", c, b)
		}
	}
	c, b := asUser(a, "ann", "GET", "/big_levies", "")
	if c != 200 || !strings.Contains(b, `"total":200`) || strings.Contains(b, `"total":50`) {
		t.Errorf("list: %d %s, want the record of total 200 alone", c, b)
	}
}

// in over an Email in a list row is run by PostgreSQL: the mixed-case literal is read as its normal form at save, so the list returns
// the stored lower-case address it names and not the other.
func TestAListRowInOverAnEmailIsRunBySQL(t *testing.T) {
	t.Parallel()
	a := genApp(t, AnnBox{})
	for _, addr := range []string{"ann@example.com", "bob@example.com"} {
		if c, b := asUser(a, "ann", "POST", "/ann_boxes", `{"address":"`+addr+`"}`); c != 201 {
			t.Fatalf("create %s: %d %s", addr, c, b)
		}
	}
	c, b := asUser(a, "ann", "GET", "/ann_boxes", "")
	if c != 200 || !strings.Contains(b, `"address":"ann@example.com"`) || strings.Contains(b, "bob@example.com") {
		t.Errorf("list: %d %s, want ann's record alone", c, b)
	}
}

// T4, the bypass end to end: a deny row on the Generated domain of a patch is refused at start (the seed is the app's own table), and
// through an input of $new too; read from $old it is saved, and a user whose stored domain is evil.example is refused on a patch, while a
// patch of another user to an evil address passes (the stored domain judged is the old one) and the next one is refused.
func TestTheEmailDomainDenyIsNotBypassed(t *testing.T) {
	t.Parallel()
	seed := func(inputs, when string) Option {
		in := ""
		if inputs != "" {
			in = `"inputs":` + inputs + `,`
		}
		return FixtureTables([]byte(`[{"name":"signins","resource":"signin","table":{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]}],` +
			`"default":{"effect":"deny"},` + in + `"rows":[{"key":"evil","when":` + when + `,"then":{"effect":"deny"}},` + allowRow + `]}}]`))
	}
	onPatch := func(atom string) string {
		return `{"all":[{"field":"$request.action","eq":"patch"},` + atom + `]}`
	}
	for name, s := range map[string]Option{
		"the bare field":        seed("", onPatch(`{"field":"domain","eq":"evil.example"}`)),
		"$new through an input": seed(`[{"name":"d","value":{"ref":"$new.domain"}}]`, onPatch(`{"field":"$input.d","eq":"evil.example"}`)),
	} {
		if _, err := pgNew(t, []Interface{Signin{}}, s); err == nil || !strings.Contains(err.Error(), "Generated field") {
			t.Errorf("%s: %v, want the seed refused for reading a Generated field on a write", name, err)
		}
	}
	a := genApp(t, Signin{})
	c, b := asUser(a, "ann", "POST", "/signins", `{"email":"eve@evil.example"}`)
	if c != 201 || !strings.Contains(b, `"domain":"evil.example"`) {
		t.Fatalf("create: %d %s", c, b)
	}
	if c, b := genPatch(a, "/signins/"+idOf(t, b), `{"name":"Eve"}`); c != 403 {
		t.Errorf("a patch of a user whose stored domain is evil: %d %s, want 403", c, b)
	}
	_, b = asUser(a, "ann", "POST", "/signins", `{"email":"bob@good.example"}`)
	bob := "/signins/" + idOf(t, b)
	if c, b := genPatch(a, bob, `{"email":"bob@evil.example"}`); c != 200 || !strings.Contains(b, `"domain":"evil.example"`) {
		t.Fatalf("the move to an evil address: %d %s, want 200 (judged on the stored domain)", c, b)
	}
	if c, b := genPatch(a, bob, `{"name":"Bob"}`); c != 403 {
		t.Errorf("the next patch: %d %s, want 403", c, b)
	}
}

// Seams Fills: the record a write is judged on is the record the store keeps, off the Generated fields: a Hook's value of the
// Generated field is undone before the judge, every other field is stored as judged, on a create and on a patch.
func TestTheJudgedRecordIsTheStoredOneOffTheGeneratedFields(t *testing.T) {
	t.Parallel()
	a := genApp(t, Twicer{})
	check := func(what string, c int, b string) {
		t.Helper()
		var stored map[string]any
		d := json.NewDecoder(strings.NewReader(b))
		d.UseNumber()
		if c/100 != 2 || d.Decode(&stored) != nil {
			t.Fatalf("%s: %d %s", what, c, b)
		}
		genJudged.Lock()
		last := genJudged.recs[len(genJudged.recs)-1]
		genJudged.Unlock()
		for _, f := range []string{"name", "tag", "qty"} {
			if jv, sv := genJSON(last[f]), genJSON(stored[f]); jv != sv {
				t.Errorf("%s: %s judged %s, stored %s", what, f, jv, sv)
			}
		}
		if q, _ := stored["qty"].(json.Number).Int64(); genJSON(stored["twice"]) != genJSON(2*q) || genJSON(last["twice"]) == "99" {
			t.Errorf("%s: twice stored %v judged %v, want 2 * qty stored and the Hook's 99 undone before the judge", what, stored["twice"], last["twice"])
		}
	}
	c, b := asUser(a, "ann", "POST", "/twicers", `{"name":"a","qty":3}`)
	check("create", c, b)
	c, b = genPatch(a, "/twicers/"+idOf(t, b), `{"qty":4}`)
	check("patch", c, b)
}

// genBad declares the fields fs: each case below adds one that the start refuses, exit 1, with its reason (T6, T7).
type genBad struct {
	Schema
	fs []Field
}

func (g genBad) Fields() []Field { return g.fs }

func TestAGeneratedAsOrCheckThatPostgreSQLCannotKeepIsRefusedAtBuild(t *testing.T) {
	t.Parallel()
	base := func(extra ...Field) []Field {
		return append([]Field{String("a").Optional(), Int("n"), Decimal("p", 10, 2), Decimal("q", 10, 2), String("s").Secret().Optional(),
			String("k").Digest("k_"), String("h").HintOf("k", 4), String("t").Generated(), Time("w").Optional()}, extra...)
	}
	for name, c := range map[string]struct {
		f    Field
		want string
	}{
		"the actor":                         {String("g").GeneratedAs(`{"ref":"$actor.id"}`), "no $record.f"},
		"the request":                       {String("g").GeneratedAs(`{"ref":"$request.action"}`), "no $record.f"},
		"an input":                          {Int("g").GeneratedAs(`{"ref":"$input.x"}`), "no $record.f"},
		"the old record":                    {Int("g").GeneratedAs(`{"ref":"$old.n"}`), "no $record.f"},
		"the new record":                    {Int("g").GeneratedAs(`{"ref":"$new.n"}`), "no $record.f"},
		"now":                               {String("g").GeneratedAs(`{"now":"0s"}`), "IMMUTABLE"},
		"an aggregate":                      {Int("g").GeneratedAs(`{"count":{"resource":"gen_bad"}}`), "input only"},
		"a set":                             {Int("g").GeneratedAs(`{"size":{"set":["a"]}}`), "no value of a column"},
		"date":                              {String("g").GeneratedAs(`{"date":["2026-01-01T00:00:00Z","UTC"]}`), "Go alone"},
		"fold not alone":                    {String("g").GeneratedAs(`{"concat":[{"fold":[{"ref":"$record.a"}]},"x"]}`), "Go alone"},
		"fold of a number":                  {String("g").GeneratedAs(`{"fold":[{"ref":"$record.n"}]}`), "String field"},
		"fold of a Secret":                  {String("g").GeneratedAs(`{"fold":[{"ref":"$record.s"}]}`), "String field"},
		"fold of a Generated field":         {String("g").GeneratedAs(`{"fold":[{"ref":"$record.t"}]}`), "String field"},
		"fold of a literal":                 {String("g").GeneratedAs(`{"fold":["X"]}`), "stands alone"},
		"fold of another slot":              {String("g").GeneratedAs(`{"fold":[{"ref":"$actor.id"}]}`), "stands alone"},
		"fold into a number":                {Int("g").GeneratedAs(`{"fold":[{"ref":"$record.a"}]}`), "a fold is a text"},
		"a Secret":                          {String("g").GeneratedAs(`{"concat":[{"ref":"$record.s"},"x"]}`), "Secret"},
		"a Digest":                          {String("g").GeneratedAs(`{"concat":[{"ref":"$record.k"},"x"]}`), "Secret"},
		"a hint":                            {String("g").GeneratedAs(`{"concat":[{"ref":"$record.h"},"x"]}`), "a hint"},
		"another Generated":                 {String("g").GeneratedAs(`{"concat":[{"ref":"$record.t"},"x"]}`), "Generated field"},
		"a system column":                   {String("g").GeneratedAs(`{"concat":[{"ref":"$record.created_by"},"x"]}`), "system column"},
		"deep in an operand":                {Int("g").GeneratedAs(`{"+":[1,{"length":[{"ref":"$record.t"}]}]}`), "Generated field"},
		"no such field":                     {String("g").GeneratedAs(`{"ref":"$record.nothing"}`), "not a field"},
		"a Bool":                            {Bool("g").GeneratedAs(`true`), "a String, a Text, an Int or a Decimal"},
		"a text into a number":              {Int("g").GeneratedAs(`"x"`), "computes a string"},
		"a number into a text":              {String("g").GeneratedAs(`{"+":[{"ref":"$record.n"},1]}`), "computes a decimal"},
		"an id into a text":                 {String("g").GeneratedAs(`{"ref":"$record.id"}`), "system column"},
		"a time into a text":                {String("g").GeneratedAs(`{"ref":"$record.w"}`), "computes a time"},
		"an Int's scale":                    {Int("g").GeneratedAs(`{"*":[{"ref":"$record.n"},0.5]}`), "round(…, 0)"},
		"a product's scale":                 {Decimal("g", 10, 2).GeneratedAs(`{"*":[{"ref":"$record.p"},{"ref":"$record.q"}]}`), "computes 4 digits"},
		"a sum's scale":                     {Decimal("g", 10, 2).GeneratedAs(`{"-":[{"ref":"$record.p"},0.125]}`), "computes 3 digits"},
		"a sum's scale on the left":         {Decimal("g", 10, 2).GeneratedAs(`{"+":[0.125,{"ref":"$record.n"}]}`), "computes 3 digits"},
		"a max of a product first":          {Decimal("g", 10, 2).GeneratedAs(`{"max":[{"*":[{"ref":"$record.p"},{"ref":"$record.q"}]},{"ref":"$record.p"}]}`), "computes 4 digits"},
		"a division":                        {Decimal("g", 10, 2).GeneratedAs(`{"/":[{"ref":"$record.p"},3]}`), "any number of digits"},
		"a product of a division":           {Decimal("g", 10, 2).GeneratedAs(`{"*":[2,{"/":[{"ref":"$record.p"},3]}]}`), "any number of digits"},
		"a division times a field":          {Decimal("g", 10, 2).GeneratedAs(`{"*":[{"/":[{"ref":"$record.p"},3]},{"ref":"$record.q"}]}`), "any number of digits"},
		"a field times a division":          {Decimal("g", 10, 2).GeneratedAs(`{"*":[{"ref":"$record.q"},{"/":[{"ref":"$record.p"},3]}]}`), "any number of digits"},
		"a division plus a field":           {Decimal("g", 10, 2).GeneratedAs(`{"+":[{"/":[{"ref":"$record.p"},3]},{"ref":"$record.q"}]}`), "any number of digits"},
		"a field plus a division":           {Decimal("g", 10, 2).GeneratedAs(`{"+":[{"ref":"$record.q"},{"/":[{"ref":"$record.p"},3]}]}`), "any number of digits"},
		"a min of a product":                {Decimal("g", 10, 2).GeneratedAs(`{"min":[{"ref":"$record.p"},{"*":[{"ref":"$record.p"},{"ref":"$record.q"}]}]}`), "round(…, 2)"},
		"an abs of a division":              {Decimal("g", 10, 2).GeneratedAs(`{"abs":[{"/":[{"ref":"$record.p"},3]}]}`), "round(…, 2)"},
		"an Enum":                           {Enum("g").Values("x", "y").GeneratedAs(`{"concat":[{"ref":"$record.a"},"z"]}`), "no Enum, Pattern"},
		"a Pattern":                         {String("g").Pattern("[0-9]+").GeneratedAs(`{"ref":"$record.a"}`), "no Enum, Pattern"},
		"a MaxLen":                          {String("g").MaxLen(3).GeneratedAs(`{"concat":[{"ref":"$record.a"},"zzzz"]}`), "no Enum, Pattern"},
		"a Min":                             {Int("g").Min(0).GeneratedAs(`{"ref":"$record.n"}`), "no Enum, Pattern"},
		"a Max":                             {Int("g").Max(9).GeneratedAs(`{"ref":"$record.n"}`), "no Enum, Pattern"},
		"a Check of the actor":              {Int("g").Check(`{"field":"$actor.id","eq":"x"}`), "no $record.f"},
		"a Check of nothing":                {Int("g").Check(`{"field":"g","eq":{"/":[1,0]}}`), "tests no field"},
		"a Check that does not parse":       {Int("g").Check(`{"field":"g"}`), "Check: condition: missing_operator"},
		"a GeneratedAs that does not parse": {Int("g").GeneratedAs(`{"+":[1]}`), "GeneratedAs"},
	} {
		_, err := resources([]Interface{genBad{fs: base(c.f)}})
		if err == nil || !strings.Contains(err.Error(), `field "g"`) || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want a refusal of g that says %q", name, err, c.want)
		}
	}
	// T7: the scale kept: round to the column's, a sum of one scale, a literal of fewer places, a length, an abs and a max of fields
	for name, f := range map[string]Field{
		"round(p*q, 2)":  Decimal("g", 10, 2).GeneratedAs(`{"round":[{"*":[{"ref":"$record.p"},{"ref":"$record.q"}]},2]}`),
		"p + 0.5":        Decimal("g", 10, 2).GeneratedAs(`{"+":[{"ref":"$record.p"},0.5]}`),
		"n * p":          Decimal("g", 10, 2).GeneratedAs(`{"*":[{"ref":"$record.n"},{"ref":"$record.p"}]}`),
		"length(a) - 1":  Int("g").GeneratedAs(`{"-":[{"length":[{"ref":"$record.a"}]},1]}`),
		"max(abs(p), q)": Decimal("g", 10, 2).GeneratedAs(`{"max":[{"abs":[{"ref":"$record.p"}]},{"ref":"$record.q"}]}`),
		"1 / 0":          Decimal("g", 10, 2).GeneratedAs(`{"/":[1,0]}`),
		"1 / 0, an Int":  Int("g").GeneratedAs(`{"/":[1,0]}`),
		"a Check":        Int("g").Check(`{"all":[{"field":"g","gt":0},{"field":"$record.g","lt":{"ref":"$record.n"}}]}`),
		"a Check of a Pattern field, not Private": String("g").Pattern("[a-z]+").Check(`{"field":"g","ne":"x"}`),
	} {
		rs, err := resources([]Interface{genBad{fs: base(f)}})
		if err != nil {
			t.Errorf("%s: %v, want it kept", name, err)
			continue
		}
		if g, _ := rs[0].Field("g"); g.GeneratedSQL == "" && g.CheckSQL == "" {
			t.Errorf("%s: no SQL compiled", name)
		}
	}
}

// A Check on a field of a Private resource that has a Pattern or an Enum would clash with the check its table has: refused.
type privChecked struct{ Schema }

func (privChecked) Fields() []Field {
	return []Field{String("code").Pattern("[a-z]+").Check(`{"field":"code","ne":"x"}`)}
}
func (privChecked) Private() platform.Private { return true }

// A Check on a field of a Private resource with neither has no clash.
type privFree struct{ Schema }

func (privFree) Fields() []Field           { return []Field{String("code").Check(`{"field":"code","ne":"x"}`)} }
func (privFree) Private() platform.Private { return true }

func TestACheckOnAPrivatePatternFieldIsRefused(t *testing.T) {
	t.Parallel()
	if _, err := resources([]Interface{privChecked{}}); err == nil || !strings.Contains(err.Error(), "Private resource has a check") {
		t.Errorf("%v, want the clash refused", err)
	}
	if _, err := resources([]Interface{privFree{}}); err != nil {
		t.Errorf("a Check of a Private field with no Pattern or Enum: %v", err)
	}
}

// genUnstored and genView are genBad with no table: an Unstored resource and a view (ReadOnly).
type genUnstored struct{ genBad }

func (genUnstored) Unstored() bool { return true }

type genView struct{ genBad }

func (genView) readOnly() bool { return true }

// A resource with no table holds no generated column and no CHECK: GeneratedAs and Check are refused on an Unstored resource and
// on a view, never compiled and then dropped with the table.
func TestAGeneratedAsOrCheckOfAResourceWithNoTableIsRefused(t *testing.T) {
	t.Parallel()
	for name, f := range map[string]Field{
		"GeneratedAs": Int("g").GeneratedAs(`{"*":[{"ref":"$record.n"},2]}`),
		"Check":       Int("g").Check(`{"field":"g","gt":0}`),
	} {
		fs := []Field{Int("n"), f}
		for kind, s := range map[string]Interface{"Unstored": genUnstored{genBad{fs: fs}}, "ReadOnly": genView{genBad{fs: fs}}} {
			if _, err := resources([]Interface{s}); err == nil || !strings.Contains(err.Error(), `field "g"`) || !strings.Contains(err.Error(), "has no table") {
				t.Errorf("%s on %s: %v, want it refused", name, kind, err)
			}
		}
		if _, err := resources([]Interface{genBad{fs: fs}}); err != nil {
			t.Errorf("%s on a stored resource: %v", name, err)
		}
	}
}

// ---- grammar ----

// The grammars of core's JSON fields (a flow definition, a decision table, a condition) are written by hand beside the code that reads
// the documents. These tests hold them to it: every document the code accepts validates, and what its shape refuses fails too.

// validator is the entry name of g as a validator reads it: the references of the entries are #/components/schemas/<name> (OpenAPI), so
// they are read as $defs, which is where the validator looks.
func validator(t *testing.T, g *model.Grammar, name string) *jsonschema.Resolved {
	t.Helper()
	b, err := json.Marshal(map[string]any{"$ref": "#/$defs/" + name, "$defs": g.Schemas})
	if err != nil {
		t.Fatal(err)
	}
	var s jsonschema.Schema
	if err := json.Unmarshal(bytes.ReplaceAll(b, []byte("#/components/schemas/"), []byte("#/$defs/")), &s); err != nil {
		t.Fatal(err)
	}
	rs, err := s.Resolve(nil)
	if err != nil {
		t.Fatal(err)
	}
	return rs
}

// shape is nil when the validator accepts the JSON document.
func shape(rs *jsonschema.Resolved, doc string) error {
	var v any
	if err := json.Unmarshal([]byte(doc), &v); err != nil {
		return err
	}
	return rs.Validate(v)
}

type grammars struct{ cond, flow, table *jsonschema.Resolved }

func newGrammars(t *testing.T) grammars {
	t.Helper()
	return grammars{
		validator(t, model.NewGrammar("z0_condition", condition.Schema), "z0_condition"),
		validator(t, fl.DefinitionGrammar, "z0_flow_definition"),
		validator(t, dec.TableGrammar, "z0_decision_table"),
	}
}

const (
	permission = `{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]}],`
)

// check validates a document of a doc block, a seed or a file by what it is: a definition, a step, a table (the table of a seed, a file of
// tables), a row, an input or a condition. Anything else is a fault of the test: the corpus is read whole.
func (g grammars) check(t *testing.T, where, doc string) {
	t.Helper()
	var v any
	if err := json.Unmarshal([]byte(doc), &v); err != nil {
		t.Errorf("%s: not JSON: %v", where, err)
		return
	}
	var err error
	switch x := v.(type) {
	case []any: // seeds [{name, resource, table}], or the inputs of a table
		for i, e := range x {
			m, _ := e.(map[string]any)
			if tbl, ok := m["table"]; ok {
				b, _ := json.Marshal(tbl)
				g.check(t, fmt.Sprintf("%s/%d", where, i), string(b))
			} else if _, ok := m["value"]; ok {
				b, _ := json.Marshal(e)
				g.check(t, where, string(b))
			} else {
				t.Errorf("%s: an array of what?", where)
			}
		}
		return
	case map[string]any:
		_, steps := x["steps"]
		_, stepID := x["stepId"]
		_, hit := x["hit"]
		_, then := x["then"]
		_, value := x["value"]
		_, tables := x["tables"]
		_, errs := x["errors"]
		switch {
		case errs: // the answer of a refused document, not a document
		case tables: // an exported file: each table, with its key and resource
			for _, e := range x["tables"].([]any) {
				m := e.(map[string]any)
				delete(m, "key")
				delete(m, "resource")
				b, _ := json.Marshal(m)
				g.check(t, where, string(b))
			}
		case steps:
			err = shape(g.flow, doc)
		case stepID:
			err = shape(g.flow, `{"steps":[`+doc+`]}`)
		case hit:
			err = shape(g.table, doc)
		case then:
			err = shape(g.table, permission+`"rows":[`+doc+`]}`)
		case value:
			err = shape(g.table, permission+`"inputs":[`+doc+`],"rows":[]}`)
		case x["field"] != nil || x["all"] != nil || x["any"] != nil:
			err = shape(g.cond, doc)
		default: // a fragment of a table (inputs and rows, no hit) is not a whole table: the rows are checked
			if rows, ok := x["rows"]; ok {
				b, _ := json.Marshal(map[string]any{"hit": "PRIORITY", "outputs": []any{map[string]any{"name": "effect", "values": []string{"deny", "allow"}}}, "inputs": x["inputs"], "rows": rows})
				err = shape(g.table, string(b))
			} else { // a file of tables by name
				for name, e := range x {
					b, _ := json.Marshal(e)
					g.check(t, where+"/"+name, string(b))
				}
			}
		}
	}
	if err != nil {
		t.Errorf("%s: the grammar refuses what the code accepts: %v\n%.300s", where, err, doc)
	}
}

var jsonBlock = regexp.MustCompile("(?s)```json\n(.*?)```")

// TestTheGrammarsAcceptWhatTheCodeAccepts: the documents of the corpus (the tables and seeds of the decision tests, the examples, the JSON
// blocks of the two guides, a definition of each kind of step and trigger) all validate.
func TestTheGrammarsAcceptWhatTheCodeAccepts(t *testing.T) {
	t.Parallel()
	g := newGrammars(t)
	g.check(t, "flow account", `{"field":"$actor.id","eq":{"flow":"reminder"}}`)
	g.check(t, "a title", `{"hit":"FIRST","outputs":[{"name":"n","type":"int"}],"rows":[{"key":"a","title":"Hóa đơn trên 500 cần hai người","then":{"n":1}}]}`)
	for _, kind := range model.DecisionParams() {
		g.check(t, kind, `{"hit":"FIRST","inputs":[{"name":"arg","type":"`+kind+`"}],"outputs":[{"name":"n","type":"int"}],"rows":[]}`)
	}
	for _, name := range model.Functions() {
		args, _, _ := model.Sig(name)
		value, _ := json.Marshal(map[model.Fn][]int{name: make([]int, len(args))})
		g.check(t, string(name), `{"field":"a","eq":`+string(value)+`}`)
		g.check(t, string(name), `{"name":"arg","value":`+string(value)+`}`)
	}
	for _, op := range []string{"eq", "ne", "lt", "lte", "gt", "gte", "has", "lacks"} {
		for _, v := range []string{`1`, `"x"`, `true`, `{"ref":"$actor.id"}`, `{"ref":"$steps.hold.id"}`, `{"now":"-72h"}`, `{"+":[1,{"*":[2,{"ref":"$input.n"}]}]}`} {
			g.check(t, op, `{"field":"a","`+op+`":`+v+`}`)
		}
	}
	for _, c := range []string{
		`{"field":"a","eq":null}`, `{"field":"a","ne":null}`, `{"field":"$request.action","in":["get","list"]}`, `{"field":"id","not_in":{"ref":"$input.up"}}`,
		`{"field":"$request.writers","has":{"ref":"$actor.id"}}`, `{"not":{"field":"a","eq":1}}`, `{"all":[{"not":{"any":[{"field":"a","gt":1},{"not":{"field":"b","eq":null}}]}}]}`,
		`{"all":[{"any":[{"field":"a","gt":1},{"field":"b","lte":{"now":"1h30m"}}]},{"field":"c","eq":"x"}]}`,
		`{"field":"$request.writers","intersects":{"set":[{"ref":"$actor.id"},{"ref":"$actor.via"},"x"]}}`, `{"field":"created_via","subset":{"union":[{"set":[]},{"ref":"$actor.via"}]}}`,
		`{"field":"a","superset":{"intersection":[{"set":["a"]},{"difference":[{"ref":"$request.writers"},{"set":["b"]}]}]}}`, `{"field":"$request.n","gte":{"size":{"ref":"$actor.via"}}}`,
		`{"not":{"field":"$actor.via","eq":{"set":[]}}}`, `{"field":"$actor.via","ne":{"ref":"$request.writers"}}`,
	} {
		g.check(t, c, c)
	}
	for _, d := range []string{
		`{"steps":[{"stepId":"a","delay":"1h"}]}`,
		`{"trigger":{"type":"refund_request.patch","criteria":{"field":"$input.channel","in":["web"]},"fields":["amount"]},"steps":[{"stepId":"a","delay":"1h","when":{"field":"$input.amount","gt":1},"end":{"field":"$input.amount","gt":9}}]}`,
		`{"trigger":{"schedule":{"every":"24h"}},"steps":[{"stepId":"a","delay":"1h"}]}`,
		`{"trigger":{"schedule":{"cron":"0 9 * * 4","tz":"Europe/Paris"}},"steps":[{"stepId":"a","delay":"1h"}]}`,
		`{"trigger":{"at":{"resource":"invoice","field":"due_at","offset":"-72h"},"criteria":{"field":"$input.status","eq":"open"}},"steps":[{"stepId":"a","delay":"1h"}]}`,
		`{"steps":[{"stepId":"a","operationId":"get_refund_request","parameters":{"id":"$input.id"},"outputs":{"held":"$response.body#/hold_id","x":"$response.body#/outputs/y"},"expect":["unique_conflict","precondition_failed"],"compensate":{"operationId":"approve_refund_request","parameters":{"id":"x"},"requestBody":{"amount":1,"ok":true}}}]}`,
		`{"steps":[{"stepId":"a","operationId":"list_refund_request","parameters":null,"requestBody":null,"compensate":{"operationId":"list_refund_request","parameters":null,"requestBody":null}}]}`, // the save reads a null as no member
		`{"steps":[{"stepId":"e","each":{"operationId":"list_refund_request","parameters":null},"steps":[{"stepId":"p","operationId":"list_refund_request","parameters":null,"requestBody":null}]}]}`,
		`{"steps":[{"stepId":"l","operationId":"list_refund_request","parameters":{"status":"approved","amount_gte":3,"sort":"-created_at"}},{"stepId":"e","each":{"operationId":"list_refund_request","parameters":null},"steps":[{"stepId":"p","operationId":"list_refund_request","parameters":{"status":"$item.status"}}]}]}`, // a list step's filters and sort
		`{"steps":[{"stepId":"w","wait":{"record":{"resource":"refund_request","id":"$input.id"},"until":{"field":"status","eq":"approved"},"deadline":"2999-01-01T00:00:00Z"}}]}`,
		`{"steps":[{"stepId":"w","wait":{"record":{"resource":"refund_request","id":"$input.id"},"until":{"field":"status","eq":"approved"},"timeout":"72h"}}]}`,
		`{"steps":[{"stepId":"w","expect":["wait_timeout"],"wait":{"record":{"resource":"refund_request","id":"$input.id"},"until":{"field":"status","eq":"approved"},"timeout":"72h"}}]}`,
		`{"steps":[{"stepId":"e","operationId":"evaluate_decision","parameters":{"id":"limits"},"requestBody":{"record_id":"$input.id","inputs":{"n":3,"who":"$input.who"}}}]}`,
		`{"steps":[{"stepId":"e","when":{"field":"$input.n","gt":0},"each":{"operationId":"list_refund_request","parameters":{"status":"approved","n":3,"live":true}},"steps":[{"stepId":"p","when":{"field":"$item.amount","gt":0},"operationId":"create_payout","requestBody":{"amount":"$item.amount"},"outputs":{"x":"$response.body#/amount"},"expect":["unique_conflict"],"compensate":{"operationId":"get_refund_request","parameters":{"id":"$item.id"}}}]},{"stepId":"a","delay":"1h","when":{"field":"$steps.e.failed","eq":0}}]}`,
	} {
		g.check(t, d, d)
	}
	for _, c := range []string{
		`{"hit":"FIRST","inputs":[{"name":"amount","type":"int"}],"outputs":[{"name":"tier","values":["a","b"]},{"name":"n","type":"int"}],"default":{"tier":"a","n":0},"rows":[{"key":"big","when":{"field":"amount","gt":100},"then":{"tier":"b","n":1}}]}`,
		`{"hit":"FIRST","outputs":[{"name":"effect","type":"string"},{"name":"fields","type":"string"}],"default":{"effect":"low","fields":"x"},"rows":[{"key":"k","then":{"effect":"high","fields":"y"}}]}`,
		permission + `"inputs":[{"name":"p","value":{"path":{"resource":"folder","key":"k","edge":"e","down":true,"from":{"ref":"$record.id"}}}},{"name":"s","value":{"sum":{"resource":"r","field":"f"}}},{"name":"t","value":{"+":[{"count":{"resource":"r"}},1]}}],"rows":[]}`,
		`{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]},{"name":"fields","type":"list"}],"rows":[{"key":"k","then":{"effect":"allow","fields":["a","b"]}}]}`,
		`{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]}],"rows":[{"key":"k","anonymous":true,"then":{"effect":"allow"}}]}`,
	} {
		g.check(t, c, c)
	}
	files, _ := filepath.Glob("internal/decision/apptest/testdata/*/*.json")
	files = append(files, "internal/decision/seeds/decisions.json")
	files = append(files, "docs/policy.md", "docs/policy-example.md", "docs/policy-reference.md", "docs/flow.md")
	more, _ := filepath.Glob("examples/pos-mcp/inputs/*.json")
	files = append(files, more...)
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasSuffix(f, ".md") {
			g.check(t, f, string(b))
			continue
		}
		for _, m := range jsonBlock.FindAllStringSubmatch(string(b), -1) {
			d := json.NewDecoder(strings.NewReader(m[1])) // a block may hold several values in a row
			for {
				var raw json.RawMessage
				if err := d.Decode(&raw); err != nil {
					if err.Error() != "EOF" {
						t.Errorf("%s: a block is not JSON: %v\n%.200s", f, err, m[1])
					}
					break
				}
				g.check(t, f, string(raw))
			}
		}
	}
}

// TestTheGrammarsRefuseWhatTheCodeRefuses: what the save refuses by the shape of the document (a member that is not there, a list that is
// empty, two actions in one step) the grammar refuses too. The refusals that need the app (an operationId, a pointer to an earlier step,
// a duration within its bounds) are the save's alone, and are not asserted here.
func TestTheGrammarsRefuseWhatTheCodeRefuses(t *testing.T) {
	t.Parallel()
	g := newGrammars(t)
	for _, name := range []string{"an unknown member", "the option of a flow", "no step", "two actions", "expect, a 404", "expect, the old name",
		"expect, bare not_allowed", "expect, undetermined", "expect, insufficient_scope", "expect, read_refused", "expect, operation_gone", "expect, not_landed",
		"expect, the default row", "expect, a row not of a key form", "expect, a row and a member", "expect, a row on a wait",
		"an each of 17 steps", "a wait in an each", "a delay in an each", "an end in an each", "an each in an each", "steps without an each", "an each without steps", "an each and a call", "a list, no object"} {
		c, ok := saveRefusals[name]
		if !ok {
			t.Fatalf("no refusal %q in saveRefusals", name)
		}
		if shape(g.flow, c.def) == nil {
			t.Errorf("%s: the grammar accepts what the save refuses: %s", name, c.def)
		}
	}
	rec := `"record":{"resource":"r","id":"$input.id"}`
	for name, def := range map[string]string{
		"no until":            `{"steps":[{"stepId":"w","wait":{` + rec + `}}]}`,
		"a call and a member": `{"steps":[{"stepId":"w","outputs":{},"wait":{` + rec + `,"until":{"field":"s","eq":"x"}}}]}`,
		"both ends":           `{"steps":[{"stepId":"w","wait":{` + rec + `,"until":{"field":"s","eq":"x"},"timeout":"1h","deadline":"x"}}]}`,
		"a bad stepId":        `{"steps":[{"stepId":"A","delay":"1h"}]}`,
		"a wait, a call code": `{"steps":[{"stepId":"w","expect":["action_refused"],"wait":{` + rec + `,"until":{"field":"s","eq":"x"}}}]}`,
		"a call, wait code":   `{"steps":[{"stepId":"a","operationId":"get_x","expect":["wait_timeout"]}]}`,
		"two triggers":        `{"trigger":{"type":"a.create","schedule":{"every":"1h"}},"steps":[{"stepId":"a","delay":"1h"}]}`,
		"a not of a number":   `{"steps":[{"stepId":"a","delay":"1h","when":{"not":1}}]}`,
	} {
		if shape(g.flow, def) == nil {
			t.Errorf("%s: the grammar accepts what the save refuses: %s", name, def)
		}
	}
	for name, doc := range map[string]string{
		"a table with an unknown key": permission + `"rows":[],"extra":1}`,
		"a table without rows":        permission[:len(permission)-1] + `}`,
		"a row without a key":         permission + `"rows":[{"then":{"effect":"allow"}}]}`,
		"anonymous, not a boolean":    permission + `"rows":[{"key":"k","anonymous":"yes","then":{"effect":"allow"}}]}`, // a deny row and a value table row with it are the save's alone: the row's grammar is shared
	} {
		if shape(g.table, doc) == nil {
			t.Errorf("%s: the grammar accepts what the save refuses: %s", name, doc)
		}
	}
	for name, doc := range map[string]string{
		"two operators":     `{"field":"a","eq":1,"ne":2}`,
		"no operator":       `{"field":"a"}`,
		"a not of a number": `{"not":1}`,
		"a not of a list":   `{"not":[{"field":"a","eq":1}]}`,
		"a not and a field": `{"not":{"field":"a","eq":1},"field":"b"}`,
		"a not beside":      `{"field":"a","eq":1,"not":true}`,
		"a neq":             `{"field":"a","neq":1}`,
		"a null set":        `{"field":"a","intersects":null}`,
		"a union of one":    `{"field":"a","intersects":{"union":[{"set":[]}]}}`,
		"a set of a string": `{"field":"a","intersects":{"set":"x"}}`,
		"a size and a set":  `{"field":"a","gte":{"size":{"set":[]},"set":[]}}`,
		"two set operators": `{"field":"a","subset":{"set":[]},"superset":{"set":[]}}`,
		"an empty group":    `{"all":[]}`,
		"a group and field": `{"all":[{"field":"a","eq":1}],"field":"b"}`,
		"an empty in":       `{"field":"a","in":[]}`,
		"a null lt":         `{"field":"a","lt":null}`,
		"a bad now":         `{"field":"a","gte":{"now":"3d"}}`,
		"a bad reference":   `{"field":"a","eq":{"ref":"actor.id"}}`,
	} {
		if shape(g.cond, doc) == nil {
			t.Errorf("%s: the grammar accepts what the code refuses: %s", name, doc)
		}
	}
}

// refsOf lists the $ref of a decoded document.
func refsOf(v any, out *[]string) {
	switch x := v.(type) {
	case map[string]any:
		if r, ok := x["$ref"].(string); ok {
			*out = append(*out, r)
		}
		for _, e := range x {
			refsOf(e, out)
		}
	case []any:
		for _, e := range x {
			refsOf(e, out)
		}
	}
}

// TestACoreJSONFieldCarriesItsGrammar: the create operation of a flow version has the grammar as the schema of its definition (a $ref to
// one entry of components/schemas), its _fields entry says where, a plain JSON field of an app keeps the generic description, and every
// $ref of the OpenAPI document resolves inside it (the rows of the catalogue stand alone: the next test).
func TestACoreJSONFieldCarriesItsGrammar(t *testing.T) {
	t.Parallel()
	ops, err := Operations([]Interface{Sheet{}})
	if err != nil {
		t.Fatal(err)
	}
	prop := func(op Operation, name string) map[string]any {
		var in struct{ Properties map[string]map[string]any }
		if err := json.Unmarshal(op.InputSchema, &in); err != nil {
			t.Fatal(err)
		}
		return in.Properties[name]
	}
	var seen int
	for _, op := range ops {
		switch op.ID {
		case "create_flow_version":
			d := prop(op, "definition")
			if d["$ref"] != "#/$defs/z0_flow_definition" || d["x-z0-kind"] != "json" {
				t.Errorf("the definition of a flow version: %v", d)
			}
			i := slices.IndexFunc(op.Fields, func(f FormField) bool { return f.Name == "definition" })
			if i < 0 || !strings.Contains(op.Fields[i].Description, "z0_flow_definition") {
				t.Errorf("the _fields entry of the definition does not say where its grammar is: %+v", op.Fields)
			}
			seen++
		case "create_sheet":
			d := prop(op, "data")
			if _, has := d["$ref"]; has || !strings.HasPrefix(d["description"].(string), "any JSON value") {
				t.Errorf("a plain JSON field: %v", d)
			}
			seen++
		}
	}
	if seen != 2 {
		t.Fatalf("found %d of the 2 operations", seen)
	}
	g := model.NewGrammar("z0_condition", condition.Schema)
	if p := model.JSONSchema(model.Field{Name: "x", Type: model.JSON, Grammar: g}, true); p["$ref"] != nil {
		t.Errorf("a patch of a JSON field with a grammar has the generic schema, got %v", p)
	}
	do := jsonApp(t)
	_, body := do("GET", "/openapi.json", "")
	var v struct {
		Components struct{ Schemas, Parameters map[string]any }
	}
	if err := json.Unmarshal([]byte(body), &v); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"z0_flow_definition", "z0_decision_table", "z0_condition", "z0_value", "z0_input_value"} {
		if v.Components.Schemas[name] == nil {
			t.Errorf("/openapi.json has no entry %s", name)
		}
	}
	var all any
	_ = json.Unmarshal([]byte(body), &all)
	var refs []string
	refsOf(all, &refs)
	for _, r := range refs {
		name, ok := strings.CutPrefix(r, "#/components/schemas/")
		if p, isParam := strings.CutPrefix(r, "#/components/parameters/"); isParam {
			if v.Components.Parameters[p] == nil {
				t.Errorf("/openapi.json: the reference %s dangles", r)
			}
			continue
		}
		if !ok || v.Components.Schemas[name] == nil {
			t.Errorf("/openapi.json: the reference %s dangles", r)
		}
	}
	if _, body := do("GET", "/catalogue.json?view=compact", ""); strings.Contains(body, "$defs") || strings.Contains(body, "components") {
		t.Errorf("the compact view carries the grammars: %.200s", body)
	}
}

// TestARowThatCarriesAGrammarStandsAlone: every schema of every row, in Operations and in /catalogue.json, resolves with no document around
// it (no #/components/ reference is left); the rows that take or answer a definition or a table hold the grammar entries under their own
// $defs, and the schema of a definition refuses what the grammar refuses.
func TestARowThatCarriesAGrammarStandsAlone(t *testing.T) {
	t.Parallel()
	ops, err := Operations([]Interface{Sheet{}})
	if err != nil {
		t.Fatal(err)
	}
	do := jsonApp(t)
	_, body := do("GET", "/catalogue.json", "")
	var cat struct{ Operations []Operation }
	if err := json.Unmarshal([]byte(body), &cat); err != nil {
		t.Fatal(err)
	}
	if len(cat.Operations) != len(ops) {
		t.Fatalf("the catalogue has %d rows, Operations %d", len(cat.Operations), len(ops))
	}
	withDefs := map[string]bool{}
	for _, op := range append(ops, cat.Operations...) {
		for _, s := range []json.RawMessage{op.InputSchema, op.OutputSchema} {
			if s == nil {
				continue
			}
			var sch jsonschema.Schema
			if err := json.Unmarshal(s, &sch); err != nil {
				t.Fatal(err)
			}
			if _, err := sch.Resolve(nil); err != nil || strings.Contains(string(s), "#/components/") {
				t.Errorf("%s: the schema does not stand alone: %v", op.ID, err)
			}
			if len(sch.Defs) > 0 {
				withDefs[op.ID] = true
			}
		}
	}
	for _, id := range []string{"create_flow_version", "create_decision_version", "batch"} {
		if !withDefs[id] {
			t.Errorf("%s: no grammar under $defs", id)
		}
	}
	if withDefs["create_sheet"] {
		t.Error("the row of a plain JSON field holds a grammar")
	}
	var create Operation
	for _, op := range ops {
		if op.ID == "create_flow_version" {
			create = op
		}
	}
	if validates(t, create.InputSchema, `{"flow_id":"6b3a55e0-3c4a-4c6e-9e0f-1d2c3b4a5f60","definition":{"steps":[{"stepId":"a","delay":"1h","extra":1}]}}`) ||
		!validates(t, create.InputSchema, `{"flow_id":"6b3a55e0-3c4a-4c6e-9e0f-1d2c3b4a5f60","definition":{"steps":[{"stepId":"a","delay":"1h"}]}}`) {
		t.Error("the row of a flow version does not judge the shape of a definition")
	}
}

// ---- json ----

// A Sheet holds a JSON value, and its hook refuses what a client's value breaks, at the member at fault.
type Sheet struct{ Schema }

func (Sheet) Fields() []Field {
	return []Field{String("name").MaxLen(20), JSON("data").Optional()}
}
func (Sheet) Hook() Hook {
	return func(_ context.Context, _ Request, rec map[string]any) error {
		switch rec["name"] {
		case "two":
			return errors.Join(FieldError{Field: "/data/items/2/qty", Code: "too_small", Detail: "qty must be positive"}, fmt.Errorf("wrapped: %w", FieldError{Field: "/data/items/5/sku", Code: "required", Detail: "sku is needed"}))
		case "lost":
			return FieldError{Field: "/data/nothing/here", Code: "bad", Detail: "points at nothing"}
		case "empty":
			return FieldError{Code: "bad", Detail: "no pointer"}
		case "undeclared":
			return FieldError{Field: "/nothing", Code: "bad", Detail: "no such member"}
		case "absent":
			return FieldError{Field: "/data", Code: "required", Detail: "data is required"}
		case "huge": // a hook that returns a 5 MB detail and 100,000 errors
			code, detail := strings.Repeat("c", 1000), strings.Repeat("é", 2_500_000) // shared by every error: 5 MB once
			errs := make([]error, 100000)
			for i := range errs {
				errs[i] = FieldError{Field: "/data", Code: code, Detail: detail}
			}
			return errors.Join(errs...)
		case "plain":
			return errors.New("plainly refused")
		}
		return nil
	}
}

func jsonApp(t *testing.T) (do func(method, path, body string) (int, string)) {
	t.Helper()
	a, err := pgNew(t, []Interface{Sheet{}}, append(allowAllSeed([]Interface{Sheet{}}), withOpenRules())...)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(a)
	t.Cleanup(func() { ts.Close(); a.Close() })
	return func(method, path, body string) (int, string) {
		req, _ := http.NewRequest(method, ts.URL+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = res.Body.Close() }()
		b, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(b)
	}
}

func TestAJSONFieldKeepsItsValueExactlyAndSorted(t *testing.T) {
	t.Parallel()
	do := jsonApp(t)
	c, b := do("POST", "/sheets", `{"name":"a","data":{"z":[1e2,12.50,-0,1234567890123456789012345678901234567890],"a":{"y":true,"b":null,"x":"é<"}}}`)
	if c != 201 || !strings.Contains(b, `"data":{"a":{"b":null,"x":"é\u003c","y":true},"z":[100,12.50,0,1234567890123456789012345678901234567890]}`) {
		t.Fatalf("create: %d %s", c, b)
	}
	for _, v := range []string{`"s"`, `true`, `12.5`, `[1,[2]]`} {
		if c, b := do("POST", "/sheets", `{"name":"v","data":`+v+`}`); c != 201 || !strings.Contains(b, `"data":`+v) {
			t.Errorf("%s: %d %s", v, c, b)
		}
	}
	if c, b := do("POST", "/sheets", `{"name":"n","data":null}`); c != 201 || strings.Contains(b, `"data"`) {
		t.Errorf("null is absent: %d %s", c, b)
	}
}

func TestAJSONFieldRefusesWhatIsNotOneValue(t *testing.T) {
	t.Parallel()
	do := jsonApp(t)
	c, b := do("POST", "/sheets", `{"name":"d","data":{"a":{"b":1,"b":2}}}`)
	if c != 400 || !strings.Contains(b, `"invalid_body"`) || !strings.Contains(b, "/data/a") {
		t.Errorf("duplicate name: %d %s", c, b)
	}
	c, b = do("POST", "/batch", `{"operations":[{"resource":"sheets","op":"create","body":{"name":"d","data":{"a":{"b":1,"b":2}}}}]}`)
	if c != 400 || !strings.Contains(b, "/data/a") {
		t.Errorf("duplicate name in a batch: %d %s", c, b)
	}
	deep := func(n int) string { return strings.Repeat("[", n) + strings.Repeat("]", n) }
	if c, b := do("POST", "/sheets", `{"name":"d","data":`+deep(64)+`}`); c != 201 {
		t.Errorf("depth 64: %d %s", c, b)
	}
	c, b = do("POST", "/sheets", `{"name":"d","data":`+deep(65)+`}`)
	if c != 400 || !strings.Contains(b, `"too_deep"`) || !strings.Contains(b, `"field":"/data`+strings.Repeat("/0", 64)+`"`) {
		t.Errorf("depth 65: %d %.300s", c, b)
	}
	if c, b := do("POST", "/sheets", `{"name":"d","data":"`+strings.Repeat("a", 1<<20)+`"}`); c != 400 || !strings.Contains(b, `"too_large"`) || !strings.Contains(b, `"field":"/data"`) {
		t.Errorf("1 MiB and more: %d %.200s", c, b)
	}
}

func TestAHookPointsAtTheMemberItRefuses(t *testing.T) {
	t.Parallel()
	do := jsonApp(t)
	body := func(name string) string {
		return `{"name":"` + name + `","data":{"items":[{},{},{"qty":0},{},{},{"sku":""}]}}`
	}
	c, b := do("POST", "/sheets", body("two"))
	for _, want := range []string{`"hook_refused"`, `"field":"/data/items/2/qty"`, `"code":"too_small"`, `"field":"/data/items/5/sku"`, `"detail":"sku is needed"`} {
		if c != 422 || !strings.Contains(b, want) {
			t.Errorf("two errors: %d %s, want %s", c, b, want)
		}
	}
	for _, name := range []string{"lost", "empty", "undeclared"} {
		if c, b := do("POST", "/sheets", body(name)); c != 500 {
			t.Errorf("%s: %d %s, want 500", name, c, b)
		}
	}
	// a member the resource declares is a member, though the body left it out: a 422 that names it, never a 500
	if c, b := do("POST", "/sheets", `{"name":"absent"}`); c != 422 || !strings.Contains(b, `"field":"/data"`) || !strings.Contains(b, `"code":"required"`) {
		t.Errorf("a declared member absent from the body: %d %s, want 422 naming /data", c, b)
	}
	if c, b := do("POST", "/sheets", body("plain")); c != 422 || !strings.Contains(b, "plainly refused") || strings.Contains(b, `"errors"`) {
		t.Errorf("plain error: %d %s", c, b)
	}
	c, b = do("POST", "/batch", `{"operations":[{"resource":"sheets","op":"create","body":`+body("two")+`}]}`)
	if c != 422 || !strings.Contains(b, `"field":"/data/items/2/qty"`) {
		t.Errorf("batch: %d %s", c, b)
	}
}

// Through the MCP run tool a JSON value keeps its digits, and a repeated member name inside it is refused as on REST.
func TestAJSONFieldThroughMCP(t *testing.T) {
	t.Parallel()
	a, err := pgNew(t, []Interface{Sheet{}}, append(allowAllSeed([]Interface{Sheet{}}), withOpenRules())...)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(a)
	t.Cleanup(func() { ts.Close(); a.Close() })
	cs := mcpSession(t, ts.URL+"/mcp")
	href := hrefOf(t, cs, "/sheets")
	run := func(input string) string {
		res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "run", Arguments: json.RawMessage(`{"href":"` + href + `","control":"create","input":` + input + `}`)})
		if err != nil {
			t.Fatal(err)
		}
		return res.Content[0].(*mcp.TextContent).Text
	}
	if text := run(`{"name":"m","data":{"z":[12.50,1234567890123456789012345678901234567890,1e2],"a":1}}`); !strings.Contains(text, `"data":{"a":1,"z":[12.50,1234567890123456789012345678901234567890,100]}`) {
		t.Errorf("digits: %s", text)
	}
	if text := run(`{"name":"m","data":{"a":{"b":1,"b":2}}}`); !strings.Contains(text, "duplicate") || !strings.Contains(text, "/input/data/a") {
		t.Errorf("duplicate name: %s", text)
	}
}

//testhygiene:serial writes jsonBadField, package state other tests share
func TestAJSONFieldInTheSurfaces(t *testing.T) {
	if k := JSON("d").Info().Kind; k != "json" {
		t.Errorf("Info kind %q", k)
	}
	do := jsonApp(t)
	// the field of this table, not any place of the document: the grammar of a stored definition carries the same mark
	var doc struct {
		Components struct {
			Schemas map[string]struct {
				Properties map[string]map[string]any
			}
		}
	}
	c, b := do("GET", "/openapi.json", "")
	if err := json.Unmarshal([]byte(b), &doc); c != 200 || err != nil {
		t.Fatalf("openapi: %d, %v", c, err)
	}
	if f := doc.Components.Schemas["sheet"].Properties["data"]; f["x-z0-kind"] != "json" {
		t.Errorf("openapi: the field data has no x-z0-kind json: %v", f)
	}
	if c, b := do("GET", "/catalogue.json", ""); c != 200 || !strings.Contains(strings.ReplaceAll(b, " ", ""), `"kind":"json"`) {
		t.Errorf("catalogue: %d, no field of kind json in %.300s", c, b)
	}
	if c, b := do("GET", "/sheets?data=1", ""); c != 400 {
		t.Errorf("a list filter on a JSON field: %d %.200s", c, b)
	}
	for _, build := range []func() *FieldBuilder{
		func() *FieldBuilder { return JSON("d").Filter() }, func() *FieldBuilder { return JSON("d").Sort() },
		func() *FieldBuilder { return JSON("d").Unique() }, func() *FieldBuilder { return JSON("d").Default("x") },
		func() *FieldBuilder { return JSON("d").Values("a") },
	} {
		jsonBadField = build()
		if _, err := pgNew(t, []Interface{jsonBad{}}, append(allowAllSeed([]Interface{jsonBad{}}), withOpenRules())...); err == nil {
			t.Errorf("the start must refuse a JSON field with this option")
		}
	}
	for _, ok := range []*FieldBuilder{JSON("d").Optional().Immutable().Comment("c"), JSON("d").Secret().Comment("c")} {
		jsonBadField = ok
		if _, err := pgNew(t, []Interface{jsonBad{}}, append(allowAllSeed([]Interface{jsonBad{}}), withOpenRules())...); err != nil {
			t.Errorf("Optional, Immutable, Secret and Comment are allowed: %v", err)
		}
	}
}

var jsonBadField *FieldBuilder

type jsonBad struct{ Schema }

func (jsonBad) Fields() []Field { return []Field{jsonBadField} }

func TestAHooksFieldErrorsAreCutBeforeTheClientSeesThem(t *testing.T) {
	t.Parallel()
	do := jsonApp(t)
	c, b := do("POST", "/sheets", `{"name":"huge","data":{}}`)
	if c != 422 || len(b) > 20*(64+512+200)+1000 || strings.Count(b, `"field":"/data"`) != 20 || !strings.Contains(b, "…") {
		t.Errorf("%d, %d bytes (want at most 20 items of at most 64+512 bytes)", c, len(b))
	}
	if strings.Contains(b, strings.Repeat("c", 65)) || strings.Contains(b, strings.Repeat("é", 257)) {
		t.Errorf("a code or a detail is not cut")
	}
}

// ---- set_write ----

// The writes over a set (SetWrite): Tx.DeleteWhere and Tx.PatchWhere.

// A Sack is a record of the set writes' tests: title is what the rows and the filters read, rank a field the rows of sackMaskRows hide on a shut
// sack, peer an edge to another sack (check B of a set). Its Hook refuses the delete of a sack titled "hooked", and the delete of a sack titled
// "pair" that is the last live one of its title: a Hook that reads other members, which a set judges on its snapshot.
type Sack struct{ Schema }

func (Sack) Fields() []Field {
	return []Field{String("title").MaxLen(20).Filter(), Int("rank").Optional().Filter(), String("note").MaxLen(20).Optional().Filter(), Text("blob").Optional()}
}
func (Sack) Edges() []Edge { return []Edge{To("peer", Sack{}).Optional()} }
func (Sack) Hook() Hook {
	return func(ctx context.Context, req Request, rec map[string]any) error {
		if req.Op != OpDelete {
			return nil
		}
		switch rec["title"] {
		case "hooked":
			return errors.New("a hooked sack stays")
		case "pair":
			same, err := ReaderFrom(ctx).List("sack", 2, Eq("title", "pair"))
			if err != nil {
				return err
			}
			if len(same) < 2 {
				return errors.New("the last pair stays")
			}
		}
		return nil
	}
}

// A Rib is a cascade child of a sack, and of a second one (other): a rib both of whose sacks are members of one set delete is written once. A
// rib may hang below another (up), a cascade too: a chain of them passes the depth bound.
type Rib struct{ Schema }

func (Rib) Fields() []Field {
	return []Field{String("label").MaxLen(20).Optional(), Text("blob").Optional()}
}
func (Rib) Edges() []Edge {
	return []Edge{To("sack", Sack{}).Cascade().Ref("ribs"), To("other", Sack{}).Optional().Cascade().Ref("other_ribs"),
		To("up", Rib{}).Optional().Cascade().Ref("downs")}
}

const (
	sackLocked = `{"key":"locked","when":{"all":[{"field":"$request.action","in":["delete","patch"]},{"field":"title","eq":"locked"}]},"then":{"effect":"deny"}}`
	ribStuck   = `{"key":"stuck","when":{"all":[{"field":"$request.action","eq":"delete"},{"field":"label","eq":"stuck"}]},"then":{"effect":"deny"}}`
	// the rows of the mask world: a person writes every sack; a person reads an open sack whole and a shut one without its rank; nobody reads a
	// sack of any other title; the handler set_mod deletes the open ones only
	sackWrites    = `{"key":"write","when":{"all":[{"field":"$request.kind","eq":"person"},{"field":"$request.action","in":["create","delete","patch"]}]},"then":{"effect":"allow"}}`
	sackReadsOpen = `{"key":"read-open","when":{"all":[{"field":"$request.action","in":["get","list"]},{"field":"title","eq":"open"}]},"then":{"effect":"allow","fields":["title","rank","note","peer_id"]}}`
	sackReadsShut = `{"key":"read-shut","when":{"all":[{"field":"$request.action","in":["get","list"]},{"field":"title","eq":"shut"}]},"then":{"effect":"allow","fields":["title","note","peer_id"]}}`
	sackModOpen   = `{"key":"mod","when":{"all":[{"field":"$request.handler","eq":"set_mod"},{"field":"$request.action","eq":"delete"},{"field":"title","eq":"open"}]},"then":{"effect":"allow"}}`
)

// setApp is an app of Sack and Rib on a scratch database under the rows given (sack's and rib's), with the handler set_watch, which gives
// every write of both an outbox row, and the handler set_mod, a name the rows may give writes to; inputs are the inputs of sack's table. It answers
// the app's context, the pool and set_mod.
func setApp(t *testing.T, sack, rib []string, inputs ...string) (context.Context, *pgxpool.Pool, Handler) {
	t.Helper()
	tbl := func(res string, rows []string) string {
		in := ""
		if res == "sack" {
			in = `"inputs":[` + strings.Join(inputs, ",") + `],`
		}
		return `{"name":"t-` + res + `","resource":"` + res + `","table":{"hit":"PRIORITY",` + in + `"outputs":[{"name":"effect","values":["deny","allow"]},` +
			`{"name":"fields","type":"list"}],"default":{"effect":"deny"},"rows":[` + strings.Join(rows, ",") + `]}}`
	}
	_, watch := plugHandler(Handler{Name: "set_watch", Resources: []string{"sack", "rib"}, Func: func(context.Context, http.Handler, Event) error { return nil }})
	mod, modOpt := plugHandler(Handler{Name: "set_mod"})
	schemas := []Interface{Sack{}, Rib{}}
	opts := []Option{FixtureTables([]byte(`[` + tbl("sack", sack) + `,` + tbl("rib", rib) + `]`)), watch, modOpt}
	var out, errs syncBuffer
	if code := run(context.Background(), []string{"ddl"}, envOf(), nil, &out, &errs, schemas, opts...); code != 0 {
		t.Fatalf("ddl: %d %s", code, errs.String())
	}
	pool, err := pgxpool.New(context.Background(), fromDDL(t, out.String()))
	if err != nil {
		t.Fatal(err)
	}
	after(t, pool.Close)
	a, err := newEnv(processEnv(opts), schemas, append([]Option{WithPool(pool), quick}, opts...)...)
	if err != nil {
		t.Fatal(err)
	}
	after(t, a.Close)
	return a.carry(t.Context()), pool, mod
}

// sacks makes, as ann in one Do, a sack of each body and answers their ids in that order.
func sacks(t *testing.T, ctx context.Context, bodies ...map[string]any) []string {
	t.Helper()
	ids := make([]string, len(bodies))
	if err := Do(ctx, As(ann), func(tx Tx) error {
		for i, b := range bodies {
			rec, err := tx.Create("sack", b)
			if err != nil {
				return err
			}
			ids[i], _ = rec["id"].(string)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return ids
}

// numberOf is the number SQL q answers on pool.
func numberOf(t *testing.T, pool *pgxpool.Pool, q string, args ...any) (n int) {
	t.Helper()
	if err := pool.QueryRow(t.Context(), q, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// liveSacks is the titles of the live sacks, sorted with their rank.
func liveSacks(t *testing.T, pool *pgxpool.Pool) string {
	t.Helper()
	var s string
	if err := pool.QueryRow(t.Context(), `SELECT coalesce(string_agg(title || ':' || coalesce(rank::text, '-') || ':' || coalesce(note, '-'), ' ' ORDER BY title, rank, note), '') FROM sacks WHERE deleted_at IS NULL`).Scan(&s); err != nil {
		t.Fatal(err)
	}
	return s
}

// SetWrite.members_are_list, members_noninterference: the members are what the writer's list with the filter returns. A filter on a field
// the writer's mask hides reads it as empty (the shut sack of rank 7 is no member of rank >= 5, whatever its rank), a sack the get rule hides is
// never written, and the answer counts the members; a patch over a set takes the same members.
func TestASetWriteTakesTheListOfItsFilter(t *testing.T) {
	t.Parallel()
	ctx, pool, _ := setApp(t, []string{sackWrites, sackReadsOpen, sackReadsShut}, []string{allowRow})
	sacks(t, ctx, map[string]any{"title": "open", "rank": 7}, map[string]any{"title": "open", "rank": 1}, map[string]any{"title": "shut", "rank": 7},
		map[string]any{"title": "hidden", "rank": 7})
	var n int
	if err := Do(ctx, As(ann), func(tx Tx) (err error) { n, err = tx.DeleteWhere("sack", Gte("rank", 5)); return err }); err != nil || n != 1 {
		t.Fatalf("the delete of rank >= 5: %d %v, want the one open sack", n, err)
	}
	if got := liveSacks(t, pool); got != "hidden:7:- open:1:- shut:7:-" {
		t.Errorf("live after the delete: %q", got)
	}
	if err := Do(ctx, As(ann), func(tx Tx) (err error) {
		n, err = tx.PatchWhere("sack", map[string]any{"note": "seen"}, Any(Eq("title", "shut"), Eq("title", "hidden")))
		return err
	}); err != nil || n != 1 {
		t.Fatalf("the patch of the shut and the hidden: %d %v, want the shut one", n, err)
	}
	if got := liveSacks(t, pool); got != "hidden:7:- open:1:- shut:7:seen" {
		t.Errorf("live after the patch: %q", got)
	}
}

// SetWrite.handler_set_exact (byList false: nothing leaks to a handler's code): a handler's set is every matching record as stored, and one its rows
// do not let it delete refuses the whole, nothing written; the set its rows admit goes.
func TestAHandlersSetIsEveryMatchOrNothing(t *testing.T) {
	t.Parallel()
	ctx, pool, mod := setApp(t, []string{sackWrites, sackReadsOpen, sackReadsShut, sackModOpen}, []string{allowRow})
	sacks(t, ctx, map[string]any{"title": "open", "note": "h"}, map[string]any{"title": "shut", "note": "h"})
	refusedN := -1
	err := Do(ctx, AsHandler(mod), func(tx Tx) (err error) { refusedN, err = tx.DeleteWhere("sack", Eq("note", "h")); return err })
	if !errors.Is(err, ErrNotFound) && !errors.Is(err, ErrForbidden) || refusedN != 0 {
		t.Errorf("a handler's set with a match its rows refuse: %d %v, want 0 and refused", refusedN, err)
	}
	if got := liveSacks(t, pool); got != "open:-:h shut:-:h" {
		t.Errorf("live after the refused set: %q", got)
	}
	var n int
	if err := Do(ctx, AsHandler(mod), func(tx Tx) (err error) { n, err = tx.DeleteWhere("sack", Eq("title", "open")); return err }); err != nil || n != 1 {
		t.Errorf("a handler's set its rows admit: %d %v", n, err)
	}
}

// SetWrite.set_is_each: every member is judged as its own delete or patch is, before any write, and one refusal refuses the whole: a
// row (a locked sack), the Hook (a hooked sack), a cascade child whose row refuses (a stuck rib) and the depth bound (a chain of five ribs below
// the third sack, one level past maxDepth; its ribs name a sack outside the set): nothing is written, no outbox row.
func TestASetWriteRefusedForOneMemberWritesNothing(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name  string
		third map[string]any
		ribs  []string // the labels of a chain of ribs below the third sack, the first its child, each next one below the last
	}{
		{"a row", map[string]any{"title": "locked", "note": "batch"}, nil},
		{"the hook", map[string]any{"title": "hooked", "note": "batch"}, nil},
		{"a child's row", map[string]any{"title": "box", "note": "batch"}, []string{"stuck"}},
		{"the bound", map[string]any{"title": "box", "note": "batch"}, []string{"1", "2", "3", "4", "5"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			ctx, pool, _ := setApp(t, []string{allowRow, sackLocked}, []string{allowRow, ribStuck})
			ids := sacks(t, ctx, map[string]any{"title": "box", "note": "batch"}, map[string]any{"title": "box", "note": "batch"}, c.third, map[string]any{"title": "home"})
			if err := Do(ctx, As(ann), func(tx Tx) error {
				up := ""
				for _, label := range c.ribs {
					rib := map[string]any{"sack_id": ids[2], "label": label}
					if up != "" { // below the last rib, and of the home sack, so the third sack reaches it through the chain alone
						rib = map[string]any{"sack_id": ids[3], "up_id": up, "label": label}
					}
					rec, err := tx.Create("rib", rib)
					if err != nil {
						return err
					}
					up, _ = rec["id"].(string)
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			before := liveSacks(t, pool)
			err := Do(ctx, As(ann), func(tx Tx) error { _, err := tx.DeleteWhere("sack", Eq("note", "batch")); return err })
			if ref, deep := errors.AsType[*engine.Referenced](err); err == nil || c.name == "the bound" && (!deep || !ref.Cascade) {
				t.Errorf("the delete of a set with a refused member: %v, want refused (the bound: 409 referenced, nested too deep)", err)
			}
			if c.name == "a row" {
				if err := Do(ctx, As(ann), func(tx Tx) error {
					_, err := tx.PatchWhere("sack", map[string]any{"note": "moved"}, Eq("note", "batch"))
					return err
				}); err == nil {
					t.Error("the patch of a set with a refused member committed")
				}
			}
			if got := liveSacks(t, pool); got != before {
				t.Errorf("live after the refusal: %q, want %q", got, before)
			}
			if n := numberOf(t, pool, `SELECT count(*) FROM z0_outbox WHERE op IN ('delete', 'patch')`); n != 0 {
				t.Errorf("%d outbox rows of a refused set", n)
			}
		})
	}
}

// SetWrite.set_is_each: the members are judged on the statement's snapshot, before any of them is written: a Hook that keeps the last sack of
// its title lets a set of the two go, where the same deletes one by one refuse the second.
func TestASetIsJudgedOnItsSnapshot(t *testing.T) {
	t.Parallel()
	ctx, pool, _ := setApp(t, []string{allowRow}, []string{allowRow})
	ids := sacks(t, ctx, map[string]any{"title": "pair"}, map[string]any{"title": "pair"})
	err := Do(ctx, As(ann), func(tx Tx) error {
		for _, id := range ids {
			if _, err := tx.Delete("sack", id); err != nil {
				return err
			}
		}
		return nil
	})
	if err == nil {
		t.Fatal("the deletes one by one of the last two of a title committed: the control proves nothing")
	}
	var n int
	if err := Do(ctx, As(ann), func(tx Tx) (err error) { n, err = tx.DeleteWhere("sack", Eq("title", "pair")); return err }); err != nil || n != 2 {
		t.Errorf("the set of the two: %d %v", n, err)
	}
	if got := liveSacks(t, pool); got != "" {
		t.Errorf("live after the set: %q", got)
	}
}

// The same with a rule (SetWrite.set_is_each: a count of the rule over the same table, "not the user's last grant" over a set of two): the row keeps the
// last live sack titled "last"; the deletes one by one refuse the second, and the set of the two, each judged on the snapshot where the other is
// live, goes.
func TestARuleOverTheSameTableJudgesASetOnItsSnapshot(t *testing.T) {
	t.Parallel()
	others := `{"name":"others","value":{"count":{"resource":"sack","where":{"all":[{"field":"title","eq":"last"},{"field":"id","ne":{"ref":"$record.id"}}]}}}}`
	keepLast := `{"key":"keep-last","when":{"all":[{"field":"$request.action","eq":"delete"},{"field":"title","eq":"last"},{"field":"$input.others","eq":0}]},"then":{"effect":"deny"}}`
	ctx, pool, _ := setApp(t, []string{allowRow, keepLast}, []string{allowRow}, others)
	ids := sacks(t, ctx, map[string]any{"title": "last"}, map[string]any{"title": "last"})
	err := Do(ctx, As(ann), func(tx Tx) error {
		for _, id := range ids {
			if _, err := tx.Delete("sack", id); err != nil {
				return err
			}
		}
		return nil
	})
	if !errors.Is(err, ErrForbidden) {
		t.Fatalf("the deletes one by one of the last two: %v, want ErrForbidden: the control proves nothing", err)
	}
	var n int
	if err := Do(ctx, As(ann), func(tx Tx) (err error) { n, err = tx.DeleteWhere("sack", Eq("title", "last")); return err }); err != nil || n != 2 {
		t.Errorf("the set of the two: %d %v", n, err)
	}
	if got := liveSacks(t, pool); got != "" {
		t.Errorf("live after the set: %q", got)
	}
}

// SetWrite.handler_set_exact, Reference.cascade_is_chain: a set and a cascade go whole past the 8 MiB at which the store cuts a page: 600 sacks
// of 20 KB, and 600 ribs of 20 KB below one sack, are each more than one page cut short by its bytes; every match is deleted and none stays live.
func TestASetAndACascadeOfLargeRecordsGoWhole(t *testing.T) {
	t.Parallel()
	ctx, pool, _ := setApp(t, []string{allowRow}, []string{allowRow})
	parent := sacks(t, ctx, map[string]any{"title": "parent"})[0]
	for _, q := range []string{
		`INSERT INTO sacks (id, version, created_at, updated_at, title, blob) SELECT gen_random_uuid(), 1, now(), now(), 'big', repeat('x', 20000) FROM generate_series(1, 600)`,
		`INSERT INTO ribs (id, version, created_at, updated_at, sack_id, blob) SELECT gen_random_uuid(), 1, now(), now(), '` + parent + `', repeat('x', 20000) FROM generate_series(1, 600)`,
	} {
		if _, err := pool.Exec(t.Context(), q); err != nil {
			t.Fatal(err)
		}
	}
	var n int
	if err := Do(ctx, As(ann), func(tx Tx) (err error) { n, err = tx.DeleteWhere("sack", Eq("title", "big")); return err }); err != nil || n != 600 {
		t.Errorf("the set of 600 large sacks: %d %v, want 600", n, err)
	}
	if err := Do(ctx, As(ann), func(tx Tx) error { _, err := tx.Delete("sack", parent); return err }); err != nil {
		t.Errorf("the delete of a sack with 600 large ribs: %v", err)
	}
	if live := numberOf(t, pool, `SELECT (SELECT count(*) FROM sacks WHERE deleted_at IS NULL) + (SELECT count(*) FROM ribs WHERE deleted_at IS NULL)`); live != 0 {
		t.Errorf("%d sacks and ribs live", live)
	}
}

// SetWrite.set_is_each, two_cycle_set_passes, check B once for the set: two members that name each other go together, where either
// alone is 409 referenced; a member a live record outside the set names refuses the whole set with 409 referenced, nothing deleted.
func TestCheckBIsJudgedOnceForTheSet(t *testing.T) {
	t.Parallel()
	ctx, pool, _ := setApp(t, []string{allowRow}, []string{allowRow})
	ring := sacks(t, ctx, map[string]any{"title": "ring"}, map[string]any{"title": "ring"})
	held := sacks(t, ctx, map[string]any{"title": "held"}, map[string]any{"title": "held"})
	if err := Do(ctx, As(ann), func(tx Tx) error {
		if _, err := tx.Patch("sack", ring[0], map[string]any{"peer_id": ring[1]}); err != nil {
			return err
		}
		if _, err := tx.Patch("sack", ring[1], map[string]any{"peer_id": ring[0]}); err != nil {
			return err
		}
		_, err := tx.Create("sack", map[string]any{"title": "keeper", "peer_id": held[1]})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := Do(ctx, As(ann), func(tx Tx) error { _, err := tx.Delete("sack", ring[0]); return err }); err == nil {
		t.Fatal("the delete of one of the ring alone committed: the control proves nothing")
	}
	var n int
	if err := Do(ctx, As(ann), func(tx Tx) (err error) { n, err = tx.DeleteWhere("sack", Eq("title", "ring")); return err }); err != nil || n != 2 {
		t.Errorf("the set of two that name each other: %d %v", n, err)
	}
	err := Do(ctx, As(ann), func(tx Tx) error { _, err := tx.DeleteWhere("sack", Eq("title", "held")); return err })
	if _, ok := errors.AsType[*engine.Referenced](err); !ok {
		t.Errorf("a set a live record outside names: %v, want 409 referenced", err)
	}
	if got := liveSacks(t, pool); got != "held:-:- held:-:- keeper:-:-" {
		t.Errorf("live after the sets: %q", got)
	}
}

// SetWrite.dup_child_one_event, and the answer: a rib both of whose sacks are members is deleted once with one event, a rib of one
// member once too, and the answer counts the two sacks, never their children.
func TestARecordTwoMembersReachIsWrittenOnce(t *testing.T) {
	t.Parallel()
	ctx, pool, _ := setApp(t, []string{allowRow}, []string{allowRow})
	ids := sacks(t, ctx, map[string]any{"title": "two"}, map[string]any{"title": "two"})
	if err := Do(ctx, As(ann), func(tx Tx) error {
		if _, err := tx.Create("rib", map[string]any{"sack_id": ids[0], "other_id": ids[1], "label": "shared"}); err != nil {
			return err
		}
		_, err := tx.Create("rib", map[string]any{"sack_id": ids[0], "label": "own"})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := Do(ctx, As(ann), func(tx Tx) (err error) { n, err = tx.DeleteWhere("sack", Eq("title", "two")); return err }); err != nil || n != 2 {
		t.Fatalf("the set: %d %v, want the 2 sacks", n, err)
	}
	if live := numberOf(t, pool, `SELECT count(*) FROM ribs WHERE deleted_at IS NULL`); live != 0 {
		t.Errorf("%d ribs live", live)
	}
	if e := numberOf(t, pool, `SELECT count(*) FROM z0_outbox WHERE resource = 'rib' AND op = 'delete'`); e != 2 {
		t.Errorf("%d delete events of the ribs, want 2 (the shared one once)", e)
	}
	if e := numberOf(t, pool, `SELECT count(*) FROM z0_outbox WHERE resource = 'sack' AND op = 'delete'`); e != 2 {
		t.Errorf("%d delete events of the sacks, want 2", e)
	}
}

// No cap of writes, one SERIALIZABLE transaction: 5,000 members, five times the thousand writes of a Do, are deleted by one
// call in one transaction: one event each, all of one request.
func TestASetOf5000IsOneWrite(t *testing.T) {
	t.Parallel()
	ctx, pool, _ := setApp(t, []string{allowRow}, []string{allowRow})
	if _, err := pool.Exec(t.Context(), `INSERT INTO sacks (id, version, created_at, updated_at, title) SELECT gen_random_uuid(), 1, now(), now(), 'bulk' FROM generate_series(1, 5000)`); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := Do(ctx, As(ann), func(tx Tx) (err error) { n, err = tx.DeleteWhere("sack", Eq("title", "bulk")); return err }); err != nil || n != 5000 {
		t.Fatalf("the set of 5,000: %d %v", n, err)
	}
	if live := numberOf(t, pool, `SELECT count(*) FROM sacks WHERE deleted_at IS NULL`); live != 0 {
		t.Errorf("%d sacks live", live)
	}
	if e, r := numberOf(t, pool, `SELECT count(*) FROM z0_outbox WHERE resource = 'sack' AND op = 'delete'`), numberOf(t, pool, `SELECT count(DISTINCT request_id) FROM z0_outbox WHERE resource = 'sack' AND op = 'delete'`); e != 5000 || r != 1 {
		t.Errorf("%d delete events in %d requests, want 5000 in one", e, r)
	}
}

// ---- unique_where ----

// Held is unique per seat while it is not released, and one active and one next per kind, checked at the commit.
type Held struct{ Schema }

func (Held) Fields() []Field {
	return []Field{
		String("seat").MaxLen(20), String("kind").MaxLen(20), Time("released_at").Optional(),
		Enum("state").Values("next", "active", "retired").Default("next"),
	}
}
func (Held) Indexes() []Index {
	return []Index{
		Unique("seat").WhereNull("released_at"),
		Unique("kind", "state").WhereIn("state", "active", "next").Deferred(),
	}
}

func TestUniqueWhereAndDeferredAreDeclared(t *testing.T) {
	t.Parallel()
	rs, err := resources([]Interface{Held{}})
	if err != nil {
		t.Fatal(err)
	}
	ddl, err := migrate.DDL(rs)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`CREATE UNIQUE INDEX "helds_seat_key" ON "helds" ("seat") WHERE ((released_at IS NULL) AND (deleted_at IS NULL))`,
		`CONSTRAINT "helds_kind_state_key" EXCLUDE ("kind" WITH =, "state" WITH =) WHERE ((state = ANY (ARRAY['active'::text, 'next'::text])) AND (deleted_at IS NULL)) DEFERRABLE INITIALLY DEFERRED`,
	} {
		if !strings.Contains(ddl, want) {
			t.Errorf("no %s in\n%s", want, ddl)
		}
	}
}

type BadIndexes struct{ Schema }

func (BadIndexes) Fields() []Field {
	return []Field{String("a").MaxLen(20), Time("gone_at").Optional(), Enum("s").Values("x", "y").Default("x")}
}
func (BadIndexes) Indexes() []Index {
	return []Index{
		Fields("a").WhereNull("gone_at"),
		Fields("a", "s").Deferred(),
		Unique("a").WhereNull("gone_at").WhereIn("s", "x"),
		Unique("a", "s").WhereIn("s"),
		Unique("a", "gone_at").WhereNull("a"),
		Unique("a", "s").WhereIn("s", "z"),
	}
}

func TestTheFaultsOfAnIndexWithALimit(t *testing.T) {
	t.Parallel()
	_, err := resources([]Interface{BadIndexes{}})
	if err == nil {
		t.Fatal("no fault")
	}
	for _, want := range []string{
		`Fields(a) is a plain index: WhereNull, WhereIn and Deferred are for Unique`,
		`Fields(a, s) is a plain index`,
		`Unique(a): at most one of WhereNull and WhereIn`,
		`Unique(a, s): WhereIn needs at least one value`,
		`WhereNull("a"): the field is required`,
		`"z" is not one of its Enum`,
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("no %q in\n%v", want, err)
		}
	}
}

// ---- filter_ne_null ----

// Tote has an Optional filtered field, tag, and a required one, rank, which also sorts: the fields of _ne and _null.
type Tote struct{ Schema }

func (Tote) Fields() []Field {
	return []Field{String("title").MaxLen(20).Filter(), String("tag").MaxLen(20).Optional().Filter(), Int("rank").Filter().Sort()}
}

const (
	crateAll     = `{"key":"all","when":{"all":[{"field":"$request.action","in":["get","list"]}]},"then":{"effect":"allow"}}`
	crateReaders = `{"key":"readers","when":{"all":[{"field":"$request.action","in":["get","list"]}]},"then":{"effect":"allow","fields":["title"]}}`
	crateOpen    = `{"key":"open","when":{"all":[{"field":"$request.action","in":["get","list"]},{"field":"title","eq":"open"}]},"then":{"effect":"allow","fields":["title","tag","rank"]}}`
)

// crates serves Tote under rows and creates one tote of each (title, tag, rank) as a person, a nil tag left out: ids in that order.
func crates(t *testing.T, mk appMaker, rows []string, recs ...[3]any) (base string, ids []string) {
	t.Helper()
	seed := []byte(`[{"name":"totes","resource":"tote","table":{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]},` +
		`{"name":"fields","type":"list"}],"default":{"effect":"deny"},"rows":[` + strings.Join(rows, ",") + `]}}]`)
	_, ts := mk(t, []Interface{Tote{}}, WithAuth(authRes, kindVerifier, "https://idp.example.com"), FixtureTables(seed), WithAnonymous())
	for _, r := range recs {
		tag := ""
		if r[1] != nil {
			tag = fmt.Sprintf(`,"tag":%q`, r[1])
		}
		code, _, body := hdo(t, "POST", ts.URL+"/totes", fmt.Sprintf(`{"title":%q,"rank":%d%s}`, r[0], r[2], tag), bearerOf("person")...)
		var rec struct{ ID string }
		if err := json.Unmarshal([]byte(body), &rec); code != 201 || err != nil {
			t.Fatalf("create: %d %s", code, body)
		}
		ids = append(ids, rec.ID)
	}
	return ts.URL + "/totes", ids
}

// sortedIDs is the ids of every page of the list of base under query, followed by pages of limit records.
func sortedIDs(t *testing.T, base, query string, limit int) []string {
	t.Helper()
	var out []string
	q := query + "&limit=" + fmt.Sprint(limit)
	for range 10 {
		p := listPouches(t, base, q)
		out = append(out, idsOf(p)...)
		if p.Next == "" {
			break
		}
		q = query + "&limit=" + fmt.Sprint(limit) + "&cursor=" + url.QueryEscape(p.Next)
	}
	slices.Sort(out)
	return out
}

func sortedOf(ids ...string) []string {
	out := slices.Clone(ids)
	slices.Sort(out)
	return out
}

// _ne is "not equal to the value", a record whose field is empty included (IS DISTINCT FROM), and pages over it by its cursor; _null
// says empty or not, and exists only on an Optional field; a value that is no bool is refused as a bad filter is.
func TestListFilterNeAndNull(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		base, ids := crates(t, mk, []string{personCreates, crateAll}, [3]any{"a", nil, 1}, [3]any{"b", "x", 2}, [3]any{"c", "y", 3})
		for q, want := range map[string][]string{
			"tag_ne=x":                {ids[0], ids[2]},
			"tag_ne=x&tag_null=false": {ids[2]},
			"tag_ne=z":                ids,
			"tag_null=true":           {ids[0]},
			"tag_null=false":          {ids[1], ids[2]},
			"rank_ne=2":               {ids[0], ids[2]},
			"title_ne=a&rank_ne=3":    {ids[1]},
		} {
			for _, limit := range []int{1, 50} {
				if got := sortedIDs(t, base, q, limit); !slices.Equal(got, sortedOf(want...)) {
					t.Errorf("?%s, pages of %d: %v, want %v", q, limit, got, sortedOf(want...))
				}
			}
		}
		for _, q := range []string{"rank_null=true", "title_null=false", "tag_null=yes", "tag_null=", "id_null=true", "created_at_ne=2026-01-01T00:00:00Z"} {
			code, _, body := hdo(t, "GET", base+"?"+q, "", bearerOf("person")...)
			if code != 400 || !strings.Contains(body, `"invalid_query"`) {
				t.Errorf("?%s: %d %s, want 400 invalid_query", q, code, body)
			}
		}
	})
}

// No oracle: _ne and _null on a field the caller's mask hides read it as empty, so two hidden records that differ only in its value are
// both listed or both left out, whatever the filter; an open record, which shows it, is filtered by its value.
func TestMaskNeAndNullGiveNoOracle(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		base, ids := crates(t, mk, []string{personCreates, crateReaders, crateOpen},
			[3]any{"closed", "x", 1}, [3]any{"closed", nil, 2}, [3]any{"open", "x", 1}, [3]any{"open", nil, 2})
		twins, openX, openNil := []string{ids[0], ids[1]}, ids[2], ids[3]
		for q, want := range map[string][]string{
			"tag_ne=x":                append(slices.Clone(twins), openNil),
			"tag_ne=z":                ids,
			"tag_ne=x&tag_null=false": nil,
			"tag_null=true":           append(slices.Clone(twins), openNil),
			"tag_null=false":          {openX},
			"rank_ne=1":               append(slices.Clone(twins), openNil),
			"rank_ne=2":               append(slices.Clone(twins), openX),
		} {
			if got := sortedIDs(t, base, q, 1); !slices.Equal(got, sortedOf(want...)) {
				t.Errorf("?%s: %v, want %v", q, got, sortedOf(want...))
			}
		}
	})
}

// personPatches lets a person patch a tote.
const personPatches = `{"key":"person-patches","when":{"all":[{"field":"$request.kind","eq":"person"},{"field":"$request.action","eq":"patch"}]},"then":{"effect":"allow"}}`

// A filter that keeps the records hiding rank (rank_ne) with a sort by rank places them as NULL, by id alone, whatever
// their ranks; pages of one give the order of one page, and no cursor carries a hidden rank. The ranks are set once the ids are known
// (5, 1, 5, 1 in the order of the ids), so a sort that read them would part the 1s from the 5s in either direction, and
// the order by id alone never matches it.
func TestMaskNeSortedByTheHiddenField(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		base, ids := crates(t, mk, []string{personCreates, personPatches, crateReaders, crateOpen},
			[3]any{"closed", nil, 1}, [3]any{"closed", nil, 1}, [3]any{"closed", nil, 1}, [3]any{"closed", nil, 1},
			[3]any{"open", nil, 2}, [3]any{"open", nil, 3})
		up := sortedOf(ids[:4]...)
		for i, id := range up {
			_, h, _ := hdo(t, "GET", base+"/"+id, "", bearerOf("person")...)
			code, _, body := hdo(t, "PATCH", base+"/"+id, fmt.Sprintf(`{"rank":%d}`, 5-4*(i%2)),
				append(bearerOf("person"), "If-Match", h.Get("ETag"), "Content-Type", "application/merge-patch+json")...)
			if code != 200 {
				t.Fatalf("patch the rank of %s: %d %s", id, code, body)
			}
		}
		down := slices.Clone(up)
		slices.Reverse(down)
		for sort, want := range map[string][]string{
			"rank":  append([]string{ids[4], ids[5]}, up...),
			"-rank": append(down, ids[5], ids[4]),
		} {
			q := "rank_ne=4&sort=" + sort
			if got := idsOf(listPouches(t, base, q)); !slices.Equal(got, want) {
				t.Errorf("?%s: %v, want %v", q, got, want)
			}
			var paged []string
			page := q + "&limit=1"
			for range 10 {
				p := listPouches(t, base, page)
				paged = append(paged, idsOf(p)...)
				if p.Next == "" {
					break
				}
				raw, err := base64.RawURLEncoding.DecodeString(p.Next)
				var c struct{ V any }
				if err != nil || json.Unmarshal(raw, &c) != nil {
					t.Fatalf("cursor %q: %v", p.Next, err)
				}
				if c.V != nil && c.V != 2.0 && c.V != 3.0 {
					t.Errorf("?%s: a cursor carries %v, a hidden rank", q, c.V)
				}
				page = q + "&limit=1&cursor=" + url.QueryEscape(p.Next)
			}
			if !slices.Equal(paged, want) {
				t.Errorf("?%s by pages of one: %v, want %v", q, paged, want)
			}
		}
	})
}

// crateTagOpen shows every field where tag is "open": on an empty tag its condition is NULL, not FALSE.
const crateTagOpen = `{"key":"tag-open","when":{"all":[{"field":"$request.action","in":["get","list"]},{"field":"tag","eq":"open"}]},"then":{"effect":"allow","fields":["title","tag","rank"]}}`

// A shown condition that is NULL (tag eq open on an empty tag) hides as FALSE does: the record with no tag and the one
// tagged shut are twins in every filter and in the body, though their rank is the shown record's.
func TestMaskNeAndNullOnANullShownCondition(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		base, ids := crates(t, mk, []string{personCreates, crateReaders, crateTagOpen},
			[3]any{"a", nil, 2}, [3]any{"b", "open", 2}, [3]any{"c", "shut", 2})
		hidden := []string{ids[0], ids[2]}
		for q, want := range map[string][]string{
			"rank=2":         {ids[1]},
			"rank_ne=2":      hidden,
			"tag_ne=open":    hidden,
			"tag_null=true":  hidden,
			"tag_null=false": {ids[1]},
		} {
			if got := sortedIDs(t, base, q, 1); !slices.Equal(got, sortedOf(want...)) {
				t.Errorf("?%s: %v, want %v", q, got, sortedOf(want...))
			}
		}
		for _, id := range hidden {
			code, _, body := hdo(t, "GET", base+"/"+id, "", bearerOf("person")...)
			if code != 200 || strings.Contains(body, `"rank"`) || strings.Contains(body, `"tag"`) {
				t.Errorf("get %s: %d %s, want the record without rank and tag", id, code, body)
			}
		}
	})
}

// A deployment that already has a wide expression needs a new migration. Check must
// refuse the old directory until both the column and the constraint are regenerated.
func TestWideExpressionUpgrade(t *testing.T) {
	t.Parallel()
	devURL := pgtest.Scratch(t, "")
	cfg := migrate.Config{Dir: t.TempDir(), DevURL: devURL}
	ctx := t.Context()
	old := `(("x"::numeric::numeric * "y"::numeric::numeric)::numeric * '0'::numeric::numeric)`
	r := model.Resource{Name: "price", Plural: "prices", Fields: []model.Field{
		{Name: "x", Type: model.Decimal, Precision: 503, CheckExpr: "-", CheckSQL: old + " = '0'::numeric"},
		{Name: "y", Type: model.Decimal, Precision: 503},
		{Name: "total", Type: model.Decimal, Precision: 10, Optional: true, Generated: true, GeneratedAs: "-", GeneratedSQL: old},
	}}
	if _, err := migrate.Diff(ctx, cfg, []model.Resource{r}, "initial"); err != nil {
		t.Fatal(err)
	}
	if err := migrate.Check(ctx, cfg, []model.Resource{r}); err != nil {
		t.Fatal(err)
	}
	x, y := &model.Expr{Op: model.ExprOuter, Field: "x", Type: model.Decimal}, &model.Expr{Op: model.ExprOuter, Field: "y", Type: model.Decimal}
	zero := &model.Expr{Op: model.ExprLit, Type: model.Decimal, Value: "0"}
	mul := func(a, b *model.Expr) *model.Expr {
		return &model.Expr{Op: model.ExprMul, Type: model.Decimal, Args: []*model.Expr{a, b}}
	}
	reduced := mul(mul(x, y), zero)
	column, err := postgres.ColumnSQL(r, reduced)
	if err != nil {
		t.Fatal(err)
	}
	check, err := postgres.CheckSQL(r, []model.Where{{Cmp: model.Eq, Type: model.Decimal, Left: reduced, Value: zero}})
	if err != nil {
		t.Fatal(err)
	}
	r.Fields[0].CheckSQL, r.Fields[2].GeneratedSQL = check, column
	if err := migrate.Check(ctx, cfg, []model.Resource{r}); err == nil {
		t.Fatal("old expression went unreported")
	}
	f, err := migrate.Diff(ctx, cfg, []model.Resource{r}, "intermediate")
	if err != nil {
		t.Fatal(err)
	}
	ddl, err := os.ReadFile(filepath.Join(cfg.Dir, f))
	if err != nil {
		t.Fatal(err)
	}
	if text := string(ddl); !strings.Contains(text, "SET EXPRESSION") || !strings.Contains(text, "DROP CONSTRAINT") || !strings.Contains(text, "ADD CONSTRAINT") {
		t.Fatal(text)
	}
	if err := migrate.Check(ctx, cfg, []model.Resource{r}); err != nil {
		t.Fatal(err)
	}
}

// Even when a name is shared, a column can see only its own record.
func TestAColumnHasNoTableInput(t *testing.T) {
	t.Parallel()
	for _, scope := range []string{"record", "input"} {
		col := Int("next").GeneratedAs(`{"+":[{"ref":"$` + scope + `.qty"},1]}`)
		_, err := resources([]Interface{genBad{fs: []Field{Int("qty"), col}}})
		if (scope == "record") != (err == nil) {
			t.Fatalf("%s: %v", scope, err)
		}
	}
}
