// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/internal/platform"
)

func TestScopeLabelsUseTheSchemaNames(t *testing.T) {
	t.Parallel()
	for name, want := range map[string]string{"list": "List people", "get": "View person", "patch": "Edit person", "update": "Replace person", "erase": "Permanently delete person", "activate": "Activate person", "open_file": "Open file person"} {
		if got := operationLabel(platform.ScopeDefinition{Resource: "person", Plural: "people", Operation: name}); got != want {
			t.Errorf("%s: got %q, want %q", name, got, want)
		}
	}
}

func TestScopeTextIsPrivateToEachViewerAndNeverCombinesCodes(t *testing.T) {
	t.Parallel()
	const text = "See <accounts> {now}"
	m := &Identity{}
	m.opt.scopes = []string{"people:activate", "people:read", "report", "external", "other"}
	defs := map[string]platform.ScopeDefinition{
		"people:activate": {Resource: "person", Operation: "activate", Description: text},
		"people:read":     {Resource: "person", Operation: "get"},
		"report":          {Resource: "person", Description: text},
		"other":           {Resource: "person", Description: text},
		"retired":         {Resource: "person", Description: text},
	}
	m.uses = scopeUses(defs, m.opt.scopes, "Shop")
	asks := 0
	m.allowed = func(_ context.Context, r z0.Request, p z0.Principal) error {
		asks++
		if r.Resource != "person" || r.Op != z0.OpList {
			t.Errorf("asked %v", r)
		}
		if p.Actor == "error" {
			return errors.New("no decision")
		}
		if p.Actor != "ann" {
			return z0.ErrForbidden
		}
		return nil
	}
	for _, actor := range []string{"bob", "ann", "error", "ann", "bob"} {
		p := z0.Principal{Actor: actor}
		asks = 0
		var codes []string
		m.describeScopes(t.Context(), p, func(code, label, description string) {
			codes = append(codes, code)
			if slices.Contains(oidcScopes, code) {
				return
			}
			if actor != "ann" || code == "external" {
				if label != "" || description != "" {
					t.Errorf("%s sees %q %q for %s", actor, label, description, code)
				}
			} else if code == "people:activate" && (label != "Activate person" || description != text) {
				t.Errorf("action: %s %s", label, description)
			}
		})
		if asks != 1 || !slices.IsSorted(codes) || len(codes) != len(m.opt.scopes)+len(oidcScopes) {
			t.Errorf("%d checks for %v", asks, codes)
		}
		says, names := m.inWords(t.Context(), p, map[string]bool{}, []string{"report", "other", "people:read", "retired"})
		if !slices.Equal(names, []string{"people:read", "report", "other", "retired"}) || says[3] != "retired" || strings.Contains(strings.Join(says, " "), text) != (actor == "ann") {
			t.Errorf("%s: %q %q", actor, says, names)
		}
	}
}
