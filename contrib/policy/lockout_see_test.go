// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package policy

import (
	"reflect"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0"
)

const (
	// the table that hides a redacted setting: without it the settings resource is closed (a health line), and nothing is counted
	revealTable = `{"key":"reveal","resource":"setting","hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]},{"name":"fields","type":"list"}],"rows":[{"key":"hide","when":{"all":[{"field":"redacted","eq":true},{"field":"$request.scopes","lacks":"settings:reveal"}]},"then":{"effect":"deny"}}]}`
	allKinds    = `["person","agent","service","unknown","system"]`
	allToks     = `["session","access","key","oauth","delegation","run"]`
)

func lockOutOf(t *testing.T, doc string) []string {
	t.Helper()
	cat, err := NewCatalogue([]z0.Interface{Setting{}}, WithScopes("settings:reveal", "settings:read", "settings:update"))
	if err != nil {
		t.Fatal(err)
	}
	doc = strings.Replace(doc, `"tables":[`, `"tables":[`+revealTable+",", 1)
	d, err := ParseDocument([]byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	ps, _ := people()
	return codesOf(denyLockOut(cat, d, ps))
}

// A confirm asks two questions of the table, and the lock-out asks them both: the table must show the principal the record (the engine's
// sees), then no deny row may fire on the move.
func TestDenyLockOutCountsWhatTheTableDoesNotShow(t *testing.T) {
	deny := func(key, when string) string {
		return `{"key":"` + key + `","when":` + when + `,"then":{"effect":"deny"}}`
	}
	for name, c := range map[string]struct {
		doc  string
		want []string
	}{
		"a deny row on read for every kind":                        {settingsDoc(metaSettingsOne, deny("noread", `{"all":[{"field":"$request.action","in":["get","list"]},{"field":"$request.kind","in":`+allKinds+`}]}`)), []string{"lock_out"}},
		"a deny row on read for one kind":                          {settingsDoc(metaSettingsOne, deny("noagent", `{"all":[{"field":"$request.action","in":["get","list"]},{"field":"$request.kind","eq":"agent"}]}`)), nil},
		"a deny row on read for a record":                          {settingsDoc(metaSettingsOne, deny("nosecret", `{"all":[{"field":"$request.action","in":["get","list"]},{"field":"key","eq":"x"}]}`)), nil},
		"no allow row of read":                                     {settingsRows(metaSettingsOne, `{"key":"w","when":{"all":[{"field":"$request.action","in":["create","update","patch"]}]},"then":{"effect":"allow"}}`), []string{"lock_out"}},
		"allow rows of read for a kind no principal has":           {settingsRows(metaSettingsOne, `{"key":"r","when":{"all":[{"field":"$request.action","in":["get","list"]},{"field":"$request.kind","eq":"system"}]},"then":{"effect":"allow"}}`), []string{"lock_out"}},
		"the allow row of read holds for a session token only":     {settingsRows(metaSettingsOne, `{"key":"r","when":{"all":[{"field":"$request.action","in":["get","list"]},{"field":"$request.token","eq":"session"}]},"then":{"effect":"allow"}}`), nil},
		"an allow row of read for persons, the agent's are hidden": {settingsRows(metaSettingsOne, `{"key":"r","when":{"all":[{"field":"$request.action","in":["get","list"]},{"field":"$request.kind","eq":"person"}]},"then":{"effect":"allow"}}`), nil},
		"the one allow row of read needs a record":                 {settingsRows(metaSettingsOne, `{"key":"r","when":{"all":[{"field":"$request.action","in":["get","list"]},{"field":"key","eq":"x"}]},"then":{"effect":"allow"}}`), nil},
		"the one allow row of read needs the scopes":               {settingsRows(metaSettingsOne, `{"key":"r","when":{"all":[{"field":"$request.action","in":["get","list"]}]},"then":{"effect":"allow"}}`), nil},
	} {
		if got := lockOutOf(t, c.doc); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: %v, want %v", name, got, c.want)
		}
	}
}

// A deny cell on the token has a finite domain (the kinds of a token, and NULL, which denies): a row that holds for every value refuses every
// confirm and is counted; one that holds for some is not, nor is one on the scopes.
func TestDenyLockOutCountsADenyRowOnTheTokenThatHoldsForEveryValue(t *testing.T) {
	deny := func(key, when string) string {
		return `{"key":"` + key + `","when":` + when + `,"then":{"effect":"deny"}}`
	}
	all := deny("tok", `{"all":[{"field":"$request.action","in":["confirm"]},{"field":"$request.token","in":`+allToks+`}]}`)
	for name, c := range map[string]struct {
		rows []string
		want []string
	}{
		"every kind of token":                                 {[]string{rwRow, all}, []string{"lock_out"}},
		"the kinds but one":                                   {[]string{rwRow, deny("tok", `{"all":[{"field":"$request.action","in":["confirm"]},{"field":"$request.token","in":["session","access","key","oauth","delegation"]}]}`)}, nil},
		"not one kind: the others and NULL":                   {[]string{rwRow, deny("tok", `{"all":[{"field":"$request.action","in":["confirm"]},{"field":"$request.token","ne":"session"}]}`)}, nil},
		"two rows that cover every value":                     {[]string{rwRow, deny("a", `{"all":[{"field":"$request.action","in":["confirm"]},{"field":"$request.token","eq":"session"}]}`), deny("b", `{"all":[{"field":"$request.action","in":["confirm"]},{"field":"$request.token","ne":"session"}]}`)}, []string{"lock_out"}},
		"a row of another action":                             {[]string{rwRow, deny("tok", `{"all":[{"field":"$request.action","in":["delete"]},{"field":"$request.token","in":`+allToks+`}]}`)}, nil},
		"every kind of token on the read":                     {[]string{rwRow, deny("tok", `{"all":[{"field":"$request.action","in":["get","list"]},{"field":"$request.token","in":`+allToks+`}]}`)}, []string{"lock_out"}},
		"a row for persons only: the agent may still confirm": {[]string{rwRow, deny("tok", `{"all":[{"field":"$request.action","in":["confirm"]},{"field":"$request.kind","eq":"person"},{"field":"$request.token","in":`+allToks+`}]}`)}, nil},
	} {
		if got := lockOutOf(t, settingsRows(metaSettingsOne, c.rows...)); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: %v, want %v", name, got, c.want)
		}
	}
}
