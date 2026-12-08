// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"slices"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
)

// A unique key of a partitioned resource starts with the partition column, so the key a CreateIfAbsentOn names is the column's too, in any
// order, as for any tuple; the bare name of the declared field is none of the resource's keys and the refusal says the ones it has.
func TestAPartitionedKeyIsNamedWithThePartitionColumn(t *testing.T) {
	r := model.Resource{
		Name: "invoice", Plural: "invoices",
		Partition: model.Partition{Kind: model.PartitionPath, Path: "firm"},
		Fields: []model.Field{
			{Name: "firm_id", Type: model.Ref, Target: "firm", Immutable: true, Filter: true},
			{Name: "ref", Type: model.String, MaxLength: 40, Unique: true},
			{Name: "code", Type: model.String, MaxLength: 40, Unique: true},
		},
	}
	for _, key := range []string{"firm_id,ref", "ref,firm_id"} {
		u, err := uniqueKeyOf(r, key)
		if err != nil || !slices.Equal(u.Columns, []string{"firm_id", "ref"}) {
			t.Errorf("the key %q: %v, %v, want the columns firm_id, ref", key, u.Columns, err)
		}
	}
	for _, key := range []string{"ref", "firm_id", "firm_id,ref,code", "company_id,ref"} {
		_, err := uniqueKeyOf(r, key)
		if err == nil || !strings.Contains(err.Error(), "firm_id,ref") || !strings.Contains(err.Error(), "firm_id,code") {
			t.Errorf("the key %q: %v, want a refusal that names the keys firm_id,ref and firm_id,code", key, err)
		}
	}
}
