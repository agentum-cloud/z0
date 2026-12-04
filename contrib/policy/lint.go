// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package policy

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/agentum-cloud/z0"
)

// A crow is a row of an enabled table as the check reads it: its cells with the column each reads and the set each takes.
type crow struct {
	t       Table
	r       Row
	ptr     string
	cells   []ccell
	enforce bool // a deny row of an enforced table and row: the only deny rows that decide
}

type ccell struct {
	cc    col
	c     Cell
	id    string // the column, as the source and the field: the same column in two tables is one
	set   vset
	plain bool
}

func (x *crow) key() string  { return x.t.Key + "/" + x.r.Key }
func (x *crow) isDeny() bool { return x.r.Effect == deny }

// A ruleSet is the rows of one resource in one version: what the Rule compiled from them decides, judged here on a witness by the same
// three-valued reading as [Document.Eval] (the compile is proved against it), without the validation of every call.
type ruleSet struct {
	res           Resource
	allow, denies []*crow
	all           []*crow
}

func newRuleSet(cat Catalogue, d Document, resource string) *ruleSet {
	s := &ruleSet{res: cat[resource]}
	for ti, t := range d.Tables {
		if t.Resource != resource || t.Disabled {
			continue
		}
		cols := columns(s.res, t)
		for ri, r := range t.Rows {
			if r.Disabled {
				continue
			}
			x := &crow{t: t, r: r, ptr: fmt.Sprintf("/tables/%d/rows/%d", ti, ri)}
			for _, c := range r.When {
				cc := cols[c.Column]
				set, ok := setOf(cc, c)
				x.cells = append(x.cells, ccell{cc: cc, c: c, id: cc.Source + "|" + cc.Field, set: set, plain: ok})
			}
			switch {
			case r.Effect != deny:
				s.allow = append(s.allow, x)
			case t.Mode != audit && r.Mode != audit:
				x.enforce = true
				s.denies = append(s.denies, x)
			default:
				continue
			}
			s.all = append(s.all, x)
		}
	}
	return s
}

// A wit is a candidate request with a record and the answers of the exists cells: built from the values the cells name, never read from a
// record.
type wit struct {
	action, kind, actor string
	via                 string // the agent a present actor acts through: "" is the direct actor
	anonymous           bool
	handler             string // the handler whose api made an internal request; "" is none
	internal            bool   // the engine's own write: a request through a handler's api, so never a visitor, a person or an agent
	at                  time.Time
	rec                 map[string]any
	writers             int // 0 the requester wrote the record, 1 nobody is known to, 2 someone else
	changed             []string
	token               string   // the kind of the token (a request with an actor holds one)
	scopes              []string // the scopes of the token; none for a request with no actor
	noToken             bool     // an actor that holds no token (WithActor, Z0_ACTOR): the token kind and the scopes are NULL, as a visitor's
	tokenOnly           bool     // a token held by no actor (WithPrincipal given an empty Actor, kind service or unknown): the token kind, the scopes and the agent stay
	exs                 map[string]bool
	f                   *facts // read once, by factsOf
}

// standardOps are the operations; any other action is a move.
var standardOps = []string{"get", "list", "create", "update", "patch", "delete"}

// facts reads the witness as the request it stands for, through factsOf: the one reading the direct evaluator and the compiled Rule share.
func (w *wit) facts(res Resource) facts {
	if w.f != nil {
		return *w.f
	}
	req := z0.Request{Resource: res.Name, Kind: z0.Kind(w.kind), Actor: w.actor, Via: w.via, Anonymous: w.anonymous, Internal: w.internal, Handler: w.handler, At: w.at}
	if slices.Contains(standardOps, w.action) {
		req.Op = z0.Op(w.action)
	} else {
		req.Move = w.action
	}
	switch {
	case w.writers == 0 && w.actor != "":
		req.Writers = []z0.Author{{Actor: w.actor}}
	case w.writers == 2:
		req.Writers = []z0.Author{{Actor: "someone-else"}}
	}
	if len(w.changed) > 0 {
		req.Old, req.New = map[string]any{}, map[string]any{}
		for _, c := range w.changed {
			req.Old[c], req.New[c] = "a", "b"
		}
	}
	f := factsOf(req, res, w.credential())
	w.f = &f
	return f
}

// credential is the token a request with an actor holds (a visitor, the system and an actor with no token hold none, so the token kind and the scopes are NULL).
func (w *wit) credential() Credential {
	return Credential{Held: w.actor != "" && !w.noToken || w.tokenOnly, Kind: w.token, Scopes: w.scopes}
}

// possible says the witness is a request z0 can send. THE RULE: every class this refuses must be one z0 cannot send, because the search that
// walks the whole grid and finds nothing is a proof (proved, widen.go): a request left out here is a widening the check cannot see. A class
// z0 sends is added here, with its test (TestPossibleAdmitsEveryRequestZ0Sends), before it ships.
//
// The classes z0 sends: a person, agent or service with a token (every door, a delegation through an agent included): an actor, a kind of
// the token, a token; an actor with no kind (a verifier that says none, WithActor, Z0_ACTOR); a visitor (anonymous: no actor, no kind, no
// token); an actor that holds no token (a handler's write-back under WithActor, Z0_ACTOR over stdio, an embedding app that sets the actor
// itself: noToken, the token kind and the scopes NULL); no sign-in (no actor, no kind, not anonymous); a token held by no actor (a handler's api
// given a Principal with an empty Actor, which z0 documents as never empty but does not check: kind service or unknown, and the token kind,
// the scopes and the agent stay: tokenOnly); and the SYSTEM (a handler's write-back through its api without WithPrincipal, the
// stdio mcp command with neither Z0_ACTOR nor WithAuth): kind system, no actor, no token, no agent behind, not anonymous. Never sent: a
// system with an actor (a token never has the kind: NarrowKind lowers it), a kind with no actor except the system's and a token's service, a visitor with a kind,
// an agent behind no actor and no token. One class is left out because another stands for it: an actor with no kind is
// read as the kind unknown (factsOf), so a witness spells it "unknown" and the empty kind belongs to the requests with no actor. Other
// facts: only an update or a patch changes fields; no writers are recorded for a get, a list or a create.
func (w *wit) possible() bool {
	switch {
	case w.action == "", w.anonymous && w.actor != "", w.via != "" && w.actor == "" && !w.tokenOnly:
		return false
	case w.tokenOnly && (w.actor != "" || w.anonymous || (w.kind != "" && w.kind != "service")):
		return false
	case w.handler != "" && !w.internal, w.internal && (w.anonymous || w.kind == "person" || w.kind == "agent" || w.actor == "" && w.kind != "system" && !w.tokenOnly):
		return false
	case w.actor != "" && (w.kind == "" || w.kind == "system"):
		return false
	case w.actor == "" && w.kind == "system" && (w.anonymous || w.tokenOnly):
		return false
	case w.actor == "" && w.kind != "" && w.kind != "system" && (!w.tokenOnly || w.kind != "service"):
		return false
	case len(w.changed) > 0 && w.action != "update" && w.action != "patch":
		return false
	case w.writers != 1 && slices.Contains(readActions, w.action):
		return false
	}
	return true
}

func (s *ruleSet) cellTri(f facts, w *wit, c *ccell) tri {
	switch c.cc.Source {
	case srcRequest, srcActor:
		return f.requestTri(c.cc, c.c)
	case srcRecord:
		return f.resolve(c.cc, c.c).h3(w.rec[c.cc.Field])
	}
	if w.exs[c.cc.Field] {
		return triTrue
	}
	return triFalse
}

// fires says the row decides on the witness: an allow row when every cell is true (and the fields it names cover the change), a deny row
// when no cell is false.
func (s *ruleSet) fires(f facts, w *wit, x *crow) bool {
	if !x.isDeny() && !f.fieldsOK(x.r) {
		return false
	}
	for i := range x.cells {
		if v := s.cellTri(f, w, &x.cells[i]); v != triTrue && (!x.isDeny() || v != triUnknown) {
			return false
		}
	}
	return true
}

// holds says every cell of the row is true on the witness (the fields of a patch are not read).
func (s *ruleSet) holds(f facts, w *wit, x *crow) bool {
	for i := range x.cells {
		if s.cellTri(f, w, &x.cells[i]) != triTrue {
			return false
		}
	}
	return true
}

// answer is the verdict on the witness: some allow row fires and no deny row does; with denyToo false the deny rows are left out.
func (s *ruleSet) answer(w *wit, denyToo bool) bool {
	f := w.facts(s.res)
	if denyToo {
		for _, d := range s.denies {
			if s.fires(f, w, d) {
				return false
			}
		}
	}
	for _, x := range s.allow {
		if s.fires(f, w, x) {
			return true
		}
	}
	return false
}

// nullAt says a cell of the deny row cannot be judged on the witness: a NULL field, no actor, no kind, no writers.
func (s *ruleSet) nullAt(w *wit, d *crow) bool {
	f := w.facts(s.res)
	for i := range d.cells {
		if c := &d.cells[i]; s.cellTri(f, w, c) == triUnknown && (c.cc.Source != srcRecord || !s.res.Fields[c.cc.Field].Required) {
			return true
		}
	}
	return false
}

// out is the witness as a finding shows it: the values of the request and the record, no more.
func (w *wit) out() map[string]any {
	m := map[string]any{"action": w.action}
	if w.kind != "" {
		m["kind"] = w.kind
	}
	if w.actor != "" {
		m["actor"] = w.actor
	}
	if w.via != "" {
		m["via"] = w.via
	}
	if w.anonymous {
		m["anonymous"] = true
	}
	if w.internal {
		m["internal"] = true
	}
	if w.handler != "" {
		m["handler"] = w.handler
	}
	rec := map[string]any{}
	var null []string
	for k, v := range w.rec {
		if v != nil {
			rec[k] = text(v)
		} else {
			null = append(null, k)
		}
	}
	if len(rec) > 0 {
		m["record"] = rec
	}
	if len(null) > 0 {
		slices.Sort(null)
		m["null"] = null
	}
	if len(w.changed) > 0 {
		m["changes"] = slices.Clone(w.changed)
	}
	if w.token != "" {
		m["token"] = w.token
	}
	if w.noToken {
		m["no_token"] = true
	}
	if w.tokenOnly {
		m["token_without_actor"] = true
	}
	if w.scopes != nil { // a known empty set is not NULL: it shows
		m["scopes"] = append([]string{}, slices.Sorted(slices.Values(w.scopes))...)
	}
	var ex []string
	for k, v := range w.exs {
		if v {
			ex = append(ex, k)
		}
	}
	if len(ex) > 0 {
		slices.Sort(ex)
		m["exists"] = ex
	}
	switch w.writers {
	case 1:
		m["writers"] = "unknown"
	case 2:
		m["writers"] = "other"
	}
	return m
}

// ---- cells: what one cell says of another

// sameCell says two cells are the same condition on the same column, wherever they were written.
func sameCell(a, b ccell) bool {
	if a.id != b.id || a.c.Op != b.c.Op || len(a.c.Vals) != len(b.c.Vals) || len(a.c.Where) != len(b.c.Where) {
		return false
	}
	for i := range a.c.Vals {
		if !reflect.DeepEqual(a.c.Vals[i], b.c.Vals[i]) {
			return false
		}
	}
	for i := range a.c.Where {
		if string(a.c.Where[i]) != string(b.c.Where[i]) {
			return false
		}
	}
	return true
}

// implies says every value (request, record) that makes the cell a true makes b true: the same cell, or two plain cells of one column whose
// sets are included (exact on a set: [incl]).
func implies(a, b ccell) bool {
	return sameCell(a, b) || a.id == b.id && a.plain && b.plain && a.cc.Source != srcExists && incl(a.set, b.set)
}

// rowImp says y matches wherever x matches: every cell of y is implied by a cell of x.
func rowImp(x, y *crow) bool {
	return !slices.ContainsFunc(y.cells, func(q ccell) bool {
		return !slices.ContainsFunc(x.cells, func(p ccell) bool { return implies(p, q) })
	})
}

// disj says x and y can never match together: a plain cell of each on one column share no value.
func disj(x, y *crow) bool {
	return slices.ContainsFunc(x.cells, func(p ccell) bool {
		return p.plain && p.cc.Source != srcExists && slices.ContainsFunc(y.cells, func(q ccell) bool {
			return q.plain && q.id == p.id && !overlap(p.set, q.set)
		})
	})
}

// bars says a plain cell of the row refuses the value v of the column.
func bars(x *crow, id, v string) bool {
	return slices.ContainsFunc(x.cells, func(p ccell) bool {
		return p.plain && p.id == id && (p.set.step != nil || !slices.Contains(p.set.fin, v))
	})
}

// ---- the lint of one resource

// budgetFor is the budget a check has for one resource, in steps (see search.go): the work of the grid, of every candidate and of every row
// judged on it. A variable only so that a test can make a search run out; a starting value, not measured.
var budgetFor = budgetSteps

type lint struct {
	cat       Catalogue
	name      string
	draft     *ruleSet
	old       *ruleSet
	doc       Document
	sets      []*ruleSet
	base      *baseGrid
	budget    int
	exhausted bool
	hasActive bool // a version is in force: there is something to widen
	findings  []finding
}

func newLint(cat Catalogue, d Document, old *Document, name string) *lint {
	l := &lint{cat: cat, name: name, doc: d, draft: newRuleSet(cat, d, name), budget: budgetFor}
	l.sets = []*ruleSet{l.draft}
	if old != nil {
		for _, t := range old.Tables {
			if t.Resource == name {
				l.old = newRuleSet(cat, *old, name)
				l.sets = append(l.sets, l.old)
				break
			}
		}
	}
	return l
}

// spend takes n steps of the budget; false when there are none left.
func (l *lint) spend(n int) bool {
	if l.budget <= 0 {
		return false
	}
	l.budget -= n
	return true
}

func (l *lint) add(code string, x *crow, rows []*crow, w *wit, detail string) {
	f := finding{Code: code, Severity: severityOf[code], Resource: l.name, Table: x.t.Key, Pointer: x.ptr, Detail: detail}
	for _, r := range rows {
		f.Rows = append(f.Rows, r.key())
	}
	if w != nil {
		f.Witness = w.out()
	}
	l.findings = append(l.findings, f)
}

// search looks for a witness guided by the rows; one that runs out of budget when it must (its finding would be missing, not wrong) is
// marked, and the check says so: it is a note, never a pass of anything the approvers rely on.
func (l *lint) search(guides []*crow, must bool, test func(*wit) bool) *wit {
	if l.base == nil {
		l.base = newBase(l.sets, l.cat.Scopes(), func(n int) { l.spend(n) })
	}
	rows := 0
	for _, s := range l.sets {
		rows += len(s.all)
	}
	w, r := l.base.forGuides(guides).walk(l, rows, test)
	if r == out && must {
		l.exhausted = true
	}
	return w
}

func (l *lint) run() {
	s := l.draft
	for _, x := range s.allow {
		l.dead(x)
		for _, d := range s.denies {
			if rowImp(x, d) {
				w := l.search([]*crow{x}, false, func(w *wit) bool { return s.holds(w.facts(s.res), w, x) })
				l.add("masked", x, []*crow{x, d}, w, "every request this allow row admits, this deny row refuses")
			}
		}
	}
	for i, x := range s.allow {
		for _, y := range s.allow[i+1:] {
			if rowImp(x, y) && rowImp(y, x) && sameFields(x.r, y.r) {
				l.add("duplicate", x, []*crow{x, y}, nil, "two allow rows that match the same requests")
			}
		}
	}
	for _, x := range s.allow {
		for _, d := range s.denies {
			if !rowImp(x, d) && !disj(x, d) {
				if w := l.search([]*crow{x, d}, true, func(w *wit) bool {
					f := w.facts(s.res)
					return s.holds(f, w, x) && s.fires(f, w, d)
				}); w != nil {
					l.add("cut", x, []*crow{x, d}, w, "the deny row cuts out part of what the allow row admits")
				}
			}
		}
	}
	for _, d := range s.denies {
		if !slices.ContainsFunc(s.allow, func(x *crow) bool { return !disj(x, d) }) {
			l.add("deny_unused", d, []*crow{d}, nil, "no allow row can match together with this deny row")
		}
	}
	l.nobody()
	l.nullDenies()
	l.selfGrant()
	l.maskedUnion()
	l.narrows()
	l.widen()
}

func sameFields(a, b Row) bool {
	if a.HasFields != b.HasFields {
		return false
	}
	x, y := slices.Clone(a.Fields), slices.Clone(b.Fields)
	slices.Sort(x)
	slices.Sort(y)
	return slices.Equal(slices.Compact(x), slices.Compact(y))
}

// dead: two cells of one allow row on one column that share no value (an allow row that can never match).
func (l *lint) dead(x *crow) {
	for i, p := range x.cells {
		for _, q := range x.cells[i+1:] {
			if p.plain && q.plain && p.id == q.id && p.cc.Source != srcExists && !overlap(p.set, q.set) {
				l.findings = append(l.findings, finding{Code: "dead_row", Severity: sevRefuses, Resource: l.name, Table: x.t.Key, Rows: []string{x.key()}, Pointer: x.ptr,
					Detail:  "two cells of this row on one column share no value, so it matches nothing",
					Witness: map[string]any{"column": p.cc.Source + "." + p.cc.Field, "cells": []string{p.c.Ptr, q.c.Ptr}}})
				return
			}
		}
	}
}

// nobody: an action no allow row admits for a kind of principal a token carries.
func (l *lint) nobody() {
	s := l.draft
	acts := map[string]bool{}
	for _, set := range l.sets {
		for _, x := range set.all {
			for _, c := range x.cells {
				if c.id == "$request|action" && c.plain {
					for _, v := range c.set.fin {
						acts[v] = true
					}
				}
			}
		}
	}
	if len(s.allow) == 0 {
		return
	}
	for _, a := range slices.Sorted(maps.Keys(acts)) {
		for _, kd := range Kinds {
			if kd == "unknown" || kd == "system" { // never issued to a token
				continue
			}
			if !slices.ContainsFunc(s.allow, func(x *crow) bool { return !bars(x, "$request|action", a) && !bars(x, "$request|kind", kd) }) {
				l.findings = append(l.findings, finding{Code: "nobody", Severity: sevInforms, Resource: l.name, Table: s.allow[0].t.Key,
					Detail: "no allow row admits a " + kd + " to " + a, Witness: map[string]any{"action": a, "kind": kd}})
			}
		}
	}
}

// nullDenies: a deny row that fires on a value it cannot judge (a column that may be NULL, no actor, no writers) where an allow row matches.
func (l *lint) nullDenies() {
	s := l.draft
	for _, d := range s.denies {
		for _, x := range s.allow {
			if disj(x, d) {
				continue
			}
			w := l.search([]*crow{x}, true, func(w *wit) bool {
				return s.answer(w, false) && !s.answer(w, true) && s.nullAt(w, d) && s.fires(w.facts(s.res), w, d)
			})
			if w != nil {
				l.add("null_denies", d, []*crow{d, x}, w, "this deny row fires on a value it cannot judge (NULL) where an allow row matches")
			}
		}
	}
}

// whereRecord is the record a principal would write to make an exists cell true, when the cell says it by equalities alone; ok is false
// when it says more (a comparison, a reference), and then nothing is claimed.
func whereRecord(c ccell) (map[string]any, bool) {
	rec := map[string]any{}
	for _, raw := range c.c.Where {
		var m map[string]any
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.UseNumber()
		if dec.Decode(&m) != nil || len(m) != 2 {
			return nil, false
		}
		f, _ := m["field"].(string)
		switch v := m["eq"].(type) {
		case string, bool:
			rec[f] = v
		case json.Number:
			rec[f] = v.String()
		default:
			return nil, false
		}
		if f == "" {
			return nil, false
		}
	}
	return rec, true
}

// selfGrant: an allow row with an exists cell on a resource that the draft lets the same principal create, with the very record the cell asks
// for: the principal makes the row match for themself. It is claimed only when the cell asks for plain equalities, so the record is known.
func (l *lint) selfGrant() {
	s := l.draft
	for _, x := range s.allow {
		for _, c := range x.cells {
			if c.cc.Source != srcExists {
				continue
			}
			rel, _, _ := strings.Cut(c.cc.Field, ".")
			rec, ok := whereRecord(c)
			if _, known := l.cat[rel]; !known || !ok || !slices.ContainsFunc(l.doc.Tables, func(t Table) bool { return t.Resource == rel }) {
				continue
			}
			m := newRuleSet(l.cat, l.doc, rel)
			field := c.cc.Field
			w := l.search([]*crow{x}, true, func(w *wit) bool {
				f := w.facts(s.res)
				if s.holds(f, w, x) {
					return false
				}
				w.exs[field] = true
				ok := s.holds(f, w, x)
				w.exs[field] = false
				if !ok {
					return false
				}
				g := *w
				g.action, g.writers, g.changed, g.rec, g.f = "create", 1, nil, rec, nil
				return g.possible() && m.answer(&g, true)
			})
			if w != nil {
				l.add("self_grant", x, []*crow{x}, w, "a principal who may create the "+rel+" record this row asks for can make the row match for themself")
			}
		}
	}
}

// narrows: a request the version in force admits and this draft refuses, for each allow row of the version in force.
func (l *lint) narrows() {
	if l.old == nil {
		return
	}
	for _, x := range l.old.allow {
		if w := l.search([]*crow{x}, true, func(w *wit) bool { return l.old.answer(w, true) && !l.draft.answer(w, true) }); w != nil {
			l.findings = append(l.findings, finding{Code: "narrows", Severity: sevInforms, Resource: l.name, Table: x.t.Key, Old: x.key(), Witness: w.out(),
				Detail: "the version in force admits this request and this draft refuses it"})
		}
	}
}
