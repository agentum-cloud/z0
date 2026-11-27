package model

import "testing"

func TestValidateListRules(t *testing.T) {
	with := func(f ...Field) Resource { return Resource{Name: "t", Plural: "ts", Fields: f} }
	for name, c := range map[string]struct {
		r       Resource
		wantErr bool
	}{
		"sorted required int":   {with(Field{Name: "a", Type: Int, Required: true, Sort: true}), false},
		"sorted required time":  {with(Field{Name: "a", Type: Time, Required: true, Sort: true}), false},
		"filtered text":         {with(Field{Name: "a", Type: String, Filter: true}), false},
		"filtered and sorted":   {with(Field{Name: "a", Type: Int, Required: true, Filter: true, Sort: true}), false},
		"sort not required":     {with(Field{Name: "a", Type: Int, Sort: true}), true},
		"sort text":             {with(Field{Name: "a", Type: String, Required: true, Sort: true}), true},
		"reserved name":         {with(Field{Name: "limit", Type: Int, Filter: true}), true},
		"reserved cursor":       {with(Field{Name: "cursor", Type: String, Filter: true}), true},
		"a field called sort":   {with(Field{Name: "sort", Type: String}), false}, // not filterable, so no parameter
		"suffix collision":      {with(Field{Name: "a", Type: Int, Filter: true}, Field{Name: "a_gte", Type: Int, Filter: true}), true},
		"built-in collision":    {with(Field{Name: "created_at_gte", Type: Time, Filter: true}), true},
		"suffix without filter": {with(Field{Name: "a", Type: Int, Filter: true}, Field{Name: "a_gte", Type: Int}), false},
	} {
		if err := c.r.Validate(); (err != nil) != c.wantErr {
			t.Errorf("%s: Validate() = %v, wantErr %v", name, err, c.wantErr)
		}
	}
}
