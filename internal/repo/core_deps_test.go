// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package repo

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

// TestTheCoreDependsOnNoCloudSDK: the object-storage adapter lives in contrib/storage-s3 so that z0 itself links no gocloud.dev and no
// AWS SDK: not in go.mod, and not in the packages the core and its tests are built from.
func TestTheCoreDependsOnNoCloudSDK(t *testing.T) {
	t.Parallel()
	banned := []string{"gocloud.dev", "github.com/aws/"}
	mod, err := os.ReadFile("../../go.mod")
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("go", "list", "-deps", "-test", "-f", "{{.ImportPath}}", "./...")
	cmd.Dir = "../.."
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("go list: %v%s", err, stderrOf(err))
	}
	for _, b := range banned {
		if strings.Contains(string(mod), b) {
			t.Errorf("go.mod holds %s: it belongs in a module of contrib/", b)
		}
		for _, p := range strings.Fields(string(out)) {
			if strings.HasPrefix(p, b) {
				t.Errorf("the core imports %s (%s): it belongs in a module of contrib/", p, b)
			}
		}
	}
}
