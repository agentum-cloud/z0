// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
)

var item = model.Resource{Name: "Item", Fields: []model.Field{
	{Name: "name", Type: model.String},
	{Name: "owner", Type: model.Email, Optional: true},
	{Name: "state", Type: model.String, Default: "open", Enum: []string{"open", "shut"}},
	{Name: "count", Type: model.Int, Optional: true},
}}

// TestPrepare drives the rules of a body with no HTTP: system fields dropped, values
// normalized, defaults given, then every fault listed in field order, unknown members last.
func TestPrepare(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		rec   model.Record
		patch bool
		want  model.Record // the record after Prepare when it passes
		codes []string     // field/code pairs of the faults, when it fails
	}{
		"whole record": {
			rec:  model.Record{"id": "x", "version": 9, "name": "a", "owner": "Ann@Example.COM"},
			want: model.Record{"name": "a", "owner": "ann@example.com", "state": "open"},
		},
		"patch is not checked or defaulted": {
			rec: model.Record{"owner": "Ann@Example.COM", "bogus": 1}, patch: true,
			want: model.Record{"owner": "ann@example.com", "bogus": 1},
		},
		"every fault at once": {
			rec:   model.Record{"state": "gone", "count": "many", "zeta": 1, "alpha": 2},
			codes: []string{"/name required", "/state not_in_enum", "/count wrong_type", "/alpha unknown_field", "/zeta unknown_field"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			err := Prepare(item, tc.rec, tc.patch)
			if tc.codes == nil {
				if err != nil || !reflect.DeepEqual(tc.rec, tc.want) {
					t.Fatalf("got %v, %v; want %v", tc.rec, err, tc.want)
				}
				return
			}
			inv, ok := errors.AsType[*Invalid](err)
			if !ok {
				t.Fatalf("error %v is not *Invalid", err)
			}
			var got []string
			for _, fe := range inv.Errs {
				got = append(got, fe.Field+" "+fe.Code)
			}
			if !reflect.DeepEqual(got, tc.codes) {
				t.Errorf("faults %q, want %q", got, tc.codes)
			}
			if inv.Msg != "5 fields are invalid; see errors" {
				t.Errorf("msg %q", inv.Msg)
			}
		})
	}
}

// A value that is not in the Record form of its field's type is one wrong_type at the field, whatever its shape, and never a panic: a record
// with one is not stored, so a condition never judges it.
func TestCheckRefusesAValueOfAnotherShape(t *testing.T) {
	t.Parallel()
	typed := model.Resource{Name: "typed", Fields: []model.Field{
		{Name: "s", Type: model.String, Optional: true}, {Name: "amount", Type: model.Decimal, Precision: 10, Scale: 2, Optional: true}, {Name: "n", Type: model.Int, Optional: true},
		{Name: "at", Type: model.Time, Optional: true}, {Name: "b", Type: model.Bool, Optional: true}, {Name: "d", Type: model.Date, Optional: true},
	}}
	for _, rec := range []model.Record{
		{"amount": 1.5}, {"amount": "abc"}, {"amount": []any{"1"}}, {"amount": true},
		{"n": 1}, {"n": float64(1)}, {"n": "1"}, {"n": 1.5},
		{"at": time.Now()}, {"at": "yesterday"}, {"at": 5},
		{"s": []any{"x"}}, {"s": 5}, {"s": map[string]any{}},
		{"b": "true"}, {"b": 1},
		{"d": 5}, {"d": "2026-13-45"},
	} {
		inv, ok := errors.AsType[*Invalid](Check(typed, rec))
		if !ok || len(inv.Errs) != 1 || inv.Errs[0].Code != model.CodeWrongType || rec[strings.TrimPrefix(inv.Errs[0].Field, "/")] == nil {
			t.Errorf("%v: %+v, want one wrong_type at the field", rec, inv)
		}
	}
	if err := Check(typed, model.Record{"s": "x", "amount": "1.50", "n": json.Number("7"), "at": "2026-12-01T00:00:00Z", "b": true, "d": "2026-12-01"}); err != nil {
		t.Errorf("a record in the Record form: %v", err)
	}
}

// TestCheckOneFaultMessage: a single fault is its own sentence.
func TestCheckOneFaultMessage(t *testing.T) {
	t.Parallel()
	err := Check(item, model.Record{"name": "a", "state": "open", "extra": true})
	if err == nil || err.Error() != `unknown field "extra"` {
		t.Errorf("got %v", err)
	}
}

// TestFaultsAreCappedAt20: a body of many unknown members lists the first 20
// and counts the rest, so the problem document stays small.
func TestFaultsAreCappedAt20(t *testing.T) {
	t.Parallel()
	rec := model.Record{"name": "a"}
	for i := range 50000 {
		rec[fmt.Sprintf("x%05d", i)] = i
	}
	var inv *Invalid
	if err := Prepare(item, rec, false); !errors.As(err, &inv) {
		t.Fatalf("got %v, want *Invalid", err)
	}
	if len(inv.Errs) != 20 || !strings.HasPrefix(inv.Msg, "50000 fields are invalid") {
		t.Errorf("%d errors, message %q", len(inv.Errs), inv.Msg)
	}
}

// An Int is written as its number, so a value is stored and read back as the same text; what is no Int stays, for Check to refuse.
func TestPrepareWritesAnIntAsItsNumber(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{"-0": "0", "+1": "1", "007": "7", "-7": "-7", "0": "0", "1e0": "1e0", "1.5": "1.5"} {
		rec := model.Record{"name": "n", "count": json.Number(in)}
		err := Prepare(item, rec, false)
		if got := rec["count"].(json.Number); string(got) != want {
			t.Errorf("count %s: kept as %s, want %s", in, got, want)
		}
		if bad := in == "1e0" || in == "1.5"; (err != nil) != bad {
			t.Errorf("count %s: Prepare = %v, want refused: %v", in, err, bad)
		}
	}
}
