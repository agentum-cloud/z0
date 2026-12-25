// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import "testing"

// The automatic scope check (story 18.2d-2 phase 3, ScopeCheck.lean `go_cases`): z0 checks a token's scopes whenever the token holds a name of
// the catalogue (the names the schemas derive and the ones they declare with Scopes()), or its Principal sets CheckScopes. In scopeToken an actor that
// starts with "n-" does not set CheckScopes, so only the catalogue can trigger the check for it.

// TestAScopeOfTheCatalogueChecksTheToken: `purchases:read` cannot create under a table that allows the person (403 insufficient_scope naming
// purchases:create) and reads; under a table that denies, the refusal is a plain 403 forbidden, never a request for a scope; a scope
// never grants what the table denies.
func TestAScopeOfTheCatalogueChecksTheToken(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		f := newScoped(t, mk, []Interface{Purchase{}}, owned)
		_, _, b := f.call("admin|purchases:create", "POST", "/purchases", `{}`)
		one := "/purchases/" + idOf(t, b)
		c, h, b := f.call("n-u|purchases:read", "POST", "/purchases", `{}`)
		wantScope(t, "a token of the catalogue, not asked to be checked", c, h, b, "purchases:create")
		if c, _, b := f.call("n-u|purchases:read", "GET", one, ""); c != 200 {
			t.Errorf("the read it holds: %d %s", c, b)
		}
		activate(t, f.app, ownerBearer, Purchase{}, denyAction("pay"))
		c, _, b = f.call("n-u|purchases:read purchases:pay", "POST", one+"/pay", "", "If-Match", `"1"`)
		if code, _ := problemOf(b); c != 403 || code != "forbidden" {
			t.Errorf("a scope grants what the table denies: %d %s", c, b)
		}
	})
}

// TestATokenWithNoNameOfTheCatalogueIsJudgedByTheTableAlone: `openid profile` alone, and a Principal with no scope at all, are not checked
// (the table allows and denies as for any token); a name beside them that the catalogue holds checks the token.
func TestATokenWithNoNameOfTheCatalogueIsJudgedByTheTableAlone(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		f := newScoped(t, mk, []Interface{Purchase{}}, owned)
		_, _, b := f.call("admin|purchases:create", "POST", "/purchases", `{}`)
		one := "/purchases/" + idOf(t, b)
		for _, held := range []string{"openid profile", "openid profile email offline_access", ""} {
			if c, _, b := f.call("n-u|"+held, "POST", "/purchases", `{}`); c != 201 {
				t.Errorf("held %q, a table that allows: %d %s", held, c, b)
			}
		}
		activate(t, f.app, ownerBearer, Purchase{}, denyAction("pay"))
		for _, held := range []string{"openid profile", ""} {
			c, _, b := f.call("n-u|"+held, "POST", one+"/pay", "", "If-Match", `"1"`)
			if code, _ := problemOf(b); c != 403 || code != "forbidden" {
				t.Errorf("held %q, a table that denies: %d %s", held, c, b)
			}
		}
		// the same names beside one of the catalogue: checked, the foreign name counts for nothing
		c, h, b := f.call("n-u|openid purchases:read", "POST", "/purchases", `{}`)
		wantScope(t, "openid purchases:read creates", c, h, b, "purchases:create")
		if c, _, b := f.call("n-u|openid purchases:read", "GET", one, ""); c != 200 {
			t.Errorf("openid purchases:read reads: %d %s", c, b)
		}
		// CheckScopes with only names outside the catalogue refuses and names the scope
		c, h, b = f.call("u|openid", "GET", one, "")
		wantScope(t, "CheckScopes with openid only", c, h, b, "purchases:read")
	})
}

// TestAScopeTheAppNamesInDecisionTablesIsOfTheCatalogue: a token whose only name is one a schema declares (Purchase's billing:audit) is checked.
func TestAScopeTheAppNamesInDecisionTablesIsOfTheCatalogue(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		f := newScoped(t, mk, []Interface{Purchase{}})
		c, h, b := f.call("n-u|billing:audit", "GET", "/purchases", "")
		wantScope(t, "billing:audit only", c, h, b, "purchases:list")
		if c, _, b := f.call("n-u|billing:other", "GET", "/purchases", ""); c != 200 {
			t.Errorf("a name no one declared is foreign: %d %s", c, b)
		}
	})
}
