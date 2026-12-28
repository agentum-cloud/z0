// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package ui_test

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
)

// The tables the screen tests read are the service's, including the defaults
// when all answers are omitted. Saving the same table by hand gives it no name.
//
//testhygiene:serial newShop sets Z0_OWNER
func TestTheScreenAndTheViewSayTheSame(t *testing.T) {
	s := newShop(t, "shop")
	b, err := os.ReadFile("testdata/ready_made_tables.json")
	if err != nil {
		t.Fatal(err)
	}
	var tables map[string]any
	if err := json.Unmarshal(b, &tables); err != nil {
		t.Fatal(err)
	}
	var words map[string]string
	b, err = os.ReadFile("web/src/locales/en.json")
	if err != nil || json.Unmarshal(b, &words) != nil {
		t.Fatal("the words of the screen", err)
	}
	view := s.want(200, shopOwner, "GET", "/catalogue.json?resource=invoice&view=templates", "", 0)
	offered := view["templates"].([]any)
	if len(offered) != 5 {
		t.Fatal(offered)
	}
	manager := map[string]any{"resource": "member", "edge": "account_id", "only": map[string]string{"field": "position", "value": "manager"}}
	got := map[string]any{}
	for _, item := range offered {
		one := item.(map[string]any)
		name := one["name"].(string)
		if one["label"] != words["choice.name-"+name] || one["description"] != words["choice.what-"+name] {
			t.Errorf("the screen and the view differ for %s", name)
		}
		choice := map[string]any{"name": name}
		request := map[string]any{"template": choice}
		_, chosen := s.save("invoice", request)
		got["invoice-"+name] = chosen["table"]
		_, whole := s.save("invoice", chosen["table"])
		if !reflect.DeepEqual(whole["table"], chosen["table"]) || !reflect.DeepEqual(whole["template"], map[string]any{}) || chosen["template"].(map[string]any)["name"] != name {
			t.Errorf("%s: %v, %v", name, chosen, whole)
		}
		if name == "together" {
			_, other := s.save("invoice", map[string]any{"template": map[string]any{"name": name, "steps": map[string]any{"approve": map[string]string{"by": "somebody_else"}}}})
			got["by-others"] = other["table"]
		}
		_, plain := s.save("product", request)
		got["product-"+name] = plain["table"]
		if name != "owners" {
			choice["everybody"] = manager
			_, byList := s.save("product", request)
			got["managers-"+name] = byList["table"]
		}
		if name == "read" {
			delete(choice, "everybody")
			choice["owners"] = manager
			_, byOwner := s.save("product", request)
			got["manager-owners"] = byOwner["table"]
		}
	}
	if !reflect.DeepEqual(got, tables) {
		out, _ := json.Marshal(got)
		t.Errorf("service tables %s", out)
	}
}

// TestEveryReadyMadeRuleIsSavedInEveryExample: each rule the service offers, with each choice of whom it means and each answer about a step, is saved by a real
// application for each resource of its own, the ERP's too, and the save finds nothing to warn of; but that a record may be written after the step that decided it,
// where that was the answer. Each example runs as itself, with one test in the place of its own.
func TestEveryReadyMadeRuleIsSavedInEveryExample(t *testing.T) {
	t.Parallel()
	program, err := os.ReadFile("testdata/ready_made_test.go.txt")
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
			run.Dir, run.Env = dir, append(os.Environ(), "Z0_OWNER=ann")
			out, err := run.CombinedOutput()
			said := regexp.MustCompile(`READY-MADE .*`).Find(out)
			if err != nil || said == nil {
				t.Fatalf("%v\n%s", err, bytes.TrimSpace(out))
			}
			t.Logf("%s", said)
		})
	}
}
