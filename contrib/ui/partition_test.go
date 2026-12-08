// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package ui

import (
	"testing"

	"github.com/agentum-cloud/z0"
)

// TestEveryModuleResourceIsGlobal: the saved themes and the pointer to the one in force belong to no partition (one look for the whole
// app; a theme for each partition is a later story), so an app that partitions its data starts with the module as it is.
func TestEveryModuleResourceIsGlobal(t *testing.T) {
	for _, s := range []z0.Interface{UITheme{}, UIAppearance{}} {
		g, ok := s.(interface{ Global() bool })
		if !ok || !g.Global() {
			t.Errorf("%T is not Global(): an app that partitions its data would partition it", s)
		}
	}
}
