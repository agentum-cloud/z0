// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package repo

import (
	"go/ast"
	"go/types"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// TestTheGoAPIGolden: testdata/api.txt is `go doc -all .` of package z0 and, for each type that z0 aliases to internal/model
// (type Request = model.Request: go doc and apidiff see no member of it), `go doc -all` of that type. The Go API is not promised
// before v1.0.0 (docs/stability.md); the file makes a change show in review, and is what apidiff is run against at the first tag.
// Z0_UPDATE=1 rewrites it.
func TestTheGoAPIGolden(t *testing.T) {
	var aliased []string
	for _, g := range goFiles(t) {
		for _, d := range g.f.Decls {
			if gd, ok := d.(*ast.GenDecl); ok && !g.test && filepath.Dir(g.path) == "../.." {
				for _, s := range gd.Specs {
					if ts, ok := s.(*ast.TypeSpec); ok && ts.Assign.IsValid() && ts.Name.IsExported() && strings.HasPrefix(types.ExprString(ts.Type), "model.") {
						aliased = append(aliased, ts.Name.Name)
					}
				}
			}
		}
	}
	slices.Sort(aliased)
	doc := func(args ...string) string {
		cmd := exec.Command("go", append([]string{"doc", "-all"}, args...)...)
		cmd.Dir = "../.."
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("go doc %v: %v", args, err)
		}
		return string(out)
	}
	got := doc(".")
	for _, name := range aliased {
		got += "\n// ---- the members of " + name + ", defined in internal/model ----\n\n" + doc("./internal/model", name)
	}
	if len(aliased) < 7 {
		t.Fatalf("found %d aliased types, the walk misses files", len(aliased))
	}
	if os.Getenv("Z0_UPDATE") != "" {
		if err := os.WriteFile("testdata/api.txt", []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if want := read(t, "internal/repo/testdata/api.txt"); got != want {
		t.Fatal("the Go API differs from internal/repo/testdata/api.txt: review the change, then rerun with Z0_UPDATE=1")
	}
}
