// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"strings"
	"testing"
)

// A Comment stands in the middle of a sentence as people write it there, and one that is a sentence itself, or a long text, is no title.
func TestTheTitleOfAResourceInASentence(t *testing.T) {
	t.Parallel()
	for comment, want := range map[string]string{
		"Invoices": "invoices", "IT tickets": "IT tickets", " Đơn hàng ": "đơn hàng", "X": "x", "": "", "  ": "", "An invoice, and who paid it.": "",
		"A memo of the team": "", "an order": "", "The bills": "", "Your bills": "", "Theatres": "theatres", "Anchors": "anchors",
		strings.Repeat("ă", maxTitle): strings.Repeat("ă", maxTitle), strings.Repeat("ă", maxTitle+1): "",
	} {
		if got := titleIn(comment); got != want {
			t.Errorf("%q: %q, want %q", comment, got, want)
		}
	}
}
