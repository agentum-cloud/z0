// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package model

import "testing"

func TestValidateListRules(t *testing.T) {
	t.Parallel()
	with := func(f ...Field) Resource { return Resource{Name: "t", Plural: "ts", Fields: f} }
	for name, c := range map[string]struct {
		r       Resource
		wantErr bool
	}{
		"sorted required int":   {with(Field{Name: "a", Type: Int, Sort: true}), false},
		"sorted required time":  {with(Field{Name: "a", Type: Time, Sort: true}), false},
		"filtered text":         {with(Field{Name: "a", Type: String, MaxLength: 100, Optional: true, Filter: true}), false},
		"filtered and sorted":   {with(Field{Name: "a", Type: Int, Filter: true, Sort: true}), false},
		"sort not required":     {with(Field{Name: "a", Type: Int, Optional: true, Sort: true}), true},
		"sort text":             {with(Field{Name: "a", Type: String, Sort: true}), true},
		"reserved name":         {with(Field{Name: "limit", Type: Int, Optional: true, Filter: true}), true},
		"reserved cursor":       {with(Field{Name: "cursor", Type: String, MaxLength: 100, Optional: true, Filter: true}), true},
		"a field called sort":   {with(Field{Name: "sort", Type: String, Optional: true}), false}, // not filterable, so no parameter
		"suffix collision":      {with(Field{Name: "a", Type: Int, Optional: true, Filter: true}, Field{Name: "a_gte", Type: Int, Optional: true, Filter: true}), true},
		"built-in collision":    {with(Field{Name: "created_at_gte", Type: Time, Optional: true, Filter: true}), true},
		"suffix without filter": {with(Field{Name: "a", Type: Int, Optional: true, Filter: true}, Field{Name: "a_gte", Type: Int, Optional: true}), false},
	} {
		if err := c.r.Validate(); (err != nil) != c.wantErr {
			t.Errorf("%s: Validate() = %v, wantErr %v", name, err, c.wantErr)
		}
	}
}
