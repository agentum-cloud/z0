// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package approval

import (
	"context"
	"errors"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
)

// TestTheInputOfAPatchOrAnActionNamesFieldsOnly: the engine checks a patch and an action body only after the merge, so the request's Hook
// refuses a member that is no field of the resource at once, at /input/<name>; a body of fields is stored as prepared.
func TestTheInputOfAPatchOrAnActionNamesFieldsOnly(t *testing.T) {
	t.Parallel()
	res := model.Resource{Name: "item", Plural: "items", Fields: []model.Field{{Name: "title", Type: model.String, Optional: true}}}
	for _, kind := range []model.BodyKind{model.BodyPatch, model.BodyAction} {
		op := operation{model.Operation{ID: "x_item", Body: kind}, res}
		var fe model.FieldError
		_, err := catalogue{}.input(context.Background(), op, map[string]any{"input": map[string]any{"nope": "a"}}, nil)
		if !errors.As(err, &fe) || fe.Field != "/input/nope" || fe.Code != model.CodeUnknownField {
			t.Errorf("%v: a member that is no field: %v, want %s at /input/nope", kind, err, model.CodeUnknownField)
		}
		rec := map[string]any{"input": map[string]any{"title": "a"}}
		if _, err := (catalogue{}).input(context.Background(), op, rec, nil); err != nil {
			t.Errorf("%v: a body of fields: %v", kind, err)
		}
		if in, _ := rec["input"].(map[string]any); in["title"] != "a" {
			t.Errorf("%v: the stored input is %v", kind, rec["input"])
		}
	}
}
