// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package apptest

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/internal/condition"
	"github.com/agentum-cloud/z0/internal/decision"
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
func (Order) Actions() []z0.Action {
	return []z0.Action{z0.Act("pay").Sets("status", "paid").From("new")}
}

// Tag keeps no writers.
type Tag struct{ z0.Schema }

func (Tag) Fields() []z0.Field { return []z0.Field{z0.String("label").MaxLen(20)} }

// Membership is a resource that points at an order: the related records an exists cell asks.
type Membership struct{ z0.Schema }

func (Membership) Fields() []z0.Field { return []z0.Field{z0.String("role").MaxLen(20)} }
func (Membership) Edges() []z0.Edge   { return []z0.Edge{z0.To("order", Order{})} }

func catalogue(t *testing.T) decision.App {
	t.Helper()
	cat, err := appOf([]z0.Interface{Order{}, Tag{}, Membership{}})
	if err != nil {
		t.Fatal(err)
	}
	return cat
}

const rows = `[
 {"key":"own","when":{"all":[{"field":"created_by","eq":{"ref":"$actor.id"}}]},"then":{"effect":"allow"}},
 {"key":"small","when":{"all":[{"field":"$request.action","in":["get","list","update"]},{"field":"amount","gte":0},{"field":"amount","lte":500}]},"then":{"effect":"allow","fields":["note"]}},
 {"key":"not-person","when":{"all":[{"field":"$request.action","eq":"pay"},{"field":"$request.kind","ne":"person"}]},"then":{"effect":"deny"}},
 {"key":"four-eyes","when":{"all":[{"field":"$request.action","in":["pay"]},{"field":"$request.writers","intersects":{"set":[{"ref":"$actor.id"},{"ref":"$actor.via"}]}}]},"then":{"effect":"deny"}}]`

// golden is the permission table of order with the rows given.
func golden(rows string) string {
	return fmt.Sprintf(`{"hit":"PRIORITY","outputs":%s,"rows":%s}`, outputsJSON, rows)
}

var goldenDoc = golden(rows)

// refused says the table of order is refused with a fault of code at the pointer ptr.
func refused(t *testing.T, doc string, cat decision.App, code, ptr string) {
	t.Helper()
	refusedOn(t, "order", doc, cat, code, ptr)
}

// refusedOn is refused for the table of res.
func refusedOn(t *testing.T, res, doc string, cat decision.App, code, ptr string) {
	t.Helper()
	err := CheckOnly(cat, res, doc)
	var pe *condition.Error
	if !errors.As(err, &pe) {
		t.Fatalf("want a %s fault at %s, got %v", code, ptr, err)
	}
	for _, f := range pe.Faults {
		if f.Code == code && f.Field == ptr {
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
	t.Parallel()
	d := Checked(t, catalogue(t), "order", goldenDoc)
	if len(d.Rows) != 4 || d.Rows[1].Then.Fields[0] != "note" {
		t.Fatalf("read wrong: %+v", d)
	}
}

func TestDocumentStrictDecoder(t *testing.T) {
	t.Parallel()
	cat := catalogue(t)
	for name, c := range map[string]struct{ doc, code, ptr string }{
		"unknown at the top":         {replace(`"hit":"PRIORITY"`, `"hit":"PRIORITY","x":1`), condition.FaultUnknownKey, "/x"},
		"unknown in a row":           {replace(`"key":"own",`, `"key":"own","colour":"red",`), condition.FaultUnknownKey, "/rows/0/colour"},
		"unknown in a value":         {replace(`{"ref":"$actor.id"}`, `{"ref":"$actor.id","x":1}`), condition.FaultNotScalar, "/rows/0/when/all/0/eq"},
		"repeated member":            {replace(`"key":"own",`, `"key":"own","key":"again",`), condition.FaultDuplicateKey, "/rows/0/key"},
		"not json":                   {`{"hit":`, condition.FaultInvalidJSON, "/hit"},
		"data after the document":    {goldenDoc + ` {}`, condition.FaultInvalidJSON, ""},
		"an atom with two operators": {replace(`{"field":"created_by","eq":{"ref":"$actor.id"}}`, `{"field":"created_by","eq":"a","in":["b"]}`), condition.FaultTwoOperators, "/rows/0/when/all/0"},
		"an atom with like":          {replace(`{"field":"created_by","eq":{"ref":"$actor.id"}}`, `{"field":"created_by","like":"a%"}`), condition.FaultUnknownKey, "/rows/0/when/all/0/like"},
		"an atom with is_null":       {replace(`{"field":"created_by","eq":{"ref":"$actor.id"}}`, `{"field":"created_by","is_null":true}`), condition.FaultUnknownKey, "/rows/0/when/all/0/is_null"},
		"a field of no resource":     {replace(`"field":"created_by"`, `"field":"nobody"`), condition.FaultUnknownPath, "/rows/0/when/all/0/field"},
		"mode on a row":              {replace(`{"key":"own",`, `{"key":"own","mode":"audit",`), condition.FaultUnknownKey, "/rows/0/mode"},
		"fields on a deny row":       {replace(`{"field":"$request.kind","ne":"person"}]},"then":{"effect":"deny"}`, `{"field":"$request.kind","ne":"person"}]},"then":{"effect":"deny","fields":["note"]}`), decision.FaultBadValue, "/rows/2/then/fields"},
		"a row key twice":            {replace(`"key":"small"`, `"key":"own"`), condition.FaultDuplicateKey, "/rows/1/key"},
		"a bad key":                  {replace(`"key":"own"`, `"key":"Own One"`), decision.FaultBadValue, "/rows/0/key"},
		"an effect of maybe":         {replace(`"then":{"effect":"allow"}},`, `"then":{"effect":"maybe"}},`), decision.FaultBadValue, "/rows/0/then/effect"},
		"an in of no value":          {replace(`["get","list","update"]`, `[]`), condition.FaultEmptyList, "/rows/1/when/all/0/in"},
		"a list as a value":          {replace(`"eq":"pay"`, `"eq":["pay"]`), condition.FaultNotScalar, "/rows/2/when/all/0/eq"},
		"no outputs":                 {replace(`"outputs":`, `"outs":`), decision.FaultRequired, "/outputs"},
		"another hit policy":         {replace(`"hit":"PRIORITY"`, `"hit":"FIRST"`), decision.FaultBadValue, "/hit"},
	} {
		t.Run(name, func(t *testing.T) { refused(t, c.doc, cat, c.code, c.ptr) })
	}
}

func TestDocumentNamesAreThoseOfTheRunningCatalogue(t *testing.T) {
	t.Parallel()
	cat := catalogue(t)
	refusedOn(t, "nothing", goldenDoc, cat, decision.FaultUnknownName, "") // a resource
	for name, c := range map[string]struct{ doc, code, ptr string }{
		"a record field":       {replace(`"field":"amount"`, `"field":"nothing"`), condition.FaultUnknownPath, "/rows/1/when/all/1/field"},
		"a request field":      {replace(`"$request.kind"`, `"$request.nothing"`), condition.FaultUnknownPath, "/rows/2/when/all/1/field"},
		"an action":            {replace(`["get","list","update"]`, `["get","list","explode"]`), decision.FaultBadValue, "/rows/1/when/all/0/in/2"},
		"a kind":               {replace(`"ne":"person"`, `"ne":"robot"`), decision.FaultBadValue, "/rows/2/when/all/1/ne"},
		"a value of an enum":   {replace(`{"field":"$request.kind","ne":"person"}`, `{"field":"$request.kind","eq":"person"},{"field":"status","in":["shipped"]}`), decision.FaultBadValue, "/rows/2/when/all/2/in"},
		"a field to patch":     {replace(`"fields":["note"]`, `"fields":["nothing"]`), decision.FaultUnknownName, "/rows/1/then/fields/0"},
		"a system field patch": {replace(`"fields":["note"]`, `"fields":["created_at"]`), decision.FaultUnknownName, "/rows/1/then/fields/0"}, // a stamp may be listed
	} {
		t.Run(name, func(t *testing.T) { refused(t, c.doc, cat, c.code, c.ptr) })
	}
}

func TestDocumentAtomsSuitTheirFields(t *testing.T) {
	t.Parallel()
	cat := catalogue(t)
	own := `{"field":"created_by","eq":{"ref":"$actor.id"}}`
	for name, c := range map[string]struct{ doc, code, ptr string }{
		"lt on text":                    {replace(own, `{"field":"created_by","lt":"a"}`), condition.FaultKindMismatch, "/rows/0/when/all/0/lt"},
		"gte on an enum":                {replace(`{"field":"$request.kind","ne":"person"}`, `{"field":"status","gte":"a"}`), condition.FaultKindMismatch, "/rows/2/when/all/1/gte"},
		"a reference of the wrong kind": {replace(`{"field":"amount","gte":0}`, `{"field":"amount","eq":{"ref":"$actor.id"}}`), condition.FaultKindMismatch, "/rows/1/when/all/1/eq/ref"},
		"a literal of the wrong kind":   {replace(`{"field":"amount","gte":0}`, `{"field":"amount","eq":"many"}`), condition.FaultKindMismatch, "/rows/1/when/all/1/eq"},
		"an unknown reference":          {replace(`"$actor.id"`, `"$actor.nothing"`), condition.FaultUnknownPath, "/rows/0/when/all/0/eq/ref"},
		"has off a set":                 {replace(own, `{"field":"created_by","has":"a"}`), condition.FaultKindMismatch, "/rows/0/when/all/0/has"},
		"eq on the writers":             {replace(own, `{"field":"$request.writers","eq":"a"}`), condition.FaultKindMismatch, "/rows/0/when/all/0/eq"},
	} {
		t.Run(name, func(t *testing.T) { refused(t, c.doc, cat, c.code, c.ptr) })
	}
}

func TestDocumentTheWritersAreOnAResourceThatKeepsWriters(t *testing.T) {
	t.Parallel()
	row := `[{"key":"r","when":{"field":"$request.writers","has":{"ref":"$actor.id"}},"then":{"effect":"deny"}}]`
	refusedOn(t, "tag", golden(row), catalogue(t), decision.FaultUnknownName, "/rows/0/when/field")
}

// goldenIn is golden with the inputs of its table.
func goldenIn(inputs, rows string) string {
	return strings.Replace(golden(rows), `"hit":"PRIORITY",`, `"hit":"PRIORITY","inputs":`+inputs+",", 1)
}

func TestDocumentBoundsAreRefusedAtSave(t *testing.T) {
	t.Parallel()
	cat := catalogue(t)
	n := func(k int, f string) string {
		var s []string
		for i := range k {
			s = append(s, fmt.Sprintf(f, i))
		}
		return "[" + strings.Join(s, ",") + "]"
	}
	row := `{"key":"r%d","then":{"effect":"allow"}}`
	// no row limit (TestBoundsAPermissionTableHasNoRowLimit); the inputs hold 256, as every row binds every input
	refused(t, goldenIn(n(condition.MaxArray+1, `{"name":"i%d","value":1}`), n(1, row)), cat, condition.FaultListTooLong, "/inputs")
	// 20 rows of an all of the kind (unknown at save: NULL) and an any of 30 atoms: 1 + 20*33 = 661 conditions for get, past 327
	wide := `{"key":"r%d","when":{"all":[{"field":"$request.action","in":["get","list"]},{"field":"$request.kind","eq":"person"},` + rushAny(30) + `]},"then":{"effect":"allow"}}`
	refused(t, golden(n(20, wide)), cat, decision.FaultTooMany, "/rows")
	refused(t, replace(`"key":"own"`, `"key":"`+strings.Repeat("x", condition.MaxBytes)+`"`), cat, decision.FaultTooLong, "")
}

// Vault is a resource with a Secret field and a JSON field: a row may test neither.
type Vault struct{ z0.Schema }

func (Vault) Fields() []z0.Field {
	return []z0.Field{z0.String("name").MaxLen(20), z0.String("pin").MaxLen(20).Secret(), z0.JSON("blob").Optional()}
}

func TestDocumentASecretAndAJSONFieldAreNotColumns(t *testing.T) {
	t.Parallel()
	cat, err := appOf([]z0.Interface{Vault{}})
	if err != nil {
		t.Fatal(err)
	}
	f := map[string]condition.Field{} // the fields a row may test: a Secret one is listed only to be refused by name
	for _, fl := range decision.FieldsOf(cat.Resources["vault"]) {
		if !fl.Secret {
			f[fl.Name] = fl
		}
	}
	if _, ok := f["pin"]; ok {
		t.Fatal("a Secret field is a column")
	}
	if _, ok := f["blob"]; !ok { // the vocabulary lists a JSON field; the check refuses a comparison of it
		t.Fatal("a JSON field is not listed")
	}
	if _, ok := f["name"]; !ok {
		t.Fatal("name is not")
	}
}

func TestDocumentAnEffectIsRequired(t *testing.T) {
	t.Parallel()
	cat := catalogue(t)
	refused(t, replace(`,"then":{"effect":"allow"}},
 {"key":"small"`, `},
 {"key":"small"`), cat, decision.FaultRequired, "/rows/0/then")
}

func TestDocumentTheConditionBoundIsExact(t *testing.T) {
	t.Parallel()
	cat := catalogue(t)
	row := `{"key":"%s","when":{"all":[{"field":"$request.action","in":["get","list"]},%s]},"then":{"effect":"allow"}}`
	n := func(k int) string { // five rows of an all (1) of an any (1) of 60 atoms, and one of k; the action folds away
		var s []string
		for i := range 5 {
			s = append(s, fmt.Sprintf(row, fmt.Sprintf("r%d", i), rushAny(60)))
		}
		return "[" + strings.Join(append(s, fmt.Sprintf(row, "last", rushAny(k))), ",") + "]"
	}
	err := CheckOnly(cat, "order", golden(n(14))) // the any of the rows: 1 + 5*62 + 16 = 327
	if err != nil {
		t.Fatalf("327 conditions are within the bound: %v", err)
	}
	refused(t, golden(n(15)), cat, decision.FaultTooMany, "/rows")
	if err := CheckOnly(cat, "order", golden(n(15))); err == nil || !strings.Contains(err.Error(), "keep the limit in a record and let one row read it") {
		t.Errorf("no advice for a row per person: %v", err)
	}
}

// rushAny is an any of k atoms on rush.
func rushAny(k int) string {
	return `{"any":[` + strings.TrimSuffix(strings.Repeat(`{"field":"rush","eq":true},`, k), ",") + `]}`
}

func TestDocumentARequestAnonymousFieldTakesABoolean(t *testing.T) {
	t.Parallel()
	cat := catalogue(t)
	row := func(atom string) string {
		return `[{"key":"r","when":` + atom + `,"then":{"effect":"deny"}}]`
	}
	err := CheckOnly(cat, "order", golden(row(`{"field":"$request.anonymous","eq":false}`)))
	if err != nil {
		t.Fatal(err)
	}
	refused(t, golden(row(`{"field":"$request.anonymous","eq":"maybe"}`)), cat, condition.FaultKindMismatch, "/rows/0/when/eq")
}

// The member "anonymous" is a boolean on an allow row; a deny row refuses it whatever its value, and a value table has no such member.
func TestDocumentTheAnonymousMemberIsABooleanOnAnAllowRow(t *testing.T) {
	t.Parallel()
	cat := catalogue(t)
	row := func(effect, member string) string {
		return `[{"key":"r",` + member + `"then":{"effect":"` + effect + `"}}]`
	}
	for _, member := range []string{`"anonymous":true,`, `"anonymous":false,`} {
		if err := CheckOnly(cat, "order", golden(row("allow", member))); err != nil {
			t.Fatalf("%s on an allow row: %v", member, err)
		}
		refused(t, golden(row("deny", member)), cat, decision.FaultBadValue, "/rows/0/anonymous")
	}
	refused(t, golden(row("allow", `"anonymous":"yes",`)), cat, condition.FaultWrongType, "/rows/0/anonymous")
	refused(t, golden(row("allow", `"anonymous":1,`)), cat, condition.FaultWrongType, "/rows/0/anonymous")
	value := `{"hit":"FIRST","outputs":[{"name":"x","type":"int"}],"rows":[{"key":"r","anonymous":true,"then":{"x":1}}]}`
	refusedOn(t, "", value, cat, condition.FaultUnknownKey, "/rows/0/anonymous")
}

func TestDocumentTheListOfFaultsIsBounded(t *testing.T) {
	t.Parallel()
	var rs []string
	for i := range 60 {
		rs = append(rs, fmt.Sprintf(`{"key":"r%d","then":{"effect":"allow"},"x":1,"y":2}`, i))
	}
	err := CheckOnly(catalogue(t), "order", golden("["+strings.Join(rs, ",")+"]"))
	var pe *condition.Error
	if !errors.As(err, &pe) || len(pe.Faults) != condition.MaxFaults+1 || pe.Faults[condition.MaxFaults].Code != decision.FaultTooManyFaults {
		t.Fatalf("%d faults, want %d and the marker: %v", len(pe.Faults), condition.MaxFaults+1, err)
	}
	var many []string
	for range 4000 { // 130,000 faults of one flat array used to be listed whole
		many = append(many, `{"x":1}`)
	}
	err = CheckOnly(catalogue(t), "order", golden("["+strings.Join(many, ",")+"]"))
	if !errors.As(err, &pe) || len(pe.Faults) > condition.MaxFaults+1 {
		t.Fatalf("%d faults", len(pe.Faults))
	}
}

// count is the input of a table that counts the records of a resource that name the record judged by a reference.
func count(resource, ref, field string, value any) string {
	where := fmt.Sprintf(`{"all":[{"field":%q,"eq":{"ref":"$record.id"}},{"field":%q,"eq":%v}]}`, ref, field, value)
	return `[{"name":"m","value":{"count":{"resource":` + fmt.Sprintf("%q", resource) + `,"where":` + where + `}}}]`
}

func TestDocumentACountNamesAResourceAndAReferenceThatAreThere(t *testing.T) {
	t.Parallel()
	cat := catalogue(t)
	row := `[{"key":"r","when":{"field":"$input.m","gte":1},"then":{"effect":"allow"}}]`
	for _, effect := range []string{"allow", "deny"} { // a deny row reads a count too: a record it cannot count is NULL there and the row fires
		err := CheckOnly(cat, "order", goldenIn(count("membership", "order_id", "role", `"admin"`), strings.Replace(row, `"allow"`, `"`+effect+`"`, 1)))
		if err != nil {
			t.Fatal(effect, err)
		}
	}
	refused(t, goldenIn(count("ghost", "order_id", "role", `"admin"`), row), cat, decision.FaultUnknownName, "/inputs")
	refused(t, goldenIn(count("membership", "nothing", "role", `"admin"`), row), cat, condition.FaultUnknownPath, "/inputs/0/value/count/where/all/0/field")
	refused(t, goldenIn(count("membership", "order_id", "nothing", `"admin"`), row), cat, condition.FaultUnknownPath, "/inputs/0/value/count/where/all/1/field")
	refused(t, goldenIn(count("membership", "order_id", "role", `7`), row), cat, condition.FaultKindMismatch, "/inputs/0/value/count/where/all/1/eq")
}
