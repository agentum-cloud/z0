// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package policy

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"maps"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/lifecycle"
)

// Hash is the digest of the catalogue: the version of a check keeps it, and a version checked against another one still compiles (a ne is
// expanded over the running domain) with the health line [StaleCatalogue].
func (c Catalogue) Hash() string {
	b, _ := json.Marshal(c) // maps are written in key order: the same catalogue, the same bytes
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// StaleCatalogue is the health line of a version whose stored catalogue hash is not the running one.
const StaleCatalogue = "catalogue changed since check"

// A Trace says which rows an answer rests on: the allow rows whose request cells hold, the deny rows that fire, and the audit rows that
// would have denied (they decided nothing). A record cell is judged by the store, so a row named here may still leave a record out.
type Trace struct{ Allow, Deny, Audit []string }

// Compiled is a version of the policy turned into one [z0.Rule] per resource it names. It is a value of the version: the version is
// immutable, so is this, and it is kept by the id of the version ([Cache]).
type Compiled struct {
	Rules         map[string]z0.Rule
	Health        []string // a line for each closed resource, and [StaleCatalogue]
	CatalogueHash string   // of the catalogue it was built against
	HighImpact    []string // the keys of the settings a person must confirm, of the document
	plans         map[string]*plan
}

type plan struct {
	res    Resource
	cat    Catalogue
	tables []Table
	cols   []map[string]col
	closed string // why the resource answers Deny to every request
}

// Compile turns the tables of doc into the Rule of each resource they name. A resource a row of which names what the running catalogue
// lacks (a resource, an action, a field removed or retyped), or that compiles past the bounds of a scope, is CLOSED: its Rule denies, and the
// Health says why. checked is the catalogue hash the version stored at its check ("" when none): another one adds [StaleCatalogue].
// It reads no head and no store; Compile of the same document and catalogue is the same Rules.
func Compile(doc Document, cat Catalogue, checked string) *Compiled {
	c := &Compiled{Rules: map[string]z0.Rule{}, CatalogueHash: cat.Hash(), plans: map[string]*plan{}}
	names := map[string][]Table{}
	for _, t := range doc.Tables {
		names[t.Resource] = append(names[t.Resource], t)
	}
	for _, name := range slices.Sorted(maps.Keys(names)) {
		p := &plan{res: cat[name], cat: cat, tables: names[name]}
		for _, t := range p.tables {
			p.cols = append(p.cols, columns(p.res, t))
		}
		if err := (Document{Schema: 1, Tables: p.tables}).Validate(cat); err != nil || p.res.Name == "" { // the bounds of a scope are in it
			p.closed = closedReason(err, name)
		}
		if p.closed != "" {
			c.Health = append(c.Health, "closed: "+p.closed)
		}
		c.plans[name] = p
		c.Rules[name] = c.rule(name)
	}
	c.HighImpact = doc.HighImpact
	if p := c.plans["setting"]; p != nil && p.closed == "" && holds(cat, "setting") && !testAllowFirstParty["setting"] && !hasReveal(p.tables) {
		p.closed = "no deny row hides a redacted setting from a token without settings:reveal (a row of redacted eq true and scopes lacks settings:reveal)"
		c.Health = append(c.Health, "closed: "+p.closed)
	}
	if checked != "" && checked != c.CatalogueHash {
		c.Health = append(c.Health, StaleCatalogue)
	}
	return c
}

// Decide answers one request: Deny for a closed resource, else the scope the request leaves open. Request cells ($request, $actor, the
// writers) are judged here, once; the record cells are the filters of the scope, joined by z0.Unless so that a NULL on a deny cell denies.
func (c *Compiled) Decide(req z0.Request) (z0.Decision, Trace, error) {
	return c.DecideWith(req, Credential{})
}

// DecideWith is [Compiled.Decide] for a request whose token is cr (Decide is the request with no token). The sources of the token and the
// chain are judged here, once, and never reach the store.
func (c *Compiled) DecideWith(req z0.Request, cr Credential) (z0.Decision, Trace, error) {
	p := c.plans[req.Resource]
	if p == nil || p.closed != "" {
		return z0.Deny(), Trace{}, nil
	}
	return p.decide(req, cr)
}

// Governs says whether the version has a table for the resource: a resource it names is ruled by it, one it does not is not.
func (c *Compiled) Governs(resource string) bool { return c.plans[resource] != nil }

func (c *Compiled) rule(name string) z0.Rule {
	return func(ctx context.Context, _ z0.Reader, req z0.Request) (z0.Decision, error) {
		req.Resource = name
		d, tr, err := c.DecideWith(req, CredentialFrom(ctx))
		if len(tr.Audit) > 0 {
			slog.InfoContext(ctx, "policy: audit rows would deny", "resource", name, "op", req.Op, "move", req.Move, "rows", tr.Audit)
		}
		return d, err
	}
}

func (p *plan) decide(req z0.Request, cr Credential) (z0.Decision, Trace, error) {
	f, all, ok, tr, err := p.scope(req, cr)
	switch {
	case err != nil || !ok:
		return z0.Deny(), tr, err
	case all:
		return z0.Allow(), tr, nil
	}
	return z0.Allow(f), tr, nil
}

// scope is what decide allows, as a filter: ok is false for a refusal (no row allows, or a deny row fires on the request alone), all for
// every record, else f is what a record must satisfy.
func (p *plan) scope(req z0.Request, cr Credential) (f z0.Filter, all, ok bool, tr Trace, err error) {
	as, ds, tr, err := p.gather(req, cr)
	if err != nil {
		return z0.Filter{}, false, false, tr, err
	}
	if len(as) == 0 || slices.ContainsFunc(ds, func(a []z0.Filter) bool { return len(a) == 0 }) {
		return z0.Filter{}, false, false, tr, nil // no row allows; or a deny row fires on the request alone
	}
	allowed, always := union(as)
	if len(ds) == 0 {
		return allowed, always, true, tr, nil
	}
	if always {
		allowed = z0.All()
	}
	denied, _ := union(ds)
	return z0.Unless(allowed, denied), false, true, tr, nil
}

// denial is what the enforced deny rows of the resource take from the request: fires is false when none holds, always when one holds for every
// record, else f is what a record must satisfy to be taken away (z0.Unless(z0.All(), f) is what stays). A deny row only narrows: this never
// says an allow. A resource that is closed refuses everything. The trace carries the audit rows that would deny too: they never refuse, and
// the caller says so in the log as the ordinary path does.
func (c *Compiled) denial(req z0.Request, cr Credential) (f z0.Filter, fires, always bool, tr Trace, err error) {
	p := c.plans[req.Resource]
	if p == nil || p.closed != "" {
		return z0.Filter{}, true, true, Trace{}, nil
	}
	_, ds, tr, err := p.gather(req, cr)
	if err != nil || len(ds) == 0 {
		return z0.Filter{}, false, false, tr, err
	}
	f, always = union(ds)
	return f, true, always, tr, nil
}

// refusesPrincipal is whether an enforced deny row of the resource fires on every request of move by p, judged by what the request says of p
// alone (the action, the kind, the actor and its chain) and of its token when that is decided without guessing: the kind of a token has a
// finite domain (TokenKinds, and NULL for a request with no token or a kind of no list), so a deny row on it that fires for each value counts,
// and the rows together must cover every value. A row with a cell on the scopes, the instant or a record is not counted (a population has no
// token to read and no record: the move is judged with them when it is made). A resource that is closed is a health line, not a deny row: it
// is not counted either.
func (c *Compiled) refusesPrincipal(resource, move string, p lifecycle.Principal) bool {
	return c.refuses(resource, z0.Request{Move: move, Actor: p.Actor, Via: p.Via, Kind: p.Kind})
}

// hidesFrom is whether the table shows p no record, the other question a confirm asks (the engine's sees): for every value of the token, an
// enforced deny row on read fires, or every allow row of an enabled table has a cell the request alone makes false (so none can match). A row
// that needs a record, the scopes or the instant is assumed possible, so a table that allows read to someone only through them hides nothing.
func (c *Compiled) hidesFrom(resource string, p lifecycle.Principal) bool {
	return c.everyToken(resource, z0.Request{Op: z0.OpGet, Actor: p.Actor, Via: p.Via, Kind: p.Kind}, func(pl *plan, f facts) bool {
		return pl.denyFires(f) || !pl.allowMayMatch(f)
	})
}

// requestFacts are the facts of the request once for each value its token may have: none (NULL), and each kind of TokenKinds.
func requestFacts(req z0.Request, res Resource) []facts {
	out := make([]facts, 0, 1+len(TokenKinds))
	for _, tok := range slices.Concat([]string{""}, TokenKinds) {
		out = append(out, factsOf(req, res, Credential{Held: tok != "", Kind: tok}))
	}
	return out
}

// knownCell is a column the request alone decides: the actor and its chain, the action, the kind, the token's kind, anonymous.
func knownCell(cc col) bool {
	return cc.kind != "writers" && (cc.Source == srcActor || cc.Source == srcRequest && slices.Contains([]string{"action", "kind", "anonymous", "internal", "handler", "token"}, cc.Field))
}

// refuses is whether an enforced deny row fires on req whatever its token is.
func (c *Compiled) refuses(resource string, req z0.Request) bool {
	return c.everyToken(resource, req, (*plan).denyFires)
}

// everyToken is whether ok holds of the facts of req for each value its token may have; false for a resource that is closed or not governed.
func (c *Compiled) everyToken(resource string, req z0.Request, ok func(*plan, facts) bool) bool {
	pl := c.plans[resource]
	if pl == nil || pl.closed != "" {
		return false
	}
	req.Resource = resource
	for _, f := range requestFacts(req, pl.res) {
		if !ok(pl, f) {
			return false
		}
	}
	return true
}

// denyFires is whether an enforced deny row holds for f: none of its cells is unknown-sourced, unresolved or false.
func (p *plan) denyFires(f facts) bool {
	for i, t := range p.tables {
		if t.Disabled || t.Mode == audit {
			continue
		}
		for _, r := range t.Rows {
			if !r.Disabled && r.Effect == deny && r.Mode != audit && !slices.ContainsFunc(r.When, func(cell Cell) bool {
				cc := p.cols[i][cell.Column]
				return !knownCell(cc) || f.resolve(cc, cell).unknown || f.requestTri(cc, cell) == triFalse
			}) {
				return true
			}
		}
	}
	return false
}

// allowMayMatch is whether an allow row of an enabled table may match f: none of its cells is one the request alone makes false.
func (p *plan) allowMayMatch(f facts) bool {
	for i, t := range p.tables {
		if t.Disabled {
			continue
		}
		for _, r := range t.Rows {
			if !r.Disabled && r.Effect != deny && !slices.ContainsFunc(r.When, func(cell Cell) bool {
				cc := p.cols[i][cell.Column]
				return knownCell(cc) && !f.resolve(cc, cell).unknown && f.requestTri(cc, cell) == triFalse
			}) {
				return true
			}
		}
	}
	return false
}

// gather is the allow rows and the enforced deny rows that hold for the request, each as the filters of its record cells, and the trace.
func (p *plan) gather(req z0.Request, cr Credential) (as, ds [][]z0.Filter, tr Trace, err error) {
	if req.At.IsZero() { // the handler sets it on every request; the binder needs an instant of its own
		req.At = time.Now()
	}
	fa := factsOf(req, p.res, cr)
	env := p.env(fa)
	for i, t := range p.tables {
		if t.Disabled {
			continue
		}
		for _, r := range t.Rows {
			if r.Disabled {
				continue
			}
			isDeny := r.Effect == deny
			if !isDeny && !fa.fieldsOK(r) {
				continue
			}
			atoms, held, err := p.row(env, fa, p.cols[i], r, isDeny)
			if err != nil {
				return nil, nil, tr, err
			}
			switch {
			case !held:
			case !isDeny:
				tr.Allow = append(tr.Allow, r.Key)
				as = append(as, atoms)
			case t.Mode == audit || r.Mode == audit:
				tr.Audit = append(tr.Audit, r.Key)
			default:
				tr.Deny = append(tr.Deny, r.Key)
				ds = append(ds, atoms)
			}
		}
	}
	sort.Strings(tr.Allow)
	sort.Strings(tr.Deny)
	sort.Strings(tr.Audit)
	return as, ds, tr, nil
}

// visible is the filter of the records the table of the resource lets the request's principal read (the request is asked as a get): ok is
// false when the resource is closed or the principal reads none; all when every record.
func (c *Compiled) visible(req z0.Request, cr Credential) (f z0.Filter, all, ok bool, err error) {
	p := c.plans[req.Resource]
	if p == nil || p.closed != "" {
		return z0.Filter{}, false, false, nil
	}
	req.Op, req.Move, req.Old, req.New = z0.OpGet, "", nil, nil
	f, all, ok, _, err = p.scope(req, cr)
	return f, all, ok, err
}

// union is the OR of the rows' atoms (each row the AND of its own); always is true when a row has none: it holds for every record.
func union(rows [][]z0.Filter) (z0.Filter, bool) {
	var fs []z0.Filter
	for _, atoms := range rows {
		switch len(atoms) {
		case 0:
			return z0.Filter{}, true
		case 1:
			fs = append(fs, atoms[0])
		default:
			fs = append(fs, z0.All(atoms...))
		}
	}
	if len(fs) == 1 {
		return fs[0], false
	}
	return z0.Any(fs...), false
}

// row judges the request cells of a row and gives the filters of its record cells. For an allow row ok means every request cell holds and
// every cell can be judged; for a deny row, that no cell is false: a record cell that cannot be judged (a reference with no actor) is
// UNKNOWN, FOLDED here: an allow row with it is dropped, a deny row fires on it, and it is never bound to an empty In.
func (p *plan) row(env z0.Env, f facts, cols map[string]col, r Row, isDeny bool) (atoms []z0.Filter, ok bool, err error) {
	for _, c := range r.When {
		cc := cols[c.Column]
		switch cc.Source {
		case srcRequest, srcActor:
			if v := f.requestTri(cc, c); v == triFalse || v == triUnknown && !isDeny {
				return nil, false, nil
			}
		case srcExists:
			fl, err := p.existsFilter(env, c, cc)
			if err != nil {
				return nil, false, err
			}
			atoms = append(atoms, fl)
		default:
			rc := f.resolve(cc, c)
			if rc.unknown { // folded
				if !isDeny {
					return nil, false, nil
				}
				continue
			}
			if rc.op == OpIn && len(rc.vals) == 0 { // an in of no value holds for no record, even a NULL one
				return nil, false, nil
			}
			fs, err := p.recordFilters(env, cc, c, rc)
			if err != nil {
				return nil, false, err
			}
			atoms = append(atoms, fs...)
		}
	}
	return atoms, true, nil
}

// recordFilters is a record cell as the conditions of the shared binder: ne and not_in as the in of the expansion, between as a gte and a lte.
func (p *plan) recordFilters(env z0.Env, cc col, c Cell, rc rcell) ([]z0.Filter, error) {
	cells := []Cell{c}
	switch c.Op {
	case OpNe, OpNotIn:
		vals := make([]Value, len(rc.vals))
		for i, x := range rc.vals {
			vals[i] = Value{Lit: x}
		}
		cells = []Cell{{Column: c.Column, Op: OpIn, Vals: vals}}
		if len(vals) == 1 { // a boolean's complement is one value, and a bool takes no in
			cells[0].Op = OpEq
		}
	case OpBetween:
		cells = []Cell{{Column: c.Column, Op: OpGte, Vals: c.Vals[:1]}, {Column: c.Column, Op: OpLte, Vals: c.Vals[1:]}}
	}
	var out []z0.Filter
	for _, x := range cells {
		node, err := condition(x, cc.Field)
		if err != nil {
			return nil, err
		}
		cond, err := z0.ParseCondition(node)
		if err != nil {
			return nil, err
		}
		fl, err := cond.Bind(env)
		if err != nil {
			return nil, err
		}
		out = append(out, fl)
	}
	return out, nil
}

func (p *plan) existsFilter(env z0.Env, c Cell, cc col) (z0.Filter, error) {
	rel, ref, _ := strings.Cut(cc.Field, ".")
	node, _ := json.Marshal(existsNode(rel, ref, c.Where))
	cond, err := z0.ParseCondition(node)
	if err != nil {
		return z0.Filter{}, err
	}
	slots := maps.Clone(env.Slots)
	slots[z0.ExistsSlot(rel)] = z0.Slot{Fields: fieldInfos(p.cat[rel])}
	return cond.Bind(z0.Env{At: env.At, Mode: env.Mode, Slots: slots})
}

// env is what the binder reads of the request: $actor.id, $request.* and the fields of the record and of the resources an exists asks.
func (p *plan) env(f facts) z0.Env {
	rec := map[string]any{"action": f.action, "anonymous": f.anonymous, "internal": f.internal, "handler": f.handler}
	if f.kind != "" {
		rec["kind"] = f.kind
	}
	if !f.at.IsZero() {
		rec["at"] = f.at.UTC().Format(time.RFC3339Nano)
	}
	slots := map[string]z0.Slot{
		z0.SubjectSlot: {Fields: fieldInfos(p.res)},
		"actor":        {Fields: []z0.FieldInfo{{Name: "id", Kind: "string"}}, Rec: map[string]any{"id": nilIfEmpty(f.actor)}},
		"request": {Fields: []z0.FieldInfo{{Name: "action", Kind: "string"}, {Name: "kind", Kind: "string"}, {Name: "anonymous", Kind: "bool"},
			{Name: "internal", Kind: "bool"}, {Name: "handler", Kind: "string"}, {Name: "at", Kind: "time"}}, Rec: rec},
	}
	return z0.Env{At: f.at, Mode: z0.ModeScope, Slots: slots}
}

// Cache keeps the Compiled of each version by its id: a version is immutable, so a hit is always right, and a retry of a transaction that
// re-reads the head finds the version it names already compiled.
type Cache struct {
	mu sync.Mutex
	m  map[string]*Compiled
}

// maxCached bounds the cache; the head moves rarely, so a handful of versions is the working set.
const maxCached = 16

// Get returns the Compiled of the version, building it with build on a miss.
func (k *Cache) Get(version string, build func() (*Compiled, error)) (*Compiled, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if c, ok := k.m[version]; ok {
		return c, nil
	}
	c, err := build()
	if err != nil {
		return nil, err
	}
	if k.m == nil || len(k.m) >= maxCached {
		k.m = map[string]*Compiled{} // ponytail: a full cache is emptied; an LRU if versions turn over fast
	}
	k.m[version] = c
	return c, nil
}

// hasReveal is whether the tables of the setting resource hide a redacted setting from a token without the reveal scope: an enforced deny row
// of exactly the two cells `redacted eq true` and `scopes lacks settings:reveal`. The Go rule of the module did this by a filter; under the
// engine it is this row or nothing, so a version without it keeps the resource closed.
func hasReveal(tables []Table) bool {
	for _, t := range tables {
		if t.Resource != "setting" || t.Disabled || t.Mode == audit {
			continue
		}
		cols := map[string]Column{}
		for _, c := range t.Columns {
			cols[c.Key] = c
		}
		for _, r := range t.Rows {
			if r.Effect != deny || r.Disabled || r.Mode == audit || len(r.When) != 2 {
				continue
			}
			var red, scp bool
			for _, c := range r.When {
				col := cols[c.Column]
				one := len(c.Vals) == 1
				red = red || col.Source == srcRecord && col.Field == "redacted" && c.Op == OpEq && one && c.Vals[0].Lit == true
				scp = scp || col.Source == srcRequest && col.Field == "scopes" && c.Op == OpLacks && one && c.Vals[0].Lit == "settings:reveal"
			}
			if red && scp {
				return true
			}
		}
	}
	return false
}
