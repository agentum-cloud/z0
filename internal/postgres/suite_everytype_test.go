// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres_test

import (
	"encoding/json"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
)

// samples holds two values of every type, written the way a client may write them (not always in the normal form).
// The two differ, and their order as text is not their order as values wherever the type has an order of its own.
// A new type needs its pair here: everyType fails without one.
var samples = map[model.Type][2]any{
	model.String:  {"éclair", "apple"},
	model.Int:     {json.Number("10"), json.Number("9")},
	model.Bool:    {true, false},
	model.Time:    {"2026-11-27T01:00:00-08:00", "2026-11-27T08:30:00Z"},
	model.Email:   {"A@Example.COM", "b@example.com"},
	model.Phone:   {"+84901234567", "+14155550100"},
	model.URL:     {"https://example.com/a", "https://example.com/b?x=1"},
	model.Domain:  {"Example.COM", "example.org"},
	model.Text:    {"line\nline", "other"},
	model.Date:    {"2026-02-28", "0001-01-01"},
	model.Decimal: {"12.5", "9.99"},
	model.IP:      {"2001:DB8::1", "10.0.0.1"},
	model.CIDR:    {"2001:DB8::/32", "10.0.0.0/8"},
	model.JSON: {map[string]any{"b": []any{json.Number("1e2"), json.Number("12.50"), json.Number("-0")}, "a": map[string]any{"z": true, "y": nil, "x": "é<&>"}},
		[]any{"s", json.Number("1234567890123456789012345678901234567890"), false}},
	model.Ref: {"3F2B8C1E-5D4A-4E9B-8A7C-1D2E3F4A5B6C", "0190a1b2-c3d4-4e5f-8a6b-7c8d9e0f1a2b"},
}

// specimen has one optional field of every type, v_<name of the type>; a Ref field names the specimen itself.
var specimen = func() model.Resource {
	r := model.Resource{Name: "specimen", Plural: "specimens"}
	for ty := range model.TypeCount {
		if ty == model.File {
			continue // its column holds the id of a row of z0_files (a foreign key), which the file tests of each store cover
		}
		if ty == model.Strings {
			continue // it is never stored: a resource that has one is refused (the Answer of a route is its only place)
		}
		f := model.Field{Name: "v_" + ty.String(), Type: ty, Optional: true}
		switch ty {
		case model.Decimal:
			f.Precision, f.Scale = 10, 2
		case model.Ref:
			f.Target = "specimen"
		}
		r.Fields = append(r.Fields, f)
	}
	return r
}()

// everyType proves each row of model.Types through the Store: a sample comes back as the normal form it was written in, and
// the order of a type that has one is the order Compare gives. A type with no sample fails.
func everyType(t *testing.T, s model.Store) {
	recs := [2]model.Record{{}, {}}
	for i, f := range specimen.Fields {
		pair, ok := samples[f.Type]
		if !ok {
			t.Errorf("type %v has no sample in the suite: add one to samples", f.Type)
			continue
		}
		for k, raw := range pair {
			if str, isStr := raw.(string); isStr {
				raw = model.NormalizeValue(specimen.Fields[i], str)
			}
			if f.Type == model.JSON {
				raw = model.NormalizeJSON(raw)
			}
			if !model.Types[f.Type].Check(raw) { // the handler checks the normal form
				t.Errorf("type %v: the model rejects its sample %v", f.Type, raw)
			}
			recs[k][f.Name] = raw
		}
	}
	if t.Failed() {
		return
	}
	for k := range recs {
		recs[k]["id"] = recs[k]["v_ref"] // the Ref names the record itself, so its target exists
		recs[k] = insert(t, s, "specimen", k+1, recs[k])
	}
	for _, f := range specimen.Fields {
		t.Run(f.Type.String(), func(t *testing.T) {
			for k, want := range recs {
				got, ok := get(t, s, "specimen", want["id"].(string))
				if !ok || !same(got[f.Name], want[f.Name]) {
					t.Errorf("sample %d came back as %v, written as %v", k, got[f.Name], want[f.Name])
				}
			}
			if !model.Types[f.Type].Ordered {
				return // no range and no Sort: there is no order of the Store to hold to Compare
			}
			c := model.Compare(f.Type, recs[0][f.Name], recs[1][f.Name])
			if c == 0 {
				t.Fatalf("the two samples of %v are equal", f.Type)
			}
			for _, desc := range []bool{false, true} {
				got := list(t, s, "specimen", model.Query{SortField: f.Name, SortType: f.Type, Desc: desc, Limit: 10})
				first := 0 // the index of the record that sorts first
				if c > 0 != desc {
					first = 1
				}
				if len(got) != 2 || got[0]["id"] != recs[first]["id"] {
					t.Errorf("sort by %s desc=%v: the Store gives %d records, %v first; Compare says record %d (%v)", f.Name, desc, len(got), got, first, recs[first][f.Name])
				}
			}
		})
	}
}

// unknownOp: a Filter with an Op that Ops has no row for is an error in every Store, not a guess.
func unknownOp(t *testing.T, s model.Store) {
	for _, op := range []model.Cmp{"", "has", "GT", "like"} {
		err := s.View(ctx, func(tx model.Tx) error {
			_, err := tx.List("order", model.Query{SortField: "created_at", SortType: model.Time, Limit: 1,
				Filters: []model.Where{flt("total", model.Int, op, json.Number("1"))}})
			return err
		})
		if err == nil {
			t.Errorf("a filter with the Op %q was accepted", op)
		}
	}
}
