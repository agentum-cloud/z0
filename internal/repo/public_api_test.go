// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package repo

import (
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// TestContribAndExamplesUseThePublicAPIOnly holds that no file of contrib/ or examples/, test files included, imports a package under
// internal/ of the core module. Go allows it, since their import paths lie under the core's, but a module that does it cannot be built
// by a user of the library and an example that does it teaches an API nobody can call.
func TestContribAndExamplesUseThePublicAPIOnly(t *testing.T) {
	const internal = "github.com/agentum-cloud/z0/internal/"
	seen := 0
	for _, dir := range []string{"contrib", "examples"} {
		err := filepath.WalkDir("../../"+dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") {
				return err
			}
			f, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
			if err != nil {
				return err
			}
			seen++
			for _, im := range f.Imports {
				p, _ := strconv.Unquote(im.Path.Value)
				if p == internal+"model" && path == "../../contrib/identity/identity.go" { // model.Reserved, the way a contrib module takes a z0_ name (RT83 A4)
					continue
				}
				if strings.HasPrefix(p, internal) {
					t.Errorf("%s imports %s: use the public API of z0, or move what it needs out of internal/", path, p)
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if seen == 0 {
		t.Error("no Go file under contrib/ or examples/: the test reads nothing")
	}
}
