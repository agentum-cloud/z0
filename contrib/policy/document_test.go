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

const cols = `[
 {"key":"action","title":"Action","source":"$request","field":"action"},
 {"key":"kind","title":"Kind","source":"$request","field":"kind"},
 {"key":"creator","title":"Created by","source":"record","field":"created_by"},
 {"key":"status","title":"Status","source":"record","field":"status"},
 {"key":"amount","title":"Amount","source":"record","field":"amount"},
 {"key":"rush","title":"Rush","source":"record","field":"rush"},
 {"key":"writers","title":"Writers","source":"$request","field":"writers"}]`

const rows = `[
 {"key":"own","title":"The creator","when":{"creator":{"eq":{"ref":"$actor.id"}}},"effect":"allow"},
 {"key":"small","title":"Small","when":{"action":{"in":["read","update"]},"amount":{"between":[0,500]}},"effect":"allow","fields":["note"]},
 {"key":"not-person","title":"Only a person pays","when":{"action":{"eq":"pay"},"kind":{"ne":"person"}},"effect":"deny"},
 {"key":"four-eyes","title":"Not a writer","when":{"action":{"in":["pay"]},"writers":{"includes_actor":true}},"effect":"deny","mode":"audit"}]`

func golden(resource, cols, rows string) string {
	return fmt.Sprintf(`{"schema":1,"tables":[{"key":"orders","title":"Orders","resource":%q,"columns":%s,"rows":%s}],"meta":%s,
 "cases":[{"key":"c1","title":"An agent pays","resource":"order","action":"pay","kind":"agent","expect":"deny"}]}`, resource, cols, rows, metaJSON)
}

var goldenDoc = golden("order", cols, rows)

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
	if len(d.Tables[0].Rows) != 4 || d.Tables[0].Rows[1].Fields[0] != "note" || d.Meta.Classes["widens"].Need != 1 || d.Meta.Who != nil {
		t.Fatalf("read wrong: %+v", d)
	}
}

func TestDocumentStrictDecoder(t *testing.T) {
	cat := catalogue(t)
	for name, c := range map[string]struct{ doc, code, ptr string }{
		"unknown at the top": {replace(`"schema":1`, `"schema":1,"x":1`), FaultUnknown, "/x"},
		"unknown in a row":   {replace(`"key":"own",`, `"key":"own","colour":"red",`), FaultUnknown, "/tables/0/rows/0/colour"},
		"unknown in a class": {replace(`"need":0,"apart":false,"moves":["policy.activate"]},
 "narrows"`, `"need":0,"apart":false,"moves":["policy.activate"],"x":1},
 "narrows"`), FaultUnknown, "/meta/classes/ordinary/x"},
		"unknown in a value":      {replace(`{"ref":"$actor.id"}`, `{"ref":"$actor.id","x":1}`), FaultUnknown, "/tables/0/rows/0/when/creator/eq/x"},
		"repeated member":         {replace(`"title":"The creator",`, `"title":"The creator","title":"again",`), FaultDuplicate, "/tables/0/rows/0/title"},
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
		"a move without a module":   {replace(`"person_only":["policy.approve"]`, `"person_only":["approve"]`), FaultBadValue, "/meta/person_only"},
		"a list is a set":           {replace(`"person_only":["policy.approve"]`, `"person_only":["policy.approve","policy.approve"]`), FaultDuplicateKey, "/meta/person_only/1"},
		"a cell with two operators": {replace(`{"eq":{"ref":"$actor.id"}}`, `{"eq":"a","in":["b"]}`), FaultBadValue, "/tables/0/rows/0/when/creator"},
		"a cell with like":          {replace(`{"eq":{"ref":"$actor.id"}}`, `{"like":"a%"}`), FaultUnknown, "/tables/0/rows/0/when/creator/like"},
		"a cell with is_null":       {replace(`{"eq":{"ref":"$actor.id"}}`, `{"is_null":true}`), FaultUnknown, "/tables/0/rows/0/when/creator/is_null"},
		"a cell for no column":      {replace(`"when":{"creator"`, `"when":{"nobody"`), FaultUnknownName, "/tables/0/rows/0/when/nobody"},
		"mode audit on an allow": {replace(`"effect":"allow"},
 {"key":"small"`, `"effect":"allow","mode":"audit"},
 {"key":"small"`), FaultBadValue, "/tables/0/rows/0/mode"},
		"fields on a deny row": {replace(`"kind":{"ne":"person"}},"effect":"deny"`, `"kind":{"ne":"person"}},"effect":"deny","fields":["note"]`), FaultBadValue, "/tables/0/rows/2/fields"},
		"a row key twice":      {replace(`"key":"small"`, `"key":"own"`), FaultDuplicateKey, "/tables/0/rows/1/key"},
		"a column key twice":   {replace(`"key":"kind"`, `"key":"action"`), FaultDuplicateKey, "/tables/0/columns/1/key"},
		"a bad key":            {replace(`"key":"own"`, `"key":"Own One"`), FaultBadValue, "/tables/0/rows/0/key"},
		"a title too long":     {replace(`"title":"Orders"`, `"title":"`+strings.Repeat("x", 121)+`"`), FaultTooLong, "/tables/0/title"},
		"an effect of maybe": {replace(`"effect":"allow"},
 {"key":"small"`, `"effect":"maybe"},
 {"key":"small"`), FaultBadValue, "/tables/0/rows/0/effect"},
		"an in of no value": {replace(`["read","update"]`, `[]`), FaultTooMany, "/tables/0/rows/1/when/action/in"},
		"a null value":      {replace(`{"eq":"pay"}`, `{"eq":null}`), FaultWrongType, "/tables/0/rows/2/when/action/eq"},
		"a list as a value": {replace(`{"eq":"pay"}`, `{"eq":["pay"]}`), FaultWrongType, "/tables/0/rows/2/when/action/eq"},
	} {
		t.Run(name, func(t *testing.T) { refused(t, c.doc, cat, c.code, c.ptr) })
	}
}

func TestDocumentDuplicateTableKeys(t *testing.T) {
	two := strings.Replace(goldenDoc, `"tables":[`, `"tables":[{"key":"orders","title":"T","resource":"tag","columns":[],"rows":[]},`, 1)
	refused(t, two, catalogue(t), FaultDuplicateKey, "/tables/1/key")
}

func TestDocumentNamesAreThoseOfTheRunningCatalogue(t *testing.T) {
	cat := catalogue(t)
	for name, c := range map[string]struct{ doc, code, ptr string }{
		"a resource":           {replace(`"resource":"order"`, `"resource":"nothing"`), FaultUnknownName, "/tables/0/resource"},
		"a record field":       {replace(`"field":"amount"`, `"field":"nothing"`), FaultUnknownName, "/tables/0/columns/4/field"},
		"a request field":      {replace(`"field":"kind"`, `"field":"nothing"`), FaultUnknownName, "/tables/0/columns/1/field"},
		"an action":            {replace(`["read","update"]`, `["read","explode"]`), FaultBadValue, "/tables/0/rows/1/when/action"},
		"a kind":               {replace(`{"ne":"person"}`, `{"ne":"robot"}`), FaultBadValue, "/tables/0/rows/2/when/kind"},
		"a value of an enum":   {replace(`"kind":{"ne":"person"}`, `"kind":{"eq":"person"},"status":{"in":["shipped"]}`), FaultBadValue, "/tables/0/rows/2/when/status"},
		"a field to patch":     {replace(`"fields":["note"]`, `"fields":["nothing"]`), FaultUnknownName, "/tables/0/rows/1/fields/0"},
		"a system field patch": {replace(`"fields":["note"]`, `"fields":["created_by"]`), FaultUnknownName, "/tables/0/rows/1/fields/0"},
		"a case resource":      {replace(`"resource":"order","action":"pay"`, `"resource":"nothing","action":"pay"`), FaultUnknownName, "/cases/0/resource"},
		"a case action":        {replace(`"action":"pay","kind":"agent"`, `"action":"explode","kind":"agent"`), FaultUnknownName, "/cases/0/action"},
		"a case kind":          {replace(`"kind":"agent"`, `"kind":"robot"`), FaultBadValue, "/cases/0/kind"},
	} {
		t.Run(name, func(t *testing.T) { refused(t, c.doc, cat, c.code, c.ptr) })
	}
}

func TestDocumentCellsSuitTheirColumns(t *testing.T) {
	cat := catalogue(t)
	for name, c := range map[string]struct{ doc, code, ptr string }{
		"ne on text":                     {replace(`{"eq":{"ref":"$actor.id"}}`, `{"ne":"a"}`), FaultBadValue, "/tables/0/rows/0/when/creator"},
		"not_in on a number":             {replace(`{"between":[0,500]}`, `{"not_in":[1]}`), FaultBadValue, "/tables/0/rows/1/when/amount"},
		"lt on text":                     {replace(`{"eq":{"ref":"$actor.id"}}`, `{"lt":"a"}`), FaultKind, "/tables/0/rows/0/when/creator"},
		"between on an enum":             {replace(`"kind":{"ne":"person"}`, `"status":{"between":["a","b"]}`), FaultKind, "/tables/0/rows/2/when/status"},
		"an empty between":               {replace(`[0,500]`, `[500,0]`), FaultBadValue, "/tables/0/rows/1/when/amount"},
		"an empty complement":            {replace(`"kind":{"ne":"person"}`, `"rush":{"not_in":[true,false]}`), FaultBadValue, "/tables/0/rows/2/when/rush"},
		"a reference of the wrong kind":  {replace(`{"between":[0,500]}`, `{"eq":{"ref":"$actor.id"}}`), FaultBadValue, "/tables/0/rows/1/when/amount"},
		"a literal of the wrong kind":    {replace(`{"between":[0,500]}`, `{"eq":"many"}`), FaultBadValue, "/tables/0/rows/1/when/amount"},
		"an unknown reference":           {replace(`"$actor.id"`, `"$actor.nothing"`), FaultBadValue, "/tables/0/rows/0/when/creator"},
		"includes_actor on a read":       {replace(`"action":{"in":["pay"]},"writers"`, `"action":{"in":["read"]},"writers"`), FaultBadValue, "/tables/0/rows/3/when/writers"},
		"includes_actor with no action":  {replace(`"action":{"in":["pay"]},"writers"`, `"writers"`), FaultBadValue, "/tables/0/rows/3/when/writers"},
		"includes_actor off the writers": {replace(`"kind":{"ne":"person"}`, `"creator":{"includes_actor":true}`), FaultKind, "/tables/0/rows/2/when/creator"},
		"eq on the writers":              {replace(`{"includes_actor":true}`, `{"eq":"a"}`), FaultKind, "/tables/0/rows/3/when/writers"},
		"exists off an exists column":    {replace(`"kind":{"ne":"person"}`, `"kind":{"exists":[{"field":"a","eq":1}]}`), FaultKind, "/tables/0/rows/2/when/kind"},
	} {
		t.Run(name, func(t *testing.T) { refused(t, c.doc, cat, c.code, c.ptr) })
	}
}

func TestDocumentTheWritersColumnIsOnAResourceThatKeepsWriters(t *testing.T) {
	c := `[{"key":"writers","title":"Writers","source":"$request","field":"writers"}]`
	refused(t, golden("tag", c, `[]`), catalogue(t), FaultUnknownName, "/tables/0/columns/0/field")
}

func TestDocumentADenyRowReadsNoData(t *testing.T) {
	c := `[{"key":"m","title":"Member","source":"exists","field":"membership.order_id"}]`
	deny := `[{"key":"r","title":"R","when":{"m":{"exists":[{"field":"role","eq":"admin"}]}},"effect":"deny"}]`
	allowRow := strings.Replace(deny, `"deny"`, `"allow"`, 1)
	refused(t, golden("order", c, deny), catalogue(t), FaultBadValue, "/tables/0/rows/0/when/m")
	d, err := ParseDocument([]byte(golden("order", c, allowRow)))
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Validate(catalogue(t)); err != nil {
		t.Fatal(err)
	}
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
	col := `{"key":"c%d","title":"C","source":"$request","field":"anonymous"}`
	row := `{"key":"r%d","title":"R","when":{},"effect":"allow"}`
	refused(t, golden("order", n(13, col), `[]`), cat, FaultTooMany, "/tables/0/columns")
	refused(t, golden("order", cols, n(65, row)), cat, FaultTooMany, "/tables/0/rows")
	ex := `{"key":"e%d","title":"E","source":"exists","field":"m.o"}`
	refused(t, golden("order", n(3, ex), `[]`), cat, FaultTooMany, "/tables/0/columns")
	// 20 rows of 3 cells: 20*4+2 = 82 conditions
	wide := `{"key":"r%d","title":"R","when":{"action":{"eq":"read"},"kind":{"eq":"person"},"rush":{"eq":true}},"effect":"allow"}`
	refused(t, golden("order", cols, n(20, wide)), cat, FaultTooMany, "/tables")
	// nine tables of one resource
	tab := `{"key":"t%d","title":"T","resource":"order","columns":[],"rows":[]}`
	nine := strings.Replace(goldenDoc, `"tables":[`, `"tables":`+strings.TrimSuffix(n(9, tab), "]")+`,`, 1)
	refused(t, nine, cat, FaultTooMany, "/tables/")
	refused(t, replace(`"title":"Orders"`, `"title":"`+strings.Repeat("x", MaxDocument)+`"`), cat, FaultTooLong, "")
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
	refused(t, replace(`,"effect":"allow"},
 {"key":"small"`, `},
 {"key":"small"`), cat, FaultRequired, "/tables/0/rows/0/effect")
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
			s = append(s, fmt.Sprintf(`{"key":"r%d","title":"R","when":{"action":{"eq":"read"}},"effect":"allow"}`, i))
		}
		return "[" + strings.Join(s, ",") + "]"
	}
	d, err := ParseDocument([]byte(golden("order", cols, n(31)))) // 31 rows of 2 conditions, the Any and the Unless: 64
	if err == nil {
		err = d.Validate(cat)
	}
	if err != nil {
		t.Fatalf("64 conditions are within the bound: %v", err)
	}
	refused(t, golden("order", cols, n(32)), cat, FaultTooMany, "/tables")
}

func TestDocumentARequestAnonymousColumnTakesABoolean(t *testing.T) {
	cat := catalogue(t)
	c := `[{"key":"anon","title":"A visitor","source":"$request","field":"anonymous"}]`
	row := func(cell string) string {
		return `[{"key":"r","title":"R","when":{"anon":` + cell + `},"effect":"deny"}]`
	}
	d, err := ParseDocument([]byte(golden("order", c, row(`{"eq":false}`))))
	if err == nil {
		err = d.Validate(cat)
	}
	if err != nil {
		t.Fatal(err)
	}
	refused(t, golden("order", c, row(`{"eq":"maybe"}`)), cat, FaultBadValue, "/tables/0/rows/0/when/anon")
}

func TestDocumentAnExistsNamesAResourceAndAReferenceThatAreThere(t *testing.T) {
	cat := catalogue(t)
	row := `[{"key":"r","title":"R","when":{"m":{"exists":[{"field":"role","eq":"admin"}]}},"effect":"allow"}]`
	col := func(field string) string {
		return `[{"key":"m","title":"Member","source":"exists","field":"` + field + `"}]`
	}
	refused(t, golden("order", col("ghost.order_id"), row), cat, FaultUnknownName, "/tables/0/rows/0/when/m")
	refused(t, golden("order", col("membership.nothing"), row), cat, FaultUnknownName, "/tables/0/rows/0/when/m")
	refused(t, golden("order", col("membership.role"), row), cat, FaultUnknownName, "/tables/0/rows/0/when/m") // not a reference
	refused(t, golden("order", col("membership.order_id"), strings.Replace(row, `"role"`, `"nothing"`, 1)), cat, FaultBadValue, "/tables/0/rows/0/when/m")
	refused(t, golden("order", col("membership.order_id"), strings.Replace(row, `"admin"`, `7`, 1)), cat, FaultBadValue, "/tables/0/rows/0/when/m")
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
		refused(t, golden(res, `[]`, `[]`), cat, FaultBadValue, "/tables/0/resource")
	}
}

func TestDocumentTheListOfFaultsIsBounded(t *testing.T) {
	var rs []string
	for i := range 60 {
		rs = append(rs, fmt.Sprintf(`{"key":"r%d","title":"R","when":{},"effect":"allow","x":1,"y":2}`, i))
	}
	_, err := ParseDocument([]byte(golden("order", `[]`, "["+strings.Join(rs, ",")+"]")))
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

func TestDocumentNoExistsAsksATableOfTheModule(t *testing.T) {
	cat, err := NewCatalogue([]z0.Interface{Order{}, PolicyVersion{}, PolicyHead{}, PolicyApproval{}, PolicyActivation{}})
	if err != nil {
		t.Fatal(err)
	}
	row := `[{"key":"r","title":"R","when":{"m":{"exists":[{"field":"id","gt":"0"}]}},"effect":"allow"}]`
	for _, c := range []struct{ res, ref string }{
		{"policy_version", "parent_id"}, {"policy_head", "active_id"}, {"policy_approval", "policy_version_id"}, {"policy_activation", "policy_version_id"},
		{"policy_version", "nothing"}, // even where the reference is not there: the resource is refused first
	} {
		col := `[{"key":"m","title":"M","source":"exists","field":"` + c.res + `.` + c.ref + `"}]`
		refused(t, golden("order", col, row), cat, FaultBadValue, "/tables/0/rows/0/when/m")
	}
	// nor from inside the conditions of an exists on another resource
	nested := `[{"key":"r","title":"R","when":{"m":{"exists":[{"exists":{"resource":"policy_approval","field":"policy_version_id","where":[{"field":"reason","eq":"x"}]}}]}},"effect":"allow"}]`
	col := `[{"key":"m","title":"M","source":"exists","field":"membership.order_id"}]`
	cat2, _ := NewCatalogue([]z0.Interface{Order{}, Membership{}, PolicyVersion{}, PolicyHead{}, PolicyApproval{}, PolicyActivation{}})
	refused(t, golden("order", col, nested), cat2, FaultBadValue, "/tables/0/rows/0/when/m")
}
