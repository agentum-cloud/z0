// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

//go:build s157todo

package apptest

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0"
)

type Order struct{ z0.Schema }

func (Order) Writers() bool { return true }
func (Order) Fields() []z0.Field {
	return []z0.Field{
		z0.Enum("status").Values("new", "paid").Default("new").Strict().Filter(),
		z0.Int("amount").Optional(),
		z0.String("note").MaxLen(100).Optional(),
		z0.Decimal("price", 10, 2).Optional(),
		z0.Bool("rush").Optional(),
	}
}
func (Order) Moves() []z0.Move { return []z0.Move{z0.MoveTo("pay", "status", "paid").From("new")} }

// Tag keeps no writers.
type Tag struct{ z0.Schema }

// Policy is the Go rule of an app that has not moved Tag to data: everyone may do everything.
func (Tag) Policy() z0.Rule {
	return func(context.Context, z0.Reader, z0.Request) (z0.Decision, error) { return z0.Allow(), nil }
}

func (Tag) Fields() []z0.Field { return []z0.Field{z0.String("label").MaxLen(20)} }

// Membership is a resource that points at an order: the related records an exists cell asks.
type Membership struct{ z0.Schema }

func (Membership) Fields() []z0.Field { return []z0.Field{z0.String("role").MaxLen(20)} }
func (Membership) Edges() []z0.Edge   { return []z0.Edge{z0.To("order", Order{})} }

func catalogue(t *testing.T) Catalogue {
	t.Helper()
	cat, err := NewCatalogue([]z0.Interface{Order{}, Tag{}, Membership{}})
	if err != nil {
		t.Fatal(err)
	}
	return cat
}

const rows = `[
 {"key":"own","when":{"all":[{"field":"created_by","eq":{"ref":"$actor.id"}}]},"then":{"effect":"allow"}},
 {"key":"small","when":{"all":[{"field":"$request.action","in":["get","list","update"]},{"field":"amount","gte":0},{"field":"amount","lte":500}]},"then":{"effect":"allow","fields":["note"]}},
 {"key":"not-person","when":{"all":[{"field":"$request.action","eq":"pay"},{"field":"$request.kind","ne":"person"}]},"then":{"effect":"deny"}},
 {"key":"four-eyes","when":{"all":[{"field":"$request.action","in":["pay"]},{"any":[{"field":"$request.writers","has":{"ref":"$actor.writer"}},{"field":"$request.writers","has":{"ref":"$actor.writer_via"}}]}]},"then":{"effect":"deny"}}]`

// golden is the permission table of order with the rows given.
func golden(rows string) string {
	return fmt.Sprintf(`{"hit":"PRIORITY","outputs":%s,"rows":%s}`, outputsJSON, rows)
}

var goldenDoc = golden(rows)

// refused says the table of order is refused with a fault of code at a pointer that starts with ptr.
func refused(t *testing.T, doc string, cat Catalogue, code, ptr string) {
	t.Helper()
	refusedOn(t, "order", doc, cat, code, ptr)
}

// refusedOn is refused for the table of res.
func refusedOn(t *testing.T, res, doc string, cat Catalogue, code, ptr string) {
	t.Helper()
	err := checkOnly(cat, res, doc)
	var pe *Error
	if !errors.As(err, &pe) {
		t.Fatalf("want a %s fault at %s, got %v", code, ptr, err)
	}
	for _, f := range pe.Faults {
		if f.Code == code && strings.HasPrefix(f.Pointer, ptr) {
			return
		}
	}
	t.Fatalf("want a %s fault at %s, got %v", code, ptr, err)
}

func replace(old, new string) string {
	if !strings.Contains(goldenDoc, old) {
		panic("no " + old)
	}
	return strings.Replace(goldenDoc, old, new, 1)
}

func TestDocumentGoldenIsValid(t *testing.T) {
	d := checked(t, catalogue(t), "order", goldenDoc)
	if len(d.Rows) != 4 || d.Rows[1].Then.Fields[0] != "note" {
		t.Fatalf("read wrong: %+v", d)
	}
}

func TestDocumentStrictDecoder(t *testing.T) {
	cat := catalogue(t)
	when := "/rows/0/when"
	for name, c := range map[string]struct{ doc, code, ptr string }{
		"unknown at the top":         {replace(`"hit":"PRIORITY"`, `"hit":"PRIORITY","x":1`), FaultUnknown, "/x"},
		"unknown in a row":           {replace(`"key":"own",`, `"key":"own","colour":"red",`), FaultUnknown, "/rows/0/colour"},
		"unknown in a value":         {replace(`{"ref":"$actor.id"}`, `{"ref":"$actor.id","x":1}`), FaultBadValue, when},
		"repeated member":            {replace(`"key":"own",`, `"key":"own","key":"again",`), FaultDuplicate, "/rows/0/key"},
		"not json":                   {`{"hit":`, FaultSyntax, ""},
		"data after the document":    {goldenDoc + ` {}`, FaultSyntax, ""},
		"an atom with two operators": {replace(`{"field":"created_by","eq":{"ref":"$actor.id"}}`, `{"field":"created_by","eq":"a","in":["b"]}`), FaultBadValue, when},
		"an atom with like":          {replace(`{"field":"created_by","eq":{"ref":"$actor.id"}}`, `{"field":"created_by","like":"a%"}`), FaultBadValue, when},
		"an atom with is_null":       {replace(`{"field":"created_by","eq":{"ref":"$actor.id"}}`, `{"field":"created_by","is_null":true}`), FaultBadValue, when},
		"a field of no resource":     {replace(`"field":"created_by"`, `"field":"nobody"`), FaultUnknownName, when},
		"mode on a row":              {replace(`{"key":"own",`, `{"key":"own","mode":"audit",`), FaultUnknown, "/rows/0/mode"},
		"fields on a deny row":       {replace(`{"field":"$request.kind","ne":"person"}]},"then":{"effect":"deny"}`, `{"field":"$request.kind","ne":"person"}]},"then":{"effect":"deny","fields":["note"]}`), FaultBadValue, "/rows/2/then/fields"},
		"a row key twice":            {replace(`"key":"small"`, `"key":"own"`), FaultDuplicateKey, "/rows/1/key"},
		"a bad key":                  {replace(`"key":"own"`, `"key":"Own One"`), FaultBadValue, "/rows/0/key"},
		"an effect of maybe":         {replace(`"then":{"effect":"allow"}},`, `"then":{"effect":"maybe"}},`), FaultBadValue, "/rows/0/then/effect"},
		"an in of no value":          {replace(`["get","list","update"]`, `[]`), FaultBadValue, "/rows/1/when"},
		"a list as a value":          {replace(`"eq":"pay"`, `"eq":["pay"]`), FaultBadValue, "/rows/2/when"},
		"no outputs":                 {replace(`"outputs":`, `"outs":`), FaultRequired, "/outputs"},
		"another hit policy":         {replace(`"hit":"PRIORITY"`, `"hit":"FIRST"`), FaultBadValue, "/hit"},
	} {
		t.Run(name, func(t *testing.T) { refused(t, c.doc, cat, c.code, c.ptr) })
	}
}

func TestDocumentNamesAreThoseOfTheRunningCatalogue(t *testing.T) {
	cat := catalogue(t)
	refusedOn(t, "nothing", goldenDoc, cat, FaultUnknownName, "") // a resource
	for name, c := range map[string]struct{ doc, code, ptr string }{
		"a record field":       {replace(`"field":"amount"`, `"field":"nothing"`), FaultUnknownName, "/rows/1/when"},
		"a request field":      {replace(`"$request.kind"`, `"$request.nothing"`), FaultUnknownName, "/rows/2/when"},
		"an action":            {replace(`["get","list","update"]`, `["get","list","explode"]`), FaultBadValue, "/rows/1/when"},
		"a kind":               {replace(`"ne":"person"`, `"ne":"robot"`), FaultBadValue, "/rows/2/when"},
		"a value of an enum":   {replace(`{"field":"$request.kind","ne":"person"}`, `{"field":"$request.kind","eq":"person"},{"field":"status","in":["shipped"]}`), FaultBadValue, "/rows/2/when"},
		"a field to patch":     {replace(`"fields":["note"]`, `"fields":["nothing"]`), FaultUnknownName, "/rows/1/then/fields/0"},
		"a system field patch": {replace(`"fields":["note"]`, `"fields":["created_by"]`), FaultUnknownName, "/rows/1/then/fields/0"},
	} {
		t.Run(name, func(t *testing.T) { refused(t, c.doc, cat, c.code, c.ptr) })
	}
}

func TestDocumentAtomsSuitTheirFields(t *testing.T) {
	cat := catalogue(t)
	own := `{"field":"created_by","eq":{"ref":"$actor.id"}}`
	for name, c := range map[string]struct{ doc, code, ptr string }{
		"lt on text":                    {replace(own, `{"field":"created_by","lt":"a"}`), FaultBadValue, "/rows/0/when"},
		"gte on an enum":                {replace(`{"field":"$request.kind","ne":"person"}`, `{"field":"status","gte":"a"}`), FaultBadValue, "/rows/2/when"},
		"a reference of the wrong kind": {replace(`{"field":"amount","gte":0}`, `{"field":"amount","eq":{"ref":"$actor.id"}}`), FaultBadValue, "/rows/1/when"},
		"a literal of the wrong kind":   {replace(`{"field":"amount","gte":0}`, `{"field":"amount","eq":"many"}`), FaultBadValue, "/rows/1/when"},
		"an unknown reference":          {replace(`"$actor.id"`, `"$actor.nothing"`), FaultBadValue, "/rows/0/when"},
		"has off a set":                 {replace(own, `{"field":"created_by","has":"a"}`), FaultBadValue, "/rows/0/when"},
		"eq on the writers":             {replace(own, `{"field":"$request.writers","eq":"a"}`), FaultBadValue, "/rows/0/when"},
	} {
		t.Run(name, func(t *testing.T) { refused(t, c.doc, cat, c.code, c.ptr) })
	}
}

func TestDocumentTheWritersAreOnAResourceThatKeepsWriters(t *testing.T) {
	row := `[{"key":"r","when":{"field":"$request.writers","has":{"ref":"$actor.writer"}},"then":{"effect":"deny"}}]`
	refusedOn(t, "tag", golden(row), catalogue(t), FaultUnknownName, "/rows/0/when")
}

// goldenIn is golden with the inputs of its table.
func goldenIn(inputs, rows string) string {
	return strings.Replace(golden(rows), `"hit":"PRIORITY",`, `"hit":"PRIORITY","inputs":`+inputs+",", 1)
}

func TestDocumentBoundsAreRefusedAtSave(t *testing.T) {
	cat := catalogue(t)
	n := func(k int, f string) string {
		var s []string
		for i := range k {
			s = append(s, fmt.Sprintf(f, i))
		}
		return "[" + strings.Join(s, ",") + "]"
	}
	row := `{"key":"r%d","then":{"effect":"allow"}}`
	refused(t, golden(n(65, row)), cat, FaultTooMany, "/rows")
	// 20 rows of 3 atoms: 20*4+2 = 82 conditions
	wide := `{"key":"r%d","when":{"all":[{"field":"$request.action","in":["get","list"]},{"field":"$request.kind","eq":"person"},{"field":"rush","eq":true}]},"then":{"effect":"allow"}}`
	refused(t, golden(n(20, wide)), cat, FaultTooMany, "/rows")
	refused(t, replace(`"key":"own"`, `"key":"`+strings.Repeat("x", MaxDocument)+`"`), cat, FaultTooLong, "")
}

// Vault is a resource with a Secret field and a JSON field: a row may test neither.
type Vault struct{ z0.Schema }

func (Vault) Fields() []z0.Field {
	return []z0.Field{z0.String("name").MaxLen(20), z0.String("pin").MaxLen(20).Secret(), z0.JSON("blob").Optional()}
}

func TestDocumentASecretAndAJSONFieldAreNotColumns(t *testing.T) {
	cat, err := NewCatalogue([]z0.Interface{Vault{}})
	if err != nil {
		t.Fatal(err)
	}
	f := cat["vault"].Fields
	if _, ok := f["pin"]; ok {
		t.Fatal("a Secret field is a column")
	}
	if _, ok := f["blob"]; ok {
		t.Fatal("a JSON field is a column")
	}
	if _, ok := f["name"]; !ok {
		t.Fatal("name is not")
	}
}

func TestDocumentAnEffectIsRequired(t *testing.T) {
	cat := catalogue(t)
	refused(t, replace(`,"then":{"effect":"allow"}},
 {"key":"small"`, `},
 {"key":"small"`), cat, FaultRequired, "/rows/0/then")
}

func TestDocumentTheConditionBoundIsExact(t *testing.T) {
	cat := catalogue(t)
	n := func(k int) string {
		var s []string
		for i := range k {
			s = append(s, fmt.Sprintf(`{"key":"r%d","when":{"all":[{"field":"$request.action","in":["get","list"]}]},"then":{"effect":"allow"}}`, i))
		}
		return "[" + strings.Join(s, ",") + "]"
	}
	err := checkOnly(cat, "order", golden(n(31))) // 31 rows of 2 conditions, the Any and the Unless: 64
	if err != nil {
		t.Fatalf("64 conditions are within the bound: %v", err)
	}
	refused(t, golden(n(32)), cat, FaultTooMany, "/rows")
}

func TestDocumentARequestAnonymousFieldTakesABoolean(t *testing.T) {
	cat := catalogue(t)
	row := func(atom string) string {
		return `[{"key":"r","when":` + atom + `,"then":{"effect":"deny"}}]`
	}
	err := checkOnly(cat, "order", golden(row(`{"field":"$request.anonymous","eq":false}`)))
	if err != nil {
		t.Fatal(err)
	}
	refused(t, golden(row(`{"field":"$request.anonymous","eq":"maybe"}`)), cat, FaultBadValue, "/rows/0/when")
}

func TestDocumentTheListOfFaultsIsBounded(t *testing.T) {
	var rs []string
	for i := range 60 {
		rs = append(rs, fmt.Sprintf(`{"key":"r%d","then":{"effect":"allow"},"x":1,"y":2}`, i))
	}
	err := checkOnly(catalogue(t), "order", golden("["+strings.Join(rs, ",")+"]"))
	var pe *Error
	if !errors.As(err, &pe) || len(pe.Faults) != MaxFaults+1 || pe.Faults[MaxFaults].Code != FaultTooManyFaults {
		t.Fatalf("%d faults, want %d and the marker: %v", len(pe.Faults), MaxFaults+1, err)
	}
	var many []string
	for range 4000 { // 130,000 faults of one flat array used to be listed whole
		many = append(many, `{"x":1}`)
	}
	err = checkOnly(catalogue(t), "order", golden("["+strings.Join(many, ",")+"]"))
	if !errors.As(err, &pe) || len(pe.Faults) > MaxFaults+1 {
		t.Fatalf("%d faults", len(pe.Faults))
	}
}

// count is the input of a table that counts the records of a resource that name the record judged by a reference.
func count(resource, ref, field string, value any) string {
	where := fmt.Sprintf(`{"all":[{"field":%q,"eq":{"ref":"$record.id"}},{"field":%q,"eq":%v}]}`, ref, field, value)
	return `[{"name":"m","value":{"count":{"resource":` + fmt.Sprintf("%q", resource) + `,"where":` + where + `}}}]`
}

func TestDocumentACountNamesAResourceAndAReferenceThatAreThere(t *testing.T) {
	cat := catalogue(t)
	row := `[{"key":"r","when":{"field":"$input.m","gte":1},"then":{"effect":"allow"}}]`
	for _, effect := range []string{"allow", "deny"} { // a deny row reads a count too: a record it cannot count is NULL there and the row fires
		err := checkOnly(cat, "order", goldenIn(count("membership", "order_id", "role", `"admin"`), strings.Replace(row, `"allow"`, `"`+effect+`"`, 1)))
		if err != nil {
			t.Fatal(effect, err)
		}
	}
	refused(t, goldenIn(count("ghost", "order_id", "role", `"admin"`), row), cat, FaultUnknownName, "/inputs")
	refused(t, goldenIn(count("membership", "nothing", "role", `"admin"`), row), cat, FaultUnknownName, "/inputs")
	refused(t, goldenIn(count("membership", "order_id", "nothing", `"admin"`), row), cat, FaultUnknownName, "/inputs")
	refused(t, goldenIn(count("membership", "order_id", "role", `7`), row), cat, FaultBadValue, "/inputs")
}
