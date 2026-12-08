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

func (PtPerson) Fields() []Field      { return []Field{String("name").MaxLen(100)} }
func (PtPerson) Partition() Partition { return Global() }

// PtSeat is the entitlement: a person may enter a firm. Global, one record for a person and a firm.
type PtSeat struct{ Schema }

func (PtSeat) Fields() []Field { return []Field{String("title").MaxLen(100).Optional()} }
func (PtSeat) Edges() []Edge {
	return []Edge{To("user", PtPerson{}), To("firm", PtFirm{})}
}
func (PtSeat) Indexes() []Index     { return []Index{Unique("user", "firm")} }
func (PtSeat) Partition() Partition { return Global() }

// PtBill belongs to the partition of its firm.
type PtBill struct{ Schema }

func (PtBill) Fields() []Field      { return []Field{Int("total")} }
func (PtBill) Edges() []Edge        { return []Edge{To("firm", PtFirm{}).Immutable()} }
func (PtBill) Partition() Partition { return PartitionBy("firm") }

// PtBillLine belongs to the partition of the firm of its bill: two edges, one hop.
type PtBillLine struct{ Schema }

func (PtBillLine) Fields() []Field      { return []Field{Int("qty")} }
func (PtBillLine) Edges() []Edge        { return []Edge{To("bill", PtBill{}).Immutable()} }
func (PtBillLine) Partition() Partition { return PartitionBy("bill.firm") }

// PtMoney is shared by every firm.
type PtMoney struct{ Schema }

func (PtMoney) Fields() []Field      { return []Field{String("code").MaxLen(3)} }
func (PtMoney) Partition() Partition { return Global() }

// PtMemo declares no partition.
type PtMemo struct{ Schema }

func (PtMemo) Fields() []Field { return []Field{String("text").MaxLen(100)} }

// ptStrict is the option every partitioning test gives: the entitlement is PtSeat's.
func ptStrict() Option { return WithPartitioning(Strict, Entitled("pt_seat", "user", "firm")) }

// ptFault is what the start says of the schemas with the options: the declaration errors of the resources, then those of the options.
func ptFault(t *testing.T, schemas []Interface, opts ...Option) error {
	t.Helper()
	rs, err := resources(schemas)
	if err != nil {
		t.Fatalf("the declaration of the schemas: %v", err)
	}
	return newConfig(opts).check(rs)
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

// TestStrictRefusesAnUndeclaredResource: in Strict a resource that declares neither PartitionBy nor Global stops the start and is named;
// the core resources (marked by core) and the root (partitioned by its own id) need no declaration.
func TestStrictRefusesAnUndeclaredResource(t *testing.T) {
	if err := ptFault(t, ptApp(), ptStrict()); err != nil {
		t.Fatalf("a sound app: %v", err)
	}
	err := ptFault(t, ptApp(PtMemo{}), ptStrict())
	wantFault(t, err, `"pt_memo"`, "declares no partition")
	if strings.Contains(err.Error(), `"pt_firm"`) || strings.Contains(err.Error(), `"decision"`) {
		t.Errorf("the root or a core resource is named: %v", err)
	}
}

// TestADeclarationWithoutPartitioningIsRefused: a PartitionBy with no WithPartitioning stops the start and names the resource; a Global
// alone is allowed (a module may declare it in an app that does not partition).
func TestADeclarationWithoutPartitioningIsRefused(t *testing.T) {
	wantFault(t, ptFault(t, []Interface{PtFirm{}, PtBill{}}), `"pt_bill"`, "WithPartitioning")
	if err := ptFault(t, []Interface{PtMoney{}, PtMemo{}}); err != nil {
		t.Errorf("a Global with no partitioning: %v", err)
	}
}

// TestRemovingTheLastDeclarationStillStartsStrict: the option is the switch, not the methods: an app whose schemas declare nothing
// still refuses what is undeclared, and says the entitlement is missing too.
func TestRemovingTheLastDeclarationStillStartsStrict(t *testing.T) {
	err := ptFault(t, []Interface{PtFirm{}, PtMemo{}}, ptStrict())
	wantFault(t, err, `"pt_memo"`, "declares no partition", `"pt_seat"`)
}

// Decision has the name of a core resource.
type Decision struct{ Schema }

func (Decision) Fields() []Field      { return []Field{String("name").MaxLen(100)} }
func (Decision) Partition() Partition { return PartitionBy("firm") }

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
		if _, ok := reflect.TypeOf(s).MethodByName("Partition"); ok {
			t.Errorf("%T has an exported Partition method: an app could shadow it by embedding", s)
		}
	}
	_, err = resources([]Interface{PtFirm{}, Decision{}})
	if err == nil || !strings.Contains(err.Error(), `"decision"`) || !strings.Contains(err.Error(), "already used") {
		t.Errorf("an app resource named decision: %v", err)
	}
}

// ptRes is a resource built by hand, for the faults of a path that no schema type would show without a type for each.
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

// ptBase is the root, a Global user and the entitlement of a sound app, named firm, person and seat.
func ptBase() []model.Resource {
	seat := ptRes("seat", ptGlobal, ptEdge("user", "person"), ptEdge("firm", "firm"))
	seat.Uniques = []model.Unique{{Names: []string{"user", "firm"}}}
	return []model.Resource{ptRes("firm", model.Partition{}), ptRes("person", ptGlobal), seat}
}

// ptCheck is the faults of the partitions of the base app with more resources.
func ptCheck(more ...model.Resource) error {
	return model.CheckPartition(append(ptBase(), more...), &model.Entitlement{Resource: "seat", User: "user", Root: "firm"})
}

// TestAPathEdgeMustBeRequiredAndImmutable: every edge of a path is required and Immutable, else a record could leave its partition or
// have none, and the start says which edge of which resource.
func TestAPathEdgeMustBeRequiredAndImmutable(t *testing.T) {
	if err := ptCheck(ptRes("bill", byPath("firm"), ptEdge("firm", "firm"))); err != nil {
		t.Fatalf("a sound path: %v", err)
	}
	wantFault(t, ptCheck(ptRes("bill", byPath("firm"), ptEdge("firm", "firm", optional))), `"bill"`, `edge "firm"`, "required")
	wantFault(t, ptCheck(ptRes("bill", byPath("firm"), ptEdge("firm", "firm", mutable))), `"bill"`, `edge "firm"`, "Immutable")
	wantFault(t, ptCheck(
		ptRes("bill", byPath("firm"), ptEdge("firm", "firm")),
		ptRes("line", byPath("bill.firm"), ptEdge("bill", "bill", mutable))), `"line"`, `edge "bill"`, "Immutable")
	wantFault(t, ptCheck(
		ptRes("bill", byPath("firm"), ptEdge("firm", "firm", optional)),
		ptRes("line", byPath("bill.firm"), ptEdge("bill", "bill"))), `"bill"`, `edge "firm"`, "required")
}

// TestAPathOfFiveHopsIsRefused: a path has at most 4 hops (5 edges); six edges are refused and named, five are not.
func TestAPathOfFiveHopsIsRefused(t *testing.T) {
	var rs []model.Resource
	for i := 1; i <= 6; i++ { // r1 .. r6 each hold the edge next to the following one, r6 holds firm
		name, next := "r"+string(rune('0'+i)), "r"+string(rune('0'+i+1))
		path := strings.Repeat("next.", 6-i) + "firm"
		edge := ptEdge("next", next)
		if i == 6 {
			edge = ptEdge("firm", "firm")
		}
		rs = append(rs, ptRes(name, byPath(path), edge))
	}
	err := ptCheck(rs...)
	wantFault(t, err, `"r1"`, "at most 4 hops")
	if strings.Contains(err.Error(), `"r2"`) {
		t.Errorf("the path of r2 has 5 edges, which is allowed: %v", err)
	}
}

// TestAPathCycleIsRefused: a path that comes back to a resource it has left stops the start, also through an edge to the resource itself.
func TestAPathCycleIsRefused(t *testing.T) {
	wantFault(t, ptCheck(
		ptRes("cyc_a", byPath("b.a"), ptEdge("b", "cyc_b")),
		ptRes("cyc_b", byPath("a.b"), ptEdge("a", "cyc_a"))), `"cyc_a"`, "cycle")
	wantFault(t, ptCheck(ptRes("tree", byPath("parent.parent"), ptEdge("parent", "tree"))), `"tree"`, "cycle")
}

// TestAPathMustEndAtTheRoot: a path that ends at another resource, names no edge, or goes on past the root is refused.
func TestAPathMustEndAtTheRoot(t *testing.T) {
	other := ptRes("other", byPath("firm"), ptEdge("firm", "firm"))
	wantFault(t, ptCheck(other, ptRes("memo", byPath("other"), ptEdge("other", "other"))), `"memo"`, "does not end at the root")
	wantFault(t, ptCheck(ptRes("memo", byPath("nope"), ptEdge("firm", "firm"))), `"memo"`, `"nope" is no edge`)
	wantFault(t, ptCheck(ptRes("memo", byPath("firm.firm"), ptEdge("firm", "firm"))), `"memo"`, "root")
	wantFault(t, ptCheck(ptRes("memo", byPath("firm."), ptEdge("firm", "firm"))), `"memo"`, "dots")
}

// ptMut is the faults of the base app after mut changed its root, user and entitlement resources, with more resources.
func ptMut(mut func(firm, person, seat *model.Resource), more ...model.Resource) error {
	rs := ptBase()
	mut(&rs[0], &rs[1], &rs[2])
	return model.CheckPartition(append(rs, more...), &model.Entitlement{Resource: "seat", User: "user", Root: "firm"})
}

// TestAGlobalEdgeToAPartitionedResourceIsRefused: a Global resource is no way round the partition: an edge to a partitioned resource
// stops the start and names both; an edge to the root or to another Global resource is allowed.
func TestAGlobalEdgeToAPartitionedResourceIsRefused(t *testing.T) {
	bill := ptRes("bill", byPath("firm"), ptEdge("firm", "firm"))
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

// TestAPartitionOnTheRootIsRefused: the root is partitioned by its own id and declares nothing; a PartitionBy would be a cycle and a
// Global would open it to every partition.
func TestAPartitionOnTheRootIsRefused(t *testing.T) {
	wantFault(t, ptMut(func(firm, _, _ *model.Resource) { firm.Partition = ptGlobal }), `"firm"`, "root")
	wantFault(t, ptMut(func(firm, _, _ *model.Resource) { firm.Partition = byPath("firm") }), `"firm"`, "root")
}
