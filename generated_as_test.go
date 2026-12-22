// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"encoding/json"
	"maps"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
)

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

// A Signin is a user whose domain PostgreSQL computes from the email, as identity's email_domain: the field of the B9 bypass.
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

// 19.13e D5: in over an Email in a list row is run by PostgreSQL: the mixed-case literal is read as its normal form at save, so the list returns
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

// T4, the B9 attack end to end: a deny row on the Generated domain of a patch is refused at start (the seed is the app's own table), and
// through an input of $new too; read from $old it is saved, and a user whose stored domain is evil.example is refused on a patch, while a
// patch of another user to an evil address passes (the stored domain judged is the old one) and the next one is refused.
func TestTheEmailDomainDenyIsNotBypassed(t *testing.T) {
	t.Parallel()
	seed := func(inputs, when string) Option {
		in := ""
		if inputs != "" {
			in = `"inputs":` + inputs + `,`
		}
		return WithSeed([]byte(`[{"name":"signins","resource":"signin","table":{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]}],` +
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
func (privChecked) Private() bool { return true }

// A Check on a field of a Private resource with neither has no clash.
type privFree struct{ Schema }

func (privFree) Fields() []Field { return []Field{String("code").Check(`{"field":"code","ne":"x"}`)} }
func (privFree) Private() bool   { return true }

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

// A resource with no table holds no generated column and no CHECK (review L2): GeneratedAs and Check are refused on an Unstored resource and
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
