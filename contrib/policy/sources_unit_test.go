// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package policy

import (
	"reflect"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/policy/internal/fixture"
)

// srcDoc is a document of one table over the fixture with the request columns and the rows given.
func srcDoc(rows ...string) string {
	return itemDoc(tableJSON("item", "t0", "", rows...))
}

func srcAllow(t *testing.T, doc string, req z0.Request, cr Credential) bool {
	t.Helper()
	d, err := ParseDocument([]byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	cat := itemCatalogue(t)
	a, err := d.EvalWith(cat, nil, req, cr, nil)
	if err != nil || a.Closed != "" {
		t.Fatalf("eval: %v closed %q\n%s", err, a.Closed, doc)
	}
	// the compiled decision says the same: a request-only document has no filter, so an allow row that matched and no deny row that fired
	_, tr, err := Compile(d, cat, "").DecideWith(req, cr)
	if err != nil {
		t.Fatal(err)
	}
	if got := len(tr.Allow) > 0 && len(tr.Deny) == 0; got != a.Allow {
		t.Fatalf("the compiled decision is %v, the evaluator %v\n%s", got, a.Allow, doc)
	}
	return a.Allow
}

var (
	mona   = z0.Request{Resource: "item", Op: z0.OpGet, Actor: "mona", Kind: z0.KindPerson}
	viaBot = z0.Request{Resource: "item", Op: z0.OpGet, Actor: "mona", Via: "bot", Kind: z0.KindPerson}
	guest  = z0.Request{Resource: "item", Op: z0.OpGet, Anonymous: true} // the anonymous visitor: kind "", no actor
	noSign = z0.Request{Resource: "item", Op: z0.OpGet}                  // no sign-in at all: kind "", no actor, not anonymous
	access = Credential{Held: true, Kind: "access", Scopes: []string{"items:read"}}
)

// ex_trial: the trial row is the one door for a request with no sign-in. The empty kind is unknown, so `ne system` holds for it; a present
// actor never reaches the row, and neither does the visitor.
func TestSourcesTheTrialRowAdmitsOnlyNoSignIn(t *testing.T) {
	doc := srcDoc(rowJSON("trial", "allow", `{"field":"$actor.present","eq":false},{"field":"$request.anonymous","eq":false},{"field":"$request.kind","ne":"system"}`))
	for name, c := range map[string]struct {
		req  z0.Request
		cr   Credential
		want bool
	}{
		"no sign-in":        {noSign, Credential{}, true},
		"a present person":  {mona, access, false},
		"a visitor":         {guest, Credential{}, false},
		"no sign-in system": {z0.Request{Resource: "item", Op: z0.OpGet, Kind: z0.KindSystem}, Credential{}, false},
	} {
		if got := srcAllow(t, doc, c.req, c.cr); got != c.want {
			t.Errorf("%s: %v, want %v", name, got, c.want)
		}
	}
}

// The kind is never NULL: "" is unknown for the visitor and the request with no sign-in alike, a row on unknown admits both, and
// $request.anonymous tells them apart.
func TestSourcesAnUnknownKindRowAdmitsTheVisitor(t *testing.T) {
	for name, c := range map[string]struct {
		doc  string
		want [3]bool // visitor, no sign-in, a person
	}{
		"kind eq unknown":         {srcDoc(rowJSON("a", "allow", `{"field":"$request.kind","eq":"unknown"}`)), [3]bool{true, true, false}},
		"kind ne system":          {srcDoc(rowJSON("a", "allow", `{"field":"$request.kind","ne":"system"}`)), [3]bool{true, true, true}},
		"kind not person, signed": {srcDoc(rowJSON("a", "allow", `{"field":"$request.kind","ne":"person"},{"field":"$actor.present","eq":true}`)), [3]bool{false, false, false}},
		"unknown but not a guest": {srcDoc(rowJSON("a", "allow", `{"field":"$request.kind","eq":"unknown"},{"field":"$request.anonymous","eq":false}`)), [3]bool{false, true, false}},
		"a deny on unknown":       {srcDoc(rowJSON("a", "allow", `{"field":"$request.kind","ne":"system"}`), rowJSON("d", "deny", `{"field":"$request.kind","eq":"unknown"}`)), [3]bool{false, false, true}},
	} {
		for i, r := range []struct {
			req z0.Request
			cr  Credential
		}{{guest, Credential{}}, {noSign, Credential{}}, {mona, access}} {
			if got := srcAllow(t, c.doc, r.req, r.cr); got != c.want[i] {
				t.Errorf("%s, request %d: %v, want %v", name, i, got, c.want[i])
			}
		}
	}
}

// sources_exact: a known empty scope set is empty (has false, lacks true); with no token it is NULL (both unknown, so an allow row on it
// never matches and a deny row on it fires). nil Scopes with a token is the empty set, not a missing one.
func TestSourcesAKnownEmptyScopeSetIsNotNull(t *testing.T) {
	has := srcDoc(rowJSON("a", "allow", `{"field":"$request.scopes","has":"items:read"}`))
	lacks := srcDoc(rowJSON("a", "allow", `{"field":"$request.scopes","lacks":"items:read"}`))
	denyHas := srcDoc(rowJSON("ok", "allow", `{"field":"$actor.present","eq":true}`), rowJSON("d", "deny", `{"field":"$request.scopes","has":"items:read"}`))
	denyLacks := srcDoc(rowJSON("ok", "allow", `{"field":"$actor.present","eq":true}`), rowJSON("d", "deny", `{"field":"$request.scopes","lacks":"items:read"}`))
	nilScopes, empty, none := Credential{Held: true, Kind: "access"}, Credential{Held: true, Kind: "access", Scopes: []string{}}, Credential{}
	for name, c := range map[string]struct {
		doc  string
		cr   Credential
		want bool
	}{
		"has, the scope held":            {has, access, true},
		"has, nil scopes with a token":   {has, nilScopes, false},
		"has, empty scopes":              {has, empty, false},
		"has, no token":                  {has, none, false},
		"lacks, the scope held":          {lacks, access, false},
		"lacks, nil scopes with a token": {lacks, nilScopes, true},
		"lacks, empty scopes":            {lacks, empty, true},
		"lacks, no token (NULL)":         {lacks, none, false},
		"deny has, held":                 {denyHas, access, false},
		"deny has, empty":                {denyHas, empty, true},
		"deny has, no token fires":       {denyHas, none, false},
		"deny lacks, empty":              {denyLacks, empty, false},
		"deny lacks, held":               {denyLacks, access, true},
		"deny lacks, no token fires":     {denyLacks, none, false},
	} {
		if got := srcAllow(t, c.doc, mona, c.cr); got != c.want {
			t.Errorf("%s: %v, want %v", name, got, c.want)
		}
	}
}

// An absent token is NULL, never because a verifier named no kind: a token whose kind is outside the domain, or unclaimed, also reads NULL
// (closed), and a token of the domain answers.
func TestSourcesTheTokenKindIsNullOnlyWithoutOne(t *testing.T) {
	eq := srcDoc(rowJSON("a", "allow", `{"field":"$request.token","eq":"access"}`))
	ne := srcDoc(rowJSON("a", "allow", `{"field":"$request.token","ne":"key"}`))
	deny := srcDoc(rowJSON("ok", "allow", `{"field":"$actor.present","eq":true}`), rowJSON("d", "deny", `{"field":"$request.token","eq":"key"}`))
	for name, c := range map[string]struct {
		doc  string
		cr   Credential
		want bool
	}{
		"eq, access":          {eq, Credential{Held: true, Kind: "access"}, true},
		"eq, session":         {eq, Credential{Held: true, Kind: "session"}, false},
		"eq, no token":        {eq, Credential{}, false},
		"ne, session":         {ne, Credential{Held: true, Kind: "session"}, true},
		"ne, key":             {ne, Credential{Held: true, Kind: "key"}, false},
		"ne, no token (NULL)": {ne, Credential{}, false},
		"ne, unclaimed kind":  {ne, Credential{Held: true}, false},
		"ne, kind outside":    {ne, Credential{Held: true, Kind: "bogus"}, false},
		"deny key, a key":     {deny, Credential{Held: true, Kind: "key"}, false},
		"deny key, no token":  {deny, Credential{}, false},
		"deny key, unclaimed": {deny, Credential{Held: true}, false},
		"deny key, an oauth":  {deny, Credential{Held: true, Kind: "oauth"}, true},
	} {
		if got := srcAllow(t, c.doc, mona, c.cr); got != c.want {
			t.Errorf("%s: %v, want %v", name, got, c.want)
		}
	}
}

// direct_via_empty: a direct actor's chain is KNOWN and empty (lacks holds, has does not); with no actor it is NULL; through an agent it
// holds that agent.
func TestSourcesADirectActorsChainIsTheKnownEmptyChain(t *testing.T) {
	lacks := srcDoc(rowJSON("a", "allow", `{"field":"$actor.via","lacks":"bot"}`))
	has := srcDoc(rowJSON("a", "allow", `{"field":"$actor.via","has":"bot"}`))
	denyLacks := srcDoc(rowJSON("ok", "allow", `{"field":"$request.kind","ne":"system"}`), rowJSON("d", "deny", `{"field":"$actor.via","lacks":"bot"}`))
	for name, c := range map[string]struct {
		doc  string
		req  z0.Request
		want bool
	}{
		"lacks, direct":              {lacks, mona, true},
		"lacks, through the agent":   {lacks, viaBot, false},
		"lacks, no actor (NULL)":     {lacks, guest, false},
		"lacks, no sign-in (NULL)":   {lacks, noSign, false},
		"has, direct":                {has, mona, false},
		"has, through the agent":     {has, viaBot, true},
		"has, no actor (NULL)":       {has, guest, false},
		"deny lacks, direct fires":   {denyLacks, mona, false},
		"deny lacks, agent passes":   {denyLacks, viaBot, true},
		"deny lacks, no actor fires": {denyLacks, guest, false},
	} {
		if got := srcAllow(t, c.doc, c.req, access); got != c.want {
			t.Errorf("%s: %v, want %v", name, got, c.want)
		}
	}
}

// actor_present_exact: $actor.present is never NULL, so a row can say "only when there is no actor", which `$actor.id` cannot say.
func TestSourcesPresentIsNeverNull(t *testing.T) {
	absent := srcDoc(rowJSON("a", "allow", `{"field":"$actor.present","eq":false}`))
	present := srcDoc(rowJSON("a", "allow", `{"field":"$actor.present","eq":true}`))
	notPresent := srcDoc(rowJSON("ok", "allow", `{"field":"$request.kind","ne":"system"}`), rowJSON("d", "deny", `{"field":"$actor.present","eq":false}`))
	for name, c := range map[string]struct {
		doc  string
		req  z0.Request
		want bool
	}{
		"absent, no sign-in":  {absent, noSign, true},
		"absent, a visitor":   {absent, guest, true},
		"absent, a person":    {absent, mona, false},
		"present, a person":   {present, mona, true},
		"present, no sign-in": {present, noSign, false},
		"deny absent fires":   {notPresent, noSign, false},
		"deny absent passes":  {notPresent, mona, true},
	} {
		if got := srcAllow(t, c.doc, c.req, Credential{}); got != c.want {
			t.Errorf("%s: %v, want %v", name, got, c.want)
		}
	}
}

// set_cells_request_only and absent_source_folded: a cell on a source is judged in Go and gives no filter; a row that mixes one with a record
// cell keeps exactly the record cell's filter; with the source absent an allow row is not kept and a deny row fires.
func TestSourcesNeverReachTheStore(t *testing.T) {
	cells := []string{
		`{"field":"$request.token","eq":"access"}`, `{"field":"$request.token","ne":"key"}`, `{"field":"$request.scopes","has":"items:read"}`, `{"field":"$request.scopes","lacks":"items:read"}`,
		`{"field":"$actor.via","lacks":"bot"}`, `{"field":"$actor.via","has":"bot"}`, `{"field":"$actor.present","eq":true}`, `{"field":"$request.kind","ne":"system"}`, `{"field":"$request.anonymous","eq":false}`,
	}
	const status = `{"field":"status","eq":"open"}`
	// atoms is the filter the row leaves for the store and whether the row is kept (it may match); a constant filter reaches no store.
	atoms := func(when string, isDeny bool, req z0.Request, cr Credential) (z0.Filter, bool) {
		t.Helper()
		eff := "allow"
		if isDeny {
			eff = "deny"
		}
		doc := itemDoc(tableJSON("item", "t0", "", rowJSON("r", eff, when)))
		d, err := ParseDocument([]byte(doc))
		if err != nil {
			t.Fatal(err)
		}
		c := Compile(d, itemCatalogue(t), "")
		p := c.plans["item"]
		if p == nil || p.closed != "" {
			t.Fatalf("closed: %v\n%s", p, doc)
		}
		as, ds, _, _, err := p.gather(req, cr)
		if err != nil {
			t.Fatal(err)
		}
		if len(as)+len(ds) == 0 {
			return z0.Filter{}, false
		}
		if m := append(as, ds...)[0]; !m.always {
			return m.f, true
		}
		return z0.Filter{}, true
	}
	base, _ := atoms(status, false, mona, access)
	if reflect.DeepEqual(base, z0.Filter{}) {
		t.Fatal("the record cell gives no filter: the test sees nothing")
	}
	kept := 0
	for _, cell := range cells {
		for _, deny := range []bool{false, true} {
			if f, _ := atoms(cell, deny, mona, access); !reflect.DeepEqual(f, z0.Filter{}) {
				t.Errorf("%s (deny %v): a filter: a source reaches the store", cell, deny)
			}
			if f, ok := atoms(cell+","+status, deny, mona, access); ok {
				kept++
				if !reflect.DeepEqual(f, base) {
					t.Errorf("%s with a record cell (deny %v): another filter than the record cell's", cell, deny)
				}
			}
		}
	}
	if kept < len(cells) {
		t.Errorf("only %d rows with a source and a record cell were kept: the test sees too little", kept)
	}
	// an absent source: the visitor has no token, no scopes, no chain
	for _, cell := range []string{`{"field":"$request.token","eq":"access"}`, `{"field":"$request.token","ne":"key"}`, `{"field":"$request.scopes","has":"items:read"}`, `{"field":"$request.scopes","lacks":"items:read"}`, `{"field":"$actor.via","lacks":"bot"}`, `{"field":"$actor.via","has":"bot"}`} {
		// judged on records, with the source NULL: an allow row is never true (NULL AND x is never true); a deny row fires where its record cell
		// is not false (NULL AND true is NULL, NULL AND false is false)
		for rec, fires := range map[string]bool{"open": true, "closed": false} {
			for _, deny := range []bool{false, true} {
				eff, rows := "allow", []string{rowJSON("a", "allow", cell+","+status)}
				if deny {
					eff = "deny"
					rows = []string{rowJSON("ok", "allow", `{"field":"$request.kind","ne":"system"}`), rowJSON("d", eff, cell+","+status)}
				}
				d, err := ParseDocument([]byte(srcDoc(rows...)))
				if err != nil {
					t.Fatal(err)
				}
				a, err := d.EvalWith(itemCatalogue(t), nil, guest, Credential{}, map[string]any{"status": rec})
				if err != nil {
					t.Fatal(err)
				}
				if want := deny && !fires; a.Allow != want {
					t.Errorf("%s on an absent source, record %s, %s row: allowed %v, want %v", cell, rec, eff, a.Allow, want)
				}
			}
		}
	}
}

// A row naming a scope no operation and no module declares is refused at save; a module's scope declared to the catalogue is accepted.
func TestSourcesAScopeTheCatalogueLacksIsRefused(t *testing.T) {
	doc := srcDoc(rowJSON("hide", "deny", `{"field":"$request.scopes","lacks":"settings:reveal"}`))
	d, err := ParseDocument([]byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	plain := itemCatalogue(t)
	if err := d.Validate(plain); err == nil || !strings.Contains(err.Error(), "settings:reveal") {
		t.Fatalf("an undeclared scope is accepted: %v", err)
	}
	declared, err := NewCatalogue([]z0.Interface{fixture.Item{}}, WithScopes("settings:reveal"))
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Validate(declared); err != nil {
		t.Fatalf("a declared scope is refused: %v", err)
	}
	if plain.Hash() == declared.Hash() {
		t.Error("the catalogue hash does not see the declared scope")
	}
}

// A scope name that is not one word (empty, blank, with a space, over 255 bytes) is refused when the catalogue is built, not kept in it.
func TestWithScopesRefusesABadName(t *testing.T) {
	for name, sc := range map[string]string{"empty": "", "blank": "  ", "a space": "a b", "a tab": "a\tb", "too long": strings.Repeat("s", 256)} {
		if _, err := NewCatalogue([]z0.Interface{fixture.Item{}}, WithScopes("ok:read", sc)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if _, err := NewCatalogue([]z0.Interface{fixture.Item{}}, WithScopes("settings:reveal", strings.Repeat("s", 255))); err != nil {
		t.Errorf("a good name refused: %v", err)
	}
}

// Every other cell on a set source, and a has on a plain column, is refused at save.
func TestSourcesRefuseWhatASetCannotSay(t *testing.T) {
	for name, when := range map[string]string{
		"an order on the scopes":  `{"field":"$request.scopes","gt":"a"}`,
		"in over the scopes":      `{"field":"$request.scopes","in":["items:read"]}`,
		"eq on the chain":         `{"field":"$actor.via","eq":"bot"}`,
		"has on the kind":         `{"field":"$request.kind","has":"person"}`,
		"has, a list":             `{"field":"$request.scopes","has":["items:read"]}`,
		"has, the empty constant": `{"field":"$request.scopes","has":""}`,
	} {
		d, err := ParseDocument([]byte(srcDoc(rowJSON("r", "allow", when))))
		if err == nil {
			err = d.Validate(itemCatalogue(t))
		}
		if err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
