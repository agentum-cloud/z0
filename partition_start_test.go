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
