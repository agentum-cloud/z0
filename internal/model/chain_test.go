// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"slices"
	"testing"
)

// TestChain: a chain holds the ids of its parts in order, a part may itself be a chain, and an empty part adds nothing.
func TestChain(t *testing.T) {
	t.Parallel()
	c := Chain(Chain("bot", "ann"), "", "flow")
	if got := ViaIDs(c); !slices.Equal(got, []string{"bot", "ann", "flow"}) {
		t.Errorf("ViaIDs(%q) = %q", c, got)
	}
	if ViaIDs("") != nil || Chain("", "") != "" || Chain("bot") != "bot" {
		t.Errorf("an empty chain: %q %q %q", ViaIDs(""), Chain("", ""), Chain("bot"))
	}
}
