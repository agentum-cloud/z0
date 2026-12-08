// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"fmt"
	"testing"
)

// The list of the request (the partitions it may enter) is one array for a Store, so MaxIn does not bound it: a service account that is a
// member of 5,000 companies has a list of 5,000 ids. An ordinary In or NotIn of a rule is still bounded.
func TestAListOfTheRequestIsNotBoundedByMaxIn(t *testing.T) {
	r := Resource{Name: "invoice", Plural: "invoices", Fields: []Field{{Name: "company_id", Type: Ref}}}
	ids := make([]any, 5000)
	for i := range ids {
		ids[i] = fmt.Sprintf("00000000-0000-4000-8000-%012d", i)
	}
	for _, c := range []Cond{CondNotInArray("company_id", ids), CondInArray("company_id", ids)} {
		fs, err := r.Scope([]Cond{c})
		if list, _ := fs[0].Value.([]any); err != nil || !fs[0].Array || len(list) != len(ids) {
			t.Errorf("a list of %d ids: err %v array %v members %d, want it kept whole", len(ids), err, fs[0].Array, len(list))
		}
	}
	if _, err := r.Scope([]Cond{CondNotIn("company_id", ids...)}); err == nil {
		t.Errorf("a NotIn of %d values that is no list of the request is accepted: MaxIn is %d", len(ids), MaxIn)
	}
}
