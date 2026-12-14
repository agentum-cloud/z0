// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package decision

import (
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
)

// A module that declares the methods of a login (WithLoginMethods) closes the domain of a $request.amr cell, as the scopes a $request.scopes
// cell may name are closed: a typo is refused at save and, in a version already in force, closes the resource. With none declared the cell is
// an open string (an app on an outside issuer alone).
func TestAMRIsClosedWhenDeclared(t *testing.T) {
	t.Parallel()
	item := model.Resource{Name: "item", Plural: "items", Fields: []model.Field{{Name: "title", Type: model.String, Optional: true}}}
	open := AppOf([]model.Resource{item})
	declared := AppOf([]model.Resource{item})
	declared.LoginMethods = []string{"pwd", "otp", "mfa"}
	table := func(cell string) []byte {
		return []byte(`{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]}],"default":{"effect":"deny"},"rows":[` +
			`{"key":"r","when":{"field":"$request.amr",` + cell + `},"then":{"effect":"deny"}},{"key":"all","then":{"effect":"allow"}}]}`)
	}
	for name, c := range map[string]struct {
		cell           string
		open, declared bool // the table saves
	}{
		"has a typo":           {`"has":"mfa_typo"`, true, false},
		"has a trailing space": {`"has":"mfa "`, true, false},
		"lacks a typo":         {`"lacks":"mfa_typo"`, true, false},
		"has mfa":              {`"has":"mfa"`, true, true},
		"lacks otp":            {`"lacks":"otp"`, true, true},
		"eq null":              {`"eq":null`, true, true},
		"ne null":              {`"ne":null`, true, true},
	} {
		for app, want := range map[string]bool{"open": c.open, "declared": c.declared} {
			cat := open
			if app == "declared" {
				cat = declared
			}
			_, err := CheckDecisionTable(cat, "item", table(c.cell))
			if (err == nil) != want {
				t.Errorf("%s, %s: saves %v, want %v (%v)", name, app, err == nil, want, err)
			}
			if err != nil && !strings.Contains(err.Error(), "pwd, otp, mfa") {
				t.Errorf("%s, %s: the refusal does not name the methods: %v", name, app, err)
			}
			// a version already in force is the same check at the next start: the resource is closed, as for a scope no one declares
			if p := PlanOf(cat, "item", table(c.cell)); (p.Closed == "") != want {
				t.Errorf("%s, %s: the plan of a version in force is closed: %q", name, app, p.Closed)
			}
		}
	}
	// the same for a scope: a $request.scopes cell naming what no resource or module declares is refused at save and closes the plan
	scope := []byte(`{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]}],"default":{"effect":"deny"},"rows":[` +
		`{"key":"r","when":{"field":"$request.scopes","has":"nope:read"},"then":{"effect":"deny"}},{"key":"all","then":{"effect":"allow"}}]}`)
	if _, err := CheckDecisionTable(open, "item", scope); err == nil {
		t.Error("an unknown scope saves")
	}
	if p := PlanOf(open, "item", scope); p.Closed == "" {
		t.Error("the plan of an unknown scope is open")
	}
}
