// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package apptest

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/internal/decision"
)

// allowedBy is the answer of the reference evaluator for the request with the credential of the principal, and the compiled decision, which
// must be the same: these documents read the request alone.
func allowedBy(t *testing.T, d decision.Table, cat decision.App, req z0.Request, p *z0.Principal) bool {
	t.Helper()
	var cr decision.Credential
	if p != nil {
		cr = decision.CredentialOf(p.Scopes, p.Claims)
		req.Actor, req.Via, req.Kind = p.Actor, p.Via, p.Kind
	}
	a, err := Eval(d, cat, nil, req, cr, nil)
	if err != nil {
		t.Fatalf("eval: %v", err)
	}
	_, tr, err := decision.Compile(cat, cat.Resources[d.Resource], d).Decide(req, cr)
	if err != nil {
		t.Fatal(err)
	}
	if got := len(tr.Allow) > 0 && len(tr.Deny) == 0; got != a.Allow {
		t.Fatalf("the compiled decision is %v, the evaluator %v", got, a.Allow)
	}
	return a.Allow
}

func claimsOf(authAt time.Time, amr ...string) map[string]any {
	return map[string]any{"token_kind": "access", "auth_time": authAt.Unix(), "amr": amr}
}

// T17: old 12.9, "a person confirmed", as a row of data.
func TestMFAExampleAMoveOnlyAFreshSecondFactorMakes(t *testing.T) {
	t.Parallel()
	b, err := os.ReadFile("testdata/tables/confirm-mfa.json")
	if err != nil {
		t.Fatal(err)
	}
	var entries []struct {
		Resource string
		Table    json.RawMessage
	}
	if err := json.Unmarshal(b, &entries); err != nil || len(entries) != 1 {
		t.Fatal(err, len(entries))
	}
	cat := exampleCatalogue()
	cat.Resources["invoice"] = resourceOf("invoice", []string{"pay"}, cat.Resources["item"].Fields...)
	d := Checked(t, cat, entries[0].Resource, string(entries[0].Table))
	now := time.Now()
	fresh := now.Add(-time.Minute)
	person := func(claims map[string]any) *z0.Principal {
		return &z0.Principal{Actor: "ana", Kind: z0.KindPerson, Claims: claims}
	}
	for name, c := range map[string]struct {
		p    *z0.Principal
		want bool
	}{
		"a fresh mfa login":             {person(claimsOf(fresh, "pwd", "otp", "mfa")), true},
		"a login 600 seconds old":       {person(claimsOf(now.Add(-600*time.Second), "pwd", "otp", "mfa")), true},
		"a password only":               {person(claimsOf(fresh, "pwd")), false},
		"an email code plus TOTP":       {person(claimsOf(fresh, "email", "otp")), false},
		"an 11-minute-old login":        {person(claimsOf(now.Add(-11*time.Minute), "pwd", "otp", "mfa")), false},
		"no auth_time":                  {person(map[string]any{"amr": []string{"pwd", "otp", "mfa"}}), false},
		"a key of a person":             {person(map[string]any{"token_kind": "key"}), false},
		"an agent key":                  {&z0.Principal{Actor: "ana", Via: "bot", Kind: z0.KindAgent, Claims: map[string]any{"token_kind": "key"}}, false},
		"an agent with the mfa login":   {&z0.Principal{Actor: "ana", Via: "bot", Kind: z0.KindPerson, Claims: claimsOf(fresh, "pwd", "otp", "mfa")}, false},
		"an outside token (JSON types)": {person(map[string]any{"amr": []any{"mfa"}, "auth_time": float64(fresh.Unix())}), false},
		"no token":                      {nil, false},
	} {
		req := z0.Request{Resource: "invoice", Action: "pay", Op: z0.OpPatch, Actor: "ana", Kind: z0.KindPerson, At: now,
			Old: map[string]any{}, New: map[string]any{}}
		if got := allowedBy(t, d, cat, req, c.p); got != c.want {
			t.Errorf("%s: %v, want %v", name, got, c.want)
		}
	}
}

// 15.7 S04 item 4: the example's deny row pay-needs-mfa refuses a pay without mfa on its own, with an allow-all row beside it: a person
// without mfa is refused, with mfa allowed, and a key (amr NULL, the row undetermined) refused.
func TestMFAExampleDenyRow(t *testing.T) {
	t.Parallel()
	b, err := os.ReadFile("testdata/tables/confirm-mfa.json")
	if err != nil {
		t.Fatal(err)
	}
	var entries []struct {
		Table struct {
			Rows []json.RawMessage
		}
	}
	if err := json.Unmarshal(b, &entries); err != nil || len(entries) != 1 {
		t.Fatal(err, len(entries))
	}
	var deny json.RawMessage
	for _, r := range entries[0].Table.Rows {
		if strings.Contains(string(r), `"pay-needs-mfa"`) {
			deny = r
		}
	}
	if deny == nil {
		t.Fatal("no row pay-needs-mfa in the example")
	}
	all := `{"key":"all","when":{"field":"$request.action","ne":null},"then":{"effect":"allow"}}`
	cat := exampleCatalogue()
	cat.Resources["invoice"] = resourceOf("invoice", []string{"pay"}, cat.Resources["item"].Fields...)
	d := Checked(t, cat, "invoice", `{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]}],"default":{"effect":"deny"},"rows":[`+
		string(deny)+`,`+all+`]}`)
	now := time.Now()
	for name, c := range map[string]struct {
		claims map[string]any
		want   bool
	}{
		"a person without mfa": {claimsOf(now, "pwd"), false},
		"a person with mfa":    {claimsOf(now, "pwd", "otp", "mfa"), true},
		"a key":                {map[string]any{"token_kind": "key"}, false},
	} {
		req := z0.Request{Resource: "invoice", Action: "pay", Op: z0.OpPatch, Actor: "ana", Kind: z0.KindPerson, At: now,
			Old: map[string]any{}, New: map[string]any{}}
		if got := allowedBy(t, d, cat, req, &z0.Principal{Actor: "ana", Kind: z0.KindPerson, Claims: c.claims}); got != c.want {
			t.Errorf("%s: %v, want %v", name, got, c.want)
		}
	}
}

// T18: the two sources are NULL when the token says nothing, a NULL denies and never allows, and a method that is none is refused at save.
func TestSourcesAMRAndAuthAge(t *testing.T) {
	t.Parallel()
	cat := itemCatalogue(t)
	parse := func(doc string) decision.Table {
		t.Helper()
		return Checked(t, cat, "item", doc)
	}
	row := func(effect, when string) string { return RowJSON(effect, effect, when) }
	ok := RowJSON("ok", "allow", `{"field":"$actor.present","eq":true}`)
	has := srcDoc(row("allow", `{"field":"$request.amr","has":"mfa"}`))
	lacks := srcDoc(row("allow", `{"field":"$request.amr","lacks":"mfa"}`))
	denyHas := srcDoc(ok, row("deny", `{"field":"$request.amr","has":"mfa"}`))
	denyLacks := srcDoc(ok, row("deny", `{"field":"$request.amr","lacks":"mfa"}`))
	young := srcDoc(row("allow", `{"field":"$request.auth_age","lte":600}`))
	denyOld := srcDoc(ok, row("deny", `{"field":"$request.auth_age","gt":600}`))
	old := srcDoc(row("allow", `{"field":"$request.auth_age","gt":600}`))
	now := time.Now()
	mfa := claimsOf(now, "pwd", "otp", "mfa")
	none := map[string]any{"token_kind": "key"} // a token, no amr, no auth_time
	empty := map[string]any{"amr": []string{}}  // the known empty set: a client's own token
	for name, c := range map[string]struct {
		doc    string
		claims map[string]any // nil: no token
		want   bool
	}{
		"has, held":                {has, mfa, true},
		"has, empty":               {has, empty, false},
		"has, no claim":            {has, none, false},
		"has, no token":            {has, nil, false},
		"lacks, empty":             {lacks, empty, true},
		"lacks, no claim":          {lacks, none, false},
		"lacks, no token":          {lacks, nil, false},
		"deny has, empty":          {denyHas, empty, true},
		"deny has, NULL fires":     {denyHas, none, false},
		"deny lacks, held":         {denyLacks, mfa, true},
		"deny lacks, NULL fires":   {denyLacks, none, false},
		"young, fresh":             {young, mfa, true},
		"young, no auth_time":      {young, none, false},
		"young, no token":          {young, nil, false},
		"old, no auth_time":        {old, none, false}, // NULL, not the age of the year 1
		"deny old, fresh":          {denyOld, mfa, true},
		"deny old, NULL fires":     {denyOld, none, false},
		"deny old, an hour is old": {denyOld, claimsOf(now.Add(-time.Hour), "pwd"), false},
	} {
		var p *z0.Principal
		if c.claims != nil {
			p = &z0.Principal{Actor: "mona", Kind: z0.KindPerson, Claims: c.claims}
		}
		req := mona
		req.At = now
		if c.claims == nil { // a signed-in request with no token: the allow row on the actor still matches
			req.Actor = "mona"
		}
		if got := allowedBy(t, parse(c.doc), cat, req, p); got != c.want {
			t.Errorf("%s: %v, want %v", name, got, c.want)
		}
	}
	if err := CheckOnly(cat, "item", srcDoc(RowJSON("a", "allow", `{"field":"$request.amr","has":"hwk"}`))); err != nil {
		t.Errorf("a method core does not name was refused: $request.amr is an open string: %v", err)
	}
	for name, when := range map[string]string{
		"eq on the set":  `{"field":"$request.amr","eq":"mfa"}`,
		"has on the age": `{"field":"$request.auth_age","has":"mfa"}`,
		"a string age":   `{"field":"$request.auth_age","lte":"soon"}`,
	} {
		err := CheckOnly(cat, "item", srcDoc(RowJSON("a", "allow", when)))
		if err == nil || !strings.Contains(err.Error(), "/rows/0/when") {
			t.Errorf("%s was saved: %v", name, err)
		}
	}
}
