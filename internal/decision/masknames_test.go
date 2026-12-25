// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package decision

import (
	"slices"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
)

// The OpenAPI schema of an answer requires the stamps no mask can hide: a field a mask may hide must never be one of them.
func TestNoFieldAMaskMayHideIsRequiredInAnAnswer(t *testing.T) {
	t.Parallel()
	res := model.Resource{Name: "order", Plural: "orders", Fields: []model.Field{{Name: "number", Type: model.String}}}
	hidden := (&Plan{res: res}).maskNames()
	required, _ := model.Schema(res)["required"].([]string)
	if len(required) == 0 {
		t.Fatal("the answer requires no stamp")
	}
	for _, n := range required {
		if slices.Contains(hidden, n) {
			t.Errorf("%s is required in the answer and a mask may hide it", n)
		}
	}
}
