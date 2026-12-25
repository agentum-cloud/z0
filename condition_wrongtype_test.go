// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/agentum-cloud/z0"
)

// A Typed is a schema with one field of each kind a value can be of the wrong shape for.
type Typed struct{ z0.Schema }

func (Typed) Fields() []z0.Field {
	return []z0.Field{
		z0.String("s").Optional(), z0.Decimal("amount", 10, 2).Optional(), z0.Int("n").Optional(),
		z0.Time("at").Optional(), z0.Bool("b").Optional(), z0.Date("d").Optional(),
	}
}

func typedInfos() []z0.FieldInfo {
	var out []z0.FieldInfo
	for _, f := range (Typed{}).Fields() {
		out = append(out, f.Info())
	}
	return out
}

// Match, Bind and Check answer a value that is not of its field's type with an error, whatever the shape of the value, and never panic.
func TestWrongTypedValuesAreErrorsAndNeverPanics(t *testing.T) {
	t.Parallel()
	wrong := []map[string]any{
		{"amount": 1.5}, {"amount": "abc"}, {"amount": []any{"1"}}, {"amount": true},
		{"n": 1}, {"n": float64(1)}, {"n": "1"}, {"n": 1.5},
		{"at": time.Now()}, {"at": "yesterday"}, {"at": 5},
		{"s": []any{"x"}}, {"s": 5}, {"s": map[string]any{}},
		{"b": "true"}, {"b": 1},
		{"d": 5}, {"d": "2026-13-45"},
	}
	for _, rec := range wrong {
		if ok, err := z0.Match(Typed{}, z0.Eq("s", "x"), rec); err == nil || ok {
			t.Errorf("Match of %v: %v %v, want an error", rec, ok, err)
		}
	}
	if ok, err := z0.Match(Typed{}, z0.Eq("s", "x"), map[string]any{"s": "x", "amount": "1.50", "n": json.Number("7"), "at": "2026-12-01T00:00:00Z", "b": true, "d": "2026-12-01"}); err != nil || !ok {
		t.Errorf("a record in the Record form: %v %v", ok, err)
	}
	for name, v := range map[string]any{"created_by": time.Now(), "version": "x", "created_at": time.Now(), "id": 5, "deleted_at": 5} { // a system field of another shape: an error that names it (18.30, D74: no recover)
		if ok, err := z0.Match(Typed{}, z0.Eq("created_by", "x"), map[string]any{name: v}); err == nil || ok || !strings.Contains(err.Error(), `"`+name+`"`) {
			t.Errorf("Match of a record whose %s is a %T: %v %v, want an error that names the field", name, v, ok, err)
		}
	}

	// A slot record of another shape than its field's: Bind refuses or reads it as the value it is, and never panics.
	for _, f := range []struct{ field, doc string }{
		{"amount", `{"field": "amount", "gt": {"ref": "$actor.amount"}}`},
		{"n", `{"field": "n", "gt": {"ref": "$actor.n"}}`},
		{"at", `{"field": "at", "gt": {"ref": "$actor.at"}}`},
		{"s", `{"field": "s", "eq": {"ref": "$actor.s"}}`},
		{"b", `{"field": "b", "eq": {"ref": "$actor.b"}}`},
	} {
		c, err := z0.ParseCondition([]byte(f.doc))
		if err != nil {
			t.Fatal(err)
		}
		for _, v := range []any{1.5, "abc", []any{"x"}, map[string]any{"a": 1}, time.Time{}, struct{}{}, float32(1)} {
			env := z0.Env{At: time.Now(), Slots: map[string]z0.Slot{
				z0.SubjectSlot: {Fields: typedInfos()},
				"actor":        {Fields: typedInfos(), Rec: map[string]any{f.field: v}},
			}}
			func() {
				defer func() {
					if r := recover(); r != nil {
						t.Errorf("Bind of %s with %T %v panics: %v", f.doc, v, v, r)
					}
				}()
				flt, err := c.Bind(env)
				if err == nil { // a shape the field's kind reads (a string for a text field): the filter must still be judgeable
					if _, err := z0.Match(Typed{}, flt, map[string]any{}); err != nil {
						t.Errorf("Bind of %s with %T %v gave a filter that does not judge: %v", f.doc, v, v, err)
					}
				}
			}()
		}
	}
	// Check of literals of the wrong kind.
	for _, doc := range []string{
		`{"field": "amount", "gt": "abc"}`, `{"field": "amount", "gt": 1.555}`, `{"field": "n", "eq": 1.5}`, `{"field": "n", "eq": "1"}`,
		`{"field": "at", "gt": 5}`, `{"field": "at", "gt": "yesterday"}`, `{"field": "b", "eq": "true"}`, `{"field": "d", "eq": 5}`,
		`{"field": "s", "eq": 5}`, `{"field": "s", "gt": "a"}`,
	} {
		c, err := z0.ParseCondition([]byte(doc))
		if err != nil {
			t.Fatalf("%s: %v", doc, err)
		}
		if err := c.Check(z0.Decl{z0.SubjectSlot: typedInfos()}); err == nil {
			t.Errorf("Check accepts %s", doc)
		}
	}
}
