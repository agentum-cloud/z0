// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package apptest

// An INDEPENDENT reference written from the statements of the laws of the tables (admits, colHolds, colFires, h3, fires3, expand,
// cellNonempty, onlyWrites, valid), not from eval.go: the random tables are kept as values of the model and rendered to JSON only for the code
// under test. The compiled rules answer a list, a get and a patch of the stores as this reference does, and close the resources it calls invalid.

import (
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"slices"
	"strconv"
	"strings"
	"testing"
)

type lTm struct {
	me  bool
	lit any
}

type lCell struct {
	col  string
	op   string // eq in lt lte gt gte btw ne notIn incl
	t    lTm    // eq
	vs   []any  // in, ne(1), notIn, btw(2), cmp(1)
	json string
}

type lRow struct {
	allow  bool
	marked bool // an allow row with "anonymous": true, drawn apart from the anon cell (18.49)
	cells  []lCell
}

type lTable struct{ rows []lRow }

var lSrc = map[string]string{"action": "req", "kind": "req", "anon": "req", "actor": "req", "writers": "req",
	"status": "own", "amount": "own", "flag": "own", "owner": "own", "by": "own"}

var lField = map[string]string{"status": "status", "amount": "amount", "flag": "flag", "owner": "owner", "by": "created_by"}

// the running catalogue's closed domains (cat.dom); actions are concrete: "read" is not an action of a request
var lActs = []any{"create", "delete", "get", "list", "patch", "restore", "submit", "update"}

type lReq struct {
	action, kind, actor string
	anon                bool
	ids, writers        []string
}

func lNorm(x any) any {
	if n, ok := x.(json.Number); ok {
		i, _ := strconv.Atoi(n.String())
		return i
	}
	if f, ok := x.(float64); ok {
		return int(f)
	}
	return x
}

func lEq(a, b any) bool { return fmt.Sprint(lNorm(a)) == fmt.Sprint(lNorm(b)) }

// h3: nil = unknown
func lH3(me *string, c lCell, x any) *bool {
	b := func(v bool) *bool { return &v }
	switch c.op {
	case "eq":
		var v any
		if c.t.me {
			if me == nil {
				return nil
			}
			v = *me
		} else {
			v = c.t.lit
		}
		if x == nil {
			return nil
		}
		return b(lEq(x, v))
	case "in", "ne", "notIn": // a comparison with NULL is unknown; ne and not_in are the plain negation, no complement over a domain
		if x == nil {
			return nil
		}
		return b(slices.ContainsFunc(c.vs, func(v any) bool { return lEq(x, v) }) == (c.op == "in"))
	}
	if x == nil {
		return nil
	}
	xi := lNorm(x).(int)
	v0 := lNorm(c.vs[0]).(int)
	switch c.op {
	case "lt":
		return b(xi < v0)
	case "lte":
		return b(xi <= v0)
	case "gt":
		return b(xi > v0)
	case "gte":
		return b(xi >= v0)
	case "btw":
		return b(xi >= v0 && xi <= lNorm(c.vs[1]).(int))
	}
	panic(c.op)
}

func lHolds(me *string, c lCell, x any) bool  { h := lH3(me, c, x); return h != nil && *h }
func lFires3(me *string, c lCell, x any) bool { h := lH3(me, c, x); return h == nil || *h }

func lMeets(a, b []string) bool {
	return slices.ContainsFunc(a, func(x string) bool { return slices.Contains(b, x) })
}

func (q lReq) me() *string {
	if q.actor == "" {
		return nil
	}
	s := q.actor
	return &s
}

func (q lReq) field(col string) any {
	switch col {
	case "action":
		return q.action
	case "kind": // the kind is never NULL, "" is unknown
		if q.kind == "" {
			return "unknown"
		}
		return q.kind
	case "anon":
		return q.anon
	case "actor":
		if q.actor == "" {
			return nil
		}
		return q.actor
	}
	panic(col)
}

func lColHolds(q lReq, rec map[string]any, c lCell) bool {
	if c.op == "incl" {
		return lMeets(q.ids, q.writers)
	}
	if lSrc[c.col] == "req" {
		return lHolds(q.me(), c, q.field(c.col))
	}
	return lHolds(q.me(), c, rec[lField[c.col]])
}

func lColFires(q lReq, rec map[string]any, c lCell) bool {
	if c.op == "incl" {
		return len(q.ids) == 0 || len(q.writers) == 0 || lMeets(q.ids, q.writers)
	}
	if lSrc[c.col] == "req" {
		return lFires3(q.me(), c, q.field(c.col))
	}
	return lFires3(q.me(), c, rec[lField[c.col]])
}

// a literal of the action cell that is no action of the running catalogue closes the resource (the closed domain of the save check)
func lRowOK(r lRow) bool {
	for _, c := range r.cells {
		if c.col != "action" {
			continue
		}
		vs := c.vs
		if c.op == "eq" {
			vs = []any{c.t.lit}
		}
		if slices.ContainsFunc(vs, func(v any) bool { return !slices.Contains(lActs, v) }) {
			return false
		}
	}
	return true
}

func lValid(ts []lTable) bool {
	for _, t := range ts {
		for _, r := range t.rows {
			if !lRowOK(r) {
				return false
			}
		}
	}
	return true
}

// admits, the meaning on sets (closed when not valid)
func lAdmits(ts []lTable, q lReq, chg []string, rec map[string]any) bool {
	if !lValid(ts) {
		return false
	}
	allow := false
	for _, t := range ts {
		for _, r := range t.rows {
			if r.allow {
				all := true
				for _, c := range r.cells {
					all = all && lColHolds(q, rec, c)
				}
				// a visitor is admitted only by an allow row marked "anonymous": true, whatever its cells name (18.49)
				allow = allow || all && (!q.anon || r.marked)
				continue
			}
			all := true
			for _, c := range r.cells {
				all = all && lColFires(q, rec, c)
			}
			if all {
				return false
			}
		}
	}
	return allow
}

// --- the random draw ---

func jl(v any) string { b, _ := json.Marshal(v); return string(b) }

func lPick[T any](rng *rand.Rand, xs ...T) T { return xs[rng.IntN(len(xs))] }

func lSub(rng *rand.Rand, xs []any, most int) []any {
	var out []any
	for _, i := range rng.Perm(len(xs))[:1+rng.IntN(min(most, len(xs)))] {
		out = append(out, xs[i])
	}
	return out
}

// lAtomField is the field of a condition atom that the column of the oracle reads.
func lAtomField(col string) string {
	if f, ok := map[string]string{"action": "$request.action", "kind": "$request.kind", "anon": "$request.anonymous", "actor": "$actor.id", "by": "created_by"}[col]; ok {
		return f
	}
	return col
}

func lDraw(rng *rand.Rand, col string) lCell {
	c := lCell{col: col}
	set := func(op string, vs []any) {
		c.op, c.vs = op, vs
		jop := map[string]string{"in": "in", "notIn": "not_in", "btw": "between"}[op]
		if jop == "" {
			jop = op
		}
		var arg any = vs
		if op == "ne" || op == "lt" || op == "lte" || op == "gt" || op == "gte" {
			arg = vs[0]
		}
		if op == "btw" {
			c.json = fmt.Sprintf(`{"field":%q,"gte":%s},{"field":%q,"lte":%s}`, lAtomField(col), jl(vs[0]), lAtomField(col), jl(vs[1]))
			return
		}
		c.json = fmt.Sprintf(`{"field":%q,%q:%s}`, lAtomField(col), jop, jl(arg))
	}
	eq := func(v any) {
		c.op, c.t = "eq", lTm{lit: v}
		c.json = fmt.Sprintf(`{"field":%q,"eq":%s}`, lAtomField(col), jl(v))
	}
	me := func() {
		c.op, c.t = "eq", lTm{me: true}
		c.json = fmt.Sprintf(`{"field":%q,"eq":{"ref":"$actor.id"}}`, lAtomField(col))
	}
	switch col {
	case "writers":
		c.op, c.json = "incl", `{"field":"$request.writers","intersects":{"set":[{"ref":"$actor.id"},{"ref":"$actor.via"}]}}`
	case "action":
		acts := slices.Clone(lActs)
		switch rng.IntN(5) {
		case 0:
			eq(lPick(rng, acts...))
		case 1:
			set("in", lSub(rng, acts, 3))
		case 2:
			set("ne", []any{lPick(rng, acts...)})
		case 3:
			set("notIn", lSub(rng, acts, 7))
		default:
			set("in", lSub(rng, []any{"list", "get", "read", "patch"}, 3))
		}
	case "kind":
		ks := []any{"person", "agent", "service", "unknown"}
		switch rng.IntN(4) {
		case 0:
			eq(lPick(rng, ks...))
		case 1:
			set("ne", []any{lPick(rng, ks...)})
		case 2:
			set("notIn", lSub(rng, ks, 2))
		default:
			set("in", lSub(rng, ks, 3))
		}
	case "anon", "flag":
		if rng.IntN(2) == 0 {
			eq(rng.IntN(2) == 0)
		} else {
			set("ne", []any{rng.IntN(2) == 0})
		}
	case "actor":
		ps := []any{"ann", "bob", "cat", "bot", "svc"}
		eq(lPick(rng, ps...))
	case "status":
		vs := []any{"new", "open", "closed"}
		switch rng.IntN(4) {
		case 0:
			eq(lPick(rng, vs...))
		case 1:
			set("ne", []any{lPick(rng, vs...)})
		case 2:
			set("in", lSub(rng, vs, 3))
		default:
			set("notIn", lSub(rng, vs, 3))
		}
	case "amount":
		n := rng.IntN(11)
		switch rng.IntN(6) {
		case 0:
			eq(n)
		case 1:
			set("lt", []any{n})
		case 2:
			set("lte", []any{n})
		case 3:
			set("gt", []any{n})
		case 4:
			set("gte", []any{n})
		default:
			set("btw", []any{n, n + rng.IntN(5)})
		}
	case "owner", "by":
		ps := []any{"ann", "bob", "cat", "bot"}
		switch rng.IntN(3) {
		case 0:
			me()
		case 1:
			eq(lPick(rng, ps...))
		default:
			if col == "by" {
				set("in", lSub(rng, ps, 3))
			} else {
				eq(lPick(rng, ps...))
			}
		}
	}
	return c
}

func lDrawTables(rng *rand.Rand) []lTable {
	cols := []string{"action", "action", "kind", "anon", "actor", "status", "amount", "flag", "owner", "by", "by", "owner", "writers"}
	var ts []lTable
	for range 1 + rng.IntN(2) { // at most 6 rows: more compile past the 64 conditions of a scope (a bound of the code, not a law)
		t := lTable{}
		for range 1 + rng.IntN(3) {
			r := lRow{allow: rng.IntN(100) < 55}
			r.marked = r.allow && rng.IntN(2) == 0
			seen := map[string]bool{}
			want := rng.IntN(4)
			for _, i := range rng.Perm(len(cols)) {
				if len(r.cells) == want {
					break
				}
				c := cols[i]
				if seen[c] {
					continue
				}
				seen[c] = true
				if c == "writers" {
					if seen["action"] { // an action cell already drawn: keep it, a writers cell may sit on a read as well
						r.cells = append(r.cells, lDraw(rng, "writers"))
						continue
					}
					seen["action"] = true
					a := lCell{col: "action"}
					vs := lSub(rng, []any{"patch", "delete", "update"}, 2)
					if rng.IntN(6) == 0 {
						vs = append(vs, "get")
					}
					a.op, a.vs, a.json = "in", vs, fmt.Sprintf(`{"field":"$request.action","in":%s}`, jl(vs))
					r.cells = append(r.cells, a, lDraw(rng, "writers"))
					continue
				}
				r.cells = append(r.cells, lDraw(rng, c))
			}
			t.rows = append(t.rows, r)
		}
		ts = append(ts, t)
	}
	return ts
}

// lRender writes the rows of the drawn tables as the one table of the resource: the tables of the model are a union of their rows.
func lRender(ts []lTable, rowOrder func(n int) []int) string {
	var rows []string
	for i, t := range ts {
		for _, j := range rowOrder(len(t.rows)) {
			r := t.rows[j]
			var when []string
			for _, c := range r.cells {
				when = append(when, c.json)
			}
			eff := "deny"
			if r.allow {
				eff = "allow"
			}
			row := RowJSON
			if r.marked {
				row = VisitorRowJSON
			}
			rows = append(rows, row(fmt.Sprintf("r%d_%d", i, j), eff, strings.Join(when, ",")))
		}
	}
	return TableJSON("", rows...)
}

func identity(n int) []int {
	out := make([]int, n)
	for i := range out {
		out[i] = i
	}
	return out
}

var lToks = []string{"ann", "bob", "cat", "bot", "svc", ""}

var lKind = map[string]string{"ann": "person", "bob": "person", "cat": "person", "bot": "agent", "svc": "service", "": ""}

func leanProp(t *testing.T, store string, seed uint64, trials int) {
	w := NewPooledWorld(t)
	rng := rand.New(rand.NewPCG(seed, 7))
	creators, bodies := RandomRecords(rng, 24)
	w.Seed(creators, bodies)
	writers := map[string][]string{}
	for i, rec := range w.Recs {
		_ = i
		writers[rec["id"].(string)] = []string{rec["created_by"].(string)}
	}
	vers := map[string]int{}
	for _, rec := range w.Recs {
		n, _ := strconv.Atoi(rec["version"].(json.Number).String())
		vers[rec["id"].(string)] = n
	}
	checks, closed, allowSeen, denySeen, wchecks := 0, 0, 0, 0, 0
	for trial := range trials {
		ts := lDrawTables(rng)
		valid := lValid(ts)
		for order := range 2 {
			ro := identity
			if order == 1 {
				ro = func(n int) []int { return rng.Perm(n) }
				rng.Shuffle(len(ts), func(a, b int) { ts[a], ts[b] = ts[b], ts[a] })
			}
			doc := lRender(ts, ro)
			c := w.Install(doc)
			goClosed := len(HealthOf(c)) > 0
			if goClosed != !valid {
				t.Errorf("trial %d: Go closed=%v (%v), Lean valid=%v\n%s", trial, goClosed, HealthOf(c), valid, doc)
			}
			if !valid {
				closed++
			}
			for _, tok := range lToks {
				q := lReq{action: "list", kind: lKind[tok], actor: tok, anon: tok == ""}
				if tok != "" {
					q.ids = []string{tok}
				}
				var want []string
				for _, rec := range w.Recs {
					if lAdmits(ts, q, nil, rec) {
						want = append(want, rec["id"].(string))
					}
					checks++
				}
				slices.Sort(want)
				got := w.ListIDs(tok)
				if !slices.Equal(got, want) {
					t.Fatalf("trial %d order %d: list as %q: got %d want %d\n got %v\nwant %v\n%s", trial, order, tok, len(got), len(want), got, want, doc)
				}
				// get, and a no-op patch, on a sample
				for k, rec := range w.Recs {
					if (k+trial)%4 != 0 {
						continue
					}
					id := rec["id"].(string)
					q.action = "get"
					want := lAdmits(ts, q, nil, rec)
					code, _ := w.Call(tok, "GET", "/items/"+id, "")
					if (code == 200) != want {
						t.Fatalf("trial %d order %d: get %v as %q: %d, Lean %v\n%s", trial, order, rec["label"], tok, code, want, doc)
					}
					checks++
					if tok == "" || order == 1 {
						continue
					}
					q.action = "patch"
					q.writers = writers[id]
					want = lAdmits(ts, q, nil, rec)
					code, out := w.Call(tok, "PATCH", "/items/"+id, fmt.Sprintf(`{"label":%q}`, rec["label"]), "If-Match", fmt.Sprintf(`"%d"`, vers[id]), "Content-Type", "application/merge-patch+json")
					for try := 0; code == 409 && strings.Contains(string(out), `"contention"`) && try < 5; try++ { // a transient answer under load: a client tries again
						code, out = w.Call(tok, "PATCH", "/items/"+id, fmt.Sprintf(`{"label":%q}`, rec["label"]), "If-Match", fmt.Sprintf(`"%d"`, vers[id]), "Content-Type", "application/merge-patch+json")
					}
					if code == 200 {
						vers[id]++
					}
					if (code == 200) != want {
						t.Fatalf("trial %d: patch %v as %q (writers %v): %d %s, Lean %v\n%s", trial, rec["label"], tok, q.writers, code, out, want, doc)
					}
					if want {
						allowSeen++
						if !slices.Contains(writers[id], tok) {
							writers[id] = append(writers[id], tok)
						}
					} else {
						denySeen++
					}
					if strings.Contains(doc, `"$request.writers"`) {
						wchecks++
					}
					checks++
					q.writers = nil
				}
			}
		}
	}
	t.Logf("%s seed %d: %d trials, %d checks, %d closed docs, patches allowed %d denied %d, %d with a writers cell, 0 skipped", store, seed, trials, checks, closed, allowSeen, denySeen, wchecks)
	if allowSeen == 0 || denySeen == 0 || wchecks == 0 || closed == 0 {
		t.Fatalf("the draw is too thin: %d patches allowed, %d denied, %d with a writers cell, %d closed documents", allowSeen, denySeen, wchecks, closed)
	}
}

// leanSeeds runs the property on each seed in parallel: a seed has its app, its pool and its database (NewPooledWorld).
func leanSeeds(t *testing.T, store string) {
	for _, seed := range []uint64{1, 2, 3} {
		t.Run(fmt.Sprintf("seed_%d", seed), func(t *testing.T) {
			t.Parallel()
			leanProp(t, store, seed, 100)
		})
	}
}

func TestCompileAgreesWithTheLawsReferencePostgreSQL(t *testing.T) {
	t.Parallel()
	leanSeeds(t, "postgres")
}
