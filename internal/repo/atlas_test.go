// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package repo

import (
	"os/exec"
	"strings"
	"testing"
)

// TestTheCoreLinksOnlyTheAtlasLibrary holds the licence reading of Atlas: z0 links its library (sql, schemahcl), which is Apache-2.0,
// and nothing else of ariga.io: not atlasexec (ariga.io/atlas/atlasexec, the wrapper of the CLI) and not a package of the
// cloud, so no feature of the paid CLI is run or shipped. An allowlist: any other ariga.io path fails.
func TestTheCoreLinksOnlyTheAtlasLibrary(t *testing.T) {
	t.Parallel()
	cmd := exec.Command("go", "list", "-deps", "./...")
	cmd.Dir = "../.." // the module root
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range strings.Fields(string(out)) {
		if strings.HasPrefix(p, "ariga.io/") && !strings.HasPrefix(p, "ariga.io/atlas/sql/") && p != "ariga.io/atlas/schemahcl" {
			t.Errorf("the core links %s: only ariga.io/atlas/sql/... and ariga.io/atlas/schemahcl are allowed", p)
		}
	}
	if !strings.Contains(string(out), "ariga.io/atlas/sql/migrate") {
		t.Error("the list of dependencies does not hold Atlas: the test reads nothing")
	}
}
