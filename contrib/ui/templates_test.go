// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package ui_test

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

const templatesScript = "web/scripts/templates.mjs"

// needsNode ends a test that runs the page's own function where there is no Node; where the web package is asked for (Z0_WEB=1, as in CI) that is a failure.
func needsNode(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("node"); err != nil {
		if os.Getenv("Z0_WEB") == "1" {
			t.Fatal("no node, which runs the ready-made rules of the page")
		}
		t.Skip("no node, which runs the ready-made rules of the page")
	}
}

// tablesOf is what the page makes of these choices for a resource, given as {"page", "wholes"}: its page of the catalogue, and those of what it is a part of.
func tablesOf(t *testing.T, resource string, choices ...string) []json.RawMessage {
	t.Helper()
	node := exec.Command("node", templatesScript)
	node.Stdin, node.Stderr = strings.NewReader(strings.TrimSuffix(resource, "}")+`,"choices":[`+strings.Join(choices, ",")+`]}`), os.Stderr
	out, err := node.Output()
	var tables []json.RawMessage
	if err != nil || json.Unmarshal(out, &tables) != nil || len(tables) != len(choices) {
		t.Fatalf("%s: %v\n%s", templatesScript, err, out)
	}
	return tables
}

// TestEveryReadyMadeRuleIsSavedInEveryExample: each rule that the page offers, with each choice of whom it means and each answer about a step, is saved by a real
// application for each resource of its own, the ERP's too, and the save finds nothing to warn of; but that a record may be written after the step that decided it,
// where that was the answer. Each example runs as itself, with one test in the place of its own.
func TestEveryReadyMadeRuleIsSavedInEveryExample(t *testing.T) {
	t.Parallel()
	needsNode(t)
	program, err := os.ReadFile("testdata/ready_made_test.go.txt")
	if err != nil {
		t.Fatal(err)
	}
	script, err := filepath.Abs(templatesScript)
	if err != nil {
		t.Fatal(err)
	}
	const own = "github.com/agentum-cloud/z0/"
	of := func(names string) string { return "[]z0.Interface{" + names + "}" }
	examples := map[string]struct{ pkg, imports, schemas string }{
		"erp":             {"main", own + "examples/erp/z0/app\"; \"" + own + "contrib/identity", "append([]z0.Interface{identity.User{}, identity.Invitation{}}, app.All...)"},
		"frontend-server": {"frontend", "", of("Note{}")},
		"identity":        {"main", "", of("Note{}")},
		"memberships":     {"main", own + "examples/memberships/z0/schema", "schema.All"},
		"oidc-keycloak":   {"main", "", "schemas"},
		"orders":          {"main", own + "examples/orders/z0/schema", "schema.All"},
		"outbox":          {"outbox", "", of("Task{}")},
		"points":          {"points_test", own + "examples/points/schema", of("schema.Card{}, schema.PointMove{}")},
		"policy":          {"policy", "", of("Doc{}, Grant{}")},
		"pos-mcp":         {"main", "", "schemas()"},
		"refund":          {"refund", "", "Schemas()"},
		"relations":       {"relations", "", of("Customer{}, Order{}, Tag{}, OrderTag{}, Client{}, Job{}")},
		"saas":            {"main", own + "examples/saas/z0/schema", "schema.All"},
		"ui-page":         {"main", own + "examples/ui-page/z0/schema", "schema.All"},
	}
	dirs, err := os.ReadDir("../../examples")
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range dirs {
		if _, here := examples[d.Name()]; d.IsDir() && !here && d.Name() != "settings-approval" { // (which has no resource of its own)
			t.Errorf("examples/%s is not among those whose resources are tried", d.Name())
		}
	}
	for name, e := range examples {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir, err := filepath.Abs("../../examples/" + name)
			if err != nil {
				t.Fatal(err)
			}
			imports := ""
			if e.imports != "" {
				imports = `"` + e.imports + `"`
			}
			file := filepath.Join(t.TempDir(), "ready_made_test.go")
			if err := os.WriteFile(file, []byte(strings.NewReplacer("PACKAGE", e.pkg, "IMPORTS", imports, "SCHEMAS", e.schemas).Replace(string(program))), 0o600); err != nil {
				t.Fatal(err)
			}
			replace := map[string]string{filepath.Join(dir, "ready_made_test.go"): file}
			tests, err := filepath.Glob(filepath.Join(dir, "*_test.go"))
			if err != nil {
				t.Fatal(err)
			}
			for _, its := range tests {
				replace[its] = "" // as if it were not there
			}
			overlay, err := json.Marshal(map[string]any{"Replace": replace})
			if err != nil {
				t.Fatal(err)
			}
			list := filepath.Join(t.TempDir(), "overlay.json")
			if err := os.WriteFile(list, overlay, 0o600); err != nil {
				t.Fatal(err)
			}
			run := exec.CommandContext(t.Context(), "go", "test", "-count=1", "-v", "-overlay="+list, "-run=^TestTheReadyMadeRules$", ".")
			run.Dir, run.Env = dir, append(os.Environ(), "Z0_OWNER=ann", "Z0_TEMPLATES="+script)
			out, err := run.CombinedOutput()
			said := regexp.MustCompile(`READY-MADE .*`).Find(out)
			if err != nil || said == nil {
				t.Fatalf("%v\n%s", err, bytes.TrimSpace(out))
			}
			t.Logf("%s", said)
		})
	}
}
