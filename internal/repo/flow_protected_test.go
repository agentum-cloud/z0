// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package repo

import (
	"os"
	"slices"
	"strings"
	"testing"
)

func TestProtectedFlowDeliveries(t *testing.T) {
	t.Parallel()
	src, err := os.ReadFile("../../bin/protected")
	if err != nil {
		t.Fatal(err)
	}
	names := strings.Fields(string(src))
	for _, name := range []string{"FE052TwoWorkers", "FE052Crash", "FE053Duties", "FE053EraseRedrive", "FE053ExpiredRedrive"} {
		if !slices.Contains(names, name) {
			t.Errorf("missing %s", name)
		}
	}
}
