// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package policy

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/lifecycle"
)

// The tests of the high_impact member, the reveal row and the start check of the settings resource (the document, the compile, the classifier,
// the seam of the Hook). The real module is exercised by examples/settings-approval, since no module of contrib/ may import another.

const (
	revealCols = `[{"key":"action","title":"Action","source":"$request","field":"action"},{"key":"kind","title":"Kind","source":"$request","field":"kind"},
 {"key":"redacted","title":"Redacted","source":"record","field":"redacted"},{"key":"scopes","title":"Scopes","source":"$request","field":"scopes"}]`
	hideRow = `{"key":"hide","title":"Hide a redacted setting","effect":"deny","when":{"redacted":{"eq":true},"scopes":{"lacks":"settings:reveal"}}}`
)

// revealDoc is a document with the one table of the settings resource: rows, then high_impact (a JSON list, "" for no member).
func revealDoc(high string, rows ...string) string {
	h := ""
	if high != "" {
		h = `"high_impact":` + high + `,`
	}
	return `{"schema":1,"tables":[{"key":"settings","title":"Settings","resource":"setting","columns":` + revealCols + `,"rows":[` + strings.Join(rows, ",") + `]}],` + h + `"meta":` + metaSettingsOne + `}`
}

func settingsCatalogue(t *testing.T, opts ...CatalogueOption) Catalogue {
	t.Helper()
	cat, err := NewCatalogue([]z0.Interface{Setting{}}, append([]CatalogueOption{WithScopes("settings:reveal")}, opts...)...)
	if err != nil {
		t.Fatal(err)
	}
	return cat
}

func TestEngineSettingsHighImpactIsReadAndBounded(t *testing.T) {
	d, err := ParseDocument([]byte(revealDoc(`["a.b.c","d.e.f"]`, rwRow, hideRow)))
	if err != nil || len(d.HighImpact) != 2 || d.HighImpact[1] != "d.e.f" {
		t.Fatalf("read: %+v %v", d.HighImpact, err)
	}
	if d, err = ParseDocument([]byte(revealDoc("", rwRow, hideRow))); err != nil || len(d.HighImpact) != 0 {
		t.Fatalf("absent: %+v %v", d.HighImpact, err)
	}
	many := make([]string, 201)
	for i := range many {
		many[i] = fmt.Sprintf("%q", fmt.Sprintf("a.b.k%d", i))
	}
	for name, c := range map[string]struct{ list, code, ptr string }{
		"a key twice":     {`["a.b.c","a.b.c"]`, FaultDuplicateKey, "/high_impact/1"},
		"too many":        {"[" + strings.Join(many, ",") + "]", FaultTooMany, "/high_impact"},
		"not a list":      {`"a.b.c"`, FaultWrongType, "/high_impact"},
		"not a string":    {`[1]`, FaultWrongType, "/high_impact/0"},
		"an empty key":    {`[""]`, FaultTooLong, "/high_impact/0"},
		"a key too long":  {`["` + strings.Repeat("a", 166) + `"]`, FaultTooLong, "/high_impact/0"},
		"an object":       {`{"a":1}`, FaultWrongType, "/high_impact"},
		"a qualified key": {`["a.b.c@eu"]`, FaultBadValue, "/high_impact/0"},
	} {
		t.Run(name, func(t *testing.T) { refused(t, revealDoc(c.list, rwRow, hideRow), settingsCatalogue(t), c.code, c.ptr) })
	}
}

func TestEngineSettingsValidateChecksTheKeysTheAppDeclares(t *testing.T) {
	doc := func(keys string) string { return revealDoc(keys, rwRow, hideRow) }
	known := settingsCatalogue(t, WithSettingKeys("shop.api.rate", "shop.net.hosts"))
	refused(t, doc(`["shop.api.rat"]`), known, FaultUnknownName, "/high_impact/0") // a typo would leave the key not high impact
	for name, cat := range map[string]Catalogue{"declared keys": known, "no keys given: the form only": settingsCatalogue(t)} {
		d, err := ParseDocument([]byte(doc(`["shop.api.rate"]`)))
		if err == nil {
			err = d.Validate(cat)
		}
		if err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	// an app with no settings resource has no key to be high impact
	refused(t, strings.Replace(goldenDoc, `"meta":`, `"high_impact":["a.b.c"],"meta":`, 1), catalogue(t), FaultUnknownName, "/high_impact/0")
}

// A removed key widens (one person would apply what two applied): not provable, so the server classes it widens. A key added asks more:
// narrows. The reveal row dropped is a deny row gone: the check's own report of that change says widens, and the class reads it.
func TestEngineSettingsTheClassOfAChangeOfHighImpactAndOfTheRevealRow(t *testing.T) {
	two := revealDoc(`["a.b.c","d.e.f"]`, rwRow, hideRow)
	cat := settingsCatalogue(t)
	for name, c := range map[string]struct {
		next string
		want string // "" = not provable
	}{
		"nothing changed":         {two, string(lifecycle.ClassOrdinary)},
		"a key removed":           {revealDoc(`["a.b.c"]`, rwRow, hideRow), ""},
		"all removed":             {revealDoc("", rwRow, hideRow), ""},
		"a key added":             {revealDoc(`["a.b.c","d.e.f","g.h.i"]`, rwRow, hideRow), string(lifecycle.ClassNarrows)},
		"a key swapped":           {revealDoc(`["a.b.c","g.h.i"]`, rwRow, hideRow), ""},
		"the reveal row dropped":  {revealDoc(`["a.b.c","d.e.f"]`, rwRow), ""},
		"the reveal row disabled": {revealDoc(`["a.b.c","d.e.f"]`, rwRow, strings.Replace(hideRow, `"effect":"deny"`, `"effect":"deny","disabled":true`, 1)), ""},
	} {
		fs, _ := check(cat, []byte(c.next), []byte(two))
		rep, err := reportMap(report{Findings: fs, Widening: wideningOf(fs, true)}) // the report the check makes of this very change
		if err != nil {
			t.Fatal(err)
		}
		got, ok := classifier([]byte(two), []byte(c.next), rep)
		if (c.want == "") == ok || ok && string(got) != c.want {
			t.Errorf("%s: class %q provable %v, want %q", name, got, ok, c.want)
		}
	}
}

func TestEngineSettingsCompileClosesTheSettingsWithoutTheRevealRow(t *testing.T) {
	cat := settingsCatalogue(t)
	for name, c := range map[string]struct {
		doc    string
		closed bool
	}{
		"the row":                   {revealDoc(`["a.b.c"]`, rwRow, hideRow), false},
		"no row":                    {revealDoc(`["a.b.c"]`, rwRow), true},
		"the row disabled":          {revealDoc(`["a.b.c"]`, rwRow, strings.Replace(hideRow, `"effect":"deny"`, `"effect":"deny","disabled":true`, 1)), true},
		"the row in audit":          {revealDoc(`["a.b.c"]`, rwRow, strings.Replace(hideRow, `"effect":"deny"`, `"effect":"deny","mode":"audit"`, 1)), true},
		"an allow row of its cells": {revealDoc(`["a.b.c"]`, rwRow, strings.Replace(hideRow, `"effect":"deny"`, `"effect":"allow"`, 1)), true},
		"a wrong scope":             {revealDoc(`["a.b.c"]`, rwRow, strings.Replace(hideRow, `"lacks":"settings:reveal"`, `"lacks":"settings:read"`, 1)), true},
		"a has instead of lacks":    {revealDoc(`["a.b.c"]`, rwRow, strings.Replace(hideRow, `"lacks"`, `"has"`, 1)), true},
		"redacted ne true":          {revealDoc(`["a.b.c"]`, rwRow, strings.Replace(hideRow, `"eq":true`, `"eq":false`, 1)), true},
	} {
		d, err := ParseDocument([]byte(c.doc))
		if err == nil {
			err = d.Validate(cat)
		}
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		comp := Compile(d, cat, "")
		closed := strings.Contains(strings.Join(comp.Health, "\n"), "settings:reveal")
		if closed != c.closed {
			t.Errorf("%s: closed %v, want %v: %v", name, closed, c.closed, comp.Health)
		}
		if len(comp.HighImpact) != 1 || comp.HighImpact[0] != "a.b.c" {
			t.Errorf("%s: the compiled list %v", name, comp.HighImpact)
		}
	}
}

func TestEngineSettingsStartAsksForTheRevealRow(t *testing.T) {
	opts := []CatalogueOption{WithScopes("settings:reveal")}
	// the refusal names the row to add
	_, err := startSettings(t, settingsDoc(metaSettingsOne), false, opts...)
	if err == nil || !strings.Contains(err.Error(), "settings:reveal") || !strings.Contains(err.Error(), "redacted eq true") {
		t.Fatalf("a version with no reveal row: %v", err)
	}
	// with the row it starts
	if _, err := startSettings(t, revealDoc("", rwRow, hideRow), false, opts...); err != nil {
		t.Fatalf("a version with the row: %v", err)
	}
	// nothing in force: the app starts (and every resource is closed until a seed or a person puts a version in force)
	if _, err := startSettings(t, "", false, opts...); err != nil {
		t.Fatalf("no version in force: %v", err)
	}
}

// shipVersion puts a document in force as the settings app's persons do: draft, check, an approval, activate (acknowledging whatever the
// check says blocks, as a widening needs).
func (a *setApp) shipVersion(doc string) {
	a.t.Helper()
	code, m := a.call("ann", "POST", "/policy_versions", `{"title":"v","reason":"why","document":`+doc+`}`)
	if code != 201 {
		a.t.Fatalf("draft: %d %v", code, m)
	}
	id := m["id"].(string)
	for _, step := range []string{"check", "approve", "activate"} {
		switch step {
		case "approve":
			if code, m = a.call("bob", "POST", "/policy_approvals", `{"policy_version_id":"`+id+`","reason":"read it"}`); code != 201 {
				a.t.Fatalf("approve: %d %v", code, m)
			}
		default:
			body := `{}`
			if step == "activate" {
				body = `{"acknowledge":["may_lock_out","widens","may_widen","incomplete"]}`
			}
			_, _, h := send(a.t, "ann", "GET", a.url+"/policy_versions/"+id, "")
			if code, out, _ := send(a.t, "ann", "POST", a.url+"/policy_versions/"+id+"/"+step, body, "If-Match", h.Get("ETag")); code != 200 {
				a.t.Fatalf("%s: %d %s", step, code, out)
			}
		}
	}
}

const secretValue = "SECRET-HOSTS"

// seedRows stores a redacted and an open setting (raw: the Hook of the fixture does not stamp what the module's does).
func (a *setApp) seedRows() {
	a.t.Helper()
	for _, r := range [][]any{{"shop.net.hosts", `"` + secretValue + `"`, true}, {"shop.api.max", "50", false}} {
		if _, err := a.db.Exec(context.Background(), `INSERT INTO settings (id, version, created_at, updated_at, key, value, status, proposal, base, redacted)
			VALUES (gen_random_uuid(), 1, now(), now(), $1, $2, 'active', 'none', $1, $3)`, r...); err != nil {
			a.t.Fatal(err)
		}
	}
}

// A redacted row never reaches a caller without the scope, whichever way it is asked (list, get, a filter or a sort that would tell it exists, a
// write whose answer would hold it), and the scope opens it; the column refuses NULL, which no deny row could read as true.
func TestEngineSettingsARedactedValueIsInvisibleWithoutTheScopeAndTheEmptyListIsAnEmptyList(t *testing.T) {
	a := newSettingsAppWith(t, revealDoc("", rwRow, hideRow), false, WithScopes("settings:reveal"))
	empty := func(tok, path string) { // a populationless answer: ok, and no record in it
		code, m := a.call(tok, "GET", path, "")
		b, _ := json.Marshal(m)
		if code != 200 && code != 400 || strings.Contains(string(b), secretValue) || strings.Contains(string(b), `"redacted"`) {
			t.Errorf("%s %s: %d %s", tok, path, code, b)
		}
	}
	for _, tok := range []string{"ann", "bot"} {
		empty(tok, "/settings") // no row at all
	}
	a.seedRows()
	var ids []string
	rows, err := a.db.Query(context.Background(), `SELECT id::text FROM settings WHERE key = 'shop.net.hosts'`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var id string
		_ = rows.Scan(&id)
		ids = append(ids, id)
	}
	rows.Close()
	hidden := "/settings/" + ids[0]
	for _, tok := range []string{"ann", "bot", "sys", "unk"} {
		if code, body, _ := send(t, tok, "GET", a.url+hidden, ""); code == 200 || strings.Contains(body, secretValue) {
			t.Errorf("%s gets the redacted row: %d %s", tok, code, body)
		}
		code, m := a.call(tok, "GET", "/settings", "")
		b, _ := json.Marshal(m)
		if code != 200 || strings.Contains(string(b), secretValue) || strings.Contains(string(b), "shop.net.hosts") || !strings.Contains(string(b), "shop.api.max") {
			t.Errorf("%s lists: %d %s", tok, code, b)
		}
		for _, q := range []string{"?key=shop.net.hosts", "?base=shop.net.hosts", "?redacted=true", "?value=" + secretValue, "?sort=value", "?sort=key", "?status=active&key=shop.net.hosts"} {
			if code, body, _ := send(t, tok, "GET", a.url+"/settings"+q, ""); strings.Contains(body, secretValue) || code == 200 && strings.Contains(body, `"shop.net.hosts"`) && !strings.Contains(body, "?") {
				t.Errorf("%s filters %s: %d %s", tok, q, code, body)
			}
		}
		if code, body, _ := send(t, tok, "PATCH", a.url+hidden, `{"value":"\"x\""}`, "If-Match", `"1.z0"`); code < 400 || strings.Contains(body, secretValue) {
			t.Errorf("%s patches the redacted row: %d %s", tok, code, body)
		}
	}
	// the filter does not tell a hidden key from one that does not exist
	_, hid, _ := send(t, "ann", "GET", a.url+"/settings?key=shop.net.hosts", "")
	_, none, _ := send(t, "ann", "GET", a.url+"/settings?key=shop.net.nothing", "")
	if strings.Count(hid, `"id"`) != strings.Count(none, `"id"`) {
		t.Errorf("the filter tells a hidden key from a missing one:\n%s\n%s", hid, none)
	}
	if code, body, _ := send(t, "rev", "GET", a.url+hidden, ""); code != 200 || !strings.Contains(body, secretValue) {
		t.Errorf("the scope does not open it: %d %s", code, body)
	}
	if _, err := a.db.Exec(context.Background(), `UPDATE settings SET redacted = NULL WHERE key = 'shop.net.hosts'`); err == nil {
		t.Error("the column accepts NULL: a deny row of redacted eq true would not match it")
	}
}

// A reveal row dropped by a later version closes the settings reads at once (the start check is for the version in force at start); a later
// version that puts it back opens them. A key made high impact by a later version is a proposal from then on.
func TestEngineSettingsALaterVersionDroppingTheRevealRowClosesReadsAndAKeyBecomesHighImpact(t *testing.T) {
	askHighImpact = true
	t.Cleanup(func() { askHighImpact = false })
	a := newSettingsAppWith(t, revealDoc("", rwRow, hideRow), false, WithScopes("settings:reveal"))
	// no key is high impact in force: the new value applies at once
	if code, m := a.call("ann", "POST", "/settings", `{"key":"shop.api.rate","value":"5"}`); code != 201 || m["proposal"] != "none" || m["status"] != "active" {
		t.Fatalf("a key not high impact: %d %v", code, m)
	}
	a.shipVersion(revealDoc(`["shop.api.rate","shop.api.burst"]`, rwRow, hideRow)) // a key added narrows: one approval
	code, m := a.call("ann", "POST", "/settings", `{"key":"shop.api.burst","value":"9"}`)
	if code != 201 || m["proposal"] != "set" || m["status"] != "inactive" {
		t.Fatalf("a key made high impact by a later version: %d %v", code, m)
	}
	if code, m = a.call("ann", "PATCH", "/settings/"+m["id"].(string), `{"proposal":"none","proposed_value":"9"}`); code != 200 {
		t.Fatalf("the proposer confirms under the one-person default: %d %v", code, m)
	}
	// a version without the row: a widening judged by the same rows, then every read is closed
	a.shipVersion(revealDoc(`["shop.api.rate","shop.api.burst"]`, rwRow))
	for _, tok := range []string{"ann", "rev"} {
		if code, body, _ := send(t, tok, "GET", a.url+"/settings", ""); code != 403 && code != 404 || strings.Contains(body, `"shop.api.rate"`) {
			t.Errorf("%s reads with the reveal row gone: %d %s", tok, code, body)
		}
	}
	a.shipVersion(revealDoc(`["shop.api.rate","shop.api.burst"]`, rwRow, hideRow))
	if code, body, _ := send(t, "rev", "GET", a.url+"/settings", ""); code != 200 || !strings.Contains(body, "shop.api.rate") {
		t.Errorf("the row is back: %d %s", code, body)
	}
	// a key no longer high impact applies at once again, which is itself a widening the rows judge
	a.shipVersion(revealDoc(`["shop.api.rate"]`, rwRow, hideRow))
	if code, m := a.call("ann", "POST", "/settings", `{"key":"shop.api.other","value":"1"}`); code != 201 || m["status"] != "active" {
		t.Errorf("a key not listed: %d %v", code, m)
	}
	if code, m := a.call("ann", "POST", "/settings", `{"key":"shop.api.rate@eu","value":"1"}`); code != 201 || m["proposal"] != "set" {
		t.Errorf("a qualified key follows its base: %d %v", code, m)
	}
}

// Nothing in force reads as high impact (fail closed): the seam answers high and governed.
func TestEngineSettingsNothingInForceIsHighImpact(t *testing.T) {
	askHighImpact = true
	t.Cleanup(func() { askHighImpact = false })
	a := newSettingsAppWith(t, "", false, WithScopes("settings:reveal"))
	if code, _ := a.call("ann", "POST", "/settings", `{"key":"shop.api.rate","value":"5"}`); code != 403 {
		t.Fatalf("nothing in force: %d", code)
	}
}
