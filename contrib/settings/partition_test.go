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
		g, ok := s.(interface{ Global() bool })
		if !ok || !g.Global() {
			t.Errorf("%T is not Global(): an app that partitions its data would partition it", s)
		}
	}
}
