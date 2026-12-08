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
