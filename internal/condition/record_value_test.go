// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package condition

import (
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
)

// saleFields are the fields of a sale as a condition reads them: two numbers, a text, a time and a Secret.
var saleFields = []Field{{Name: "qty", Kind: "int"}, {Name: "price", Kind: "decimal", Scale: 2}, {Name: "title", Kind: "string"},
	{Name: "start", Kind: "time"}, {Name: "end", Kind: "time"}, {Name: "pin", Kind: "string", Secret: true}}

// A generated value reads its own record alone: each $record.f is the open term of the record (ExprOuter), and anything a request, a clock,
// another row or Go alone gives is a fault of the bind.
func TestARecordValueReadsItsRecordAlone(t *testing.T) {
	t.Parallel()
	v, err := ParseValue([]byte(`{"*":[{"ref":"$record.qty"},{"ref":"$record.price"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	e, kind, err := RecordValue(v, saleFields)
	if err != nil || kind != "decimal" || e.Op != model.ExprMul || e.Args[0].Op != model.ExprOuter || e.Args[0].Field != "qty" || e.Args[1].Field != "price" {
		t.Fatalf("qty * price: %+v %q %v, want the product of the two fields of the record", e, kind, err)
	}
	if _, kind, err := RecordValue(Value{Kind: Literal, Text: "x", Str: true}, saleFields); err != nil || kind != "string" {
		t.Errorf("a literal: %q %v", kind, err)
	}
	for name, c := range map[string]struct{ doc, want string }{ // want: the first fault, the record-only check's where it has one
		"the actor":       {`{"ref":"$actor.id"}`, "$actor.id is no $record.f"},
		"the request":     {`{"concat":[{"ref":"$request.action"},"x"]}`, "$request.action is no $record.f"},
		"an input":        {`{"+":[{"ref":"$input.n"},1]}`, "$input.n is no $record.f"},
		"the old record":  {`{"ref":"$old.qty"}`, "$old.qty is no $record.f"},
		"the new record":  {`{"ref":"$new.qty"}`, "$new.qty is no $record.f"},
		"now":             {`{"now":"0s"}`, "IMMUTABLE"},
		"a set":           {`{"size":{"set":["a"]}}`, "a set is no value of a column"},
		"a fold":          {`{"concat":[{"fold":[{"ref":"$record.title"}]},"x"]}`, "fold is computed by Go alone: PostgreSQL"},
		"a closed fold":   {`{"concat":[{"fold":["X"]},{"ref":"$record.title"}]}`, "fold is computed by Go alone: PostgreSQL"},
		"a closed date":   {`{"date":["2026-01-01T00:00:00Z","UTC"]}`, "date is computed by Go alone: PostgreSQL"},
		"a Secret":        {`{"concat":[{"ref":"$record.pin"},"x"]}`, "Secret"},
		"no such field":   {`{"ref":"$record.nothing"}`, "not a field of the record judged"},
		"a kind mismatch": {`{"+":[{"ref":"$record.title"},1]}`, "computes with numbers"},
	} {
		v, err := ParseValue([]byte(c.doc))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if _, _, err := RecordValue(v, saleFields); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want the fault %q", name, err, c.want)
		}
	}
	// the reads of records, which only an input's value parses: a value made in Go is refused all the same
	for _, v := range []Value{{Kind: Aggregate, Fn: "count", Resource: "sale"}, {Kind: Values, Fn: "values", Resource: "sale", Field: "qty"},
		{Kind: Path, Fn: "path", Resource: "sale", Field: "qty", Args: []Value{{Kind: Nil}}}, {Kind: Items}} {
		if _, _, err := RecordValue(v, saleFields); err == nil || !strings.Contains(err.Error(), "no read of records") {
			t.Errorf("%+v: %v, want the refusal of a read", v, err)
		}
	}
}

// A CHECK reads the record as a generated value does: a bare name and $record.f are the fields of the row; a slot of the request, a set
// comparison and a Secret are faults.
func TestARecordNodeReadsItsRecordAlone(t *testing.T) {
	t.Parallel()
	node := func(doc string) Node {
		t.Helper()
		n, err := ParseNode([]byte(doc))
		if err != nil {
			t.Fatalf("%s: %v", doc, err)
		}
		return n
	}
	c, err := RecordNode(node(`{"all":[{"field":"qty","gt":0},{"field":"end","gte":{"ref":"$record.start"}},{"field":"$record.qty","lt":100}]}`), saleFields)
	if err != nil {
		t.Fatal(err)
	}
	if _, constant := model.ConstOf(c); constant {
		t.Fatalf("the check folded to a constant: %v", c)
	}
	for name, c := range map[string]struct{ doc, want string }{
		"the actor":         {`{"field":"$actor.id","eq":"x"}`, "$actor.id is no $record.f"},
		"the request":       {`{"field":"qty","eq":{"ref":"$request.n"}}`, "$request.n is no $record.f"},
		"now":               {`{"field":"start","lt":{"now":"0s"}}`, "IMMUTABLE"},
		"a set comparison":  {`{"field":"title","intersects":"a"}`, "intersects reads a set"},
		"a Secret":          {`{"field":"pin","eq":"1"}`, "Secret"},
		"a nested fault":    {`{"not":{"any":[{"field":"qty","gt":0},{"field":"$new.qty","gt":0}]}}`, "$new.qty is no $record.f"},
		"has of a set slot": {`{"field":"$record.title","has":"a"}`, "has reads a set"},
		"lacks":             {`{"field":"$record.title","lacks":"a"}`, "lacks reads a set"},
		"inside an all":     {`{"all":[{"field":"qty","gt":0},{"field":"$actor.id","eq":"x"}]}`, "$actor.id is no $record.f"},
	} {
		if _, err := RecordNode(node(c.doc), saleFields); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want the fault %q", name, err, c.want)
		}
	}
}
