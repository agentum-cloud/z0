// Package storetest holds the tests every z0.Store must pass.
package storetest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/agentum-cloud/z0"
)

var order = z0.Resource{
	Name:   "order",
	Plural: "orders",
	Fields: []z0.Field{
		{Name: "number", Type: z0.String, Required: true},
		{Name: "total", Type: z0.Int},
		{Name: "paid", Type: z0.Bool},
		{Name: "placed_at", Type: z0.Time},
		{Name: "contact", Type: z0.Email},
		{Name: "phone", Type: z0.Phone},
		{Name: "website", Type: z0.URL},
		{Name: "domain", Type: z0.Domain},
		{Name: "price", Type: z0.Money},
	},
}

// product has fields to filter and sort by; its sort fields are Required.
var product = z0.Resource{
	Name:   "product",
	Plural: "products",
	Fields: []z0.Field{
		{Name: "name", Type: z0.String, Required: true, Filter: true},
		{Name: "price", Type: z0.Int, Required: true, Filter: true, Sort: true},
		{Name: "listed_at", Type: z0.Time, Required: true, Filter: true, Sort: true},
		{Name: "active", Type: z0.Bool, Filter: true},
		{Name: "contact", Type: z0.Email, Filter: true},
		{Name: "sku", Type: z0.String, Unique: true},
	},
}

// Resources are the resources the tests use; the Store under test must have their tables.
var Resources = []z0.Resource{order, product}

var (
	ctx  = context.Background()
	base = time.Date(2026, 11, 27, 8, 0, 0, 0, time.UTC)
	// a well-formed id no record has
	unknown = "00000000-0000-4000-8000-000000000000"
)

// at is a Stamp i milliseconds after base, so created_at orders records the way they were made.
func at(i int, by string) z0.Stamp {
	return z0.Stamp{At: base.Add(time.Duration(i) * time.Millisecond), By: by}
}

func full(number string) z0.Record {
	return z0.Record{
		"number": number, "total": json.Number("-7"), "paid": false,
		"placed_at": "2026-11-27T08:00:00Z", "contact": "a@example.com", "phone": "+84901234567",
		"website": "https://example.com", "domain": "example.com",
		"price": map[string]any{"amount": json.Number("1050"), "currency": "USD"},
	}
}

func mustCreate(t *testing.T, s z0.Store, rec z0.Record, by z0.Stamp) z0.Record {
	t.Helper()
	out, err := s.Create(ctx, "order", rec, by)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	return out
}

func same(a, b any) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return string(x) == string(y)
}

// Run runs every test against the Store that mk returns.
func Run(t *testing.T, mk func(t *testing.T, rs []z0.Resource) z0.Store) {
	for name, fn := range map[string]func(*testing.T, z0.Store){
		"RoundTrip":         roundTrip,
		"SystemFields":      systemFields,
		"Missing":           missing,
		"ListAndCursor":     listAndCursor,
		"Queries":           queries,
		"Unique":            unique,
		"ConcurrentUpdates": concurrentUpdates,
		"IfMatch":           ifMatch,
	} {
		t.Run(name, func(t *testing.T) { fn(t, mk(t, Resources)) })
	}
}

func roundTrip(t *testing.T, s z0.Store) {
	want := full("A-1")
	id := mustCreate(t, s, full("A-1"), at(0, "ann"))["id"].(string)
	got, ok, err := s.Get(ctx, "order", id)
	if err != nil || !ok {
		t.Fatalf("Get: %v %v", ok, err)
	}
	for k, v := range want {
		if !same(got[k], v) {
			t.Errorf("%s: got %v, want %v", k, got[k], v)
		}
	}
	// optional fields left out come back absent, not as zero values
	id = mustCreate(t, s, z0.Record{"number": "A-2"}, at(1, ""))["id"].(string)
	got, _, _ = s.Get(ctx, "order", id)
	for _, k := range []string{"total", "paid", "price", "placed_at", "created_by", "deleted_at"} {
		if _, has := got[k]; has {
			t.Errorf("%s should be absent, got %v", k, got[k])
		}
	}
}

func systemFields(t *testing.T, s z0.Store) {
	created := mustCreate(t, s, full("A"), at(0, "ann"))
	id := created["id"].(string)
	if created["created_by"] != "ann" || created["updated_by"] != "ann" || created["created_at"] != created["updated_at"] {
		t.Fatalf("create: %v", created)
	}

	upd, ok, err := s.Update(ctx, "order", id, z0.Record{"number": "B"}, at(5, "bob"), 0)
	if err != nil || !ok {
		t.Fatalf("Update: %v %v", ok, err)
	}
	if upd["number"] != "B" || upd["created_by"] != "ann" || upd["created_at"] != created["created_at"] ||
		upd["updated_by"] != "bob" || upd["updated_at"] == created["updated_at"] {
		t.Fatalf("update: %v", upd)
	}
	if _, has := upd["total"]; has {
		t.Errorf("Update replaces the record, total should be gone: %v", upd)
	}

	if ok, err := s.Delete(ctx, "order", id, at(6, "cy"), 0); err != nil || !ok {
		t.Fatalf("Delete: %v %v", ok, err)
	}
	if _, ok, _ := s.Get(ctx, "order", id); ok {
		t.Fatal("deleted record is visible")
	}
	back, ok, err := s.Restore(ctx, "order", id, at(7, "dee"))
	if err != nil || !ok {
		t.Fatalf("Restore: %v %v", ok, err)
	}
	if _, has := back["deleted_at"]; has || back["updated_by"] != "dee" || back["created_by"] != "ann" || back["number"] != "B" {
		t.Fatalf("restore: %v", back)
	}
}

func missing(t *testing.T, s z0.Store) {
	id := mustCreate(t, s, full("A"), at(0, ""))["id"].(string)
	for _, bad := range []string{unknown, "nope", ""} {
		if _, ok, err := s.Get(ctx, "order", bad); ok || err != nil {
			t.Errorf("Get %q: %v %v", bad, ok, err)
		}
		if _, ok, err := s.Update(ctx, "order", bad, z0.Record{"number": "x"}, at(1, ""), 0); ok || err != nil {
			t.Errorf("Update %q: %v %v", bad, ok, err)
		}
		if ok, err := s.Delete(ctx, "order", bad, at(1, ""), 0); ok || err != nil {
			t.Errorf("Delete %q: %v %v", bad, ok, err)
		}
		if _, ok, err := s.Restore(ctx, "order", bad, at(1, "")); ok || err != nil {
			t.Errorf("Restore %q: %v %v", bad, ok, err)
		}
	}
	if _, ok, _ := s.Restore(ctx, "order", id, at(1, "")); ok {
		t.Error("Restore of a live record")
	}
	s.Delete(ctx, "order", id, at(2, ""), 0)
	if ok, _ := s.Delete(ctx, "order", id, at(3, ""), 0); ok {
		t.Error("second Delete")
	}
	if _, ok, _ := s.Update(ctx, "order", id, z0.Record{"number": "x"}, at(3, ""), 0); ok {
		t.Error("Update of a deleted record")
	}
}

// all lists the first limit records of a query on resource, one page at a time,
// and returns them in the order they came.
func pages(t *testing.T, s z0.Store, resource string, q z0.Query, size int) []z0.Record {
	t.Helper()
	var out []z0.Record
	q.Limit = size
	for n := 0; n < 100; n++ {
		page, err := s.List(ctx, resource, q)
		if err != nil {
			t.Fatalf("List: %v", err)
		}
		out = append(out, page...)
		if len(page) < size {
			return out
		}
		last := page[len(page)-1]
		q.After = &z0.Position{Value: last[q.SortField], ID: last["id"].(string)}
	}
	t.Fatal("pages never end")
	return nil
}

func flt(field string, ty z0.Type, op string, v any) z0.Filter {
	return z0.Filter{Field: field, Type: ty, Op: op, Value: v}
}

func newest() z0.Query { return z0.Query{SortField: "created_at", SortType: z0.Time, Limit: 100} }

func listAndCursor(t *testing.T, s z0.Store) {
	var ids []string
	for i := 1; i <= 5; i++ {
		ids = append(ids, mustCreate(t, s, z0.Record{"number": fmt.Sprintf("n%d", i)}, at(i, ""))["id"].(string))
	}
	numbers := func(recs []z0.Record) (out []string) {
		for _, r := range recs {
			out = append(out, r["number"].(string))
		}
		return
	}
	all, err := s.List(ctx, "order", newest())
	if err != nil || fmt.Sprint(numbers(all)) != "[n1 n2 n3 n4 n5]" {
		t.Fatalf("List: %v %v", numbers(all), err)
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
	pos := &z0.Position{Value: all[1]["created_at"], ID: ids[1]}
	s.Delete(ctx, "order", ids[1], at(9, ""), 0)
	q := newest()
	q.After = pos
	after, _ := s.List(ctx, "order", q)
	if fmt.Sprint(numbers(after)) != "[n3 n4 n5]" {
		t.Fatalf("after the deleted record: %v", numbers(after))
	}
	rest, _ := s.List(ctx, "order", newest())
	if fmt.Sprint(numbers(rest)) != "[n1 n3 n4 n5]" {
		t.Fatalf("list with a deleted record: %v", numbers(rest))
	}
	q = newest()
	q.IncludeDeleted = true
	withDeleted, _ := s.List(ctx, "order", q)
	if fmt.Sprint(numbers(withDeleted)) != "[n1 n2 n3 n4 n5]" {
		t.Fatalf("include_deleted: %v", numbers(withDeleted))
	}

	q = newest()
	q.After = &z0.Position{Value: rest[len(rest)-1]["created_at"], ID: rest[len(rest)-1]["id"].(string)}
	empty, err := s.List(ctx, "order", q)
	if err != nil || empty == nil || len(empty) != 0 {
		t.Errorf("after the last record: %v %v, want an empty non-nil list", empty, err)
	}
}

func product3(t *testing.T, s z0.Store, i int, name string, price int, day int, active any) string {
	t.Helper()
	rec := z0.Record{"name": name, "price": json.Number(fmt.Sprint(price)),
		"listed_at": fmt.Sprintf("2026-11-%02dT08:00:00Z", day)}
	if active != nil {
		rec["active"] = active
	}
	out, err := s.Create(ctx, "product", rec, at(i, ""))
	if err != nil {
		t.Fatalf("Create product: %v", err)
	}
	return out["id"].(string)
}

func queries(t *testing.T, s z0.Store) {
	// prices repeat on purpose: the id has to break the ties
	for i, p := range []struct {
		name   string
		price  int
		day    int
		active any
	}{
		{"p1", 10, 5, true}, {"p2", 20, 4, false}, {"p3", 20, 3, true}, {"p4", 30, 2, nil},
		{"p5", 30, 1, true}, {"p6", 30, 6, false}, {"p7", 40, 7, true},
	} {
		product3(t, s, i+1, p.name, p.price, p.day, p.active)
	}
	names := func(recs []z0.Record) string {
		var out []string
		for _, r := range recs {
			out = append(out, r["name"].(string))
		}
		return fmt.Sprint(out)
	}
	num := func(n int) any { return json.Number(fmt.Sprint(n)) }
	byPrice := z0.Query{SortField: "price", SortType: z0.Int, Limit: 100}
	filter := func(q z0.Query, f ...z0.Filter) z0.Query { q.Filters = f; return q }
	list := func(q z0.Query) []z0.Record {
		t.Helper()
		recs, err := s.List(ctx, "product", q)
		if err != nil {
			t.Fatalf("List: %v", err)
		}
		return recs
	}

	// filters: equal, ranges, a bool, a time, two at once; a NULL matches nothing
	for _, c := range []struct {
		what string
		q    z0.Query
		want string
	}{
		{"price = 20", filter(newest(), flt("price", z0.Int, "eq", num(20))), "[p2 p3]"},
		{"price > 20", filter(newest(), flt("price", z0.Int, "gt", num(20))), "[p4 p5 p6 p7]"},
		{"20 <= price <= 30", filter(newest(), flt("price", z0.Int, "gte", num(20)), flt("price", z0.Int, "lte", num(30))), "[p2 p3 p4 p5 p6]"},
		{"price < 20", filter(newest(), flt("price", z0.Int, "lt", num(20))), "[p1]"},
		{"active = true", filter(newest(), flt("active", z0.Bool, "eq", true)), "[p1 p3 p5 p7]"},
		{"active = false", filter(newest(), flt("active", z0.Bool, "eq", false)), "[p2 p6]"},
		{"name = p5", filter(newest(), flt("name", z0.String, "eq", "p5")), "[p5]"},
		{"listed_at >= day 5", filter(newest(), flt("listed_at", z0.Time, "gte", "2026-11-05T08:00:00Z")), "[p1 p6 p7]"},
		{"listed_at = day 3 in another zone", filter(newest(), flt("listed_at", z0.Time, "eq", "2026-11-03T15:00:00+07:00")), "[p3]"},
		{"created_at >= the 4th record", filter(newest(), flt("created_at", z0.Time, "gte", at(4, "").At.UTC().Format(time.RFC3339Nano))), "[p4 p5 p6 p7]"},
		{"price = 20 and active", filter(newest(), flt("price", z0.Int, "eq", num(20)), flt("active", z0.Bool, "eq", true)), "[p3]"},
		{"no match", filter(newest(), flt("price", z0.Int, "eq", num(99))), "[]"},
	} {
		if got := names(list(c.q)); got != c.want {
			t.Errorf("%s: got %s, want %s", c.what, got, c.want)
		}
	}

	// sort by price: the prices come in order whichever way, and pages of 2 or 3
	// return every record once, in the same order as one big page
	for _, desc := range []bool{false, true} {
		q := byPrice
		q.Desc = desc
		whole := list(q)
		prices := ""
		for _, r := range whole {
			prices += string(r["price"].(json.Number)) + " "
		}
		want := "10 20 20 30 30 30 40 "
		if desc {
			want = "40 30 30 30 20 20 10 "
		}
		if prices != want {
			t.Errorf("sort by price desc=%v: %s, want %s", desc, prices, want)
		}
		for _, size := range []int{1, 2, 3} {
			if got := names(pages(t, s, "product", q, size)); got != names(whole) {
				t.Errorf("sort by price desc=%v in pages of %d: %s, want %s", desc, size, got, names(whole))
			}
		}
	}

	// the same through a time sort, and a filter with a sort and a cursor together
	byTime := z0.Query{SortField: "listed_at", SortType: z0.Time, Limit: 100}
	if got := names(list(byTime)); got != "[p5 p4 p3 p2 p1 p6 p7]" {
		t.Errorf("sort by listed_at: %s", got)
	}
	q := filter(byPrice, flt("price", z0.Int, "gte", num(20)))
	q.Desc = true
	if got, whole := names(pages(t, s, "product", q, 2)), names(list(q)); got != whole || len(list(q)) != 6 {
		t.Errorf("filter, sort and pages: %s, whole %s", got, whole)
	}

	// a deleted record is in a list only when asked for, and filters apply to it too
	recs := list(newest())
	s.Delete(ctx, "product", recs[0]["id"].(string), at(20, ""), 0)
	if got := names(list(newest())); got != "[p2 p3 p4 p5 p6 p7]" {
		t.Errorf("after delete: %s", got)
	}
	q = filter(newest(), flt("price", z0.Int, "eq", num(10)))
	if got := names(list(q)); got != "[]" {
		t.Errorf("a deleted record matched a filter: %s", got)
	}
	q.IncludeDeleted = true
	if got := names(list(q)); got != "[p1]" {
		t.Errorf("include_deleted with a filter: %s", got)
	}
}

// concurrentUpdates makes every writer read and write one row; PostgreSQL
// refuses all but one at a time and the Store has to retry.
func concurrentUpdates(t *testing.T, s z0.Store) {
	id := mustCreate(t, s, full("A"), at(0, ""))["id"].(string)
	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, ok, err := s.Update(ctx, "order", id, z0.Record{"number": fmt.Sprintf("g%d", i)}, at(10+i, ""), 0)
			if err != nil || !ok {
				errs <- fmt.Errorf("Update: ok=%v err=%v", ok, err)
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
	// every update counted: a store that lets two read the same version and both
	// write it (a lost update) ends below 9
	got, _, _ := s.Get(ctx, "order", id)
	if version(got) != 9 {
		t.Errorf("after 8 updates of version 1 the version is %d, want 9", version(got))
	}
}

func version(rec z0.Record) int64 { return z0.Version(rec) }

func ifMatch(t *testing.T, s z0.Store) {
	created := mustCreate(t, s, full("A"), at(0, ""))
	id := created["id"].(string)
	if version(created) != 1 {
		t.Fatalf("a new record is version 1, got %d", version(created))
	}

	// a stale or never-issued version is refused and changes nothing
	for _, bad := range []int64{2, -1, 99} {
		if _, ok, err := s.Update(ctx, "order", id, z0.Record{"number": "B"}, at(1, ""), bad); err != z0.ErrPreconditionFailed || ok {
			t.Errorf("Update with %d: ok=%v err=%v, want ErrPreconditionFailed", bad, ok, err)
		}
		if ok, err := s.Delete(ctx, "order", id, at(1, ""), bad); err != z0.ErrPreconditionFailed || ok {
			t.Errorf("Delete with %d: ok=%v err=%v, want ErrPreconditionFailed", bad, ok, err)
		}
	}
	got, _, _ := s.Get(ctx, "order", id)
	if got["number"] != "A" || version(got) != 1 {
		t.Fatalf("a refused write changed the record: %v", got)
	}

	// the current version is accepted, and every write moves it
	upd, ok, err := s.Update(ctx, "order", id, z0.Record{"number": "B"}, at(2, ""), 1)
	if err != nil || !ok || version(upd) != 2 {
		t.Fatalf("Update with 1: %v ok=%v err=%v", upd, ok, err)
	}
	if _, _, err := s.Update(ctx, "order", id, z0.Record{"number": "C"}, at(3, ""), 1); err != z0.ErrPreconditionFailed {
		t.Errorf("the version 1 is stale now: %v", err)
	}
	if ok, err := s.Delete(ctx, "order", id, at(4, ""), 2); err != nil || !ok {
		t.Fatalf("Delete with 2: ok=%v err=%v", ok, err)
	}
	back, _, _ := s.Restore(ctx, "order", id, at(5, ""))
	if version(back) != 4 { // delete made 3, restore 4
		t.Errorf("version after delete and restore: %d, want 4", version(back))
	}

	// a missing record is not found, whatever the condition
	if _, ok, err := s.Update(ctx, "order", unknown, z0.Record{"number": "x"}, at(6, ""), 1); ok || err != nil {
		t.Errorf("missing with a condition: ok=%v err=%v", ok, err)
	}

	// of writers that all read version 4, exactly one wins
	var wg sync.WaitGroup
	var mu sync.Mutex
	wins, refused := 0, 0
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, ok, err := s.Update(ctx, "order", id, z0.Record{"number": fmt.Sprintf("w%d", i)}, at(20+i, ""), 4)
			mu.Lock()
			defer mu.Unlock()
			switch {
			case err == nil && ok:
				wins++
			case err == z0.ErrPreconditionFailed:
				refused++
			default:
				t.Errorf("writer %d: ok=%v err=%v", i, ok, err)
			}
		}()
	}
	wg.Wait()
	if wins != 1 || refused != 7 {
		t.Errorf("%d writers won and %d were refused, want 1 and 7", wins, refused)
	}
}

func conflicts(err error, field string) bool {
	var ce *z0.ConflictError
	return errors.As(err, &ce) && ce.Field == field && errors.Is(err, z0.ErrConflict)
}

func unique(t *testing.T, s z0.Store) {
	body := func(sku any) z0.Record {
		rec := z0.Record{"name": "n", "price": json.Number("1"), "listed_at": "2026-11-01T08:00:00Z"}
		if sku != nil {
			rec["sku"] = sku
		}
		return rec
	}
	create := func(i int, sku any) (z0.Record, error) { return s.Create(ctx, "product", body(sku), at(i, "")) }

	a, err := create(1, "A")
	if err != nil {
		t.Fatal(err)
	}
	idA := a["id"].(string)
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
	if _, ok, err := s.Update(ctx, "product", idA, body("A"), at(6, ""), 0); err != nil || !ok {
		t.Errorf("Update keeping its own sku: ok=%v err=%v", ok, err)
	}
	if _, ok, err := s.Update(ctx, "product", idA, body("B"), at(7, ""), 0); !conflicts(err, "sku") || ok {
		t.Errorf("Update to B: ok=%v err=%v, want a conflict", ok, err)
	}
	if got, _, _ := s.Get(ctx, "product", idA); got["sku"] != "A" {
		t.Errorf("a refused Update changed the record: %v", got)
	}

	// a deleted record frees its value; restoring it needs the value free again
	if ok, err := s.Delete(ctx, "product", idA, at(8, ""), 0); err != nil || !ok {
		t.Fatal(ok, err)
	}
	a2, err := create(9, "A")
	if err != nil {
		t.Fatalf("A after A was deleted: %v", err)
	}
	if _, ok, err := s.Restore(ctx, "product", idA, at(10, "")); !conflicts(err, "sku") || ok {
		t.Errorf("Restore while A is taken: ok=%v err=%v, want a conflict", ok, err)
	}
	s.Delete(ctx, "product", a2["id"].(string), at(11, ""), 0)
	if _, ok, err := s.Restore(ctx, "product", idA, at(12, "")); err != nil || !ok {
		t.Errorf("Restore once A is free: ok=%v err=%v", ok, err)
	}
	_ = b

	// of writers that all want the same value, one wins
	var wg sync.WaitGroup
	var mu sync.Mutex
	wins, clashes := 0, 0
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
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
		}()
	}
	wg.Wait()
	if wins != 1 || clashes != 7 {
		t.Errorf("%d writers won and %d clashed, want 1 and 7", wins, clashes)
	}
}
