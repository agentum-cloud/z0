// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/migrate"
)

// Entry has one field of each of Text, Date, Decimal, IP and CIDR; its DDL is testdata/entry.sql.
type Entry struct{ Schema }

func (Entry) Fields() []Field {
	return []Field{
		Text("memo").Optional(),
		Date("day").Filter().Sort(),
		Decimal("price", 10, 2).Filter().Sort(),
		IP("addr").Optional().Filter(),
		CIDR("net").Optional().Filter(),
	}
}

func TestEntryDDLGolden(t *testing.T) {
	t.Parallel()
	rs, err := resources([]Interface{Entry{}})
	if err != nil {
		t.Fatal(err)
	}
	got, err := migrate.DDL(rs)
	if err != nil {
		t.Fatal(err)
	}
	const golden = "testdata/entry.sql"
	if *update {
		if err := os.WriteFile(golden, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatal(err)
	}
	if got != string(want) {
		t.Fatalf("DDL differs from %s; rerun with -update and review the diff", golden)
	}
}

func TestTheNewTypesThroughTheAPI(t *testing.T) {
	t.Parallel()
	h := handlerFor(t, []Interface{Entry{}})
	entry := func(extra string) string { return `{"day":"2026-02-28","price":"1.00"` + extra + `}` }
	for _, c := range []struct {
		what, body string
		code       int
	}{
		{"a Text of 1 MiB", entry(`,"memo":"` + strings.Repeat("x", 1<<20) + `"`), 201},
		{"a Text of 1 MiB and one more", entry(`,"memo":"` + strings.Repeat("x", 1<<20+1) + `"`), 400},
		{"a Text with newlines", entry(`,"memo":"a\nb\tc"`), 201},
		{"a Text with a NUL", entry(`,"memo":"a\u0000b"`), 400},
		{"a day", `{"day":"2026-02-28","price":"1"}`, 201},
		{"a day that is not there", `{"day":"2026-02-29","price":"1"}`, 400},
		{"a day with a time", `{"day":"2026-02-28T00:00:00Z","price":"1"}`, 400},
		{"a day with a zone", `{"day":"2026-02-28+07:00","price":"1"}`, 400},
		{"a day of year 0", `{"day":"0000-01-01","price":"1"}`, 400},
		{"a price at the precision", `{"day":"2026-02-28","price":"99999999.99"}`, 201},
		{"a price over the precision", `{"day":"2026-02-28","price":"100000000.00"}`, 400},
		{"a price over the scale", `{"day":"2026-02-28","price":"12.505"}`, 400},
		{"a price with zeros over the scale", `{"day":"2026-02-28","price":"12.500"}`, 201},
		{"a price as a number", `{"day":"2026-02-28","price":12.5}`, 400},
		{"a price in exponent form", `{"day":"2026-02-28","price":"1e2"}`, 400},
		{"a mapped address", entry(`,"addr":"::ffff:1.2.3.4"`), 201},
		{"an address", entry(`,"addr":"10.0.0.1"`), 201},
		{"an address with a prefix", entry(`,"addr":"10.0.0.1/8"`), 400},
		{"an address with a zone", entry(`,"addr":"fe80::1%eth0"`), 400},
		{"a network", entry(`,"net":"10.0.0.0/8"`), 201},
		{"a network with host bits", entry(`,"net":"10.0.0.1/8"`), 400},
		{"a network that is an address", entry(`,"net":"10.0.0.1"`), 400},
	} {
		if w := call(h, "POST", "/entries", c.body); w.Code != c.code {
			t.Errorf("%s: %d %.200s, want %d", c.what, w.Code, w.Body, c.code)
		}
	}

	// the forms that come back
	w := call(h, "POST", "/entries", `{"day":"2026-03-01","price":"-0","addr":"2001:DB8:0:0::1","net":"2001:DB8::/32"}`)
	if w.Code != 201 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	var got map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	for k, want := range map[string]string{"price": "0.00", "addr": "2001:db8::1", "net": "2001:db8::/32", "day": "2026-03-01"} {
		if got[k] != want {
			t.Errorf("%s came back as %v, want %q", k, got[k], want)
		}
	}
	if w := call(h, "POST", "/entries", `{"day":"2026-03-01","price":"12.5"}`); !strings.Contains(w.Body.String(), `"12.50"`) {
		t.Errorf("a price of 12.5 comes back as %s, want 12.50", w.Body)
	}

	// filters and sort
	count := func(query string) int {
		t.Helper()
		w := call(h, "GET", "/entries?"+query, "")
		if w.Code != 200 {
			t.Fatalf("GET ?%s: %d %.200s", query, w.Code, w.Body)
		}
		var doc struct {
			Items []json.RawMessage `json:"items"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &doc); err != nil {
			t.Fatal(err)
		}
		return len(doc.Items)
	}
	if n := count("price_gt=12"); n != 3 { // 99999999.99, 12.500 (12.50) and the 12.50 of the last create
		t.Errorf("price_gt=12: %d records", n)
	}
	if n := count("price=12.5"); n != 2 {
		t.Errorf("price=12.5: %d records", n)
	}
	if n := count("day_lt=2026-03-01"); n != 8 { // the day 2026-02-28 of every create but the last two
		t.Errorf("day_lt=2026-03-01: %d records", n)
	}
	if n := count("addr=::ffff:1.2.3.4"); n != 1 {
		t.Errorf("addr=::ffff:1.2.3.4: %d records", n)
	}
	if n := count("net=10.0.0.0/8"); n != 1 {
		t.Errorf("net=10.0.0.0/8: %d records", n)
	}
	for _, q := range []string{"day_lt=2026-03-01T00:00:00Z", "price_gt=1e2", "price_gt=abc", "addr_gt=10.0.0.1", "net=10.0.0.1/8", "memo=x"} {
		if w := call(h, "GET", "/entries?"+q, ""); w.Code != 400 {
			t.Errorf("?%s: %d, want 400", q, w.Code)
		}
	}
	for _, q := range []string{"sort=price", "sort=-price", "sort=day", "sort=-day"} {
		if w := call(h, "GET", "/entries?"+q, ""); w.Code != 200 {
			t.Errorf("?%s: %d %.200s", q, w.Code, w.Body)
		}
	}
}

//testhygiene:serial writes oneField, package state other tests share
func TestATextHasNoIndex(t *testing.T) {
	for _, f := range []Field{Text("a").Unique(), Text("a").Sort(), Text("a").MaxLen(2 << 20).Unique(), Decimal("a", 0, 0), Decimal("a", 5, 6), Decimal("a", 1001, 0), String("a").Min(1).MaxLen(5)} {
		oneField = f
		if _, err := resources([]Interface{one{}}); err == nil {
			t.Errorf("%#v: no error", f)
		}
	}
	for _, f := range []Field{Text("a").Filter(), Decimal("a", 5, 5), Decimal("a", 1, 0)} {
		oneField = f
		if _, err := resources([]Interface{one{}}); err != nil {
			t.Errorf("%v: %v", f, err)
		}
	}
}

// one is a schema of one field.
// one is a schema of oneField; resources makes a value of it, so the field comes by a variable.
type one struct{ Schema }

var oneField Field

func (one) Fields() []Field { return []Field{oneField} }
