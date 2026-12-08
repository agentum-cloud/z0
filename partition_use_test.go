// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
)

// TestAModuleRowOnAPartitionedResourceIsRefused: a module writes as itself, with no actor and no partition, and the app gives it rows for
// each Need; the generated row of a partitioned resource refuses such a request, so a Need on one (or on the root) is a rule that can
// never admit. The start refuses it, naming the module and the resource; a Need on a Global resource stands.
func TestAModuleRowOnAPartitionedResourceIsRefused(t *testing.T) {
	for _, res := range []string{"pt_bill", "pt_bill_line", "pt_firm"} {
		_, mod := WithModule("pt_mod", Need{Resource: res, Op: OpDelete})
		wantFault(t, ptFault(t, ptApp(), ptStrict(), mod), `"pt_mod"`, `"`+res+`"`, "partition")
	}
	_, ok := WithModule("pt_mod", Need{Resource: "pt_money", Op: OpDelete}, Need{Resource: "decision", Op: OpPatch})
	if err := ptFault(t, ptApp(), ptStrict(), ok); err != nil {
		t.Errorf("a module that writes Global resources: %v", err)
	}
}

// TestTheBypassesTouchNoPartitionedResource: what skips the judge (the activation and stop steps of a version, the SQL of identity on its
// users and keys, the outbox, the sweeps of the files) writes only Global resources or tables that are no resource. The start refuses a
// partitioned resource of one of those names and says which bypass writes it.
func TestTheBypassesTouchNoPartitionedResource(t *testing.T) {
	rs, err := resources(ptApp())
	if err != nil {
		t.Fatal(err)
	}
	c := newConfig([]Option{ptStrict()})
	if err := c.check(rs); err != nil {
		t.Fatalf("a sound app: %v", err)
	}
	for _, b := range judgeBypasses {
		for _, name := range b.writes {
			for _, r := range rs {
				if r.Name == name && r.Partition.Kind != model.PartitionGlobal {
					t.Errorf("%s writes %q, which is not Global: %+v", b.what, name, r.Partition)
				}
			}
			bad := append(ptBase(), ptRes(name, byPath("firm"), ptEdge("firm", "firm")))
			hand := newConfig([]Option{WithPartitioning(Strict, Entitled("seat", "user", "firm"))})
			wantFault(t, hand.partitionedUseFault(bad), `"`+name+`"`, b.what)
		}
	}
	for _, name := range []string{"decision", "decision_version", "user", "api_key", "z0_outbox", "z0_files", "z0_file_chunks"} {
		found := false
		for _, b := range judgeBypasses {
			found = found || slicesHas(b.writes, name)
		}
		if !found {
			t.Errorf("no bypass lists %q", name)
		}
	}
}

func slicesHas(xs []string, s string) bool {
	for _, x := range xs {
		if x == s {
			return true
		}
	}
	return false
}

// TestAPublicPartitionedResourceIsRefused: a first table that lets a visitor (a request with no token, $request.anonymous) do something on a
// partitioned resource is refused at the start: the visitor has no partition, so the table would promise what the judge never gives.
func TestAPublicPartitionedResourceIsRefused(t *testing.T) {
	seed := func(res, when string) Option {
		return WithSeed([]byte(`[{"name":"t","resource":"` + res + `","table":{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]}],` +
			`"rows":[{"key":"r","when":` + when + `,"then":{"effect":"allow"}}]}}]`))
	}
	const visitor, signedIn = `{"field":"$request.anonymous","eq":true}`, `{"field":"$request.action","eq":"get"}`
	for _, res := range []string{"pt_bill", "pt_bill_line", "pt_firm"} {
		wantFault(t, ptFault(t, ptApp(), ptStrict(), seed(res, visitor)), `"`+res+`"`, "visitor")
	}
	if err := ptFault(t, ptApp(), ptStrict(), seed("pt_money", visitor)); err != nil {
		t.Errorf("a visitor on a Global resource: %v", err)
	}
	if err := ptFault(t, ptApp(), ptStrict(), seed("pt_bill", signedIn)); err != nil {
		t.Errorf("a table with no visitor row on a partitioned resource: %v", err)
	}
}
