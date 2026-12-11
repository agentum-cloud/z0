// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"context"
	"slices"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
)

// The hidden names of an audit row are what the rule says when asked (model.WithHidesAsked): the table's names, whatever this request's
// decision shows. A resource with no rule has none; a rule that does not answer the question gives none.
func TestHiddenNamesAreWhatTheRuleSaysWhenAsked(t *testing.T) {
	r := model.Resource{Name: "note", Plural: "notes"}
	if got, err := hiddenOf(t.Context(), nil, r); err != nil || got != nil {
		t.Errorf("no rule: %v, %v", got, err)
	}
	r.Policy = func(ctx context.Context, _ model.Reader, req model.Request) (model.Decision, error) {
		if model.HidesAsked(ctx) && req.Op == model.OpGet {
			return model.WithHides(model.Deny(), []string{"body", "memo"}), nil
		}
		return model.Allow(), nil // the writer sees every field
	}
	if got, err := hiddenOf(t.Context(), nil, r); err != nil || !slices.Equal(got, []string{"body", "memo"}) {
		t.Errorf("hidden %v, %v; want body and memo", got, err)
	}
	r.Policy = func(context.Context, model.Reader, model.Request) (model.Decision, error) { return model.Allow(), nil }
	if got, err := hiddenOf(t.Context(), nil, r); err != nil || got != nil {
		t.Errorf("a rule that says nothing: %v, %v", got, err)
	}
}
