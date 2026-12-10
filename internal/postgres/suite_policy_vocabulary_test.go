// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres_test

import (
	"context"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/rest"
)

// policyVocabulary: every field and comparison the vocabulary of a resource lists builds a scope that a list answers on every Store,
// and a Secret is not listed (a scope naming it is refused, not run).
func policyVocabulary(t *testing.T, mk func(t *testing.T, rs []model.Resource) model.Store) {
	res := model.Resource{Name: "specimen", Plural: "specimens"}
	for _, f := range specimen.Fields {
		if f.Type == model.Ref {
			f.Target = "specimen"
		}
		f.Filter = f.Type == model.Int
		res.Fields = append(res.Fields, f)
	}
	res.Fields = append(res.Fields,
		model.Field{Name: "v_enum", Type: model.String, Enum: []string{"a", "b"}, Optional: true},
		model.Field{Name: "v_secret", Type: model.String, Secret: true, Optional: true})
	var cur []model.Cond
	res.Policy = func(context.Context, model.Reader, model.Request) (model.Decision, error) {
		return model.Allow(cur...), nil
	}
	rs := model.Link([]model.Resource{res})
	h, err := rest.Handler(rs, mk(t, rs))
	if err != nil {
		t.Fatal(err)
	}
	listed := 0
	for _, v := range rs[0].Vocabulary() {
		if v.Name == "v_secret" {
			t.Error("a Secret is in the vocabulary")
		}
		ty, ok := specimenType(rs[0], v.Name)
		if !ok {
			t.Errorf("%s: no type", v.Name)
			continue
		}
		sample := samples[ty][0]
		if v.Enum != nil {
			sample = v.Enum[0]
		}
		for _, c := range v.Cmps {
			switch model.Cmp(c) {
			case model.In:
				cur = []model.Cond{model.CondIn(v.Name, sample)}
			default:
				cur = []model.Cond{model.CondCmp(v.Name, model.Cmp(c), sample)}
				if model.Cmp(c) == model.Eq {
					cur = []model.Cond{model.CondEq(v.Name, sample)}
				}
			}
			if r := call(h, "GET", "/specimens", ""); r.code != 200 {
				t.Errorf("%s %s: a list under its scope answered %d %s", v.Name, c, r.code, r.body)
			}
			listed++
		}
	}
	if listed < 10 {
		t.Errorf("only %d comparisons were tried", listed)
	}
	cur = []model.Cond{model.CondEq("v_secret", "x")}
	if r := call(h, "GET", "/specimens", ""); r.code == 200 {
		t.Errorf("a scope that names a Secret answered %d", r.code)
	}
}

func specimenType(r model.Resource, name string) (model.Type, bool) {
	switch name {
	case "id":
		return model.Ref, true
	case "version":
		return model.Int, true
	case "created_at", "updated_at":
		return model.Time, true
	case "created_by", "updated_by", "created_kind", "created_via":
		return model.String, true
	}
	if f, ok := r.Field(name); ok {
		return f.Type, true
	}
	return 0, false
}
