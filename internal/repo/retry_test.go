// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package repo

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The rule that runs a write again at SERIALIZABLE is written once, in internal/postgres (Run), and a module calls it by z0.Serializable
// (a module does not import internal/). A module that wrote its own loop would be a second copy that drifts: no Go file of contrib/ holds the
// SQLSTATE of a serialization failure or a deadlock, the codes that loop is made of. (Tests inject those codes into the one runner; they
// are not looked at.)
func TestNoModuleHoldsARetryLoop(t *testing.T) {
	root := filepath.Join("..", "..", "contrib")
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return err
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for _, code := range []string{`"40001"`, `"40P01"`} {
			if strings.Contains(string(b), code) {
				t.Errorf("%s holds the SQLSTATE %s: run the write by z0.Serializable, not a retry loop of the module's own", path, code)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
