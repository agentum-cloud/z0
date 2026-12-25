// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package ui_test

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// TestEveryIncidentHasASentence: the page says why a run of a flow stopped in a sentence of its own (docs/flow.md, "An incident says why"), and in a shorter one
// in the list of the runs, so each code that the engine writes, a constant of internal/flow named Incident…, has both.
func TestEveryIncidentHasASentence(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile("web/src/locales/en.json")
	if err != nil {
		t.Fatal(err)
	}
	var texts map[string]string
	if err := json.Unmarshal(raw, &texts); err != nil {
		t.Fatal(err)
	}
	files, err := filepath.Glob("../../internal/flow/*.go")
	if err != nil {
		t.Fatal(err)
	}
	codes := map[string]string{}
	for _, file := range files {
		f, err := parser.ParseFile(token.NewFileSet(), file, nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(f, func(n ast.Node) bool {
			v, ok := n.(*ast.ValueSpec)
			if !ok {
				return true
			}
			for i, name := range v.Names {
				if !strings.HasPrefix(name.Name, "Incident") || i >= len(v.Values) {
					continue
				}
				if lit, ok := v.Values[i].(*ast.BasicLit); ok && lit.Kind == token.STRING {
					code, err := strconv.Unquote(lit.Value)
					if err != nil {
						t.Fatal(err)
					}
					codes[code] = name.Name
				}
			}
			return true
		})
	}
	if len(codes) < 19 {
		t.Fatalf("%d codes found, want every one of the engine: %v", len(codes), codes)
	}
	for code, name := range codes {
		if s := texts["run.why-"+code]; s == "" || !strings.HasSuffix(s, ".") || texts["run.brief-"+code] == "" {
			t.Errorf("%s (%s) has no sentence run.why-%s, or none for a line of a list, run.brief-%s, in web/src/locales/en.json: %q", name, code, code, code, s)
		}
	}
}
