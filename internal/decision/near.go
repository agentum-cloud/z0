// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package decision

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/agentum-cloud/z0/internal/condition"
	"github.com/agentum-cloud/z0/internal/model"
)

// nearest is the allow row of the request with the fewest told top-level conjuncts of its condition that are not true on the request and
// the record holds judges (nil: none, a conjunct that reads the record is not true), table order breaking a tie. It is a function of told
// facts only, so neither the row nor whether there is one says anything of a value the caller may not compute:
//   - a candidate is an allow row of the request that no atom of the request alone rules out ([Plan.certain], the facts the caller holds)
//     and whose fields, if it lists some, are every field the write changes; a conjunct on $old, $new or the writers never rules a row out;
//   - a told conjunct that is not true is counted and named; an untold one is neither, whatever its value, and is not judged.
//
// nil when no row is a candidate. Each Failed is the JSON Pointer into the table (the form [checkNulls] writes).
func (p *Plan) nearest(req model.Request, cr Credential, changed []string, holds func(model.Cond) (bool, error), told func(*condition.Node, []condition.Input) (bool, error)) (*model.Near, error) {
	fa := FactsOf(p.res, req, cr)
	env, visitor := fa.env(p.res), fromVisitor(req)
	var best *model.Near
	for i := range p.rows {
		r := &p.rows[i]
		if r.then.Effect != allow || r.when == nil || visitor && !r.anonymous || !p.certain(fa, r.when) ||
			r.then.HasFields && slices.ContainsFunc(changed, func(c string) bool { return !slices.Contains(r.then.Fields, c) }) {
			continue
		}
		var failed []model.Failed
		for _, part := range r.parts() {
			c := part.node
			ok, err := told(&c, r.inputs)
			if err != nil {
				return nil, err
			}
			if !ok {
				continue
			}
			f, err := p.bindNode(env, r.inputs, &c)
			if err != nil {
				return nil, err
			}
			v, constant := model.ConstOf(f)
			switch {
			case constant:
			case holds == nil:
				v = model.TriFalse
			default:
				if v, err = triOn(holds, f); err != nil {
					return nil, err
				}
			}
			if v != model.TriTrue {
				failed = append(failed, model.Failed{Pointer: part.at})
			}
		}
		if best == nil || len(failed) < len(best.Failed) {
			best = &model.Near{Row: r.key, RowTitle: r.title, Failed: failed}
		}
	}
	return best, nil
}

// A part is a top-level conjunct of the condition of a row, with its JSON Pointer into the table.
type part struct {
	node condition.Node
	at   string
}

// parts are those of the row: none of one with no condition.
func (r *planRow) parts() (out []part) {
	if r.when == nil {
		return nil
	}
	ptr := fmt.Sprintf("/rows/%d/when", r.at)
	if r.when.Op != model.All {
		return []part{{*r.when, ptr}}
	}
	for k, n := range r.when.Subs {
		out = append(out, part{n, fmt.Sprintf("%s/%s/%d", ptr, model.All, k)})
	}
	return out
}

// certain says an allow row may match the request, knowing only the atoms the request alone decides ([known]); any other atom counts as
// holding, and so does its negation, so it names no value the caller may not see. [Plan.Gather] drops a row by it too: a row on a NULL of another fact the request
// leaves (amr, scopes, auth_age, $old, $new) is kept and cannot be judged, as every evaluator answers.
func (p *Plan) certain(f Facts, n *condition.Node) bool {
	if n == nil {
		return true // no condition
	}
	may, _ := mayBe(f.asking(), n)
	return may
}

// mayBe says whether the atoms that the request alone decides leave n true, and whether they leave it something else. A NULL is something else, and so may the negation of
// one be: only what is TRUE for sure is false for sure under a not.
func mayBe(env condition.Env, n *condition.Node) (holds, fails bool) {
	switch n.Op {
	case model.All, model.Any:
		all := n.Op == model.All
		holds, fails = all, !all
		for i := range n.Subs {
			h, f := mayBe(env, &n.Subs[i])
			if all {
				holds, fails = holds && h, fails || f
			} else {
				holds, fails = holds || h, fails && f
			}
		}
		return holds, fails
	case model.Not:
		h, f := mayBe(env, &n.Subs[0])
		return f, h
	}
	v, known := known(env, *n)
	return !known || v == model.TriTrue, !known || v != model.TriTrue
}

// known is an atom the request alone decides, judged: on the action, the kind, the token's kind, anonymous, the handler or the
// actor and its chain, against literals or references that are not NULL. ok is false for another one, and for whether the actor is an owner when
// that cannot be said: the row then cannot be judged.
func known(env condition.Env, atom condition.Node) (v model.Tri, ok bool) {
	slot, name, _ := strings.Cut(strings.TrimPrefix(atom.Field, "$"), ".")
	if atom.Field == ownerSource && env.Slots["actor"].Rec["owner"] == nil {
		return model.TriUnknown, false
	}
	if !strings.HasPrefix(atom.Field, "$") || slot != "actor" && (slot != "request" || !slices.Contains([]string{"action", "kind", "anonymous", "handler", "token", "approval_request"}, name)) {
		return model.TriUnknown, false
	}
	for _, x := range atom.Vals {
		slot, name, _ := strings.Cut(strings.TrimPrefix(x.RefText(), "$"), ".")
		switch {
		case x.Kind == condition.Ref && ((slot != "request" && slot != "actor") || env.Slots[slot].Rec[name] == nil):
			return model.TriUnknown, false // a reference the request leaves NULL, or to the record or an input
		case x.Kind != condition.Ref && x.Kind != condition.Literal && x.Kind != condition.Nil:
			return model.TriUnknown, false // computed: an arithmetic, an offset of now
		}
	}
	fl, err := atom.Bind(env)
	if err != nil {
		return model.TriUnknown, false
	}
	return model.ConstOf(fl)
}

// readsOf is what the condition n of a request of op reads, sorted: own, the fields of the target record (a field of an atom, $old.f,
// $record.f, and $new.f but on a create, where $new is the body), and others, the reads it makes of other records (a count, a sum, a list of
// values, a path), through the inputs it names ($input.x) as far as they go. writers says it reads $request.writers, the stored writers of the record, or those of the
// records it reads, which no read shows the caller. What else it reads of the request ($actor, $request) is the caller's own and is in none.
func readsOf(n *condition.Node, inputs []condition.Input, op model.Op) (own []string, others []*condition.Value, writers bool) {
	seen := map[string]bool{}
	var value func(*condition.Value)
	ref := func(slot, name string) {
		switch {
		case name == model.WritersName && (slot == "request" || slot == condition.RowSlot):
			writers = true
		case slot == "old" || slot == condition.RecordSlot || slot == "new" && op != model.OpCreate:
			own = append(own, name)
		case slot == condition.InputSlot:
			if seen[name] {
				return
			}
			seen[name] = true
			for _, in := range inputs {
				if in.Name == name {
					in.Value.Each(value)
				}
			}
		}
	}
	value = func(v *condition.Value) {
		switch v.Kind {
		case condition.Ref:
			ref(v.Slot, v.Field)
		case condition.Aggregate, condition.Values, condition.Path:
			others = append(others, v)
			if v.Where != nil {
				v.Where.Atoms(func(a *condition.Node) { // the side of a comparison that is not a value, `$record.f` or `$input.x` (a bare name is a field of the records read)
					if f, ok := strings.CutPrefix(a.Field, "$"); ok {
						slot, name, _ := strings.Cut(f, ".")
						ref(slot, name)
					} else {
						ref(condition.RowSlot, a.Field)
					}
				})
			}
		}
	}
	n.Atoms(func(a *condition.Node) {
		if f, ok := strings.CutPrefix(a.Field, "$"); ok {
			slot, name, _ := strings.Cut(f, ".")
			ref(slot, name)
		} else {
			own = append(own, a.Field)
		}
	})
	n.EachValue(value)
	slices.Sort(own)
	return slices.Compact(own), others, writers
}

// shows says that whoever asks the list req of the resource p rules could make a read of its records by it: each record that meets where (nil: every record) is in
// their list, and a get of it shows them each of fields (nil: every field of an answer). The rows in force say so alone, by what where says of each record it picks
// ([Plan.given]), and never a record: that a read is not told would else tell whom the list hides. With once there is a second way, by decision and by no theorem:
// the whole list, where a fact of the caller gives it (a count of their own memberships, [ownTest]). That the word is missing then tells whether that fact holds (Controls.whole_by_a_fact_tells).
// The values that where compares with are those of the facts of, which are not the caller's own when somebody else is tried.
// Law: Controls.told_read_same
func (p *Plan) shows(ctx context.Context, rd model.Reader, req model.Request, of *Facts, where *condition.Node, fields []string, once bool) (bool, error) {
	if slices.ContainsFunc(fields, func(name string) bool { return unshown(p.res, name) }) {
		return false, nil
	}
	cr, err := credentialFor(ctx, rd, req.Actor, p.owner)
	if err != nil {
		return false, err
	}
	if of == nil {
		own := FactsOf(p.res, req, cr)
		of = &own
	}
	if ok, err := p.showsBy(rd, req, cr, p.given(*of, where), fields, false); err != nil || ok || !once {
		return ok, err
	}
	return p.showsBy(rd, req, cr, nil, fields, true)
}

// showsBy is [Plan.shows] in one of its ways: the rows of the list and those of the get show every record that has the values of given, and the mask each of fields.
// Both rows are asked: the mask of a get leaves out a field that is shown wherever the get's scope is.
func (p *Plan) showsBy(rd model.Reader, req model.Request, cr Credential, given model.Record, fields []string, once bool) (bool, error) {
	for _, req.Op = range []model.Op{model.OpList, model.OpGet} {
		if ok, err := p.showsEach(rd, req, cr, given, once); err != nil || !ok {
			return false, err
		}
	}
	mask, err := p.Mask(req, cr)
	for name, c := range mask {
		if (fields == nil || slices.Contains(fields, name)) && p.judgedBy(given, c) != model.TriTrue {
			return false, err
		}
	}
	return err == nil, err
}

// unshown says that no answer has the field name of res, whatever the mask says: a Secret, and who wrote a record.
func unshown(res model.Resource, name string) bool {
	f, declared := res.Field(name)
	return f.Secret || !declared && name == model.WritersName
}

// An onceReader judges a condition that reads no field of a record: the engine's Reader. A Reader with none shows no list whole by it.
type onceReader interface {
	Holds(resource string, c model.Cond) (bool, error)
}

// showsEach says the rows of the read req show every record that has the values of given: one of them allows, and no deny row may fire. With once, a row that
// reads no field of the records read, and nothing else but records about the caller (a count of their own memberships), is judged once, as a fact of the caller: one
// about somebody else would tell whether it holds.
func (p *Plan) showsEach(rd model.Reader, req model.Request, cr Credential, given model.Record, once bool) (bool, error) {
	as, ds, _, _, err := p.Gather(req, cr)
	if err != nil {
		return false, err
	}
	reader, ok := rd.(onceReader)
	ofCaller := judging(func(c model.Cond) (bool, error) { return reader.Holds(p.res.Name, c) })
	judged := func(m match) (model.Tri, error) {
		if m.row.when == nil {
			return model.TriTrue, nil
		}
		v := p.judgedBy(given, m.f)
		if v != model.TriUnknown || !once || !ok {
			return v, nil
		}
		own, others, writers := readsOf(m.row.when, m.row.inputs, req.Op)
		if len(own) > 0 || writers || slices.ContainsFunc(others, func(r *condition.Value) bool { return ownTest(p.cat.Resources[r.Resource], r.Where) == "" }) {
			return v, nil
		}
		return ofCaller(m)
	}
	for _, m := range ds {
		if v, err := judged(m); err != nil || v != model.TriFalse {
			return false, err
		}
	}
	for _, m := range as {
		if v, err := judged(m); err != nil || v == model.TriTrue {
			return err == nil, err
		}
	}
	return false, nil
}

// conjuncts are the conditions that are all true where n is: those of an all at its top, and of each all in it, else n itself.
func conjuncts(n *condition.Node) (out []condition.Node) {
	if n.Op != model.All {
		return []condition.Node{*n}
	}
	for i := range n.Subs {
		out = append(out, conjuncts(&n.Subs[i])...)
	}
	return out
}

// isOwnID says v is the id of who asks.
func isOwnID(v condition.Value) bool {
	return v.Kind == condition.Ref && v.Slot == "actor" && v.Field == "id"
}

// fixes says that a, one of the conjuncts conj of a where on the records of res, gives a field one value on every record that is picked, the caller's id or one that
// is written out, and is never unknown: the field is never empty, or `ne null` stands beside it. One record of which a where is unknown, whoever's it is, makes the
// whole read impossible to compute, so an equality on a field that may be empty tells that there is such a record.
// Law: Controls.empty_known_field_tells
func fixes(res model.Resource, conj []condition.Node, a condition.Node) bool {
	if a.Op != model.Eq || strings.HasPrefix(a.Field, "$") || a.Vals[0].Kind != condition.Literal && !isOwnID(a.Vals[0]) || unshown(res, a.Field) {
		return false
	}
	return !nullable(res, a.Field) || slices.ContainsFunc(conj, func(b condition.Node) bool { return b.Field == a.Field && b.Op == model.Ne && isNullTest(b) })
}

// ownTest is the field of res that where [fixes] to the id of who asks, so that each record it picks is about them: "" for none.
func ownTest(res model.Resource, where *condition.Node) string {
	if where == nil {
		return ""
	}
	conj := conjuncts(where)
	for _, a := range conj {
		if fixes(res, conj, a) && isOwnID(a.Vals[0]) {
			return a.Field
		}
	}
	return ""
}

// given is what where, the condition of a read of the records of p by the values of the facts of, says that each record it picks holds: the values of the fields that a
// conjunct of it [fixes].
func (p *Plan) given(of Facts, where *condition.Node) model.Record {
	rec := model.Record{}
	if where == nil {
		return rec
	}
	env := of.env(p.res)
	conj := conjuncts(where)
	for _, a := range conj {
		if !fixes(p.res, conj, a) {
			continue
		}
		c, err := a.Bind(env)
		if err != nil { // one that cannot be bound gives nothing: the read is not told by it
			continue
		}
		if fs, err := p.res.Scope([]model.Cond{c}); err == nil { // the value in the form a record has it
			rec[fs[0].Field] = fs[0].Value
		}
	}
	return rec
}

// judgedBy is the condition c of a row of p on every record that has the values of given, and whatever else: an atom on another field, a test for null too, and
// one that reads data are unknown.
// Law: Controls.known_sound
func (p *Plan) judgedBy(given model.Record, c model.Cond) model.Tri {
	fs, err := p.res.Scope([]model.Cond{c})
	if err != nil { // what core refuses to ask shows nothing
		return model.TriUnknown
	}
	v, _ := model.Eval(nil, model.Where{Cmp: model.All, Sub: blind(fs, given)}, given) // no read of data is left in it, which alone fails
	return v
}

// blind is fs with NULL in place of each atom that reads more than the fields of given.
func blind(fs []model.Where, given model.Record) []model.Where {
	out := slices.Clone(fs)
	for i, f := range fs {
		if len(f.Sub) > 0 {
			out[i].Sub = blind(f.Sub, given)
		} else if !readsShown(fs[i:i+1], given) {
			out[i] = model.Where{Cmp: model.Null}
		}
	}
	return out
}

// sight is what the caller of req may see now: the facts told to them. The naming of a refusal's nearest row ([Judge.name]) and the word that a
// second person is waited for ([Judge.Waits]) both read it, and nothing else of the record. holds judges the record of the request (nil: none).
type sight struct {
	j     *Judge
	ctx   context.Context
	rd    model.Reader
	p     *Plan
	req   model.Request
	cr    Credential
	holds func(model.Cond) (bool, error)
	once  bool // of [Plan.showsEach]
	// probed is the record that the document of a record is made of, as the caller sees it, when the question is that document's and not a request's: what is told
	// is then what it shows, and the mask is never asked of the one that a step leaves. A condition of the mask that reads a field it hides would say "shown" of an
	// empty value that is not empty ([sight.showsEmpty]).
	probed model.Record
	// tried, when not nil, is the subject of a trial, whom the caller speaks for: a field is told when the rows in force show it to the caller on every record
	// (what is stored says nothing), and the values of a read are the subject's. The rows in force are p, nil or closed when there are none to show anything.
	// Law: Trial.premise_by_data_tells
	tried  *Facts
	made   bool // the record is the caller's own words, so each field of it is told
	masked bool
	mask   map[string]model.Cond
	shown  map[string]bool // by field
	listed map[string]bool // by resource
}

// load asks the get mask of the caller, once.
func (s *sight) load() (err error) {
	if !s.masked {
		s.masked, s.shown = true, map[string]bool{}
		s.mask, err = s.p.Mask(s.req, s.cr)
	}
	return err
}

// hidden says no answer of get shows field to the caller: z0 cuts a Secret from every answer, whatever the mask says (model.Hide).
func (s *sight) hidden(field string) (bool, error) {
	if s.tried != nil && (s.p == nil || s.p.Closed != "") {
		return true, nil
	}
	if f, _ := s.p.res.Field(field); f.Secret || s.tried != nil && unshown(s.p.res, field) {
		return true, nil
	}
	if err := s.load(); err != nil {
		return false, err
	}
	c, ok := s.mask[field]
	if !ok {
		return false, nil
	}
	if s.tried != nil {
		return s.p.judgedBy(nil, c) != model.TriTrue, nil
	}
	if s.probed != nil {
		if s.probed[field] != nil {
			return false, nil
		}
		shown, err := s.showsEmpty(c)
		return !shown, err
	}
	if s.holds == nil {
		return true, nil
	}
	if _, ok := s.shown[field]; !ok {
		got, err := s.holds(c)
		s.shown[field] = got
		if err != nil {
			return false, err
		}
	}
	return !s.shown[field], nil
}

// showsEmpty says that an empty field of the probed record is empty, and not hidden: the condition of the mask that shows it is TRUE on what the document shows, and
// each field that condition reads has a value there, so it is TRUE on the stored record as well. One that reads more than fields and values says nothing.
func (s *sight) showsEmpty(c model.Cond) (bool, error) {
	fs, err := s.p.res.Scope([]model.Cond{c})
	if err != nil || !readsShown(fs, s.probed) {
		return false, err
	}
	return model.HoldsOn(s.p.res, nil, s.probed)(c) // (no read of data is left in it)
}

// readsShown says that fs read fields of the record alone, compared with values, and that rec has a value of each.
func readsShown(fs []model.Where, rec model.Record) bool {
	isExpr := func(v any) bool { _, is := v.(*model.Expr); return is }
	return !slices.ContainsFunc(fs, func(f model.Where) bool {
		many, _ := f.Value.([]any)
		return f.Left != nil || f.Resource != "" || isExpr(f.Value) || slices.ContainsFunc(many, isExpr) || f.Field != "" && rec[f.Field] == nil || !readsShown(f.Sub, rec)
	})
}

// whole says the caller's list of res is all of it, and no field of it is hidden from them.
func (s *sight) whole(res string) (bool, error) {
	if v, ok := s.listed[res]; ok {
		return v, nil
	}
	v, err := s.reads(res, nil, nil)
	if s.listed == nil {
		s.listed = map[string]bool{}
	}
	s.listed[res] = v
	return v, err
}

// reads says the caller could make a read of the records of res that meet where by their own list of it, and sees fields of each ([Plan.shows]).
// Law: Controls.told_read_same
func (s *sight) reads(res string, where *condition.Node, fields []string) (bool, error) {
	list := s.req
	list.Resource, list.Op, list.Action, list.Old, list.New, list.Writers, list.IncludeDeleted = res, model.OpList, "", nil, nil, nil, false
	list.Handler, list.Approval = "", "" // a list of theirs comes through no handler and cites nothing
	if err := s.j.core(s.ctx, list); err != nil {
		if errors.Is(err, model.ErrForbidden) {
			return false, nil
		}
		return false, err
	}
	_, other, err := s.j.inForce(s.rd, res)
	if err != nil || other == nil || other.Closed != "" {
		return false, err
	}
	return other.shows(s.ctx, s.rd, list, s.tried, where, fields, s.once)
}

// name is the [nameFn] of the judge: it sets Near of the refusal w of req by the table in force p (the version in) when the caller could have
// read that table, and chooses the row and names its conjuncts by told facts only, what the caller could compute by reads it may already
// make (docs/policy-reference.md). The rule: near is a function only of what the 403 says without it (the code, decision, row and step-up) and of the
// told facts, so every input to the naming, the decision whether to name included, must be one of those and never a value the caller
// cannot see (TestNearIsNoOracle):
//  1. the table: the caller may get its version, else nothing is named and nothing is read;
//  2. each conjunct by what it reads, before any row is chosen ([Plan.nearest]): a field of the record, when the get mask of the caller shows
//     it; another resource, when the caller's list of it is all of it (no scope), they may get each and no field is hidden; never the stored
//     writers. A conjunct told in neither way is not judged, counted or named.
//
// The inner questions run the rules on the reader of this refusal: one that allows may set its mask and writes, harmless only because every
// path that names ends in this refusal.
func (j *Judge) name(ctx context.Context, rd model.Reader, p *Plan, in source, req model.Request, w *model.Why, holds func(model.Cond) (bool, error)) error {
	v, found, err := rd.Get(model.ResDecisionVersion, in.version)
	if err != nil || !found {
		return err
	}
	if err := j.core(ctx, model.Request{Resource: model.ResDecisionVersion, Op: model.OpGet, Old: v}); err != nil {
		if errors.Is(err, model.ErrForbidden) {
			return nil
		}
		return err
	}
	cr, err := credentialFor(ctx, rd, req.Actor, p.owner)
	if err != nil {
		return err
	}
	s := &sight{j: j, ctx: ctx, rd: rd, p: p, req: req, cr: cr, holds: holds}
	told := func(c *condition.Node, inputs []condition.Input) (bool, error) {
		own, others, writers := readsOf(c, inputs, req.Op)
		if writers {
			return false, nil
		}
		for _, field := range own {
			if no, err := s.hidden(field); err != nil || no {
				return false, err
			}
		}
		for _, r := range others {
			if ok, err := s.whole(r.Resource); err != nil || !ok {
				return false, err
			}
		}
		return true, nil
	}
	// The fields a write changes, as the caller may know them: a changed field the mask shows, and every field it hides whether or not it
	// changed, for whether a hidden field changed says whether the stored value equals the value sent.
	if err := s.load(); err != nil {
		return err
	}
	var changed []string
	for _, c := range FactsOf(p.res, req, cr).changed {
		if no, err := s.hidden(c); err != nil {
			return err
		} else if !no {
			changed = append(changed, c)
		}
	}
	hides := slices.Collect(maps.Keys(s.mask))
	for _, f := range p.res.Fields {
		if f.Secret {
			hides = append(hides, f.Name)
		}
	}
	for _, f := range hides {
		if no, err := s.hidden(f); err != nil {
			return err
		} else if no {
			changed = append(changed, f)
		}
	}
	near, err := p.nearest(req, cr, changed, holds, told)
	if err != nil || near == nil {
		return err
	}
	near.Version = in.version
	w.Near = near
	return nil
}
