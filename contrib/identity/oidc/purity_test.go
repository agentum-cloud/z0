// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package oidc

import (
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
)

// The verifier rests on the standard library, z0 and internal/jose: no third party but what z0 itself brings, and the module asks for
// nothing it did not ask for before.
func TestNoThirdParty(t *testing.T) {
	t.Parallel()
	deps := func(pkg string) []string {
		t.Helper()
		out, err := exec.Command("go", "list", "-deps", "-f", "{{if not .Standard}}{{.ImportPath}}{{end}}", pkg).Output()
		if err != nil {
			t.Fatal(err)
		}
		return strings.Fields(string(out))
	}
	core := deps("github.com/agentum-cloud/z0")
	for _, d := range deps(".") {
		if d != "github.com/agentum-cloud/z0/contrib/identity/oidc" && d != "github.com/agentum-cloud/z0/contrib/identity/internal/jose" && !slices.Contains(core, d) {
			t.Errorf("a dependency of its own: %s", d)
		}
	}
	mod, err := os.ReadFile("../go.mod")
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"coreos/go-oidc", "go-jose"} {
		if strings.Contains(string(mod), bad) {
			t.Errorf("go.mod requires %s", bad)
		}
	}
}
