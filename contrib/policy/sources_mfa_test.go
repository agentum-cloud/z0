// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package policy

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/agentum-cloud/z0"
)

// allowedBy is the answer of the reference evaluator for the request with the credential of the principal, and the compiled decision, which
// must be the same: these documents read the request alone.
func allowedBy(t *testing.T, d Document, cat Catalogue, req z0.Request, p *z0.Principal) bool {
	t.Helper()
	var cr Credential
	if p != nil {
		cr = credentialOf(*p)
		req.Actor, req.Via, req.Kind = p.Actor, p.Via, p.Kind
	}
	a, err := d.EvalWith(cat, nil, req, cr, nil)
	if err != nil || a.Closed != "" {
		t.Fatalf("eval: %v closed %q", err, a.Closed)
	}
	_, tr, err := Compile(d, cat).DecideWith(req, cr)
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
	b, err := os.ReadFile("testdata/examples/confirm-mfa.json")
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	delete(m, "meta") // a version of 15.5 has tables only
	delete(m, "cases")
	if b, err = json.Marshal(m); err != nil {
		t.Fatal(err)
	}
	d, err := ParseDocument(b)
	if err != nil {
		t.Fatal(err)
	}
	cat := exampleCatalogue()
	cat["invoice"] = Resource{Name: "invoice", Actions: []string{"read", "get", "list", "pay"}, Fields: cat["item"].Fields}
	if err := d.Validate(cat); err != nil {
		t.Fatal(err)
	}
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
		req := z0.Request{Resource: "invoice", Move: "pay", Op: z0.OpPatch, Actor: "ana", Kind: z0.KindPerson, At: now,
			Old: map[string]any{}, New: map[string]any{}}
		if got := allowedBy(t, d, cat, req, c.p); got != c.want {
			t.Errorf("%s: %v, want %v", name, got, c.want)
		}
	}
}

// T18: the two sources are NULL when the token says nothing, a NULL denies and never allows, and a method that is none is refused at save.
func TestSourcesAMRAndAuthAge(t *testing.T) {
	cat := itemCatalogue(t)
	parse := func(doc string) Document {
		t.Helper()
		d, err := ParseDocument([]byte(doc))
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	row := func(effect, when string) string { return rowJSON(effect, effect, when) }
	ok := rowJSON("ok", "allow", `{"field":"$actor.present","eq":true}`)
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
	for name, when := range map[string]string{
		"an unknown method": `{"field":"$request.amr","has":"hwk"}`,
		"eq on the set":     `{"field":"$request.amr","eq":"mfa"}`,
		"has on the age":    `{"field":"$request.auth_age","has":"mfa"}`,
		"a string age":      `{"field":"$request.auth_age","lte":"soon"}`,
	} {
		err := parse(srcDoc(rowJSON("a", "allow", when))).Validate(cat)
		if err == nil || !strings.Contains(err.Error(), "/rows/0/when") {
			t.Errorf("%s was saved: %v", name, err)
		}
	}
}
