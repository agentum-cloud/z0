// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package settings

import (
	"testing"

	"github.com/agentum-cloud/z0"
)

// TestEveryModuleResourceIsGlobal: the overrides of the settings and their approvals belong to no partition: a setting is the app's, not a
// company's, so an app that partitions its data starts with the module as it is.
func TestEveryModuleResourceIsGlobal(t *testing.T) {
	for _, s := range []z0.Interface{Setting{}, SettingApproval{}} {
		p, ok := s.(interface{ Partition() z0.Partition })
		if !ok {
			t.Errorf("%T declares no Partition(): a Strict app would refuse to start", s)
			continue
		}
		if p.Partition() != z0.Global() {
			t.Errorf("%T is not Global()", s)
		}
	}
}
