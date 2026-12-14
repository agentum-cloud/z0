// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package apptest

import (
	"context"
	"fmt"
	"math/rand/v2"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/internal/decision"
)

// The reference below is written from the statement of the request sources alone, not from
// eval.go: a Principal gives an id, the raw kind, a chain, a scope set and a token kind, each ABSENT (nil) or known; lower turns them into
// the request fields a cell reads; a cell on an absent field is unknown; an allow row matches when every cell is true, a deny row fires
// when no cell is false; a request passes when an allow row matches and no deny row fires.

// sPrin is what a principal gives a request.
type sPrin struct {
	id          *string
	kind        string
	via, scopes *[]string
	token       *string
	anonymous   bool
	name        string
}

func sStr(s string) *string { return &s }

// sRead reads the kind: the empty kind IS unknown.
func sRead(k string) string {
	if k == "" {
		return "unknown"
	}
	return k
}

// sMem is membership: NULL for an absent set, else whether the known set (the empty one too) holds x.
func sMem(set *[]string, x string) (bool, bool) {
	if set == nil {
		return false, false
	}
	return slices.Contains(*set, x), true
}

// sCell is one cell of a row: its JSON and its value on a principal.
type sCell struct {
	col  string
	when string
	eval func(p sPrin, action string) *bool
}

func sBool(b bool) *bool { return &b }

var sKinds = []string{"person", "agent", "service", "unknown"}

func sDrawCell(rng *rand.Rand, scopes []string) sCell {
	switch rng.IntN(8) {
	case 0, 1: // kind eq / in / ne over its closed domain
		col, dom := "kind", sKinds
		return sDrawDom(rng, col, dom)
	case 2, 3:
		return sDrawDom(rng, "token", decision.TokenKinds)
	case 4:
		v := rng.IntN(2) == 0
		return sCell{"present", fmt.Sprintf(`{"field":"$actor.present","eq":%v}`, v), func(p sPrin, _ string) *bool { return sBool((p.id != nil) == v) }}
	case 5:
		v := rng.IntN(2) == 0
		return sCell{"anon", fmt.Sprintf(`{"field":"$request.anonymous","eq":%v}`, v), func(p sPrin, _ string) *bool { return sBool(p.anonymous == v) }}
	case 6:
		x := lPick(rng, scopes...)
		op := lPick(rng, "has", "lacks")
		return sCell{"scopes", fmt.Sprintf(`{"field":"$request.scopes",%q:%q}`, op, x), func(p sPrin, _ string) *bool {
			in, known := sMem(p.scopes, x)
			if !known {
				return nil
			}
			return sBool(in == (op == "has"))
		}}
	}
	x := lPick(rng, "bot", "other")
	op := lPick(rng, "has", "lacks")
	return sCell{"via", fmt.Sprintf(`{"field":"$actor.via",%q:%q}`, op, x), func(p sPrin, _ string) *bool {
		in, known := sMem(p.via, x)
		if !known {
			return nil
		}
		return sBool(in == (op == "has"))
	}}
}

// sDrawDom is an eq, in or ne cell on a closed column: eq and in are true on a member, ne is the in over the rest of the domain; a NULL field is unknown.
func sDrawDom(rng *rand.Rand, col string, dom []string) sCell {
	read := func(p sPrin) (string, bool) {
		if col == "kind" {
			return sRead(p.kind), true
		}
		if p.token == nil {
			return "", false
		}
		return *p.token, true
	}
	var members []string
	var when string
	switch op := lPick(rng, "eq", "in", "ne"); op {
	case "eq":
		x := lPick(rng, dom...)
		members, when = []string{x}, fmt.Sprintf(`{"field":"$request.%s","eq":%q}`, col, x)
	case "in":
		members = []string{dom[rng.IntN(len(dom))], dom[rng.IntN(len(dom))]}
		when = fmt.Sprintf(`{"field":"$request.%s","in":%s}`, col, jl(slices.Compact(slices.Sorted(slices.Values(members)))))
	default:
		x := lPick(rng, dom...)
		for _, d := range dom {
			if d != x {
				members = append(members, d)
			}
		}
		when = fmt.Sprintf(`{"field":"$request.%s","ne":%q}`, col, x)
	}
	return sCell{col, when, func(p sPrin, _ string) *bool {
		v, ok := read(p)
		if !ok {
			return nil
		}
		return sBool(slices.Contains(members, v))
	}}
}

type sRow struct {
	allow  bool
	marked bool // an allow row with "anonymous": true, drawn apart from the anon cell (18.49)
	cells  []sCell
}

// sPasses is the verdict of the reference: an allow row whose cells are all true, and no deny row with a cell false.
func sPasses(rows []sRow, p sPrin, action string) bool {
	allowed := false
	for _, r := range rows {
		allTrue, anyFalse := true, false
		for _, c := range r.cells {
			v := c.eval(p, action)
			allTrue = allTrue && v != nil && *v
			anyFalse = anyFalse || (v != nil && !*v)
		}
		// a visitor is admitted only by an allow row marked "anonymous": true, whatever its cells name (18.49)
		if r.allow && allTrue && (!p.anonymous || r.marked) {
			allowed = true
		}
		if !r.allow && !anyFalse {
			return false
		}
	}
	return allowed
}

func sDrawDoc(rng *rand.Rand, scopes []string) (string, []sRow) {
	var rows []sRow
	var js []string
	for i := range 1 + rng.IntN(5) {
		r := sRow{allow: rng.IntN(100) < 60}
		r.marked = r.allow && rng.IntN(2) == 0
		var when []string
		for range 1 + rng.IntN(3) {
			c := sDrawCell(rng, scopes)
			if slices.ContainsFunc(r.cells, func(o sCell) bool { return o.col == c.col }) { // a column once in a row
				continue
			}
			r.cells = append(r.cells, c)
			when = append(when, c.when)
		}
		eff := "deny"
		if r.allow {
			eff = "allow"
		}
		rows = append(rows, r)
		row := RowJSON
		if r.marked {
			row = VisitorRowJSON
		}
		js = append(js, row("r"+strconv.Itoa(i), eff, strings.Join(when, ",")))
	}
	return TableJSON("", js...), rows
}

// sPool draws the principals the HTTP verifier knows: every kind (the empty one too), a direct actor and one through an agent, every
// token kind, none claimed, one outside the domain, and scopes nil, empty and some.
func sPool(rng *rand.Rand, scopes []string, n int) []sPrinCase {
	var out []sPrinCase
	for i := range n {
		kind := lPick(rng, "person", "agent", "service", "")
		via := lPick(rng, "", "", "bot")
		tk := lPick(rng, "", "session", "access", "key", "oauth", "delegation", "bogus")
		var sc []string
		switch rng.IntN(3) {
		case 1:
			sc = []string{}
		case 2:
			sc = slices.Clone(scopes[:rng.IntN(len(scopes)+1)])
			for _, n := range []string{"items:read", "items:list"} { // a token with a name of the catalogue is checked: the get and the list need theirs
				if len(sc) > 0 && !slices.Contains(sc, n) {
					sc = append(sc, n)
				}
			}
		}
		out = append(out, sPrinCase{id: "u" + strconv.Itoa(i), kind: kind, via: via, tk: tk, scopes: sc})
	}
	return out
}

type sPrinCase struct {
	id, kind, via, tk string
	scopes            []string
}

func (c sPrinCase) principal() z0.Principal {
	p := z0.Principal{Actor: c.id, Via: c.via, Kind: z0.Kind(c.kind), Scopes: c.scopes, Audience: []string{itemAud}}
	if c.tk != "" {
		p.Claims = map[string]any{"token_kind": c.tk}
	}
	return p
}

// prin is the reference's reading of the case: the token is held, so its scopes are KNOWN (nil is the empty set), its kind is the claim when
// the claim is one of the closed domain and NULL else; the chain of a present actor is known.
func (c sPrinCase) prin() sPrin {
	p := sPrin{id: sStr(c.id), kind: c.kind, name: c.id}
	chain := []string{}
	if c.via != "" {
		chain = []string{c.via}
	}
	p.via = &chain
	sc := slices.Clone(c.scopes)
	if sc == nil {
		sc = []string{}
	}
	p.scopes = &sc
	if slices.Contains(decision.TokenKinds, c.tk) {
		p.token = sStr(c.tk)
	}
	return p
}

func (c sPrinCase) credential() decision.Credential {
	return decision.Credential{Held: true, Kind: c.tk, Scopes: c.scopes}
}

func (c sPrinCase) request(op z0.Op) z0.Request {
	return z0.Request{Resource: "item", Op: op, Actor: c.id, Via: c.via, Kind: z0.Kind(c.kind)}
}

// sNoSignIn are the principals that never reach HTTP: no actor, no token and no visitor flag, with the kind a verifier left or one it named.
var sNoSignIn = []sPrin{
	{kind: "", name: "no sign-in"},
	{kind: "service", name: "no sign-in, service"},
	{kind: "person", name: "no sign-in, person"},
}

func sosReq(p sPrin, op z0.Op) z0.Request {
	return z0.Request{Resource: "item", Op: op, Kind: z0.Kind(p.kind), Anonymous: p.anonymous}
}

func sourcesProp(t *testing.T, store string, seed uint64, trials int) {
	rng := rand.New(rand.NewPCG(seed, 11))
	pool := sPool(rng, itemCatalogue(t).ScopeNames(), 36)
	byID := map[string]sPrinCase{}
	for _, c := range pool {
		byID[c.id] = c
	}
	verify := func(ctx context.Context, tok string) (z0.Principal, error) {
		if tok == "ann" { // the one the seed reads with
			return itemVerify(ctx, tok)
		}
		c, ok := byID[tok]
		if !ok {
			return z0.Principal{}, z0.ErrInvalidToken
		}
		return c.principal(), nil
	}
	w := newWorldWith(t, verify)
	creators, bodies := RandomRecords(rng, 3)
	for i := range creators {
		creators[i] = "ann"
	}
	w.Seed(creators, bodies)
	scopes := w.Cat.ScopeNames()
	one := w.Recs[0]["id"].(string)

	anon := sPrin{kind: "", anonymous: true, name: "visitor"}
	checks, allowed, refused := 0, 0, 0
	for trial := range trials {
		doc, rows := sDrawDoc(rng, scopes)
		d := Checked(t, w.Cat, "item", doc)
		c := w.Install(doc)
		if len(HealthOf(c)) > 0 {
			t.Fatalf("trial %d: closed %v\n%s", trial, HealthOf(c), doc)
		}
		verdict := func(who string, got, want bool, via string) {
			t.Helper()
			checks++
			if want {
				allowed++
			} else {
				refused++
			}
			if got != want {
				t.Fatalf("trial %d %s: %s answered %v, the reference %v\n%s", trial, who, via, got, want, doc)
			}
		}
		for _, op := range []z0.Op{z0.OpGet, z0.OpList} {
			action := string(op)
			// over HTTP: the visitor and every pooled principal, through the compiled rule
			path := "/items?limit=200"
			if op == z0.OpGet {
				path = "/items/" + one
			}
			code, _ := w.Call("", "GET", path, "")
			verdict("visitor "+action, code == 200, sPasses(rows, anon, action), "HTTP")
			for _, pc := range pool {
				code, _ := w.Call(pc.id, "GET", path, "")
				verdict(fmt.Sprintf("%+v %s", pc, action), code == 200, sPasses(rows, pc.prin(), action), "HTTP")
				// the evaluator and the compiled decision, on the same principal
				ans, err := onTable(d).Eval(w.Cat, nil, pc.request(op), pc.credential(), nil)
				if err != nil {
					t.Fatal(err)
				}
				verdict(fmt.Sprintf("%+v %s", pc, action), ans.Allow, sPasses(rows, pc.prin(), action), "Eval")
			}
			// no sign-in at all: never over HTTP
			for _, p := range append([]sPrin{anon}, sNoSignIn...) {
				ans, err := onTable(d).Eval(w.Cat, nil, sosReq(p, op), decision.Credential{}, nil)
				if err != nil {
					t.Fatal(err)
				}
				verdict(p.name+" "+action, ans.Allow, sPasses(rows, p, action), "Eval")
				_, tr, err := onPlan(c).Decide(sosReq(p, op), decision.Credential{})
				if err != nil {
					t.Fatal(err)
				}
				verdict(p.name+" "+action, len(tr.Allow) > 0 && len(tr.Deny) == 0, sPasses(rows, p, action), "Decide")
			}
		}
	}
	t.Logf("%s seed %d: %d trials, %d checks, %d allowed, %d refused", store, seed, trials, checks, allowed, refused)
	if allowed < checks/10 || refused < checks/10 {
		t.Fatalf("the draw is too thin: %d allowed, %d refused of %d", allowed, refused, checks)
	}
}

//testhygiene:serial t.Setenv of Z0_OWNER: the environment is the process's
func TestSourcesAgreeWithTheReferencePostgreSQL(t *testing.T) {
	for _, seed := range []uint64{1, 2, 3} {
		sourcesProp(t, "postgres", seed, 40)
	}
}
