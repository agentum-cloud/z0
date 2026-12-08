// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"reflect"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
)

// PtFirm is the root of the partitioning tests: it declares nothing.
type PtFirm struct{ Schema }

func (PtFirm) Fields() []Field { return []Field{String("name").MaxLen(100)} }

// PtPerson is the user of the partitioning tests: Global.
type PtPerson struct{ Schema }

func (PtPerson) Fields() []Field { return []Field{String("name").MaxLen(100)} }
func (PtPerson) Global() bool    { return true }

// PtSeat is the entitlement: a person may enter a firm. Global, one record for a person and a firm.
type PtSeat struct{ Schema }

func (PtSeat) Fields() []Field { return []Field{String("title").MaxLen(100).Optional()} }
func (PtSeat) Edges() []Edge {
	return []Edge{To("user", PtPerson{}), To("firm", PtFirm{})}
}
func (PtSeat) Indexes() []Index { return []Index{Unique("user", "firm")} }
func (PtSeat) Global() bool     { return true }

// PtBill belongs to the partition of its firm, which z0 adds: it declares nothing.
type PtBill struct{ Schema }

func (PtBill) Fields() []Field { return []Field{Int("total"), String("number").MaxLen(20).Unique()} }

// PtBillLine is a line of a bill: one edge, and the firm z0 adds.
type PtBillLine struct{ Schema }

func (PtBillLine) Fields() []Field { return []Field{Int("qty")} }
func (PtBillLine) Edges() []Edge   { return []Edge{To("bill", PtBill{}).Immutable()} }

// PtMoney is shared by every firm.
type PtMoney struct{ Schema }

func (PtMoney) Fields() []Field { return []Field{String("code").MaxLen(3).Unique()} }
func (PtMoney) Global() bool    { return true }

// PtMemo says nothing: in a partitioned app it is partitioned.
type PtMemo struct{ Schema }

func (PtMemo) Fields() []Field { return []Field{String("text").MaxLen(100)} }

// PtNote is an Unstored resource that says nothing.
type PtNote struct{ Schema }

func (PtNote) Fields() []Field { return []Field{String("text").MaxLen(100)} }
func (PtNote) Unstored() bool  { return true }

// ptStrict is the option every partitioning test gives: the entitlement is PtSeat's.
func ptStrict() Option { return WithPartitioning(Entitled("pt_seat", "user", "firm")) }

// ptAssembled is the resources the start serves: the declarations of the schemas, the partition edges added and the faults of the options.
func ptAssembled(t *testing.T, schemas []Interface, opts ...Option) ([]model.Resource, error) {
	t.Helper()
	rs, err := resources(schemas)
	if err != nil {
		t.Fatalf("the declaration of the schemas: %v", err)
	}
	return newConfig(opts).check(rs)
}

// ptFault is what the start says of the schemas with the options: the declaration errors of the resources, then those of the options.
func ptFault(t *testing.T, schemas []Interface, opts ...Option) error {
	t.Helper()
	_, err := ptAssembled(t, schemas, opts...)
	return err
}

// ptApp is the schemas of a sound partitioned app, with more.
func ptApp(more ...Interface) []Interface {
	return append([]Interface{PtFirm{}, PtPerson{}, PtSeat{}, PtBill{}, PtBillLine{}, PtMoney{}}, more...)
}

// wantFault fails unless err holds every text.
func wantFault(t *testing.T, err error, texts ...string) {
	t.Helper()
	if err == nil {
		t.Fatalf("the start went on: want a fault with %q", texts)
	}
	for _, s := range texts {
		if !strings.Contains(err.Error(), s) {
			t.Errorf("the fault %q lacks %q", err, s)
		}
	}
}

// TestAResourceThatSaysNothingIsPartitioned: in an app that partitions, a resource that does not say Global is partitioned by its edge
// firm, which z0 added; the root, the entitlement, its user and the core resources keep what they are.
func TestAResourceThatSaysNothingIsPartitioned(t *testing.T) {
	rs, err := ptAssembled(t, ptApp(PtMemo{}), ptStrict())
	if err != nil {
		t.Fatalf("a sound app: %v", err)
	}
	for _, name := range []string{"pt_memo", "pt_bill", "pt_bill_line"} {
		if got, want := resourceNamed(t, rs, name).Partition.Path, "firm"; got != want || resourceNamed(t, rs, name).Partition.Kind != model.PartitionPath {
			t.Errorf("%s: partition %+v, want the path %q", name, resourceNamed(t, rs, name).Partition, want)
		}
	}
	for _, name := range []string{"pt_firm", "pt_seat", "pt_person", "pt_money", "decision", "flow_run"} {
		if k := resourceNamed(t, rs, name).Partition.Kind; k == model.PartitionPath {
			t.Errorf("%s is partitioned by an edge", name)
		}
	}
	// the root is partitioned by its own id: it says nothing and keeps it
	if k := resourceNamed(t, rs, "pt_firm").Partition.Kind; k != model.PartitionUndeclared {
		t.Errorf("the root: kind %d", k)
	}
}

// TestTheColumnIsAddedToEveryPartitionedResource: each partitioned resource has one required Immutable edge firm to the root, so the
// column firm_id; a Global resource and the root have none; the declarations the app made are not touched.
func TestTheColumnIsAddedToEveryPartitionedResource(t *testing.T) {
	declared, err := resources(ptApp(PtMemo{}))
	if err != nil {
		t.Fatal(err)
	}
	rs, err := newConfig([]Option{ptStrict()}).check(declared)
	if err != nil {
		t.Fatal(err)
	}
	partitioned := 0
	for _, r := range rs {
		f, has := r.Field("firm_id")
		if r.Partition.Kind != model.PartitionPath {
			if has && r.Name != "pt_seat" {
				t.Errorf("%s is not partitioned and has the column", r.Name)
			}
			continue
		}
		partitioned++
		if !has || f.Type != model.Ref || f.Target != "pt_firm" || f.Optional || !f.Immutable || !f.Filter {
			t.Errorf("%s: the column is %+v, want a required Immutable edge to pt_firm", r.Name, f)
		}
		if r.PartitionColumn() != "firm_id" {
			t.Errorf("%s: PartitionColumn %q", r.Name, r.PartitionColumn())
		}
	}
	if partitioned != 3 {
		t.Errorf("%d resources are partitioned, want pt_bill, pt_bill_line and pt_memo", partitioned)
	}
	if _, has := resourceNamed(t, declared, "pt_bill").Field("firm_id"); has {
		t.Error("the declared resources were changed")
	}
	if root := resourceNamed(t, rs, "pt_firm"); len(root.Inbound) < 4 {
		t.Errorf("the root has %d inbound links, want those of the added edges", len(root.Inbound))
	}
}

// TestAnAppWithoutPartitioningBehavesAsBefore: with no WithPartitioning a resource that says Global keeps it, a resource that says nothing
// gets no column and no partition, and no unique is prefixed.
func TestAnAppWithoutPartitioningBehavesAsBefore(t *testing.T) {
	declared, err := resources(ptApp(PtMemo{}))
	if err != nil {
		t.Fatal(err)
	}
	rs, err := newConfig(nil).check(declared)
	if err != nil {
		t.Fatalf("an app that does not partition: %v", err)
	}
	if !reflect.DeepEqual(rs, declared) {
		t.Error("the resources changed")
	}
	if k := resourceNamed(t, rs, "pt_money").Partition.Kind; k != model.PartitionGlobal {
		t.Errorf("pt_money: kind %d, want Global", k)
	}
	if k := resourceNamed(t, rs, "pt_bill").Partition.Kind; k != model.PartitionUndeclared {
		t.Errorf("pt_bill: kind %d, want none", k)
	}
	if cols := resourceNamed(t, rs, "pt_bill").UniqueIndexes()[0].Columns; !reflect.DeepEqual(cols, []string{"number"}) {
		t.Errorf("the unique of pt_bill: %v", cols)
	}
}

// TestTheCoreDeclarationsCannotBeChangedByTheApp: the five definition tables of core are Global, the three run tables are stamped, an
// app cannot give a core schema another mark (no core type has the method an app may write, and a type of an app that takes a core name
// stops the start), and the unexported method that holds the mark cannot be written outside the package.
func TestTheCoreDeclarationsCannotBeChangedByTheApp(t *testing.T) {
	rs, err := resources([]Interface{PtFirm{}})
	if err != nil {
		t.Fatal(err)
	}
	global := model.Partition{Kind: model.PartitionGlobal}
	for _, name := range []string{"decision", "decision_version", "decision_approval", "flow", "flow_version"} {
		if got := resourceNamed(t, rs, name).Partition; got != global {
			t.Errorf("%s: partition %+v, want Global", name, got)
		}
	}
	for _, s := range coreSchemas {
		if _, ok := reflect.TypeOf(s).MethodByName("Global"); ok {
			t.Errorf("%T has an exported Global method: an app could shadow it by embedding", s)
		}
	}
	_, err = resources([]Interface{PtFirm{}, Decision{}})
	if err == nil || !strings.Contains(err.Error(), `"decision"`) || !strings.Contains(err.Error(), "already used") {
		t.Errorf("an app resource named decision: %v", err)
	}
}

// Decision has the name of a core resource.
type Decision struct{ Schema }

func (Decision) Fields() []Field { return []Field{String("name").MaxLen(100)} }

func resourceNamed(t *testing.T, rs []model.Resource, name string) model.Resource {
	t.Helper()
	for _, r := range rs {
		if r.Name == name {
			return r
		}
	}
	t.Fatalf("no resource %q", name)
	return model.Resource{}
}

// TestTheFlowRunTablesArePartitionedByTheirStamp: a run, a step and a wait are marked as partitioned by the column partition_id that the
// engine writes once; the column itself is another story, the mark is the declaration.
func TestTheFlowRunTablesArePartitionedByTheirStamp(t *testing.T) {
	rs, err := resources([]Interface{PtFirm{}})
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"flow_run", "flow_step", "flow_wait"} {
		want := model.Partition{Kind: model.PartitionStamp, Field: "partition_id"}
		if got := resourceNamed(t, rs, name).Partition; got != want {
			t.Errorf("%s: partition %+v, want %+v", name, got, want)
		}
	}
}

// ptRes is a resource built by hand, for the faults that no schema type would show without a type for each.
func ptRes(name string, p model.Partition, fields ...model.Field) model.Resource {
	return model.Resource{Name: name, Plural: name + "s", Fields: fields, Partition: p}
}

// ptEdge is the field of an edge: required and Immutable unless said.
func ptEdge(name, target string, opts ...func(*model.Field)) model.Field {
	f := model.Field{Name: name + "_id", Type: model.Ref, Target: target, Immutable: true}
	for _, o := range opts {
		o(&f)
	}
	return f
}

func optional(f *model.Field) { f.Optional = true }
func mutable(f *model.Field)  { f.Immutable = false }

func byPath(p string) model.Partition { return model.Partition{Kind: model.PartitionPath, Path: p} }

var ptGlobal = model.Partition{Kind: model.PartitionGlobal}

// ptEnt is the entitlement of the base app.
var ptEnt = &model.Entitlement{Resource: "seat", User: "user", Root: "firm"}

// ptBase is the root, a Global user and the entitlement of a sound app, named firm, person and seat.
func ptBase() []model.Resource {
	seat := ptRes("seat", ptGlobal, ptEdge("user", "person"), ptEdge("firm", "firm"))
	seat.Uniques = []model.Unique{{Names: []string{"user", "firm"}}}
	return []model.Resource{ptRes("firm", model.Partition{}), ptRes("person", ptGlobal), seat}
}

// ptCheck is the faults of the partitions of the base app with more resources, after the partition edges are added.
func ptCheck(more ...model.Resource) error {
	return model.CheckPartition(model.AddPartitionEdges(append(ptBase(), more...), ptEnt), ptEnt)
}

// TestThePartitionEdgeMustBeRequiredAndImmutable: a resource that declares the edge of the column itself uses it, and the start refuses
// it optional, mutable or to another resource than the root, naming the resource and the edge; a resource with none gets a sound one.
func TestThePartitionEdgeMustBeRequiredAndImmutable(t *testing.T) {
	none := model.Partition{}
	if err := ptCheck(ptRes("bill", none, ptEdge("firm", "firm")), ptRes("memo", none, model.Field{Name: "text", Type: model.String})); err != nil {
		t.Fatalf("a sound edge, and none declared: %v", err)
	}
	wantFault(t, ptCheck(ptRes("bill", none, ptEdge("firm", "firm", optional))), `"bill"`, `"firm"`, "required")
	wantFault(t, ptCheck(ptRes("bill", none, ptEdge("firm", "firm", mutable))), `"bill"`, `"firm"`, "Immutable")
	wantFault(t, ptCheck(ptRes("bill", none, ptEdge("firm", "person"))), `"bill"`, `"firm"`, "edge to the root")
	// an edge of the other resources is an ordinary one: it may change, and the partition edge of its own resource is sound
	if err := ptCheck(ptRes("bill", none), ptRes("line", none, ptEdge("bill", "bill", mutable))); err != nil {
		t.Errorf("a parent edge that may move: %v", err)
	}
}

// TestAFieldNamedLikeThePartitionColumnIsRefused: z0 adds the column firm_id, so a field of that name stops the start and says what to do.
func TestAFieldNamedLikeThePartitionColumnIsRefused(t *testing.T) {
	wantFault(t, ptCheck(ptRes("bill", model.Partition{}, model.Field{Name: "firm_id", Type: model.String})), `"bill"`, `"firm_id"`, "partition column")
	if err := ptCheck(ptRes("rate", ptGlobal, model.Field{Name: "firm_id", Type: model.String})); err != nil {
		t.Errorf("a Global resource may name a field firm_id: %v", err)
	}
}

// TestAnUnstoredPartitionedResourceGetsAPlainColumn: an Unstored resource has no table and no edge, so z0 gives it a field firm_id of the
// kind of an id (the root's), which the record handed to Allowed must hold; it is no edge: the root has no link back to the resource.
func TestAnUnstoredPartitionedResourceGetsAPlainColumn(t *testing.T) {
	rs, err := ptAssembled(t, ptApp(PtNote{}), ptStrict())
	if err != nil {
		t.Fatalf("an Unstored resource that says nothing: %v", err)
	}
	r := resourceNamed(t, rs, "pt_note")
	f, ok := r.Field("firm_id")
	if !ok || f.Type != model.Ref || f.Target != "pt_firm" || f.Optional {
		t.Errorf("pt_note: the column is %+v", f)
	}
	for _, in := range resourceNamed(t, rs, "pt_firm").Inbound {
		if in.From == "pt_note" {
			t.Errorf("the root links back to the Unstored resource: %+v", in)
		}
	}
	if r.Partition.Kind != model.PartitionPath || r.PartitionColumn() != "firm_id" {
		t.Errorf("pt_note: partition %+v", r.Partition)
	}
}

// TestARequiredEdgeToTheRootUnderAnotherNameIsWarned: a required edge to the root that is not the partition edge is an ordinary reference
// beside the column, which the author may not mean: the start warns, and says nothing of an optional one or of the partition edge itself.
func TestARequiredEdgeToTheRootUnderAnotherNameIsWarned(t *testing.T) {
	none := model.Partition{}
	rs := model.AddPartitionEdges(append(ptBase(), ptRes("warehouse", none, ptEdge("owner", "firm")), ptRes("credit", none, ptEdge("partner", "firm", optional))), ptEnt)
	ws := model.PartitionWarnings(rs, ptEnt)
	if len(ws) != 1 || !strings.Contains(ws[0], `"warehouse"`) || !strings.Contains(ws[0], `"owner"`) || !strings.Contains(ws[0], "rename it to") {
		t.Errorf("warnings %q, want one for warehouse.owner", ws)
	}
}

// ptMut is the faults of the base app after mut changed its root, user and entitlement resources, with more resources.
func ptMut(mut func(firm, person, seat *model.Resource), more ...model.Resource) error {
	rs := ptBase()
	mut(&rs[0], &rs[1], &rs[2])
	return model.CheckPartition(append(rs, more...), ptEnt)
}

// TestAGlobalEdgeToAPartitionedResourceIsRefused: a Global resource is no way round the partition: an edge to a partitioned resource
// stops the start and names both; an edge to the root or to another Global resource is allowed.
func TestAGlobalEdgeToAPartitionedResourceIsRefused(t *testing.T) {
	bill := ptRes("bill", model.Partition{}, ptEdge("firm", "firm"))
	wantFault(t, ptCheck(bill, ptRes("rate", ptGlobal, ptEdge("bill", "bill"))), `"rate"`, `"bill"`, "Global")
	wantFault(t, ptCheck(bill, ptRes("rate", ptGlobal, ptEdge("bill", "bill", optional))), `"rate"`, `"bill"`)
	if err := ptCheck(bill, ptRes("rate", ptGlobal, ptEdge("firm", "firm"), ptEdge("who", "person"))); err != nil {
		t.Errorf("a Global with an edge to the root and to a Global: %v", err)
	}
}

// TestTheEntitlementMustBeGlobal: the resource of Entitled and the user it names are Global: an isolated entitlement would hide every
// membership from the person it admits.
func TestTheEntitlementMustBeGlobal(t *testing.T) {
	wantFault(t, ptMut(func(_, _, seat *model.Resource) { seat.Partition = byPath("firm") }), `"seat"`, "Global")
	wantFault(t, ptMut(func(_, _, seat *model.Resource) { seat.Partition = model.Partition{} }), `"seat"`, "Global")
	wantFault(t, ptMut(func(_, person, _ *model.Resource) { person.Partition = byPath("x") }), `"person"`, "Global")
	wantFault(t, ptMut(func(_, _, seat *model.Resource) { seat.Fields = seat.Fields[1:] }), `"seat"`, `"user"`)
	// an entitlement that says nothing is not partitioned by the column: the start says it must be Global, as before
	rs := ptBase()
	rs[2].Partition = model.Partition{}
	wantFault(t, model.CheckPartition(model.AddPartitionEdges(rs, ptEnt), ptEnt), `"seat"`, "Global")
}

// TestTheUserEdgeOfTheEntitlementIsTheDeclaredOne: the user the list of partitions is read for is the edge Entitled names, so the start
// refuses a declaration whose user edge is not an edge of the entitlement resource, or leads to no resource.
func TestTheUserEdgeOfTheEntitlementIsTheDeclaredOne(t *testing.T) {
	wantFault(t, ptMut(func(_, _, seat *model.Resource) { seat.Fields = seat.Fields[1:] }), `"seat"`, `"user"`, "no edge")
	wantFault(t, ptMut(func(_, _, seat *model.Resource) { seat.Fields[0].Target = "ghost" }), `"seat"`, `"ghost"`, "no resource")
}

// TestTheEntitlementUserFieldMustBeRequired: a membership with no user or no root would be a row that admits nobody and blocks nothing; the
// start refuses the optional edge, so a row of that kind cannot be written.
func TestTheEntitlementUserFieldMustBeRequired(t *testing.T) {
	wantFault(t, ptMut(func(_, _, seat *model.Resource) { seat.Fields[0].Optional = true }), `"seat"`, `edge "user"`, "required")
	wantFault(t, ptMut(func(_, _, seat *model.Resource) { seat.Fields[1].Optional = true }), `"seat"`, `edge "firm"`, "required")
}

// TestTheEntitlementNeedsAUniqueUserAndRoot: one live record for a user and a root, in either order, with no limit that lets a second in.
func TestTheEntitlementNeedsAUniqueUserAndRoot(t *testing.T) {
	wantFault(t, ptMut(func(_, _, seat *model.Resource) { seat.Uniques = nil }), `"seat"`, "Unique(user, firm)")
	wantFault(t, ptMut(func(_, _, seat *model.Resource) { seat.Uniques = []model.Unique{{Names: []string{"user"}}} }), `"seat"`, "Unique(user, firm)")
	wantFault(t, ptMut(func(_, _, seat *model.Resource) {
		seat.Uniques = []model.Unique{{Names: []string{"user", "firm"}, Field: "gone"}}
	}), `"seat"`, "Unique(user, firm)")
	if err := ptMut(func(_, _, seat *model.Resource) { seat.Uniques = []model.Unique{{Names: []string{"firm", "user"}}} }); err != nil {
		t.Errorf("the tuple in the other order: %v", err)
	}
}

// TestAGlobalOnTheRootIsRefused: the root is partitioned by its own id and declares nothing; a Global would open it to every partition.
func TestAGlobalOnTheRootIsRefused(t *testing.T) {
	wantFault(t, ptMut(func(firm, _, _ *model.Resource) { firm.Partition = ptGlobal }), `"firm"`, "root", "Global()")
}
