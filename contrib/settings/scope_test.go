// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package settings_test

import (
	"context"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/settings"
)

// verifyScopes: a token is "actor|scope,scope": the actor and exactly the scopes it names.
func verifyScopes(_ context.Context, tok string) (z0.Principal, error) {
	actor, sc, ok := strings.Cut(tok, "|")
	if !ok {
		return z0.Principal{}, z0.ErrInvalidToken
	}
	var scopes []string
	if sc != "" {
		scopes = strings.Split(sc, ",")
	}
	return z0.Principal{Actor: actor, Kind: z0.KindPerson, Scopes: scopes, Audience: []string{aud, aud + "/mcp"}}, nil
}

// scoped is an app of the module under the options given (its rows), with the settings ss and the tokens of verifyScopes.
func scoped(t *testing.T, opts []z0.Option, ss ...z0.AnySetting) hi {
	t.Helper()
	app, err := z0.New([]z0.Interface{}, append(opts, newPG(t).opt, withSettings(ss...), z0.WithAuth(aud, verifyScopes, "https://idp.test"))...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	ts := httptest.NewServer(app)
	t.Cleanup(ts.Close)
	return hi{t, ts.URL}
}

// table is the table of the resource setting with the rows given, in order, and every request refused by default.
func table(rows ...string) []z0.Option {
	return []z0.Option{settings.Plugin(), z0.WithSeed([]byte(`[{"name":"settings","resource":"setting","table":{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]}],` +
		`"default":{"effect":"deny"},"rows":[` + strings.Join(rows, ",") + `]}}]`))}
}

// Each write of the settings resource needs the one scope the Catalogue names for its operation (a patch is an update), and nothing else:
// with that scope alone it passes, without it the answer is the 403 that names it. The Hook asks no other scope of its own.
func TestEachSettingsWriteNeedsItsOneScope(t *testing.T) {
	h := scoped(t, ungovernedOptions(), rate)
	tok := func(sc ...string) string { return "ann|" + strings.Join(append([]string{"settings:read"}, sc...), ",") }
	all := []string{"settings:create", "settings:update", "settings:delete", "settings:restore"}
	without := func(scope string) string { // every write scope but one
		return tok(slices.DeleteFunc(slices.Clone(all), func(s string) bool { return s == scope })...)
	}
	refused := func(scope, method, path, body string, match ...string) {
		t.Helper()
		c, m := h.call(without(scope), method, path, body, match...)
		if c != 403 || str(m, "scope") != scope {
			t.Errorf("%s %s without %s: %d %v, want a 403 naming it", method, path, scope, c, m)
		}
	}
	refused("settings:create", "POST", "/settings", `{"key":"shop.api.rate","value":"5"}`)
	id := str(h.must(201, tok("settings:create"), "POST", "/settings", `{"key":"shop.api.rate","value":"5"}`), "id")
	path := "/settings/" + id
	refused("settings:update", "PUT", path, `{"key":"shop.api.rate","value":"6"}`)
	refused("settings:update", "PATCH", path, `{"value":"6"}`)
	h.must(200, tok("settings:update"), "PUT", path, `{"key":"shop.api.rate","value":"6"}`)
	h.must(200, tok("settings:update"), "PATCH", path, `{"value":"7"}`)
	refused("settings:delete", "DELETE", path, ``)
	h.must(204, tok("settings:delete"), "DELETE", path, ``)
	refused("settings:restore", "POST", path+"/restore", ``, `"2.z0"`)
	h.must(200, tok("settings:restore"), "POST", path+"/restore", ``, `"2.z0"`)
}

// Who may write which key is a row on base, which the Hook stamps: ann may write shop.api.rate and not shop.bill.limit, the biller the
// other way round. The declaration names no scope.
func TestPerKeyAuthorityIsARow(t *testing.T) {
	const writes = `"in":["create","update","patch","delete","restore"]`
	h := scoped(t, table(
		`{"key":"read","when":{"field":"$request.action","in":["get","list"]},"then":{"effect":"allow"}}`,
		`{"key":"ann-rate","when":{"all":[{"field":"$request.action",`+writes+`},{"field":"base","eq":"shop.api.rate"},{"field":"$actor.id","eq":"ann"}]},"then":{"effect":"allow"}}`,
		`{"key":"biller-limit","when":{"all":[{"field":"$request.action",`+writes+`},{"field":"base","eq":"shop.bill.limit"},{"field":"$actor.id","eq":"biller"}]},"then":{"effect":"allow"}}`),
		rate, limit)
	const sc = "|settings:read,settings:create,settings:update,settings:delete,settings:restore"
	ann, biller := "ann"+sc, "biller"+sc
	h.must(403, ann, "POST", "/settings", `{"key":"shop.bill.limit","value":"7"}`)
	h.must(403, biller, "POST", "/settings", `{"key":"shop.api.rate","value":"7"}`)
	rid := str(h.must(201, ann, "POST", "/settings", `{"key":"shop.api.rate","value":"7"}`), "id")
	lid := str(h.must(201, biller, "POST", "/settings", `{"key":"shop.bill.limit","value":"7"}`), "id")
	h.must(403, ann, "PATCH", "/settings/"+lid, `{"value":"8"}`)
	h.must(403, biller, "PATCH", "/settings/"+rid, `{"value":"8"}`)
	h.must(200, biller, "PATCH", "/settings/"+lid, `{"value":"8"}`)
	h.must(200, ann, "PATCH", "/settings/"+rid, `{"value":"8"}`)
	h.must(403, ann, "DELETE", "/settings/"+lid, ``)
	h.must(204, biller, "DELETE", "/settings/"+lid, ``)
}
