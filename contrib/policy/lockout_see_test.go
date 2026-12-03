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
	revealTable = `{"key":"reveal","title":"Reveal","resource":"setting","columns":[{"key":"redacted","title":"Redacted","source":"record","field":"redacted"},{"key":"scopes","title":"Scopes","source":"$request","field":"scopes"}],"rows":[{"key":"hide","title":"hide","when":{"redacted":{"eq":true},"scopes":{"lacks":"settings:reveal"}},"effect":"deny"}]}`
	recCol      = `,{"key":"k","title":"Key","source":"record","field":"key"}`
	tokCols     = `[{"key":"action","title":"Action","source":"$request","field":"action"},{"key":"kind","title":"Kind","source":"$request","field":"kind"},{"key":"token","title":"Token","source":"$request","field":"token"}` + recCol + `]`
	allKinds    = `["person","agent","service","unknown","system"]`
	allToks     = `["session","access","key","oauth","delegation","run"]`
)

func lockOutOf(t *testing.T, cols, doc string) []string {
	t.Helper()
	cat, err := NewCatalogue([]z0.Interface{Setting{}}, WithScopes("settings:reveal", "settings:read", "settings:update"))
	if err != nil {
		t.Fatal(err)
	}
	doc = strings.Replace(strings.Replace(doc, setCols, cols, 1), `"tables":[`, `"tables":[`+revealTable+",", 1)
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
		return `{"key":"` + key + `","title":"` + key + `","when":` + when + `,"effect":"deny"}`
	}
	for name, c := range map[string]struct {
		doc  string
		want []string
	}{
		"a deny row on read for every kind": {settingsDoc(metaSettingsOne, deny("noread", `{"action":{"eq":"read"},"kind":{"in":`+allKinds+`}}`)), []string{"lock_out"}},
		"a deny row on read for one kind":   {settingsDoc(metaSettingsOne, deny("noagent", `{"action":{"eq":"read"},"kind":{"eq":"agent"}}`)), nil},
		"a deny row on read for a record":   {settingsDoc(metaSettingsOne, deny("nosecret", `{"action":{"eq":"read"},"k":{"eq":"x"}}`)), nil},
		"no allow row of read":              {settingsRows(metaSettingsOne, `{"key":"w","title":"w","when":{"action":{"in":["create","update","patch"]}},"effect":"allow"}`), []string{"lock_out"}},
		"the only allow row of read is disabled": {settingsRows(metaSettingsOne, `{"key":"w","title":"w","when":{"action":{"in":["create","update","patch"]}},"effect":"allow"}`,
			`{"key":"r","title":"r","disabled":true,"when":{"action":{"eq":"read"}},"effect":"allow"}`), []string{"lock_out"}},
		"the only allow row of read is in a disabled table":        {strings.Replace(settingsDoc(metaSettingsOne), `"title":"Settings",`, `"title":"Settings","disabled":true,`, 1), []string{"lock_out"}},
		"allow rows of read for a kind no principal has":           {settingsRows(metaSettingsOne, `{"key":"r","title":"r","when":{"action":{"eq":"read"},"kind":{"eq":"system"}},"effect":"allow"}`), []string{"lock_out"}},
		"the allow row of read holds for a session token only":     {settingsRows(metaSettingsOne, `{"key":"r","title":"r","when":{"action":{"eq":"read"},"token":{"eq":"session"}},"effect":"allow"}`), nil},
		"an allow row of read for persons, the agent's are hidden": {settingsRows(metaSettingsOne, `{"key":"r","title":"r","when":{"action":{"eq":"read"},"kind":{"eq":"person"}},"effect":"allow"}`), nil},
		"the one allow row of read needs a record":                 {settingsRows(metaSettingsOne, `{"key":"r","title":"r","when":{"action":{"eq":"read"},"k":{"eq":"x"}},"effect":"allow"}`), nil},
		"the one allow row of read needs the scopes":               {settingsRows(metaSettingsOne, `{"key":"r","title":"r","when":{"action":{"eq":"read"}},"effect":"allow"}`), nil},
	} {
		if got := lockOutOf(t, tokCols, c.doc); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: %v, want %v", name, got, c.want)
		}
	}
}

// A deny cell on the token has a finite domain (the kinds of a token, and NULL, which denies): a row that holds for every value refuses every
// confirm and is counted; one that holds for some is not, nor is one on the scopes.
func TestDenyLockOutCountsADenyRowOnTheTokenThatHoldsForEveryValue(t *testing.T) {
	deny := func(key, when string) string {
		return `{"key":"` + key + `","title":"` + key + `","when":` + when + `,"effect":"deny"}`
	}
	all := deny("tok", `{"action":{"in":["confirm"]},"token":{"in":`+allToks+`}}`)
	for name, c := range map[string]struct {
		rows []string
		want []string
	}{
		"every kind of token":                                 {[]string{rwRow, all}, []string{"lock_out"}},
		"the kinds but one":                                   {[]string{rwRow, deny("tok", `{"action":{"in":["confirm"]},"token":{"in":["session","access","key","oauth","delegation"]}}`)}, nil},
		"not one kind: the others and NULL":                   {[]string{rwRow, deny("tok", `{"action":{"in":["confirm"]},"token":{"ne":"session"}}`)}, nil},
		"two rows that cover every value":                     {[]string{rwRow, deny("a", `{"action":{"in":["confirm"]},"token":{"eq":"session"}}`), deny("b", `{"action":{"in":["confirm"]},"token":{"ne":"session"}}`)}, []string{"lock_out"}},
		"a row of another action":                             {[]string{rwRow, deny("tok", `{"action":{"in":["delete"]},"token":{"in":`+allToks+`}}`)}, nil},
		"every kind of token on the read":                     {[]string{rwRow, deny("tok", `{"action":{"in":["read"]},"token":{"in":`+allToks+`}}`)}, []string{"lock_out"}},
		"a row for persons only: the agent may still confirm": {[]string{rwRow, deny("tok", `{"action":{"in":["confirm"]},"kind":{"eq":"person"},"token":{"in":`+allToks+`}}`)}, nil},
	} {
		if got := lockOutOf(t, tokCols, settingsRows(metaSettingsOne, c.rows...)); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: %v, want %v", name, got, c.want)
		}
	}
}
