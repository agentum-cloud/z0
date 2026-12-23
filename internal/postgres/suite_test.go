// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The suite of this package holds the tests every Store must pass. Run tests the
// storage a Store provides, through Tx; RunAPI tests the API on top of it, over
// HTTP, so the rules written once in z0 (versions, If-Match, soft delete, unique
// fields) are tried on every Store too.
package postgres_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/rest"
)

var order = model.Resource{
	Name:   "order",
	Plural: "orders",
	Fields: []model.Field{
		{Name: "number", Type: model.String},
		{Name: "total", Type: model.Int, Optional: true},
		{Name: "paid", Type: model.Bool, Optional: true},
		{Name: "placed_at", Type: model.Time, Optional: true},
		{Name: "contact", Type: model.Email, Optional: true},
		{Name: "phone", Type: model.Phone, Optional: true},
		{Name: "website", Type: model.URL, Optional: true},
		{Name: "domain", Type: model.Domain, Optional: true},
	},
}

// product has fields to filter, sort and keep unique; its sort fields are Required.
var product = model.Resource{
	Name:   "product",
	Plural: "products",
	Fields: []model.Field{
		{Name: "name", Type: model.String, MaxLength: 100, Filter: true},
		{Name: "price", Type: model.Int, Filter: true, Sort: true},
		{Name: "listed_at", Type: model.Time, Filter: true, Sort: true},
		{Name: "active", Type: model.Bool, Optional: true, Filter: true},
		{Name: "contact", Type: model.Email, Optional: true, Filter: true},
		{Name: "sku", Type: model.String, MaxLength: 100, Optional: true, Unique: true},
	},
}

// ledger holds one field of each of the later types: the Store keeps them in a column of their own and compares them exactly.
var ledger = model.Resource{
	Name:   "ledger",
	Plural: "ledgers",
	Fields: []model.Field{
		{Name: "memo", Type: model.Text, Optional: true, Filter: true},
		{Name: "day", Type: model.Date, Filter: true, Sort: true},
		{Name: "amount", Type: model.Decimal, Precision: 10, Scale: 2, Filter: true, Sort: true},
		{Name: "addr", Type: model.IP, Optional: true, Filter: true},
		{Name: "net", Type: model.CIDR, Optional: true, Filter: true},
	},
}

// customer, parcel and node are the edges: a parcel names its customer, a node may name another node (or itself).
var (
	customer = model.Resource{Name: "customer", Plural: "customers", Fields: []model.Field{{Name: "name", Type: model.String}}}
	parcel   = model.Resource{Name: "parcel", Plural: "parcels", Fields: []model.Field{{Name: "customer_id", Type: model.Ref, Target: "customer", Filter: true}}}
	node     = model.Resource{Name: "node", Plural: "nodes", Fields: []model.Field{{Name: "parent_id", Type: model.Ref, Target: "node", Optional: true, Filter: true}}}
)

// link holds a customer and a parcel and is unique over the pair; a link with no parcel holds no pair.
var link = model.Resource{Name: "link", Plural: "links", Uniques: []model.Unique{{Names: []string{"customer_id", "parcel_id"}}, {Names: []string{"parcel_id", "customer_id"}}}, Fields: []model.Field{
	{Name: "customer_id", Type: model.Ref, Target: "customer", Filter: true},
	{Name: "parcel_id", Type: model.Ref, Target: "parcel", Optional: true, Filter: true},
	{Name: "kind", Type: model.String, MaxLength: 20, Optional: true},
}}

// Resources are the resources the tests use, linked; the Store under test must have their tables.
func Resources() []model.Resource {
	return model.Link([]model.Resource{order, product, ledger, specimen, edge, customer, parcel, node, link, tenancy, desk, shift})
}

var (
	ctx  = context.Background()
	base = time.Date(2026, 11, 27, 8, 0, 0, 0, time.UTC)
	// a well-formed id no record has
	unknown = "00000000-0000-4000-8000-000000000000"
)

// at is a Stamp i milliseconds after base, so created_at orders records the way they were made.
func at(i int, by string) model.Stamp {
	return model.Stamp{At: base.Add(time.Duration(i) * time.Millisecond), By: by}
}

func full(number string) model.Record {
	return model.Record{
		"number": number, "total": json.Number("-7"), "paid": false,
		"placed_at": "2026-11-27T08:00:00Z", "contact": "a@example.com", "phone": "+84901234567",
		"website": "https://example.com", "domain": "example.com",
	}
}

func same(a, b any) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return string(x) == string(y)
}

func flt(field string, ty model.Type, op model.Cmp, v any) model.Where {
	return model.Where{Field: field, Type: ty, Cmp: op, Value: v}
}

func newest() model.Query {
	return model.Query{SortField: "created_at", SortType: model.Time, Limit: 100}
}

func copyRec(r model.Record) model.Record {
	c := make(model.Record, len(r))
	maps.Copy(c, r)
	return c
}

// insert makes rec a new record of resource, stamped as the i-th change, and returns it.
func insert(t *testing.T, s model.Store, resource string, i int, rec model.Record) model.Record {
	t.Helper()
	rec = model.NewRecord(rec, at(i, ""))
	if err := s.Do(ctx, func(tx model.Tx) error { return tx.Insert(resource, rec) }); err != nil {
		t.Fatalf("Insert into %s: %v", resource, err)
	}
	return rec
}

func get(t *testing.T, s model.Store, resource, id string) (rec model.Record, ok bool) {
	t.Helper()
	err := s.View(ctx, func(tx model.Tx) (err error) { rec, ok, err = tx.Get(resource, id); return })
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	return
}

func list(t *testing.T, s model.Store, resource string, q model.Query) []model.Record {
	t.Helper()
	var recs []model.Record
	err := s.View(ctx, func(tx model.Tx) (err error) { recs, err = tx.List(resource, q); return })
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	return recs
}

func update(s model.Store, resource string, rec model.Record) error {
	return s.Do(ctx, func(tx model.Tx) error { return tx.Update(resource, rec) })
}

// deleted returns rec as the API stores a deleted record: with deleted_at set.
func deleted(rec model.Record) model.Record {
	d := copyRec(rec)
	d["deleted_at"] = "2026-11-28T00:00:00Z"
	return d
}

// revived returns rec with deleted_at gone.
func revived(rec model.Record) model.Record {
	d := copyRec(rec)
	delete(d, "deleted_at")
	return d
}

func conflicts(err error, field string) bool {
	var ce *model.ConflictError
	return errors.As(err, &ce) && ce.Field == field && errors.Is(err, model.ErrConflict)
}

// conflictsOn says err is the conflict of the tuple cols.
func conflictsOn(err error, cols ...string) bool {
	var ce *model.ConflictError
	return errors.As(err, &ce) && errors.Is(err, model.ErrConflict) && ce.Field == cols[0] && slices.Equal(ce.Fields, cols)
}

// Run runs the storage tests against the Store that mk returns.
func Run(t *testing.T, mk func(t *testing.T, rs []model.Resource) model.Store) {
	for name, fn := range map[string]func(*testing.T, model.Store){
		"RoundTrip":           roundTrip,
		"Missing":             missing,
		"DeletedRows":         deletedRows,
		"ListAndCursor":       listAndCursor,
		"Queries":             queries,
		"Types":               types,
		"EveryType":           everyType,
		"ScopeMatches":        scopeMatchesStore,
		"ScopeTree":           scopeTreeMatchesStore,
		"ScopeUnless":         scopeUnlessKeepsWhatTheDenyDoesNotDeny,
		"ScopeNot":            scopeNotIsKleene,
		"BoundCondition":      boundConditionMatchesStore,
		"BoundConditionEdges": boundConditionEdges,
		"TwoValuedDenyBreaks": twoValuedDenyBreaks,
		"ExprMatchesStore":    exprMatchesStore,
		"SkipNullBreaks":      skipNullBreaks,
		"IsNullBreaks":        isNullBreaks,
		"DivZeroBreaks":       divZeroBreaks,
		"CountEmpty":          countEmpty,
		"WhereUnknownBreaks":  whereUnknownBreaks,
		"NestedAggBreaks":     nestedAggBreaks,
		"NullFieldRefuses":    nullFieldRefuses,
		"RowDivBreaks":        rowDivBreaks,
		"NotinFalseInert":     notinFalseInert,
		"GuardNarrowed":       guardNarrowed,
		"WhereOrderAfterList": whereOrderAfterAValuesList,
		"UnknownOp":           unknownOp,
		"Unique":              unique,
		"UniqueTuple":         uniqueTuple,
		"UniqueWhereNull":     uniqueWhereNullHoldsNoValueOutsideIt,
		"UniqueWhereIn":       uniqueWhereInHoldsNoValueOutsideIt,
		"DeferredUnique":      deferredUniqueIsCheckedAtCommit,
		"Transactions":        transactions,
		"ReadOnlyView":        readOnlyView,
		"LostUpdates":         lostUpdates,
		"Keys":                keys,
		"BigPage":             bigPage,
	} {
		t.Run(name, func(t *testing.T) { fn(t, mk(t, Resources())) })
	}
	runValuesPath(t, mk)
}

func roundTrip(t *testing.T, s model.Store) {
	want := full("A-1")
	rec := insert(t, s, "order", 0, full("A-1"))
	got, ok := get(t, s, "order", rec["id"].(string))
	if !ok {
		t.Fatal("the record is not there")
	}
	for k, v := range want {
		if !same(got[k], v) {
			t.Errorf("%s: got %v, want %v", k, got[k], v)
		}
	}
	if !same(got["id"], rec["id"]) || !same(got["version"], json.Number("1")) || got["created_at"] != rec["created_at"] {
		t.Errorf("system fields came back as %v, stored as %v", got, rec)
	}
	// optional fields left out come back absent, not as zero values
	rec = insert(t, s, "order", 1, model.Record{"number": "A-2"})
	got, _ = get(t, s, "order", rec["id"].(string))
	for _, k := range []string{"total", "paid", "price", "placed_at", "created_by", "deleted_at"} {
		if _, has := got[k]; has {
			t.Errorf("%s should be absent, got %v", k, got[k])
		}
	}
}

func missing(t *testing.T, s model.Store) {
	rec := insert(t, s, "order", 0, full("A"))
	for _, bad := range []string{unknown, "nope", ""} {
		if _, ok := get(t, s, "order", bad); ok {
			t.Errorf("Get %q found a record", bad)
		}
	}
	ghost := model.NewRecord(full("ghost"), at(1, ""))
	if err := update(s, "order", ghost); !errors.Is(err, model.ErrNotFound) {
		t.Errorf("Update of a record that is not there: %v, want ErrNotFound", err)
	}
	if err := s.Do(ctx, func(tx model.Tx) error { return tx.Insert("order", rec) }); err == nil {
		t.Error("Insert of an id that exists was accepted")
	}
}

// deletedRows: a record with deleted_at is still there for Get, and left out of a
// list unless asked for.
func deletedRows(t *testing.T, s model.Store) {
	a := insert(t, s, "order", 0, model.Record{"number": "a"})
	b := insert(t, s, "order", 1, model.Record{"number": "b"})
	if err := update(s, "order", deleted(a)); err != nil {
		t.Fatal(err)
	}
	if got, ok := get(t, s, "order", a["id"].(string)); !ok || got["deleted_at"] == nil {
		t.Errorf("Get of a deleted record: %v %v", got, ok)
	}
	if got := list(t, s, "order", newest()); len(got) != 1 || got[0]["id"] != b["id"] {
		t.Errorf("a list shows %d records, want only b", len(got))
	}
	q := newest()
	q.IncludeDeleted = true
	if got := list(t, s, "order", q); len(got) != 2 {
		t.Errorf("a list with deleted shows %d records, want 2", len(got))
	}
	if err := update(s, "order", revived(deleted(a))); err != nil {
		t.Fatal(err)
	}
	if got := list(t, s, "order", newest()); len(got) != 2 || got[0]["id"] != a["id"] {
		t.Errorf("after the record is back it keeps its place: %d records", len(got))
	}
}

// pages lists the records of a query one page at a time and returns them in the order they came.
func pages(t *testing.T, s model.Store, resource string, q model.Query, size int) []model.Record {
	t.Helper()
	var out []model.Record
	q.Limit = size
	for range 100 {
		page := list(t, s, resource, q)
		out = append(out, page...)
		if len(page) < size {
			return out
		}
		last := page[len(page)-1]
		q.After = &model.Position{Value: last[q.SortField], ID: last["id"].(string)}
	}
	t.Fatal("pages never end")
	return nil
}

func listAndCursor(t *testing.T, s model.Store) {
	var recs []model.Record
	for i := 1; i <= 5; i++ {
		recs = append(recs, insert(t, s, "order", i, model.Record{"number": fmt.Sprintf("n%d", i)}))
	}
	numbers := func(recs []model.Record) (out []string) {
		for _, r := range recs {
			out = append(out, r["number"].(string))
		}
		return
	}
	if got := numbers(list(t, s, "order", newest())); fmt.Sprint(got) != "[n1 n2 n3 n4 n5]" {
		t.Fatalf("List: %v", got)
	}
	if got := numbers(pages(t, s, "order", newest(), 2)); fmt.Sprint(got) != "[n1 n2 n3 n4 n5]" {
		t.Fatalf("pages of 2: %v", got)
	}
	down := newest()
	down.Desc = true
	if got := numbers(pages(t, s, "order", down, 2)); fmt.Sprint(got) != "[n5 n4 n3 n2 n1]" {
		t.Fatalf("pages of 2, newest first: %v", got)
	}

	// a deleted record leaves the list, and a position at it still works
	pos := &model.Position{Value: recs[1]["created_at"], ID: recs[1]["id"].(string)}
	if err := update(s, "order", deleted(recs[1])); err != nil {
		t.Fatal(err)
	}
	q := newest()
	q.After = pos
	if got := numbers(list(t, s, "order", q)); fmt.Sprint(got) != "[n3 n4 n5]" {
		t.Fatalf("after the deleted record: %v", got)
	}
	if got := numbers(list(t, s, "order", newest())); fmt.Sprint(got) != "[n1 n3 n4 n5]" {
		t.Fatalf("list with a deleted record: %v", got)
	}
	q = newest()
	q.After = &model.Position{Value: recs[4]["created_at"], ID: recs[4]["id"].(string)}
	if got := list(t, s, "order", q); got == nil || len(got) != 0 {
		t.Errorf("after the last record: %v, want an empty non-nil list", got)
	}
}

func product3(t *testing.T, s model.Store, i int, name string, price int, day int, active any) model.Record {
	rec := model.Record{"name": name, "price": json.Number(fmt.Sprint(price)),
		"listed_at": fmt.Sprintf("2026-11-%02dT08:00:00Z", day)}
	if active != nil {
		rec["active"] = active
	}
	return insert(t, s, "product", i, rec)
}

func queries(t *testing.T, s model.Store) {
	// prices repeat on purpose: the id has to break the ties
	var recs []model.Record
	for i, p := range []struct {
		name   string
		price  int
		day    int
		active any
	}{
		{"p1", 10, 5, true}, {"p2", 20, 4, false}, {"p3", 20, 3, true}, {"p4", 30, 2, nil},
		{"p5", 30, 1, true}, {"p6", 30, 6, false}, {"p7", 40, 7, true},
	} {
		recs = append(recs, product3(t, s, i+1, p.name, p.price, p.day, p.active))
	}
	names := func(recs []model.Record) string {
		var out []string
		for _, r := range recs {
			out = append(out, r["name"].(string))
		}
		return fmt.Sprint(out)
	}
	num := func(n int) any { return json.Number(fmt.Sprint(n)) }
	byPrice := model.Query{SortField: "price", SortType: model.Int, Limit: 100}
	filter := func(q model.Query, f ...model.Where) model.Query { q.Filters = f; return q }
	run := func(q model.Query) []model.Record { t.Helper(); return list(t, s, "product", q) }

	for _, c := range []struct {
		what string
		q    model.Query
		want string
	}{
		{"price = 20", filter(newest(), flt("price", model.Int, "eq", num(20))), "[p2 p3]"},
		{"price > 20", filter(newest(), flt("price", model.Int, model.Gt, num(20))), "[p4 p5 p6 p7]"},
		{"20 <= price <= 30", filter(newest(), flt("price", model.Int, model.Gte, num(20)), flt("price", model.Int, model.Lte, num(30))), "[p2 p3 p4 p5 p6]"},
		{"price < 20", filter(newest(), flt("price", model.Int, "lt", num(20))), "[p1]"},
		{"active = true", filter(newest(), flt("active", model.Bool, "eq", true)), "[p1 p3 p5 p7]"},
		{"active = false", filter(newest(), flt("active", model.Bool, "eq", false)), "[p2 p6]"},
		{"name = p5", filter(newest(), flt("name", model.String, "eq", "p5")), "[p5]"},
		{"listed_at >= day 5", filter(newest(), flt("listed_at", model.Time, model.Gte, "2026-11-05T08:00:00Z")), "[p1 p6 p7]"},
		{"created_at >= the 4th record", filter(newest(), flt("created_at", model.Time, model.Gte, at(4, "").At.UTC().Format(time.RFC3339Nano))), "[p4 p5 p6 p7]"},
		{"price = 20 and active", filter(newest(), flt("price", model.Int, "eq", num(20)), flt("active", model.Bool, "eq", true)), "[p3]"},
		{"no match", filter(newest(), flt("price", model.Int, "eq", num(99))), "[]"},
	} {
		if got := names(run(c.q)); got != c.want {
			t.Errorf("%s: got %s, want %s", c.what, got, c.want)
		}
	}

	// sort by price: the prices come in order whichever way, and pages of 1, 2 or 3
	// return every record once, in the same order as one big page
	for _, desc := range []bool{false, true} {
		q := byPrice
		q.Desc = desc
		whole := run(q)
		var prices strings.Builder
		for _, r := range whole {
			prices.WriteString(string(r["price"].(json.Number)) + " ")
		}
		want := "10 20 20 30 30 30 40 "
		if desc {
			want = "40 30 30 30 20 20 10 "
		}
		if prices.String() != want {
			t.Errorf("sort by price desc=%v: %s, want %s", desc, prices.String(), want)
		}
		for _, size := range []int{1, 2, 3} {
			if got := names(pages(t, s, "product", q, size)); got != names(whole) {
				t.Errorf("sort by price desc=%v in pages of %d: %s, want %s", desc, size, got, names(whole))
			}
		}
	}
	byTime := model.Query{SortField: "listed_at", SortType: model.Time, Limit: 100}
	if got := names(run(byTime)); got != "[p5 p4 p3 p2 p1 p6 p7]" {
		t.Errorf("sort by listed_at: %s", got)
	}
	q := filter(byPrice, flt("price", model.Int, model.Gte, num(20)))
	q.Desc = true
	if got, whole := names(pages(t, s, "product", q, 2)), names(run(q)); got != whole || len(run(q)) != 6 {
		t.Errorf("filter, sort and pages: %s, whole %s", got, whole)
	}

	// a deleted record is in a list only when asked for, and filters apply to it too
	if err := update(s, "product", deleted(recs[0])); err != nil {
		t.Fatal(err)
	}
	if got := names(run(newest())); got != "[p2 p3 p4 p5 p6 p7]" {
		t.Errorf("after delete: %s", got)
	}
	q = filter(newest(), flt("price", model.Int, "eq", num(10)))
	if got := names(run(q)); got != "[]" {
		t.Errorf("a deleted record matched a filter: %s", got)
	}
	q.IncludeDeleted = true
	if got := names(run(q)); got != "[p1]" {
		t.Errorf("include_deleted with a filter: %s", got)
	}
	inFilters(t, s, recs, names, run)
}

// inFilters: In keeps the records that have one of the listed values, on the id, an Int and a String, with sort, pages,
// deleted records and a value that no record has; an empty list is an error.
func inFilters(t *testing.T, s model.Store, recs []model.Record, names func([]model.Record) string, run func(model.Query) []model.Record) {
	id := func(i int) any { return recs[i]["id"] }
	many := func(vs ...any) []any { return vs }
	in := func(q model.Query, f model.Where) model.Query { q.Filters = []model.Where{f}; return q }
	// p1 is deleted by now: recs[1], recs[2] are p2, p3
	for _, c := range []struct {
		what string
		q    model.Query
		want string
	}{
		{"id in p2, p4, p7", in(newest(), flt("id", model.Ref, model.In, many(id(1), id(3), id(6)))), "[p2 p4 p7]"},
		{"id in p2, p2", in(newest(), flt("id", model.Ref, model.In, many(id(1), id(1)))), "[p2]"},
		{"id in an id no record has", in(newest(), flt("id", model.Ref, model.In, many("00000000-0000-4000-8000-0000000000ff"))), "[]"},
		{"price in 20, 40", in(newest(), flt("price", model.Int, model.In, many(json.Number("20"), json.Number("40")))), "[p2 p3 p7]"},
		{"name in p5, p6, nothing", in(newest(), flt("name", model.String, model.In, many("p5", "p6", "nope"))), "[p5 p6]"},
		{"a deleted id", in(newest(), flt("id", model.Ref, model.In, many(id(0), id(1)))), "[p2]"},
		{"a deleted id with include_deleted", func() model.Query {
			q := in(newest(), flt("id", model.Ref, model.In, many(id(0), id(1))))
			q.IncludeDeleted = true
			return q
		}(), "[p1 p2]"},
		{"in and equal", func() model.Query {
			q := in(newest(), flt("price", model.Int, model.In, many(json.Number("20"), json.Number("30"))))
			q.Filters = append(q.Filters, flt("active", model.Bool, "eq", true))
			return q
		}(), "[p3 p5]"},
	} {
		if got := names(run(c.q)); got != c.want {
			t.Errorf("%s: got %s, want %s", c.what, got, c.want)
		}
	}
	q := in(model.Query{SortField: "price", SortType: model.Int, Limit: 100}, flt("price", model.Int, model.In, many(json.Number("20"), json.Number("30"), json.Number("40"))))
	whole := names(run(q))
	if len(run(q)) != 6 || !strings.HasSuffix(whole, " p7]") { // the ties in price are in the order of the ids
		t.Errorf("in with a sort: %s", whole)
	}
	for _, size := range []int{1, 2, 4} {
		if got := names(pages(t, s, "product", q, size)); got != whole {
			t.Errorf("in in pages of %d: %s, want %s", size, got, whole)
		}
	}
	tooMany := make([]any, model.MaxIn+1) // a Store refuses a list longer than the API takes, whoever made the filter
	for i := range tooMany {
		tooMany[i] = json.Number(strconv.Itoa(i))
	}
	for _, empty := range []model.Where{flt("id", model.Ref, model.In, []any{}), flt("id", model.Ref, model.In, nil), flt("price", model.Int, model.In, "20"), flt("price", model.Int, model.In, tooMany)} {
		err := s.View(ctx, func(tx model.Tx) error { _, err := tx.List("product", in(newest(), empty)); return err })
		if err == nil {
			t.Errorf("an In with the value %#v was accepted", empty.Value)
		}
	}
}

func unique(t *testing.T, s model.Store) {
	body := func(sku any) model.Record {
		rec := model.Record{"name": "n", "price": json.Number("1"), "listed_at": "2026-11-01T08:00:00Z"}
		if sku != nil {
			rec["sku"] = sku
		}
		return rec
	}
	create := func(i int, sku any) (model.Record, error) {
		rec := model.NewRecord(body(sku), at(i, ""))
		return rec, s.Do(ctx, func(tx model.Tx) error { return tx.Insert("product", rec) })
	}

	a, err := create(1, "A")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := create(2, "A"); !conflicts(err, "sku") {
		t.Errorf("a second A: %v, want a conflict on sku", err)
	}
	b, err := create(3, "B")
	if err != nil {
		t.Fatalf("B: %v", err)
	}
	for i := 4; i <= 5; i++ { // NULL is never equal to NULL
		if _, err := create(i, nil); err != nil {
			t.Errorf("a record without sku, the %dth: %v", i, err)
		}
	}

	// an update may keep its own value but not take another's
	own := model.NewRecord(body("A"), at(6, ""))
	own["id"] = a["id"]
	if err := update(s, "product", own); err != nil {
		t.Errorf("Update keeping its own sku: %v", err)
	}
	take := model.NewRecord(body("B"), at(7, ""))
	take["id"] = a["id"]
	if err := update(s, "product", take); !conflicts(err, "sku") {
		t.Errorf("Update to B: %v, want a conflict", err)
	}
	if got, _ := get(t, s, "product", a["id"].(string)); got["sku"] != "A" {
		t.Errorf("a refused Update changed the record: %v", got)
	}
	_ = b

	// a deleted record frees its value; bringing it back needs the value free again
	if err := update(s, "product", deleted(own)); err != nil {
		t.Fatal(err)
	}
	a2, err := create(9, "A")
	if err != nil {
		t.Fatalf("A after A was deleted: %v", err)
	}
	if err := update(s, "product", revived(deleted(own))); !conflicts(err, "sku") {
		t.Errorf("reviving while A is taken: %v, want a conflict", err)
	}
	if err := update(s, "product", deleted(a2)); err != nil {
		t.Fatal(err)
	}
	if err := update(s, "product", revived(deleted(own))); err != nil {
		t.Errorf("reviving once A is free: %v", err)
	}

	// of writers that all want the same value, one wins
	var wg sync.WaitGroup
	var mu sync.Mutex
	wins, clashes := 0, 0
	for i := range 8 {
		wg.Go(func() {
			_, err := create(20+i, "Z")
			mu.Lock()
			defer mu.Unlock()
			switch {
			case err == nil:
				wins++
			case conflicts(err, "sku"):
				clashes++
			default:
				t.Errorf("writer %d: %v", i, err)
			}
		})
	}
	wg.Wait()
	if wins != 1 || clashes != 7 {
		t.Errorf("%d writers won and %d clashed, want 1 and 7", wins, clashes)
	}
}

// uniqueTuple: at most one live link holds a (customer, parcel) pair; a pair with a null member holds nothing, a deleted link holds
// none, and a restore, an update and a patch are checked like a create.
func uniqueTuple(t *testing.T, s model.Store) {
	pair := []string{"customer_id", "parcel_id"}
	c1 := insert(t, s, "customer", 0, model.Record{"name": "c1"})["id"].(string)
	c2 := insert(t, s, "customer", 1, model.Record{"name": "c2"})["id"].(string)
	p1 := insert(t, s, "parcel", 2, model.Record{"customer_id": c1})["id"].(string)
	p2 := insert(t, s, "parcel", 3, model.Record{"customer_id": c1})["id"].(string)
	n := 10
	create := func(c string, p any) (model.Record, error) {
		n++
		body := model.Record{"customer_id": c}
		if p != nil {
			body["parcel_id"] = p
		}
		rec := model.NewRecord(body, at(n, ""))
		return rec, s.Do(ctx, func(tx model.Tx) error { return tx.Insert("link", rec) })
	}

	a, err := create(c1, p1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := create(c1, p1); !conflictsOn(err, pair...) {
		t.Errorf("the same pair twice: %v, want a conflict on %v", err, pair)
	}
	for _, other := range []struct{ c, p string }{{c1, p2}, {c2, p1}} { // one member differs
		if _, err := create(other.c, other.p); err != nil {
			t.Errorf("pair %v: %v", other, err)
		}
	}
	for range 2 { // a null member never conflicts
		if _, err := create(c1, nil); err != nil {
			t.Errorf("a link without a parcel: %v", err)
		}
	}

	// a patch that sets a member to null leaves the pair, and escapes it
	esc, err := create(c2, p2)
	if err != nil {
		t.Fatal(err)
	}
	gone := copyRec(esc)
	delete(gone, "parcel_id")
	if err := update(s, "link", gone); err != nil {
		t.Errorf("Update that nulls a member of the pair: %v", err)
	}

	// an update keeps its own pair, and a change outside the pair is no change of it
	own := copyRec(a)
	own["kind"] = "x"
	if err := update(s, "link", own); err != nil {
		t.Errorf("Update keeping its own pair: %v", err)
	}
	// but it may not take the pair of a live link, and a refused update changes nothing
	take := copyRec(a)
	take["parcel_id"] = p2
	if err := update(s, "link", take); !conflictsOn(err, pair...) {
		t.Errorf("Update onto a held pair: %v, want a conflict", err)
	}
	if got, _ := get(t, s, "link", a["id"].(string)); got["parcel_id"] != p1 {
		t.Errorf("a refused Update changed the link: %v", got)
	}

	// a deleted link frees its pair; a restore needs the pair free again
	if err := update(s, "link", deleted(own)); err != nil {
		t.Fatal(err)
	}
	a2, err := create(c1, p1)
	if err != nil {
		t.Fatalf("the pair after its link was deleted: %v", err)
	}
	if err := update(s, "link", revived(deleted(own))); !conflictsOn(err, pair...) {
		t.Errorf("restoring while the pair is held: %v, want a conflict", err)
	}
	// the pair of a deleted link is no obstacle to moving onto it
	x, err := create(c2, p2)
	if err != nil {
		t.Fatal(err)
	}
	if err := update(s, "link", deleted(x)); err != nil {
		t.Fatal(err)
	}
	move := copyRec(a2)
	move["customer_id"], move["parcel_id"] = c2, p2
	if err := update(s, "link", move); err != nil {
		t.Errorf("Update onto the pair of a deleted link: %v", err)
	}
	if err := update(s, "link", deleted(move)); err != nil {
		t.Fatal(err)
	}
	if err := update(s, "link", revived(deleted(own))); err != nil {
		t.Errorf("restoring once the pair is free: %v", err)
	}
}

// transactions: what Do writes is seen inside it, all of it or none of it lands,
// and a View is not a way to write.
func transactions(t *testing.T, s model.Store) {
	x := model.NewRecord(model.Record{"number": "x"}, at(1, ""))
	y := model.NewRecord(model.Record{"number": "y"}, at(2, ""))

	boom := errors.New("boom")
	err := s.Do(ctx, func(tx model.Tx) error {
		if err := tx.Insert("order", x); err != nil {
			return err
		}
		if got, ok, _ := tx.Get("order", x["id"].(string)); !ok || got["number"] != "x" {
			t.Error("a write is not seen by the transaction that made it")
		}
		if got, _ := tx.List("order", newest()); len(got) != 1 {
			t.Errorf("a list inside the transaction shows %d records, want 1", len(got))
		}
		if err := tx.Insert("order", y); err != nil {
			return err
		}
		return boom
	})
	if !errors.Is(err, boom) {
		t.Fatalf("Do returned %v, want the error of fn", err)
	}
	if got := list(t, s, "order", newest()); len(got) != 0 {
		t.Errorf("a failed transaction left %d records", len(got))
	}

	// an update rolls back too, and so does the place of a new record
	x = insert(t, s, "order", 3, model.Record{"number": "x"})
	err = s.Do(ctx, func(tx model.Tx) error {
		changed := copyRec(x)
		changed["number"] = "changed"
		if err := tx.Update("order", changed); err != nil {
			return err
		}
		if err := tx.Insert("order", y); err != nil {
			return err
		}
		return boom
	})
	if !errors.Is(err, boom) {
		t.Fatal(err)
	}
	if got, _ := get(t, s, "order", x["id"].(string)); got["number"] != "x" {
		t.Errorf("a failed transaction changed a record: %v", got)
	}
	z := insert(t, s, "order", 4, model.Record{"number": "z"})
	if got := list(t, s, "order", newest()); len(got) != 2 || got[1]["id"] != z["id"] {
		t.Errorf("after a rollback the list is %d records", len(got))
	}

	// a transaction that succeeds lands as a whole
	err = s.Do(ctx, func(tx model.Tx) error {
		if err := tx.Insert("order", y); err != nil {
			return err
		}
		changed := copyRec(x)
		changed["number"] = "x2"
		return tx.Update("order", changed)
	})
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := get(t, s, "order", y["id"].(string)); !ok || got["number"] != "y" {
		t.Errorf("y: %v %v", got, ok)
	}
	if got, _ := get(t, s, "order", x["id"].(string)); got["number"] != "x2" {
		t.Errorf("x: %v", got)
	}
}

func readOnlyView(t *testing.T, s model.Store) {
	rec := insert(t, s, "order", 0, model.Record{"number": "a"})
	err := s.View(ctx, func(tx model.Tx) error {
		return tx.Insert("order", model.NewRecord(model.Record{"number": "b"}, at(1, "")))
	})
	if !errors.Is(err, model.ErrReadOnly) {
		t.Errorf("Insert in a View: %v, want ErrReadOnly", err)
	}
	err = s.View(ctx, func(tx model.Tx) error { return tx.Update("order", deleted(rec)) })
	if !errors.Is(err, model.ErrReadOnly) {
		t.Errorf("Update in a View: %v, want ErrReadOnly", err)
	}
	if got := list(t, s, "order", newest()); len(got) != 1 || got[0]["deleted_at"] != nil {
		t.Errorf("a View changed something: %v", got)
	}
}

// lostUpdates: eight transactions each read a record and write it back one
// version up. If any two read the same version, a write is lost and the version
// ends below 9. This is the test that fails when a Store is not serializable.
func lostUpdates(t *testing.T, s model.Store) {
	rec := insert(t, s, "order", 0, model.Record{"number": "a"})
	id := rec["id"].(string)
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Go(func() {
			err := s.Do(ctx, func(tx model.Tx) error {
				cur, ok, err := tx.Get("order", id)
				if err != nil || !ok {
					return fmt.Errorf("get: %v %v", ok, err)
				}
				next := copyRec(cur)
				v, _ := cur["version"].(json.Number).Int64()
				next["version"] = json.Number(strconv.FormatInt(v+1, 10))
				next["number"] = fmt.Sprintf("w%d", i)
				return tx.Update("order", next)
			})
			if err != nil {
				t.Errorf("writer %d: %v", i, err)
			}
		})
	}
	wg.Wait()
	got, _ := get(t, s, "order", id)
	if got["version"] != json.Number("9") {
		t.Errorf("after 8 writes of version 1 the version is %v, want 9", got["version"])
	}
}

// keys: what a Store keeps for the Idempotency-Keys. A key is read back whole,
// it is the key of its actor only, an old one is not read and is replaced, a
// fresh one cannot be saved over, and a transaction that fails keeps none.
func keys(t *testing.T, s model.Store) {
	now := time.Now().UTC().Truncate(time.Microsecond)
	day := 24 * time.Hour
	k := model.KeyRecord{Actor: "ann", Key: "k1", Fingerprint: []byte{1, 2, 3}, Value: []byte(`{"a":1}` + "\n"), At: now}
	save := func(k model.KeyRecord, since time.Time) error {
		return s.Do(ctx, func(tx model.Tx) error { return tx.SaveKey(k, since) })
	}
	load := func(actor, key string, since time.Time) (got model.KeyRecord, ok bool) {
		if err := s.View(ctx, func(tx model.Tx) (err error) { got, ok, err = tx.LoadKey(actor, key, since); return }); err != nil {
			t.Fatalf("LoadKey: %v", err)
		}
		return
	}
	if err := save(k, now.Add(-day)); err != nil {
		t.Fatal(err)
	}
	got, ok := load("ann", "k1", now.Add(-day))
	if !ok || string(got.Value) != string(k.Value) ||
		string(got.Fingerprint) != string(k.Fingerprint) || !got.At.Equal(now) {
		t.Fatalf("a key read back: %+v (%v), kept %+v", got, ok, k)
	}
	if _, ok := load("bob", "k1", now.Add(-day)); ok {
		t.Error("a key is read by another actor")
	}
	if _, ok := load("ann", "k2", now.Add(-day)); ok {
		t.Error("a key that was never kept is read")
	}
	if _, ok := load("ann", "k1", now.Add(time.Second)); ok {
		t.Error("a key kept before 'since' is read")
	}

	// a fresh key cannot be saved over, an old one can
	if err := save(k, now.Add(-day)); err == nil {
		t.Error("a second save of a fresh key was accepted")
	}
	newer := k
	newer.Value, newer.At = []byte(`{"a":2}`), now.Add(time.Hour)
	if err := save(newer, now.Add(30*time.Minute)); err != nil { // the kept one is older than 'since'
		t.Errorf("saving over an old key: %v", err)
	}
	if got, _ := load("ann", "k1", now.Add(-day)); string(got.Value) != `{"a":2}` {
		t.Errorf("the old key was not replaced: %+v", got)
	}

	// a failed transaction keeps no key
	boom := errors.New("boom")
	err := s.Do(ctx, func(tx model.Tx) error {
		other := k
		other.Key = "k3"
		if err := tx.SaveKey(other, now.Add(-day)); err != nil {
			return err
		}
		return boom
	})
	if !errors.Is(err, boom) {
		t.Fatal(err)
	}
	if _, ok := load("ann", "k3", now.Add(-day)); ok {
		t.Error("a key was kept by a transaction that failed")
	}
	if err := s.View(ctx, func(tx model.Tx) error { return tx.SaveKey(k, now) }); !errors.Is(err, model.ErrReadOnly) {
		t.Errorf("SaveKey in a View: %v", err)
	}

	// purging forgets the old ones and counts them
	if n, err := rest.PurgeKeys(ctx, s, now.Add(-day)); err != nil || n != 0 {
		t.Errorf("a purge of nothing old: %d %v", n, err)
	}
	if n, err := rest.PurgeKeys(ctx, s, now.Add(2*time.Hour)); err != nil || n != 1 {
		t.Errorf("a purge of the one key: %d %v", n, err)
	}
	if _, ok := load("ann", "k1", now.Add(-day)); ok {
		t.Error("a purged key is read")
	}
}

// types: Text, Date, Decimal, IP and CIDR come back as they were written, filter, sort and page by their own order.
func types(t *testing.T, s model.Store) {
	row := func(i int, day, amount string, extra model.Record) model.Record {
		rec := model.Record{"day": day, "amount": amount}
		maps.Copy(rec, extra)
		return insert(t, s, "ledger", i, rec)
	}
	big := strings.Repeat("é", 1<<20) // a Text of 1,048,576 characters
	r1 := row(1, "2026-02-28", "12.50", model.Record{"memo": big, "addr": "::ffff:1.2.3.4", "net": "10.0.0.0/8"})
	row(2, "2026-03-01", "-0.01", model.Record{"addr": "10.0.0.1", "net": "2001:db8::/32"})
	row(3, "2026-01-31", "100.00", model.Record{"addr": "2001:db8::1"})
	row(4, "2026-03-01", "9.99", nil)
	row(5, "0001-01-01", "99999999.99", nil)
	zero := row(6, "2026-02-01", "0.00", nil) // a zero keeps its scale: the column's own text of a zero has none

	for _, w := range []model.Record{r1, zero} {
		got, ok := get(t, s, "ledger", w["id"].(string))
		if !ok || !same(got, w) {
			t.Errorf("a ledger record came back changed: amount %v (was %v), day %v, addr %v, net %v, memo of %d bytes", got["amount"], w["amount"], got["day"], got["addr"], got["net"], len(fmt.Sprint(got["memo"])))
		}
	}
	amounts := func(recs []model.Record) string {
		var out []string
		for _, r := range recs {
			out = append(out, r["amount"].(string))
		}
		return fmt.Sprint(out)
	}
	with := func(q model.Query, f ...model.Where) model.Query { q.Filters = f; return q }
	for _, c := range []struct {
		what string
		q    model.Query
		want string
	}{
		{"amount > 12 (by value, not by text)", with(newest(), flt("amount", model.Decimal, model.Gt, "12")), "[12.50 100.00 99999999.99]"},
		{"amount = 12.5", with(newest(), flt("amount", model.Decimal, "eq", "12.5")), "[12.50]"},
		{"amount <= -0.01", with(newest(), flt("amount", model.Decimal, model.Lte, "-0.010")), "[-0.01]"},
		{"day < 2026-03-01", with(newest(), flt("day", model.Date, "lt", "2026-03-01")), "[12.50 100.00 99999999.99 0.00]"},
		{"day = 2026-03-01", with(newest(), flt("day", model.Date, "eq", "2026-03-01")), "[-0.01 9.99]"},
		{"addr = the mapped address", with(newest(), flt("addr", model.IP, "eq", "::ffff:1.2.3.4")), "[12.50]"},
		{"addr = 10.0.0.1", with(newest(), flt("addr", model.IP, "eq", "10.0.0.1")), "[-0.01]"},
		{"net = 10.0.0.0/8", with(newest(), flt("net", model.CIDR, "eq", "10.0.0.0/8")), "[12.50]"},
		{"memo = the big text", with(newest(), flt("memo", model.Text, "eq", big)), "[12.50]"},
		{"memo = other", with(newest(), flt("memo", model.Text, "eq", "other")), "[]"},
	} {
		if got := amounts(list(t, s, "ledger", c.q)); got != c.want {
			t.Errorf("%s: got %s, want %s", c.what, got, c.want)
		}
	}
	// sorted by the order of the type, in one page and in pages of 2 (the id breaks the tie of day 2026-03-01)
	for _, c := range []struct {
		field string
		ty    model.Type
		want  string // the first and the last of the days or the amounts, ascending
	}{
		{"amount", model.Decimal, "-0.01 99999999.99"},
		{"day", model.Date, "0001-01-01 2026-03-01"},
	} {
		for _, desc := range []bool{false, true} {
			q := model.Query{SortField: c.field, SortType: c.ty, Desc: desc, Limit: 100}
			whole := list(t, s, "ledger", q)
			first, last := fmt.Sprint(whole[0][c.field]), fmt.Sprint(whole[len(whole)-1][c.field])
			if desc {
				first, last = last, first
			}
			if first+" "+last != c.want || len(whole) != 6 {
				t.Errorf("sort by %s desc=%v: %d records from %s to %s, want 6 from %s", c.field, desc, len(whole), first, last, c.want)
			}
			if got, want := amounts(pages(t, s, "ledger", q, 2)), amounts(whole); got != want {
				t.Errorf("sort by %s desc=%v in pages of 2: got %s, want %s", c.field, desc, got, want)
			}
		}
	}
	if got, want := amounts(list(t, s, "ledger", model.Query{SortField: "amount", SortType: model.Decimal, Limit: 100})), "[-0.01 0.00 9.99 12.50 100.00 99999999.99]"; got != want {
		t.Errorf("sort by amount: got %s, want %s", got, want)
	}
}

// bigPage: ten records of 1 MiB read with a Limit of 200 give the records that fill a page and one more, which tells
// the page there is a next; a store that stops its read earlier would leave the rest of the list out of reach.
func bigPage(t *testing.T, s model.Store) {
	big := strings.Repeat("x", 1<<20)
	for i := range 10 {
		insert(t, s, "ledger", i, model.Record{"memo": big, "day": "2026-01-01", "amount": "1.00"})
	}
	q := newest()
	q.Limit = model.MaxLimit
	recs := list(t, s, "ledger", q)
	if n := model.PageLen(recs); len(recs) <= n || n >= 10 {
		t.Errorf("read %d records, a page holds %d, want a page and one more", len(recs), n)
	}
}
