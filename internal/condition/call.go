// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The built-in functions of a value: the grammar {"round": [x, 2]} and its binder. The functions of model.Call have a
// SQL twin and may stand over a field of the record; fold and date have none (the app's fold and the zone database are Go's alone), so they
// are computed at bind and refused over a term that is open.
// Law: Builtins.compile_faithful

package condition

import (
	"maps"
	"slices"
	"time"
	_ "time/tzdata" // a zone means the same on every host
	"unicode/utf8"

	"github.com/agentum-cloud/z0/internal/model"
)

// The two functions Go alone computes.
const (
	FnFold = "fold" // (x): the app's text fold, WithSearchFold
	FnDate = "date" // (instant, zone): the calendar date of the instant in the zone
)

var emailKind = model.Types[model.Email].Name

var localFunctions = map[string]struct {
	in  []model.Type
	out model.Type
}{
	FnFold: {[]model.Type{model.String}, model.String},
	FnDate: {[]model.Type{model.Time, model.String}, model.Date},
}

func functions() []string {
	names := slices.Sorted(maps.Keys(localFunctions))
	for _, fn := range model.Functions() {
		names = append(names, string(fn))
	}
	return names
}

func sig(name string) (in []model.Type, out model.Type, ok bool) {
	if s, found := localFunctions[name]; found {
		return s.in, s.out, true
	}
	return model.Sig(model.Fn(name))
}

func isCall(name string) bool { _, _, ok := sig(name); return ok }

// call reads {"round": [x, 2]} and its like: as many values as the function takes.
func (b *builder) call(m Member) Value {
	b.f.push(m.Name)
	defer b.f.pop()
	if !b.count() {
		return Value{}
	}
	in, _, _ := sig(m.Name)
	if len(m.Value.Elems) != len(in) {
		b.f.add(FaultWrongType, "%s takes a list of %d values", m.Name, len(in))
		return Value{}
	}
	out := Value{Kind: Call, Fn: m.Name}
	for i, a := range m.Value.Elems {
		b.f.pushIdx(i)
		out.Args = append(out.Args, b.operand(a))
		b.f.pop()
	}
	return out
}

// argField is what an argument of type t is read as: a text (an Email is stored as its normal text, so a function of a text takes one), an
// instant, or a number.
func argField(fn string, t model.Type) Field {
	switch t {
	case model.String:
		return Field{Name: fn, Kind: model.Types[model.String].Name, text: true}
	case model.Time:
		return Field{Name: fn, Kind: timeKind}
	}
	return numberField(fn)
}

// call is the expression of a function. Over a record it is an Expr the Store computes (a twin); over closed values it is computed here, by
// model.Call or, for fold and date, by Go alone, which refuses an open term.
func (w *walker) call(v Value) (operand, bool) {
	w.f.push(v.Fn)
	defer w.f.pop()
	in, out, known := sig(v.Fn)
	if !known || len(v.Args) != len(in) {
		w.f.add(FaultWrongType, "%s takes %d values", v.Fn, len(in))
		return operand{}, false
	}
	args, ok := make([]*model.Expr, len(in)), true
	for i, a := range v.Args {
		want := argField(v.Fn, in[i])
		w.f.pushIdx(i)
		o, read := w.expr(a, want)
		if read && !want.takes(o.kind) {
			w.f.add(FaultKindMismatch, "%s takes a %s, not a %s", v.Fn, want.Kind, o.kind)
			read = false
		}
		w.f.pop()
		ok, args[i] = ok && read, o.e
	}
	if !ok {
		return operand{}, false
	}
	kind := model.Types[out].Name
	e := &model.Expr{Op: model.ExprFn, Fn: model.Fn(v.Fn), Type: out, Args: args}
	if _, scaled := e.RoundScale(); v.Fn == string(model.FnRound) && (!scaled || v.Args[1].Kind != Literal) { // S is written into the twin
		w.f.pushIdx(1)
		w.f.add(FaultWrongType, "round takes a literal number of places, a whole number from 0 to %d", model.MaxRoundScale)
		w.f.pop()
		return operand{}, false
	}
	for _, a := range args {
		if a.Closed() {
			continue
		}
		if v.Fn == FnFold || v.Fn == FnDate {
			w.f.add(FaultKindMismatch, "%s is computed by Go alone: it takes values known when the request is judged, never a field of a record", v.Fn)
			return operand{}, false
		}
		return operand{e: e, kind: kind}, true
	}
	return operand{e: w.closedCall(v.Fn, args, kind), kind: kind}, true
}

// closedCall is the value of fn over arguments that are constants: one that cannot be computed stays so.
func (w *walker) closedCall(fn string, args []*model.Expr, kind string) *model.Expr {
	vals := make([]any, len(args))
	for i, a := range args {
		if a.Op == model.ExprFail {
			return &failed
		}
		vals[i] = a.Value
	}
	var v any
	var ok bool
	switch fn {
	case FnFold:
		v, ok = w.foldText(vals[0])
	case FnDate:
		v, ok = dateIn(vals[0], vals[1])
	default:
		v, ok = model.Call(model.Fn(fn), vals)
		if s, isText := v.(string); fn == string(model.FnConcat) && isText && utf8.RuneCountInString(s) > model.MaxString {
			// a text no String can hold is refused, or a chain of inputs doubling it would never end
			w.f.add(FaultTooLarge, "a concat is longer than %d characters", model.MaxString)
			return &failed
		}
	}
	if !ok {
		return &failed
	}
	return constant(kind, v)
}

// foldText is the app's fold of a text, NULL for NULL; a text PostgreSQL could not hold, in or out, cannot be computed (Builtins).
func (w *walker) foldText(x any) (any, bool) {
	if x == nil {
		return nil, true
	}
	s, isText := x.(string)
	if !isText || !model.TextOK(s) {
		return nil, false
	}
	fold := w.fold
	if fold == nil {
		fold = model.DefaultFold
	}
	r := fold(s)
	return r, model.TextOK(r)
}

// dateIn is the date, as 2006-01-02, of the instant at in the IANA zone: NULL for a NULL; a zone the database does not know, "" and
// "Local" (the host's own), and an instant that is no instant, cannot be computed, even beside a NULL.
func dateIn(at, zone any) (any, bool) {
	var loc *time.Location
	if zone != nil {
		name, isText := zone.(string)
		if !isText || name == "" || name == "Local" || !utf8.ValidString(name) {
			return nil, false
		}
		var err error
		if loc, err = time.LoadLocation(name); err != nil {
			return nil, false
		}
	}
	var t time.Time
	if at != nil {
		text, isText := at.(string)
		if !isText {
			return nil, false
		}
		var err error
		if t, err = time.Parse(time.RFC3339Nano, text); err != nil {
			return nil, false
		}
	}
	if at == nil || zone == nil {
		return nil, true
	}
	return t.In(loc).Format(time.DateOnly), true
}
