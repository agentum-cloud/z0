// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package policy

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

const metaJSON = `{"classes":{
 "ordinary":{"need":0,"apart":false,"moves":["policy.activate"]},
 "narrows":{"need":0,"apart":false,"moves":["policy.activate"]},
 "widens":{"need":1,"apart":false,"moves":["policy.approve","policy.activate"]},
 "meta":{"need":1,"apart":false,"moves":["policy.approve","policy.activate"]}},
 "person_only":["policy.approve"]}`

const rows = `[
 {"key":"own","when":{"all":[{"field":"created_by","eq":{"ref":"$actor.id"}}]},"then":{"effect":"allow"}},
 {"key":"small","when":{"all":[{"field":"$request.action","in":["get","list","update"]},{"field":"amount","gte":0},{"field":"amount","lte":500}]},"then":{"effect":"allow","fields":["note"]}},
 {"key":"not-person","when":{"all":[{"field":"$request.action","eq":"pay"},{"field":"$request.kind","ne":"person"}]},"then":{"effect":"deny"}},
 {"key":"four-eyes","when":{"all":[{"field":"$request.action","in":["pay"]},{"any":[{"field":"$request.writers","has":{"ref":"$actor.writer"}},{"field":"$request.writers","has":{"ref":"$actor.writer_via"}}]}]},"then":{"effect":"deny"}}]`

func golden(resource, rows string) string {
	return fmt.Sprintf(`{"schema":1,"tables":[{"key":"orders","resource":%q,"hit":"PRIORITY","outputs":%s,"rows":%s}],"meta":%s,
 "cases":[{"key":"c1","title":"T","resource":"order","action":"pay","kind":"agent","expect":"deny"}]}`, resource, outputsJSON, rows, metaJSON)
}

var goldenDoc = golden("order", rows)

// refused says the document is refused with a fault of code at a pointer that starts with ptr.
func refused(t *testing.T, doc string, cat Catalogue, code, ptr string) {
	t.Helper()
	d, err := ParseDocument([]byte(doc))
	if err == nil && cat != nil {
		err = d.Validate(cat)
	}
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
	d, err := ParseDocument([]byte(goldenDoc))
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Validate(catalogue(t)); err != nil {
		t.Fatal(err)
	}
	if len(d.Tables[0].Rows) != 4 || d.Tables[0].Rows[1].Then.Fields[0] != "note" || d.Meta.Classes["widens"].Need != 1 || d.Meta.Who != nil {
		t.Fatalf("read wrong: %+v", d)
	}
}

func TestDocumentStrictDecoder(t *testing.T) {
	cat := catalogue(t)
	when := "/tables/0/rows/0/when"
	for name, c := range map[string]struct{ doc, code, ptr string }{
		"unknown at the top": {replace(`"schema":1`, `"schema":1,"x":1`), FaultUnknown, "/x"},
		"unknown in a row":   {replace(`"key":"own",`, `"key":"own","colour":"red",`), FaultUnknown, "/tables/0/rows/0/colour"},
		"unknown in a class": {replace(`"need":0,"apart":false,"moves":["policy.activate"]},
 "narrows"`, `"need":0,"apart":false,"moves":["policy.activate"],"x":1},
 "narrows"`), FaultUnknown, "/meta/classes/ordinary/x"},
		"unknown in a value":      {replace(`{"ref":"$actor.id"}`, `{"ref":"$actor.id","x":1}`), FaultBadValue, when},
		"repeated member":         {replace(`"key":"own",`, `"key":"own","key":"again",`), FaultDuplicate, "/tables/0/rows/0/key"},
		"not json":                {`{"schema":`, FaultSyntax, ""},
		"data after the document": {goldenDoc + ` {}`, FaultSyntax, ""},
		"schema 2":                {replace(`"schema":1`, `"schema":2`), FaultBadValue, "/schema"},
		"no schema":               {replace(`"schema":1,`, ``), FaultRequired, "/schema"},
		"schema as a string":      {replace(`"schema":1`, `"schema":"1"`), FaultBadValue, "/schema"},
		"no meta":                 {strings.Replace(goldenDoc, `"meta":`, `"meta2":`, 1), FaultRequired, "/meta"},
		"a class missing":         {replace(`"narrows":{"need":0,"apart":false,"moves":["policy.activate"]},`, ``), FaultRequired, "/meta/classes/narrows"},
		"apart missing": {replace(`"need":1,"apart":false,"moves":["policy.approve","policy.activate"]},
 "meta"`, `"need":1,"moves":["policy.approve","policy.activate"]},
 "meta"`), FaultRequired, "/meta/classes/widens/apart"},
		"a move without a module":    {replace(`"person_only":["policy.approve"]`, `"person_only":["approve"]`), FaultBadValue, "/meta/person_only"},
		"a list is a set":            {replace(`"person_only":["policy.approve"]`, `"person_only":["policy.approve","policy.approve"]`), FaultDuplicateKey, "/meta/person_only/1"},
		"an atom with two operators": {replace(`{"field":"created_by","eq":{"ref":"$actor.id"}}`, `{"field":"created_by","eq":"a","in":["b"]}`), FaultBadValue, when},
		"an atom with like":          {replace(`{"field":"created_by","eq":{"ref":"$actor.id"}}`, `{"field":"created_by","like":"a%"}`), FaultBadValue, when},
		"an atom with is_null":       {replace(`{"field":"created_by","eq":{"ref":"$actor.id"}}`, `{"field":"created_by","is_null":true}`), FaultBadValue, when},
		"a field of no resource":     {replace(`"field":"created_by"`, `"field":"nobody"`), FaultUnknownName, when},
		"mode on a row":              {replace(`{"key":"own",`, `{"key":"own","mode":"audit",`), FaultUnknown, "/tables/0/rows/0/mode"},
		"fields on a deny row":       {replace(`{"field":"$request.kind","ne":"person"}]},"then":{"effect":"deny"}`, `{"field":"$request.kind","ne":"person"}]},"then":{"effect":"deny","fields":["note"]}`), FaultBadValue, "/tables/0/rows/2/then/fields"},
		"a row key twice":            {replace(`"key":"small"`, `"key":"own"`), FaultDuplicateKey, "/tables/0/rows/1/key"},
		"a bad key":                  {replace(`"key":"own"`, `"key":"Own One"`), FaultBadValue, "/tables/0/rows/0/key"},
		"an effect of maybe":         {replace(`"then":{"effect":"allow"}},`, `"then":{"effect":"maybe"}},`), FaultBadValue, "/tables/0/rows/0/then/effect"},
		"an in of no value":          {replace(`["get","list","update"]`, `[]`), FaultBadValue, "/tables/0/rows/1/when"},
		"a list as a value":          {replace(`"eq":"pay"`, `"eq":["pay"]`), FaultBadValue, "/tables/0/rows/2/when"},
		"no outputs":                 {replace(`"outputs":`, `"outs":`), FaultRequired, "/tables/0/outputs"},
		"another hit policy":         {replace(`"hit":"PRIORITY"`, `"hit":"FIRST"`), FaultBadValue, "/tables/0/hit"},
	} {
		t.Run(name, func(t *testing.T) { refused(t, c.doc, cat, c.code, c.ptr) })
	}
}

func TestDocumentDuplicateTableKeys(t *testing.T) {
	two := strings.Replace(goldenDoc, `"tables":[`, `"tables":[{"key":"orders","resource":"tag","hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]},{"name":"fields","type":"list"}],"rows":[]},`, 1)
	refused(t, two, catalogue(t), FaultDuplicateKey, "/tables/1/key")
}

func TestDocumentNamesAreThoseOfTheRunningCatalogue(t *testing.T) {
	cat := catalogue(t)
	for name, c := range map[string]struct{ doc, code, ptr string }{
		"a resource":           {replace(`"resource":"order"`, `"resource":"nothing"`), FaultUnknownName, "/tables/0/resource"},
		"a record field":       {replace(`"field":"amount"`, `"field":"nothing"`), FaultUnknownName, "/tables/0/rows/1/when"},
		"a request field":      {replace(`"$request.kind"`, `"$request.nothing"`), FaultUnknownName, "/tables/0/rows/2/when"},
		"an action":            {replace(`["get","list","update"]`, `["get","list","explode"]`), FaultBadValue, "/tables/0/rows/1/when"},
		"a kind":               {replace(`"ne":"person"`, `"ne":"robot"`), FaultBadValue, "/tables/0/rows/2/when"},
		"a value of an enum":   {replace(`{"field":"$request.kind","ne":"person"}`, `{"field":"$request.kind","eq":"person"},{"field":"status","in":["shipped"]}`), FaultBadValue, "/tables/0/rows/2/when"},
		"a field to patch":     {replace(`"fields":["note"]`, `"fields":["nothing"]`), FaultUnknownName, "/tables/0/rows/1/then/fields/0"},
		"a system field patch": {replace(`"fields":["note"]`, `"fields":["created_by"]`), FaultUnknownName, "/tables/0/rows/1/then/fields/0"},
		"a case resource":      {replace(`"resource":"order","action":"pay"`, `"resource":"nothing","action":"pay"`), FaultUnknownName, "/cases/0/resource"},
		"a case action":        {replace(`"action":"pay","kind":"agent"`, `"action":"explode","kind":"agent"`), FaultUnknownName, "/cases/0/action"},
		"a case kind":          {replace(`"kind":"agent"`, `"kind":"robot"`), FaultBadValue, "/cases/0/kind"},
	} {
		t.Run(name, func(t *testing.T) { refused(t, c.doc, cat, c.code, c.ptr) })
	}
}

func TestDocumentAtomsSuitTheirFields(t *testing.T) {
	cat := catalogue(t)
	own := `{"field":"created_by","eq":{"ref":"$actor.id"}}`
	for name, c := range map[string]struct{ doc, code, ptr string }{
		"lt on text":                    {replace(own, `{"field":"created_by","lt":"a"}`), FaultBadValue, "/tables/0/rows/0/when"},
		"gte on an enum":                {replace(`{"field":"$request.kind","ne":"person"}`, `{"field":"status","gte":"a"}`), FaultBadValue, "/tables/0/rows/2/when"},
		"a reference of the wrong kind": {replace(`{"field":"amount","gte":0}`, `{"field":"amount","eq":{"ref":"$actor.id"}}`), FaultBadValue, "/tables/0/rows/1/when"},
		"a literal of the wrong kind":   {replace(`{"field":"amount","gte":0}`, `{"field":"amount","eq":"many"}`), FaultBadValue, "/tables/0/rows/1/when"},
		"an unknown reference":          {replace(`"$actor.id"`, `"$actor.nothing"`), FaultBadValue, "/tables/0/rows/0/when"},
		"has off a set":                 {replace(own, `{"field":"created_by","has":"a"}`), FaultBadValue, "/tables/0/rows/0/when"},
		"eq on the writers":             {replace(own, `{"field":"$request.writers","eq":"a"}`), FaultBadValue, "/tables/0/rows/0/when"},
	} {
		t.Run(name, func(t *testing.T) { refused(t, c.doc, cat, c.code, c.ptr) })
	}
}

func TestDocumentTheWritersAreOnAResourceThatKeepsWriters(t *testing.T) {
	row := `[{"key":"r","when":{"field":"$request.writers","has":{"ref":"$actor.writer"}},"then":{"effect":"deny"}}]`
	refused(t, golden("tag", row), catalogue(t), FaultUnknownName, "/tables/0/rows/0/when")
}

// goldenIn is golden with the inputs of its table.
func goldenIn(resource, inputs, rows string) string {
	return strings.Replace(golden(resource, rows), `"hit":"PRIORITY",`, `"hit":"PRIORITY","inputs":`+inputs+",", 1)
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
	refused(t, golden("order", n(65, row)), cat, FaultTooMany, "/tables/0/rows")
	// 20 rows of 3 atoms: 20*4+2 = 82 conditions
	wide := `{"key":"r%d","when":{"all":[{"field":"$request.action","in":["get","list"]},{"field":"$request.kind","eq":"person"},{"field":"rush","eq":true}]},"then":{"effect":"allow"}}`
	refused(t, golden("order", n(20, wide)), cat, FaultTooMany, "/tables")
	// nine tables of one resource
	tab := `{"key":"t%d","resource":"order","hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]},{"name":"fields","type":"list"}],"rows":[]}`
	nine := strings.Replace(goldenDoc, `"tables":[`, `"tables":`+strings.TrimSuffix(n(9, tab), "]")+`,`, 1)
	refused(t, nine, cat, FaultTooMany, "/tables/")
	refused(t, replace(`"key":"orders"`, `"key":"`+strings.Repeat("x", MaxDocument)+`"`), cat, FaultTooLong, "")
}

func TestDocumentAnEmptyDocumentIsReadable(t *testing.T) {
	d, err := ParseDocument([]byte(`{"schema":1,"tables":[],"meta":` + metaJSON + `}`))
	if err != nil || len(d.Tables) != 0 {
		t.Fatal(d, err)
	}
}

func TestDocumentWhoIsASetOfActors(t *testing.T) {
	d, err := ParseDocument([]byte(`{"schema":1,"tables":[],"meta":` + strings.Replace(metaJSON, `{"classes"`, `{"who":["ann","bob"],"classes"`, 1) + `}`))
	if err != nil || len(d.Meta.Who) != 2 {
		t.Fatal(d.Meta, err)
	}
	d, err = ParseDocument([]byte(`{"schema":1,"tables":[],"meta":` + strings.Replace(metaJSON, `{"classes"`, `{"who":[],"classes"`, 1) + `}`))
	if err != nil || d.Meta.Who == nil || len(d.Meta.Who) != 0 {
		t.Fatal("an empty who is no one, not everyone:", d.Meta, err)
	}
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

func TestDocumentAnEffectAndAnExpectAreRequired(t *testing.T) {
	cat := catalogue(t)
	refused(t, replace(`,"then":{"effect":"allow"}},
 {"key":"small"`, `},
 {"key":"small"`), cat, FaultRequired, "/tables/0/rows/0/then")
	refused(t, replace(`,"expect":"deny"`, ``), cat, FaultRequired, "/cases/0/expect")
}

func TestDocumentTheFourResourcesHaveTheirFieldsAndEdges(t *testing.T) {
	cat, err := NewCatalogue([]z0.Interface{PolicyVersion{}, PolicyHead{}, PolicyApproval{}, PolicyActivation{}})
	if err != nil {
		t.Fatal(err)
	}
	for res, want := range map[string][]string{
		"policy_version":    {"number", "title", "reason", "digest", "status", "parent_id"},
		"policy_head":       {"active_id", "previous_id"},
		"policy_approval":   {"report_digest", "reason", "policy_version_id"},
		"policy_activation": {"seq", "kind", "hash", "prev_hash", "policy_version_id", "from_version_id"},
	} {
		for _, f := range want {
			if _, ok := cat[res].Fields[f]; !ok {
				t.Errorf("%s has no %s", res, f)
			}
		}
	}
	if !cat["policy_version"].Writers || cat["policy_head"].Writers {
		t.Fatal("a version keeps its writers: the set an approval is apart from")
	}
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
	d, err := ParseDocument([]byte(golden("order", n(31)))) // 31 rows of 2 conditions, the Any and the Unless: 64
	if err == nil {
		err = d.Validate(cat)
	}
	if err != nil {
		t.Fatalf("64 conditions are within the bound: %v", err)
	}
	refused(t, golden("order", n(32)), cat, FaultTooMany, "/tables")
}

func TestDocumentARequestAnonymousFieldTakesABoolean(t *testing.T) {
	cat := catalogue(t)
	row := func(atom string) string {
		return `[{"key":"r","when":` + atom + `,"then":{"effect":"deny"}}]`
	}
	d, err := ParseDocument([]byte(golden("order", row(`{"field":"$request.anonymous","eq":false}`))))
	if err == nil {
		err = d.Validate(cat)
	}
	if err != nil {
		t.Fatal(err)
	}
	refused(t, golden("order", row(`{"field":"$request.anonymous","eq":"maybe"}`)), cat, FaultBadValue, "/tables/0/rows/0/when")
}

func TestDocumentAMetaRowNamesDecisionMovesOnly(t *testing.T) {
	cat := catalogue(t)
	refused(t, replace(`"moves":["policy.activate"]},
 "narrows"`, `"moves":["ghost.move"]},
 "narrows"`), cat, FaultUnknownName, "/meta/classes/ordinary/moves/0")
	refused(t, replace(`"person_only":["policy.approve"]`, `"person_only":["policy.nothing"]`), cat, FaultUnknownName, "/meta/person_only/0")
	// a move of a module that has no consumer yet is refused
	refused(t, replace(`"person_only":["policy.approve"]`, `"person_only":["flow.approve"]`), cat, FaultUnknownName, "/meta/person_only/0")
}

func TestDocumentNoTableDecidesTheTablesOfTheModule(t *testing.T) {
	cat, err := NewCatalogue([]z0.Interface{Order{}, PolicyVersion{}, PolicyHead{}, PolicyApproval{}, PolicyActivation{}})
	if err != nil {
		t.Fatal(err)
	}
	for _, res := range []string{"policy_version", "policy_head", "policy_approval", "policy_activation"} {
		refused(t, golden(res, `[]`), cat, FaultBadValue, "/tables/0/resource")
	}
}

func TestDocumentTheListOfFaultsIsBounded(t *testing.T) {
	var rs []string
	for i := range 60 {
		rs = append(rs, fmt.Sprintf(`{"key":"r%d","then":{"effect":"allow"},"x":1,"y":2}`, i))
	}
	_, err := ParseDocument([]byte(golden("order", "["+strings.Join(rs, ",")+"]")))
	var pe *Error
	if !errors.As(err, &pe) || len(pe.Faults) != MaxFaults+1 || pe.Faults[MaxFaults].Code != FaultTooManyFaults {
		t.Fatalf("%d faults, want %d and the marker: %v", len(pe.Faults), MaxFaults+1, err)
	}
	var many []string
	for range 4000 { // 130,000 faults of one flat array used to be listed whole
		many = append(many, `{"x":1}`)
	}
	_, err = ParseDocument([]byte(`{"schema":1,"tables":[` + strings.Join(many, ",") + `],"meta":` + metaJSON + `}`))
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
		d, err := ParseDocument([]byte(goldenIn("order", count("membership", "order_id", "role", `"admin"`), strings.Replace(row, `"allow"`, `"`+effect+`"`, 1))))
		if err == nil {
			err = d.Validate(cat)
		}
		if err != nil {
			t.Fatal(effect, err)
		}
	}
	refused(t, goldenIn("order", count("ghost", "order_id", "role", `"admin"`), row), cat, FaultUnknownName, "/tables/0/inputs")
	refused(t, goldenIn("order", count("membership", "nothing", "role", `"admin"`), row), cat, FaultUnknownName, "/tables/0/inputs")
	refused(t, goldenIn("order", count("membership", "order_id", "nothing", `"admin"`), row), cat, FaultUnknownName, "/tables/0/inputs")
	refused(t, goldenIn("order", count("membership", "order_id", "role", `7`), row), cat, FaultBadValue, "/tables/0/inputs")
}

func TestDocumentNoCountAsksATableOfTheModule(t *testing.T) {
	cat, err := NewCatalogue([]z0.Interface{Order{}, PolicyVersion{}, PolicyHead{}, PolicyApproval{}, PolicyActivation{}})
	if err != nil {
		t.Fatal(err)
	}
	row := `[{"key":"r","when":{"field":"$input.m","gte":1},"then":{"effect":"allow"}}]`
	for _, c := range []struct{ res, ref string }{
		{"policy_version", "parent_id"}, {"policy_head", "active_id"}, {"policy_approval", "policy_version_id"}, {"policy_activation", "policy_version_id"},
		{"policy_version", "nothing"}, // even where the reference is not there: the resource is refused first
	} {
		refused(t, goldenIn("order", count(c.res, c.ref, "id", `"0"`), row), cat, FaultBadValue, "/tables/0/inputs")
	}
}
