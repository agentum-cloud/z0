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
