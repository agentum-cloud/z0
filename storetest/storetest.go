// Package storetest holds the tests every z0.Store must pass.
package storetest

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/agentum-cloud/z0"
)

// Resources are the resources the tests use; the Store under test must have their tables.
var Resources = []z0.Resource{{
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
}}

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
		"ConcurrentUpdates": concurrentUpdates,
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

	upd, ok, err := s.Update(ctx, "order", id, z0.Record{"number": "B"}, at(5, "bob"))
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

	if ok, err := s.Delete(ctx, "order", id, at(6, "cy")); err != nil || !ok {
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
		if _, ok, err := s.Update(ctx, "order", bad, z0.Record{"number": "x"}, at(1, "")); ok || err != nil {
			t.Errorf("Update %q: %v %v", bad, ok, err)
		}
		if ok, err := s.Delete(ctx, "order", bad, at(1, "")); ok || err != nil {
			t.Errorf("Delete %q: %v %v", bad, ok, err)
		}
		if _, ok, err := s.Restore(ctx, "order", bad, at(1, "")); ok || err != nil {
			t.Errorf("Restore %q: %v %v", bad, ok, err)
		}
	}
	if _, ok, _ := s.Restore(ctx, "order", id, at(1, "")); ok {
		t.Error("Restore of a live record")
	}
	s.Delete(ctx, "order", id, at(2, ""))
	if ok, _ := s.Delete(ctx, "order", id, at(3, "")); ok {
		t.Error("second Delete")
	}
	if _, ok, _ := s.Update(ctx, "order", id, z0.Record{"number": "x"}, at(3, "")); ok {
		t.Error("Update of a deleted record")
	}
}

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
	all, err := s.List(ctx, "order", "", 10)
	if err != nil || fmt.Sprint(numbers(all)) != "[n1 n2 n3 n4 n5]" {
		t.Fatalf("List: %v %v", numbers(all), err)
	}
	page, _ := s.List(ctx, "order", "", 2)
	next, _ := s.List(ctx, "order", page[1]["id"].(string), 2)
	if fmt.Sprint(numbers(page), numbers(next)) != "[n1 n2] [n3 n4]" {
		t.Fatalf("pages: %v %v", numbers(page), numbers(next))
	}

	// a deleted record leaves the list but still works as a cursor
	s.Delete(ctx, "order", ids[1], at(9, ""))
	after, _ := s.List(ctx, "order", ids[1], 10)
	if fmt.Sprint(numbers(after)) != "[n3 n4 n5]" {
		t.Fatalf("after the deleted cursor: %v", numbers(after))
	}
	rest, _ := s.List(ctx, "order", "", 10)
	if fmt.Sprint(numbers(rest)) != "[n1 n3 n4 n5]" {
		t.Fatalf("list with a deleted record: %v", numbers(rest))
	}

	for _, bad := range []string{"nope", unknown} {
		if _, err := s.List(ctx, "order", bad, 10); err != z0.ErrBadCursor {
			t.Errorf("cursor %q: %v, want ErrBadCursor", bad, err)
		}
	}
	empty, err := s.List(ctx, "order", ids[4], 10)
	if err != nil || empty == nil || len(empty) != 0 {
		t.Errorf("the last cursor: %v %v, want an empty non-nil list", empty, err)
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
			_, ok, err := s.Update(ctx, "order", id, z0.Record{"number": fmt.Sprintf("g%d", i)}, at(10+i, ""))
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
}
