// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/agentum-cloud/z0/internal/model"
)

// mask replaces each record of recs (as stored) by a copy without the fields the field mask shown hides on it (draft §6): a field of
// shown is kept on a record that meets its condition, and dropped from the others; a field not in shown is kept. shown is the mask of the
// decision that allowed the read or the write (model.MaskOf), nil for none. A condition core cannot judge hides its field; conditions that
// are the same filters are judged once a record.
// A get is masked here, after the read; a list and an expand's targets are masked by the store (Query.Mask, maskQuery, maskOf).
func mask(tx model.Tx, r model.Resource, recs []model.Record, shown map[string]model.Cond) error {
	if len(shown) == 0 {
		return nil
	}
	for i, rec := range recs {
		fail, err := failing(tx, r, shown, rec)
		if err != nil {
			return err
		}
		var out model.Record
		for name := range fail {
			if _, has := rec[name]; has {
				if out == nil {
					out = maps.Clone(rec)
				}
				delete(out, name)
			}
		}
		if out != nil {
			recs[i] = out // #nosec G602 -- i ranges over recs
		}
	}
	return nil
}

// failing is the fields of shown whose condition fails on rec: the ones mask drops from it, whether rec holds them or not. Conditions that
// are the same filters are judged once.
func failing(tx model.Tx, r model.Resource, shown map[string]model.Cond, rec model.Record) (map[string]bool, error) {
	out := map[string]bool{}
	held := map[string]bool{}
	for name, c := range shown {
		w := shownWhere(r, c)
		key, err := model.FilterDigest(w)
		if err != nil {
			return nil, err
		}
		in, done := held[key]
		if !done {
			if in, err = model.Matches(tx, w, rec); err != nil {
				return nil, err
			}
			held[key] = in
		}
		if !in {
			out[name] = true
		}
	}
	return out, nil
}

// notedOf is what the announcement of the write of old (nil for a create) to rec says of the fields (model.Noted): Hidden is what everyones hides
// and what the writer's own mask (rd.mask) hides on either image. A side of the second is kept, of a write that is the writer's own (ownWrite):
// the old value where the mask shows it on old, the new one where it shows it on rec, or where the writer gave the value that is stored
// (reader.given), which is compared after the last Hook with the record handed to the store, never with the record before the Hook: a JSON
// field is merged into the hidden value there. A field everyones hides keeps no side, sent or not. Each image is judged once.
// Law: MaskWrite.sides_apart
func notedOf(ctx context.Context, rd *reader, r model.Resource, old, rec model.Record) (n model.Noted, err error) {
	after, err := failing(rd.tx, r, rd.mask, rec)
	if err != nil {
		return n, err
	}
	var before map[string]bool
	if old != nil {
		if before, err = failing(rd.tx, r, rd.mask, old); err != nil {
			return n, err
		}
	}
	all, err := everyones(ctx, rd, r, rec, old)
	if err != nil {
		return n, err
	}
	n.Hidden = slices.Compact(slices.Sorted(slices.Values(slices.Concat(all, slices.Collect(maps.Keys(after)), slices.Collect(maps.Keys(before))))))
	n.Secrets = changedSecrets(r, old, rec)
	if !ownWrite(ctx) {
		return n, nil
	}
	given := rd.given
	if code, _ := ctx.Value(byCodeKey{}).(bool); code {
		given = nil
	}
	for _, name := range n.Hidden {
		f, ok := r.Field(name) // a system field is in no row of the trail
		if !ok || slices.Contains(all, name) {
			continue
		}
		if old != nil && !before[name] {
			n.KeepOld = append(n.KeepOld, name)
		}
		if v, gave := given[name]; !after[name] || gave && model.SameValue(f, v, rec[name]) {
			n.KeepNew = append(n.KeepNew, name)
		}
	}
	return n, nil
}

// ownWrite says the write of ctx is its actor's own: there is one, no handler makes it, and it is made for no outer one (a Hook's Writer, a cascade, a
// step of core's). The values of any other are not what the actor sent, and its mask may be the handler's. A step of a flow is the flow's own write,
// and an anonymous visitor is no actor.
// Law: MaskWrite.others_as_today
func ownWrite(ctx context.Context) bool {
	return model.ActorFrom(ctx).ID != "" && model.InternalFrom(ctx) == "" && outerFrom(ctx) == nil
}

type byCodeKey struct{}

// ByCode is ctx, whose actor the code of a module acts as (z0.As): what it writes is the actor's act, and its body is the code's, which reads raw. So no
// value of it is one the actor gave (notedOf), or their own row of the trail would tell them what the code read; a side they may see stays. Only z0.As sets
// it: a request of the person, the pages' included, and a step of a flow carry none.
// Law: MaskWrite.own_row_tells_nothing
func ByCode(ctx context.Context) context.Context { return context.WithValue(ctx, byCodeKey{}, true) }

// givenOf is what the client gives of the fields of r in body, a body the engine was handed, in its canonical form (reader.given): the members that
// names names, never of a Generated field, whose value the database makes after the comparison. A create's names is nil: its body holds the Defaults of
// what the client left out too, which count, for the published description has them, but not that of a field no client may send (Field.Given): the
// row would tell what the Hook decided. The Hook changes a deep copy of a record (runHook), so no value of it is one of these.
func givenOf(r model.Resource, body model.Record, names Names) model.Record {
	out := model.Record{}
	for _, f := range r.Fields {
		v, sent := body[f.Name]
		if _, named := names[f.Name]; sent && !f.Generated && (named || names == nil && !f.Given()) {
			out[f.Name] = v
		}
	}
	return out
}

// everyones is the names an audit trigger keeps no value of whoever the writer is and whatever they sent: the fields r.Redacts names on each of recs (a
// settings row stamped redacted), the fields the table in force leaves out of some allow get or list row (whatever the row's conditions and whatever the
// writer sees: a reader of the trail may see less than the writer did), and every Secret or Digest field of the live schema (a Digest is a
// Secret), so a trigger made before the field was a Secret still keeps no value of it. Any side alone would leak, so all count. The table's
// side asks no rule: it is what the rule of this write already read (rd.hides), and only a write the rows did not judge reads the table (r.Hides).
func everyones(ctx context.Context, rd *reader, r model.Resource, recs ...model.Record) (names []string, err error) {
	for _, f := range r.Fields {
		if f.Secret {
			names = append(names, f.Name)
		}
	}
	if r.Redacts != nil {
		for _, rec := range recs {
			if rec != nil {
				names = append(names, r.Redacts(rec)...)
			}
		}
	}
	table := rd.hides
	if !rd.hidesKnown && r.Hides != nil {
		table, err = r.Hides(ctx, rd)
		if rd.dbErr != nil {
			return nil, rd.dbErr
		}
		if err != nil {
			return nil, err
		}
	}
	return slices.Concat(names, table), nil
}

// hiddenOn is the fields the caller's mask hides on old, the stored record of its update or patch: what its get of old leaves out, which is
// the mask of the write's own decision (the judge gives a write the mask of the get rows), and every field when no get row shows old. It is
// nil when no mask bounds the write: a resource with no rule (the engine's own fixtures), the write of the action the route names (its Input
// is the action's), a write made for an outer one (a Hook's Writer, a cascade, a step) and a handler's own write, which see every field. The
// rows are asked as the get, without the token (the write's own ask checks it). The mask reads the record as Mask does.
// ponytail: one more ask of the rows on every client update or patch (clientWrite); take the mask from the write's own ask if target ever
// asks before the merge.
// Law: MaskWrite.noninterference_any_order
func hiddenOn(ctx context.Context, tx model.Tx, r model.Resource, old model.Record) (map[string]bool, error) {
	if r.Judge == nil || named(ctx, r, old) != "" || outerFrom(ctx) != nil || model.InternalFrom(ctx) != "" {
		return nil, nil
	}
	rd := &reader{tx: tx, peers: r.Peers}
	fs, err := ruleScope(ctx, rd, r, request(ctx, r, model.OpGet))
	shows := err == nil
	if _, refused := errors.AsType[*model.Refusal](err); err != nil && !refused {
		return nil, err
	}
	if shows {
		if shows, err = model.Matches(tx, fs, old); err != nil {
			return nil, err
		}
	}
	if shows {
		return failing(tx, r, rd.mask, old)
	}
	all := make(map[string]bool, len(r.Fields))
	for _, f := range r.Fields {
		all[f.Name] = true
	}
	return all, nil
}

// outsideOf is the guarded fields of hidden: outside the caller's write. A body that names one answers unknown_field (unknownOutside), and the
// record keeps its stored value, on a replace too. A hidden field no guard reads (a write-only one) is the caller's to write.
// Law: MaskWrite.put_of_get_keeps
func outsideOf(r model.Resource, hidden map[string]bool) map[string]bool {
	var out map[string]bool
	for _, f := range r.Fields {
		if hidden[f.Name] && guarded(r, f) {
			if out == nil {
				out = map[string]bool{}
			}
			out[f.Name] = true
		}
	}
	return out
}

// unknownOutside is the refusal of a body that names a field outside the caller's write: each is a member that is no field of the resource
// (unknown_field, the answer Check gives one), whatever its value. It reads no stored value of such a field, and every other check comes after.
// Law: MaskWrite.named_outside_unknown
func unknownOutside(r model.Resource, body model.Record, hidden map[string]bool) error {
	var errs []FieldError
	for _, f := range r.Fields {
		if _, sent := body[f.Name]; sent && hidden[f.Name] && guarded(r, f) {
			errs = append(errs, FieldError{Field: "/" + f.Name, Code: model.CodeUnknownField, Detail: fmt.Sprintf("unknown field %q", f.Name)})
		}
	}
	if errs == nil {
		return nil
	}
	return newInvalid(errs)
}

// clientWrite is the body of a client's update or patch (finish): it asks the caller's mask (hiddenOn) on every such write, so whether the
// rows are asked, and the error they can give, never depends on a stored value; refuses a body that names a field outside the write
// (unknownOutside, first); then mk makes the new record of old, given the hidden fields. rd keeps the provenance the rule and check A read
// (reader.named): a hidden field is changed when the body names it, and on a replace when it is not outside and the replace does not keep
// it, since a PUT writes each such field with the body's value, its Default or null; an unsent Secret or z0-made field (Field.ServerSet: a
// digest, its hint, previous digest and window end) is kept as stored (keepSecrets), so it is no edit.
// Law: MaskWrite.write_noninterference
func clientWrite(ctx context.Context, tx model.Tx, r model.Resource, op model.Op, old, body model.Record, rd *reader, mk func(old model.Record, hidden map[string]bool) (model.Record, error)) (model.Record, error) {
	hidden, err := hiddenOn(ctx, tx, r, old)
	if err != nil {
		return nil, err
	}
	if err := unknownOutside(r, body, hidden); err != nil {
		return nil, err
	}
	rec, err := mk(old, hidden)
	if err != nil {
		return nil, err
	}
	rd.named = nil
	if len(hidden) > 0 {
		out := outsideOf(r, hidden)
		rd.named = make(map[string]bool, len(hidden))
		for name := range hidden {
			_, sent := body[name]
			f, _ := r.Field(name)
			rd.named[name] = sent || op == model.OpUpdate && !out[name] && !f.Secret && !f.ServerSet()
		}
	}
	return rec, nil
}

// maskOf is shown as the filters of each field (Query.Mask), nil for none: what a store weighs a page with.
func maskOf(r model.Resource, shown map[string]model.Cond) map[string][]model.Where {
	if len(shown) == 0 {
		return nil
	}
	out := make(map[string][]model.Where, len(shown))
	for name, c := range shown {
		out[name] = shownWhere(r, c)
	}
	return out
}

// shownWhere is the filters of the condition c of a field mask: where the field is shown. One core cannot judge is FALSE.
func shownWhere(r model.Resource, c model.Cond) []model.Where {
	w, err := r.Scope([]model.Cond{c})
	if err != nil {
		return []model.Where{{Cmp: model.Any}} // an Any of none: FALSE
	}
	return w
}

// neverShown is the fields of shown whose condition core judges FALSE for every record (an Any of none, as shownWhere makes it): the field
// is shown on no record, so a control does not offer a parameter on it.
func neverShown(r model.Resource, shown map[string]model.Cond) map[string]bool {
	var out map[string]bool
	for name, c := range shown {
		if w := shownWhere(r, c); len(w) == 1 && w[0].Cmp == model.Any && len(w[0].Sub) == 0 {
			if out == nil {
				out = map[string]bool{}
			}
			out[name] = true
		}
	}
	return out
}

// maskQuery makes the client's filters of q and its sort read a masked field as empty (draft §6): a filter on a field of shown is the
// filter of the masked value, its value where the field is shown and its value on an empty field where it is hidden. A filter that is not
// TRUE on an empty field (an eq, a range, an in, a contains, _null=false) holds only where the field is shown; one that is (_null=true, _ne)
// holds wherever it is hidden, the shown test made two-valued as the store's projection makes it ((shown) IS TRUE). Either way no hidden
// value decides it. The sort value is NULL where it is hidden (Query.SortMask). The store returns the records masked (Query.Mask), so the
// cursor is made of the masked record.
// Law: Mask.mask_noninterference
func maskQuery(r model.Resource, q *model.Query, shown map[string]model.Cond) {
	if len(shown) == 0 {
		return
	}
	q.Mask = maskOf(r, shown)
	fs := make([]model.Where, len(q.Filters))
	for i, f := range q.Filters {
		fs[i] = f
		if w, ok := q.Mask[f.Field]; ok {
			// a client's filter reads no store; an error is TriFalse
			if empty, _ := model.Eval(nil, f, model.Record{}); empty == model.TriTrue {
				is := model.Where{Cmp: model.Unless, Sub: []model.Where{{Cmp: model.All, Sub: w}, {Cmp: model.Any}}} // (shown) IS TRUE
				fs[i] = model.Where{Cmp: model.Any, Sub: []model.Where{{Cmp: model.Not, Sub: []model.Where{is}}, f}}
			} else {
				fs[i] = model.Where{Cmp: model.All, Sub: append(slices.Clip(w), f)}
			}
		}
	}
	q.Filters = fs
	if w, ok := q.Mask[q.SortField]; ok {
		q.SortMask = w
	}
}

// Mask is the record rec of r without the fields shown hides on it (see mask): what an idempotent replay shows.
// Law: Mask.mask_noninterference
func Mask(tx model.Tx, r model.Resource, rec model.Record, shown map[string]model.Cond) (model.Record, error) {
	one := []model.Record{rec}
	err := mask(tx, r, one, shown)
	return one[0], err
}

// masked is the answer of a write of the stored record rec (answer), without the fields shown hides on it.
func masked(tx model.Tx, r model.Resource, rec model.Record, shown map[string]model.Cond) (model.Record, error) {
	rec, err := Mask(tx, r, rec, shown)
	if err != nil {
		return nil, err
	}
	return answer(tx, r, rec)
}
