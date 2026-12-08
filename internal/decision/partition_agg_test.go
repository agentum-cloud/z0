// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package decision

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/condition"
	"github.com/agentum-cloud/z0/internal/model"
)

// aggCatalogue is an app of firms: invoices and lines, each partitioned by its own column firm_id; currencies, Global.
func aggCatalogue() App {
	ref := func(name, target string) model.Field {
		return model.Field{Name: name + "_id", Type: model.Ref, Target: target, Immutable: true}
	}
	global := model.Partition{Kind: model.PartitionGlobal}
	cat := AppOf([]model.Resource{
		{Name: "firm", Plural: "firms", Fields: []model.Field{{Name: "name", Type: model.String}}},
		{Name: "seat", Plural: "seats", Fields: []model.Field{ref("user", "person"), ref("firm", "firm")}, Partition: global},
		{Name: "invoice", Plural: "invoices", Fields: []model.Field{ref("firm", "firm"), {Name: "total", Type: model.Int}}, Partition: model.Partition{Kind: model.PartitionPath, Path: "firm"}},
		{Name: "line", Plural: "lines", Fields: []model.Field{ref("firm", "firm"), ref("invoice", "invoice"), {Name: "qty", Type: model.Int}}, Partition: model.Partition{Kind: model.PartitionPath, Path: "firm"}},
		{Name: "currency", Plural: "currencies", Fields: []model.Field{{Name: "code", Type: model.String}, {Name: "rate", Type: model.Int}}, Partition: global},
	})
	cat.Entitlement = &model.Entitlement{Resource: "seat", User: "user", Root: "firm"}
	return cat
}

// aggShape is a table of currency that reads an aggregate in one shape: the inputs, and the condition of its one allow row.
type aggShape struct{ name, inputs, when string }

func count(res string, where ...string) string {
	w := ""
	if len(where) > 0 {
		w = `,"where":` + where[0]
	}
	return fmt.Sprintf(`{"count":{"resource":%q%s}}`, res, w)
}

func fn(f, res, field string) string {
	return fmt.Sprintf(`{%q:{"resource":%q,"field":%q}}`, f, res, field)
}

func in(name, value string) string { return fmt.Sprintf(`{"name":%q,"value":%s}`, name, value) }

const readsNothing = `{"field":"$request.action","ne":null}`

// aggShapes are the places an aggregate or a list of a partitioned resource can stand in a table: one table for each, and the aggregate
// functions, the operands of an arithmetic to any depth, a where, a list read by in and not_in, a row's any and all, a second input.
var aggShapes = []aggShape{
	{"count at the top", in("n", count("invoice")), `{"field":"$input.n","gte":0}`},
	{"count of a second partitioned resource", in("n", count("line")), `{"field":"$input.n","gte":0}`},
	{"count with its own where", in("n", count("invoice", `{"field":"total","gt":5}`)), `{"field":"$input.n","gte":0}`},
	{"count with a nested all and any in its where", in("n", count("invoice", `{"all":[{"any":[{"field":"total","gt":5},{"field":"total","lt":2}]},{"field":"total","ne":null}]}`)), `{"field":"$input.n","gte":0}`},
	{"sum", in("n", fn("sum", "invoice", "total")), `{"field":"$input.n","gte":0}`},
	{"min", in("n", fn("min", "invoice", "total")), `{"field":"$input.n","gte":0}`},
	{"max", in("n", fn("max", "line", "qty")), `{"field":"$input.n","gte":0}`},
	{"mean", in("n", fn("mean", "invoice", "total")), `{"field":"$input.n","gte":0}`},
	{"median", in("n", fn("median", "invoice", "total")), `{"field":"$input.n","gte":0}`},
	{"the left operand of an arithmetic", in("n", `{"+":[`+count("invoice")+`,1]}`), `{"field":"$input.n","gte":0}`},
	{"the right operand of an arithmetic", in("n", `{"-":[1,`+count("invoice")+`]}`), `{"field":"$input.n","gte":0}`},
	{"an arithmetic in an arithmetic", in("n", `{"*":[{"+":[`+count("line")+`,1]},2]}`), `{"field":"$input.n","gte":0}`},
	{"both operands", in("n", `{"/":[`+fn("sum", "invoice", "total")+`,`+count("invoice")+`]}`), `{"field":"$input.n","gte":0}`},
	{"a list of the partitioned resource", in("l", `{"values":{"resource":"invoice","field":"id"}}`), `{"field":"id","in":{"ref":"$input.l"}}`},
	{"a list of a second partitioned resource", in("l", `{"values":{"resource":"line","field":"invoice_id"}}`), `{"field":"id","in":{"ref":"$input.l"}}`},
	{"a list with a where", in("l", `{"values":{"resource":"invoice","field":"id","where":{"field":"total","gt":5}}}`), `{"field":"id","in":{"ref":"$input.l"}}`},
	{"a list read by not_in", in("l", `{"values":{"resource":"invoice","field":"id"}}`), `{"field":"id","not_in":{"ref":"$input.l"}}`},
	{"the second input only", in("a", count("currency")) + "," + in("n", count("invoice")), `{"field":"$input.n","gte":0}`},
	{"the input a row never reads", in("n", count("invoice")), readsNothing},
	{"under an any of the row", in("n", count("invoice")), `{"any":[{"field":"$input.n","gte":0},{"field":"$request.action","eq":"get"}]}`},
	{"under an all of the row", in("n", count("invoice")), `{"all":[{"field":"$request.action","eq":"get"},{"field":"$input.n","gte":0}]}`},
	{"under an any inside an all inside an any", in("n", count("invoice")), `{"any":[{"all":[{"any":[{"field":"$input.n","gte":0}]}]}]}`},
}

// tableOf is the table of currency of one shape, checked by core as a save checks it.
func tableOf(t *testing.T, cat App, res string, s aggShape) Table {
	t.Helper()
	raw := fmt.Sprintf(`{"hit":"PRIORITY","inputs":[%s],"outputs":[{"name":"effect","values":["deny","allow"]}],"rows":[{"key":"r","when":%s,"then":{"effect":"allow"}}]}`, s.inputs, s.when)
	d, err := CheckDecisionTable(cat, res, []byte(raw))
	if err != nil {
		t.Fatalf("%s: %v\n%s", s.name, err, raw)
	}
	return d.Table
}

// Every aggregate and list over a partitioned resource, in any shape, is kept to the list of the request by its own where (not NULL, in
// $request.z0_partitions): the table gets no input and no row for it, and an actor whose chain is longer than itself (an agent acting for a
// person) is no longer refused: the list is the meet. The control of the guard is the compiled plan: with it no where is left unguarded.
func TestEveryAggregateShapeReadsTheListOfTheRequest(t *testing.T) {
	cat := aggCatalogue()
	for _, s := range aggShapes {
		table := tableOf(t, cat, "currency", s)
		with, err := cat.withPartition(cat.Resources["currency"], table)
		if err != nil || len(with.Rows) != 1 {
			t.Errorf("%s: the table of a Global resource that reads a partitioned one holds %d rows, err %v: want its own, no stop row", s.name, len(with.Rows), err)
			continue
		}
		guarded := strings.Contains(string(with.Inputs), `"ne":null`) && strings.Contains(string(with.Inputs), `"in":{"ref":"`+listRef+`"}`)
		if s.name != "the second input only" && s.name != "the input a row never reads" && !guarded || strings.Contains(string(with.Inputs), "z0_entitled") {
			t.Errorf("%s: the aggregates are not guarded by the list of the request: %s", s.name, with.Inputs)
		}
		if p := Compile(cat, cat.Resources["currency"], table); p.Closed != "" {
			t.Errorf("%s: the plan is closed: %s", s.name, p.Closed)
		}
	}
	// the same shapes on the partitioned resource itself: its own row comes last, and nothing is first
	for _, s := range aggShapes[:3] {
		with, err := cat.withPartition(cat.Resources["invoice"], tableOf(t, cat, "invoice", s))
		if err != nil || len(with.Rows) != 2 || with.Rows[1].Key != PartitionRow {
			t.Errorf("%s on invoice: %d rows, last %v, err %v: want the table's own and the partition row last", s.name, len(with.Rows), with.Rows, err)
		}
	}
}

// An agent acting for a person has the meet of both as its list, and an aggregate of the table reads it: the plan allows the agent as it does
// the person (the stop row that refused an agent is gone). An absent list is not an empty one: the guard is NULL.
func TestAnAgentViaAPersonIsNotRefusedByTheTable(t *testing.T) {
	const lan, mai = "11111111-1111-4111-8111-111111111111", "22222222-2222-4222-8222-222222222222"
	cat := aggCatalogue()
	at := time.Unix(1700000000, 0)
	agent := model.Request{Resource: "currency", Op: model.OpGet, Actor: mai, Kind: model.KindAgent, Via: lan, At: at}
	p := Compile(cat, cat.Resources["currency"], tableOf(t, cat, "currency", aggShapes[0]))
	if p.Closed != "" {
		t.Fatalf("the plan is closed: %s", p.Closed)
	}
	if _, _, ok, tr, err := p.Scope(agent, Credential{}); err != nil || !ok || slices.Contains(tr.Deny, "z0-partition-aggregate") {
		t.Errorf("the plan answers ok=%v deny=%v err=%v for an agent for a person, want it allowed as for a person", ok, tr.Deny, err)
	}
}

// A table that reads nothing partitioned is not touched, and the walk of the kinds of a value is complete: a new kind makes this fail until
// a shape is written for it.
func TestAnAggregateTableShapesAreComplete(t *testing.T) {
	if condition.Path != 7 {
		t.Fatalf("a kind of value was added after Path (%d): write the shapes of aggShapes for it, and teach guarder.value what it holds", condition.Path)
	}
	cat := aggCatalogue()
	covered := map[condition.ValueKind]bool{condition.Literal: true, condition.Ref: true, condition.Now: true, condition.Nil: true, condition.Path: true}
	seen := func(kind condition.ValueKind) {
		covered[kind] = true
	}
	for _, s := range aggShapes {
		in, err := condition.ParseInputs([]byte("[" + s.inputs + "]"))
		if err != nil {
			t.Fatalf("%s: %v", s.name, err)
		}
		for i := range in {
			in[i].Value.Each(func(v *condition.Value) { seen(v.Kind) })
		}
	}
	for k := condition.Literal; k <= condition.Path; k++ {
		if !covered[k] {
			t.Errorf("no shape holds a value of kind %d", k)
		}
	}
	// a table of Global resources alone is not marked: its rows and inputs are as written, and an agent for a person is answered
	plain := aggShape{"currencies only", in("n", count("currency")), `{"field":"$input.n","gte":0}`}
	table := tableOf(t, cat, "currency", plain)
	with, err := cat.withPartition(cat.Resources["currency"], table)
	if err != nil || len(with.Rows) != 1 || string(with.Inputs) != string(table.Inputs) {
		t.Errorf("a table that reads no partitioned resource is changed: %d rows, %s, err %v", len(with.Rows), with.Inputs, err)
	}
	// a path over a partitioned resource is refused (it reads rows raw): the plan is closed, or the table does not check
	if _, err := ParseInputs([]byte(`[{"name":"p","value":{"path":{"resource":"line","key":"invoice_id","edge":"invoice_id","from":{"ref":"$actor.id"}}}}]`)); err == nil {
		if _, _, err := cat.guardAggregates(Table{Inputs: []byte(`[{"name":"p","value":{"path":{"resource":"line","key":"invoice_id","edge":"invoice_id","from":{"ref":"$actor.id"}}}}]`)}); err == nil {
			t.Error("a path input over a partitioned resource is not refused")
		}
	}
}

// A value table that reads a partitioned resource has its aggregates guarded and the generated lists first.
func TestAValueTableThatReadsAPartitionedResourceIsGuarded(t *testing.T) {
	cat := aggCatalogue()
	raw := `{"hit":"FIRST","inputs":[{"name":"n","value":` + count("invoice") + `}],"outputs":[{"name":"x","type":"int"}],"rows":[{"key":"r","when":{"field":"$input.n","gte":0},"then":{"x":1}}]}`
	d, err := CheckDecisionTable(cat, "", []byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	got, marked, err := cat.guardValueTable(d.Table)
	if err != nil || !marked || !strings.Contains(string(got.Inputs), `"in":{"ref":"`+listRef+`"}`) || len(got.Rows) != len(d.Rows) {
		t.Errorf("a value table: marked %v err %v rows %d, inputs %s", marked, err, len(got.Rows), got.Inputs)
	}
}
